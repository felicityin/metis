package da

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/metisl2/metis/protocol"
)

type CollectionPolicy struct {
	Through  uint64
	MaxWait  time.Duration
	Compress bool
}

type batchStream struct {
	records                                [][]byte
	stream                                 []byte
	segment                                segmentEncoder
	total                                  int
	previous, instance, profile, execution common.Hash
}
type collection struct {
	Parent     protocol.Head
	Settlement common.Hash
	First      time.Time
	Deadline   time.Time
	End        uint64
	Compress   bool
}

func recordKey(h uint64) []byte { return binary.BigEndian.AppendUint64([]byte{'r'}, h) }

// Collect receives only jointly installed records. load must honor context cancellation;
// when caught up it may wait for the next commit until the collection deadline.
// through provides an explicit operational sealing boundary.
func (a *Archive) Collect(ctx context.Context, parent protocol.Head, settlement common.Hash, domain protocol.BlockIDDomain, policy CollectionPolicy, load func(context.Context, uint64) ([]byte, error)) (Prepared, error) {
	if policy.Through <= parent.H || policy.MaxWait <= 0 {
		return Prepared{}, errors.New("invalid collection range or duration")
	}
	a.writer.Lock()
	defer a.writer.Unlock()
	if p, ok, err := a.reusable(ctx, parent, settlement, domain, load); err != nil || ok {
		return p, err
	}
	active := collection{Parent: parent, Settlement: settlement, End: parent.H, Compress: policy.Compress}
	active, err := a.resume(active)
	if err != nil {
		return Prepared{}, err
	}
	batch := batchStream{previous: parent.BlockID}
	if err := batch.collect(ctx, a, &active, domain, policy, load); err != nil {
		return Prepared{}, err
	}
	finalizing := time.Now()
	if batch.segment.count > 0 {
		batch.stream, err = batch.segment.seal(batch.stream)
		if err != nil {
			return Prepared{}, err
		}
	}
	m, err := replayManifest(batch.records, settlement, domain)
	if err != nil {
		return Prepared{}, err
	}
	m, blobs, err := packManifest(m, batch.stream)
	if err != nil {
		return Prepared{}, err
	}
	return a.freeze(ctx, active, finalizing, m, blobs, domain)
}

// Check even a selection reached after a gap against the source's current tail.
func (a *Archive) reusable(ctx context.Context, parent protocol.Head, settlement common.Hash, domain protocol.BlockIDDomain, load func(context.Context, uint64) ([]byte, error)) (Prepared, bool, error) {
	p, ok, err := a.selected(parent, settlement)
	if err != nil || !ok {
		return p, false, err
	}
	raw, err := load(ctx, p.Manifest.EndHeight)
	if err != nil {
		return p, false, err
	}
	r, err := protocol.DecodeRecord(raw)
	if err != nil {
		return p, false, err
	}
	root, err := protocol.HashTreeRoot(&r.Header)
	if err != nil {
		return p, false, err
	}
	if common.Hash(protocol.DeriveBlockID(protocol.HeaderRoot(root), domain)) != p.Manifest.LastBlockID {
		return p, false, nil
	}
	err = a.verifyFrozen(p, domain)
	if errors.Is(err, errUnusableArtifact) {
		return p, false, nil
	}
	return p, true, err
}

func (a *Archive) resume(active collection) (collection, error) {
	ok, err := a.db.Has([]byte(activeKey))
	if err != nil {
		return active, err
	}
	if ok {
		b, err := a.db.Get([]byte(activeKey))
		if err != nil {
			return active, err
		}
		var previous collection
		if err = json.Unmarshal(b, &previous); err != nil {
			return active, err
		}
		if previous.Parent == active.Parent && previous.Settlement == active.Settlement {
			active = previous
		}
	}
	return active, nil
}
func (active collection) read(ctx context.Context, a *Archive, h uint64, load func(context.Context, uint64) ([]byte, error)) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var raw []byte
	var err error
	if h <= active.End {
		raw, err = a.db.Get(recordKey(h))
	} else {
		request := ctx
		cancel := func() {}
		if !active.First.IsZero() {
			now := time.Now()
			if !now.Before(active.Deadline) || now.Before(active.First) {
				return nil, nil
			}
			request, cancel = context.WithDeadline(ctx, active.Deadline)
		}
		raw, err = load(request, h)
		expired := errors.Is(request.Err(), context.DeadlineExceeded)
		cancel()
		if expired && ctx.Err() == nil && !active.First.IsZero() {
			return nil, nil
		}
	}
	return raw, err
}
func (active *collection) accept(a *Archive, h uint64, raw []byte, wait time.Duration) error {
	if active.First.IsZero() {
		active.First = time.Now()
		active.Deadline = active.First.Add(wait)
	}
	active.End = h
	b, err := json.Marshal(active)
	if err != nil {
		return err
	}
	tx := a.db.NewBatch()
	defer tx.Close()
	if err = tx.Put(recordKey(h), raw); err != nil {
		return err
	}
	if err = tx.Put([]byte(activeKey), b); err != nil {
		return err
	}
	if err = tx.Write(); err != nil {
		return err
	}
	if err = a.db.SyncKeyValue(); err != nil {
		return err
	}
	return nil
}

