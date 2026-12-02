package da

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto/kzg4844"
	"github.com/ethereum/go-ethereum/ethdb"
	"github.com/ethereum/go-ethereum/ethdb/pebble"

	"github.com/metisl2/metis/protocol"
)

// Archive owns a single local scheduling domain. Pebble locks out concurrent writers.
type Archive struct {
	db         ethdb.KeyValueStore
	writer     sync.Mutex
	handoff    sync.RWMutex
	handoffErr error
}
type Prepared struct {
	ID                    common.Hash
	Parent                protocol.Head
	Manifest              BatchManifest
	CollectionStartedAt   time.Time
	FinalizationStartedAt time.Time
	PreparedAt            time.Time
	FinalizationDuration  time.Duration
}

func OpenArchive(dir string, readonly bool) (*Archive, error) {
	db, err := pebble.New(dir, 16, 16, "", readonly)
	if err != nil {
		return nil, err
	}
	a := &Archive{db: db}
	if !readonly {
		found, err := db.Has([]byte(sealingKey))
		if err == nil && found {
			err = a.resumeFreeze()
		}
		if err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	return a, nil
}
func (a *Archive) resumeFreeze() error {
	data, err := a.db.Get([]byte(sealingKey))
	if err != nil {
		return err
	}
	var p Prepared
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	_, err = a.publishPrepared(p)
	return err
}

func (a *Archive) Close() error { return a.db.Close() }

func objectKey(kind byte, id common.Hash) []byte { return append([]byte{kind}, id[:]...) }
func slotKey(height uint64) []byte               { return binary.BigEndian.AppendUint64([]byte{'s'}, height) }

// PreparedPage is ordered by durable publication to the local read API. A
// consumer can resume at Next even if lower-valued BatchIDs appear later.
type PreparedPage struct {
	IDs  []common.Hash
	Next uint64
}

const MaxPreparedPage = 64
const (
	sealingKey = "sealing"
	activeKey  = "active"
)

func (a *Archive) List(after uint64) (PreparedPage, error) {
	a.handoff.RLock()
	defer a.handoff.RUnlock()
	if a.handoffErr != nil {
		return PreparedPage{}, a.handoffErr
	}
	page := PreparedPage{Next: after, IDs: []common.Hash{}}
	if after == math.MaxUint64 {
		return page, nil
	}
	it := a.db.NewIterator([]byte{'l'}, binary.BigEndian.AppendUint64(nil, after+1))
	defer it.Release()
	for len(page.IDs) < MaxPreparedPage && it.Next() {
		page.Next = binary.BigEndian.Uint64(it.Key()[1:])
		page.IDs = append(page.IDs, common.BytesToHash(it.Value()))
	}
	return page, it.Error()
}

func (a *Archive) index(tx ethdb.Batch, id common.Hash) error {
	var seq uint64
	key := []byte("sequence")
	found, err := a.db.Has(key)
	if err != nil {
		return err
	}
	if found {
		data, err := a.db.Get(key)
		if err != nil {
			return err
		}
		seq = binary.BigEndian.Uint64(data)
	}
	if seq == math.MaxUint64 {
		return errors.New("prepared archive sequence exhausted")
	}
	next := binary.BigEndian.AppendUint64(nil, seq+1)
	if err = tx.Put(key, next); err != nil {
		return err
	}
	return tx.Put(append([]byte{'l'}, next...), id[:])
}
func (a *Archive) Get(id common.Hash) (Prepared, error) {
	a.handoff.RLock()
	defer a.handoff.RUnlock()
	if a.handoffErr != nil {
		return Prepared{}, a.handoffErr
	}
	return a.prepared(id)
}

func (a *Archive) prepared(id common.Hash) (Prepared, error) {
	var p Prepared
	b, err := a.db.Get(objectKey('m', id))
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal(b, &p); err != nil {
		return p, err
	}
	got, err := p.Manifest.ID()
	if err != nil || got != id || p.ID != id || p.Parent.H == math.MaxUint64 || p.Parent.H+1 != p.Manifest.StartHeight || p.Parent.BlockID != p.Manifest.ParentBlockID {
		return p, errors.New("invalid archived manifest or parent")
	}
	return p, nil
}

var errUnusableArtifact = errors.New("prepared artifact unavailable or invalid")

func (a *Archive) Blob(id common.Hash, index uint32) (kzg4844.Blob, error) {
	var blob kzg4844.Blob
	a.handoff.RLock()
	defer a.handoff.RUnlock()
	if a.handoffErr != nil {
		return blob, a.handoffErr
	}
	found, err := a.db.Has(objectKey('m', id))
	if err != nil {
		return blob, err
	}
	if !found {
		return blob, errUnusableArtifact
	}
	key := binary.BigEndian.AppendUint32(objectKey('b', id), index)
	b, err := a.db.Get(key)
	if err != nil {
		if found, hasErr := a.db.Has(key); hasErr == nil && !found {
			return blob, errUnusableArtifact
		}
		return blob, err
	}
	if len(b) != len(blob) {
		return blob, fmt.Errorf("%w: invalid archived blob size", errUnusableArtifact)
	}
	copy(blob[:], b)
	return blob, nil
}

func (a *Archive) freeze(ctx context.Context, active collection, finalizing time.Time, m BatchManifest, blobs []kzg4844.Blob, domain protocol.BlockIDDomain) (Prepared, error) {
	id, err := m.ID()
	if err != nil {
		return Prepared{}, err
	}
	parent := active.Parent
	p := Prepared{ID: id, Parent: parent, Manifest: m, CollectionStartedAt: active.First.UTC(), FinalizationStartedAt: finalizing.UTC()}
	if parent.H == math.MaxUint64 || m.StartHeight != parent.H+1 || m.ParentBlockID != parent.BlockID {
		return Prepared{}, errors.New("batch does not extend selected parent")
	}
	if _, err = RecoverBatch(m, blobs, domain); err != nil {
		return Prepared{}, err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return Prepared{}, err
	}
	tx := a.db.NewBatch()
	defer tx.Close()
	for i := range blobs {
		key := binary.BigEndian.AppendUint32(objectKey('b', id), uint32(i))
		if err = tx.Put(key, blobs[i][:]); err != nil {
			return Prepared{}, err
		}
	}
	// Freeze bytes and the recovery intent before making the task discoverable.
	if err = tx.Put([]byte(sealingKey), b); err != nil {
		return Prepared{}, err
	}
	a.handoff.Lock()
	defer a.handoff.Unlock()
	if err := context.Cause(ctx); err != nil {
		return Prepared{}, err
	}
	if err = tx.Write(); err != nil {
		return Prepared{}, err
	}
	if a.handoffErr = a.db.SyncKeyValue(); a.handoffErr != nil {
		return Prepared{}, a.handoffErr
	}
	return a.publishPrepared(p)
}

// publishPrepared completes a durable freeze, including one interrupted by restart.
// The caller owns the handoff lock or has exclusive access during OpenArchive.
func (a *Archive) publishPrepared(p Prepared) (Prepared, error) {
	key := objectKey('m', p.ID)
	found, err := a.db.Has(key)
	if err != nil {
		return Prepared{}, err
	}
	tx := a.db.NewBatch()
	defer tx.Close()
	if found {
		p, err = a.prepared(p.ID)
		if err != nil {
			return Prepared{}, err
		}
	} else {
		p.PreparedAt = time.Now().UTC()
		p.FinalizationDuration = p.PreparedAt.Sub(p.FinalizationStartedAt)
		b, err := json.Marshal(p)
		if err != nil {
			return Prepared{}, err
		}
		if err = tx.Put(key, b); err != nil {
			return Prepared{}, err
		}
		if err = a.index(tx, p.ID); err != nil {
			return Prepared{}, err
		}
	}
	if err = tx.Delete([]byte(sealingKey)); err != nil {
		return Prepared{}, err
	}
	if err = tx.Put(slotKey(p.Manifest.StartHeight), p.ID[:]); err != nil {
		return Prepared{}, err
	}
	if err = tx.DeleteRange([]byte{'r'}, []byte{'s'}); err != nil {
		return Prepared{}, err
	}
	if err = tx.Delete([]byte(activeKey)); err != nil {
		return Prepared{}, err
	}
	if err = tx.Write(); err != nil {
		return Prepared{}, err
	}
	a.handoffErr = a.db.SyncKeyValue()
	return p, a.handoffErr
}

// CoveredHead walks only the selected contiguous frozen tasks. The caller supplies
// the authenticated settlement anchor and local jointly installed source heads.
func (a *Archive) CoveredHead(anchor protocol.Head, settlement common.Hash, domain protocol.BlockIDDomain, installed func(uint64) (protocol.Head, error)) (protocol.Head, error) {
	local, err := installed(anchor.H)
	if err != nil {
		return anchor, err
	}
	if local != anchor {
		return anchor, fmt.Errorf("settlement anchor differs from installed history at %d", anchor.H)
	}
	for anchor.H != math.MaxUint64 {
		p, ok, err := a.selected(anchor, settlement)
		if err != nil || !ok {
			return anchor, err
		}
		next, err := installed(p.Manifest.EndHeight)
		if err != nil {
			return anchor, err
		}
		if next.BlockID != p.Manifest.LastBlockID {
			return anchor, nil
		}
		if err = a.verifyFrozen(p, domain); err != nil {
			if errors.Is(err, errUnusableArtifact) {
				return anchor, nil
			}
			return anchor, err
		}
		anchor = next
	}
	return anchor, errors.New("height exhausted")
}

func (a *Archive) verifyFrozen(p Prepared, domain protocol.BlockIDDomain) error {
	if len(p.Manifest.BlobVersionedHashes) > MaxBatchBlobs {
		return fmt.Errorf("%w: invalid archived blob count", errUnusableArtifact)
	}
	var err error
	blobs := make([]kzg4844.Blob, len(p.Manifest.BlobVersionedHashes))
	for i := range blobs {
		blobs[i], err = a.Blob(p.ID, uint32(i))
		if err != nil {
			return err
		}
	}
	if _, err = RecoverBatch(p.Manifest, blobs, domain); err != nil {
		return errors.Join(errUnusableArtifact, err)
	}
	return nil
}

const deploymentKey = "deployment"

// BoundTo checks the archive's authenticated deployment before serving it offline.
func (a *Archive) BoundTo(network, instance common.Hash) (bool, error) {
	found, err := a.db.Has([]byte(deploymentKey))
	if err != nil || !found {
		return false, err
	}
	stored, err := a.db.Get([]byte(deploymentKey))
	if err != nil {
		return false, err
	}
	if !bytes.Equal(stored, append(bytes.Clone(network[:]), instance[:]...)) {
		return false, errors.New("archive belongs to another deployment")
	}
	return true, nil
}

// Bind keeps the selected task chain in exactly one Ethereum deployment domain.
func (a *Archive) Bind(network, instance common.Hash) error {
	if found, err := a.BoundTo(network, instance); err != nil || found {
		return err
	}
	if err := a.db.Put([]byte(deploymentKey), append(bytes.Clone(network[:]), instance[:]...)); err != nil {
		return err
	}
	return a.db.SyncKeyValue()
}

func (a *Archive) selected(parent protocol.Head, profile common.Hash) (Prepared, bool, error) {
	key := slotKey(parent.H + 1)
	found, err := a.db.Has(key)
	if err != nil || !found {
		return Prepared{}, false, err
	}
	id, err := a.db.Get(key)
	if err != nil {
		return Prepared{}, false, err
	}
	p, err := a.Get(common.BytesToHash(id))
	return p, err == nil && p.Parent == parent && p.Manifest.SettlementProfileID == profile, err
}