func (b *batchStream) admit(h uint64, raw []byte, domain protocol.BlockIDDomain) (bool, error) {
	r, err := protocol.DecodeRecord(raw)
	if err != nil {
		return false, err
	}
	if r.Header.ParentID != b.previous || r.Header.Height != h {
		return false, errors.New("source record does not extend installed history")
	}
	if err := validateReplayContext(r); err != nil {
		return false, err
	}
	if len(b.records) == 0 {
		b.instance = r.Header.Instance
		b.profile, b.execution = r.Header.ProtocolProfile, r.Header.ExecutionProfile
	}
	if r.Header.Instance != b.instance {
		return false, errors.New("source network changed during collection")
	}
	if r.Header.ProtocolProfile != b.profile || r.Header.ExecutionProfile != b.execution {
		return false, nil
	}
	size := len(raw) + 4
	if b.total+size > MaxBatchBytes {
		return false, nil
	}
	if b.segment.count > 0 && (b.segment.raw.Len()+size > MaxSegmentBytes || len(b.stream)+segmentHeaderSize+b.segment.raw.Len()+size > MaxBatchBytes) {
		if err := b.seal(); err != nil {
			return false, err
		}
	}
	if len(b.stream)+segmentHeaderSize+b.segment.raw.Len()+size > MaxBatchBytes {
		return false, nil
	}
	root, err := protocol.HashTreeRoot(&r.Header)
	if err != nil {
		return false, err
	}
	b.previous = common.Hash(protocol.DeriveBlockID(protocol.HeaderRoot(root), domain))
	return true, nil
}

func (b *batchStream) seal() error {
	stream, err := b.segment.seal(b.stream)
	if err != nil {
		return err
	}
	b.stream = stream
	b.segment = segmentEncoder{}
	return nil
}
func (b *batchStream) append(raw []byte, compress bool) (bool, error) {
	size := len(raw) + 4
	if err := b.segment.append(raw, compress); err != nil {
		return false, err
	}
	b.total += size
	b.records = append(b.records, raw)
	const maxTailWaste = BlobCapacity / 8
	nextBoundary := (len(b.stream)/BlobCapacity + 1) * BlobCapacity
	if len(b.stream)+segmentHeaderSize+b.segment.raw.Len() < nextBoundary-maxTailWaste {
		return false, nil
	}
	if err := b.seal(); err != nil {
		return false, err
	}
	tail := len(b.stream) % BlobCapacity
	return tail == 0 || tail >= BlobCapacity-maxTailWaste, nil
}

func (batch *batchStream) collect(ctx context.Context, a *Archive, active *collection, domain protocol.BlockIDDomain, policy CollectionPolicy, load func(context.Context, uint64) ([]byte, error)) error {
	for h := active.Parent.H + 1; ; h++ {
		recorded := h <= active.End
		raw, err := active.read(ctx, a, h, load)
		if raw == nil && err == nil {
			break
		}
		if err != nil {
			return err
		}
		admitted, err := batch.admit(h, raw, domain)
		if err != nil {
			return err
		}
		if !admitted {
			break
		}
		full, err := batch.append(raw, active.Compress)
		if err != nil {
			return err
		}
		if !recorded {
			err = active.accept(a, h, raw, policy.MaxWait)
		}
		if err != nil {
			return err
		}
		if full || h == math.MaxUint64 || h >= policy.Through && h >= active.End {
			break
		}
	}
	return nil
}
