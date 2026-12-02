package da

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/crypto/kzg4844"
	"github.com/klauspost/compress/zstd"

	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/protocol"
)

// Rebuild the guest input and public values independently from the signed NORMAL vector.
func TestSegmentOpening(t *testing.T) {
	record, err := os.ReadFile("../spec/testvectors/normal.ssz")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := protocol.DecodeRecord(record); err != nil {
		t.Fatal(err)
	}
	raw := append(binary.LittleEndian.AppendUint32(nil, uint32(len(record))), record...)
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBestCompression), zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	frame := encoder.EncodeAll(raw, nil)
	if err := encoder.Close(); err != nil {
		t.Fatal(err)
	}
	segment := binary.LittleEndian.AppendUint16(nil, 1)
	segment = binary.LittleEndian.AppendUint32(segment, 1)
	segment = binary.LittleEndian.AppendUint64(segment, uint64(len(raw)))
	segment = binary.LittleEndian.AppendUint64(segment, uint64(len(frame)))
	segment = append(segment, frame...)
	blobs, err := Pack(segment)
	if err != nil {
		t.Fatal(err)
	}
	p := Position{Network: protocol.NetworkInstanceID(common.HexToHash("0x01")), Settlement: common.HexToHash("0x02"), Batch: common.HexToHash("0x03")}
	commitment, proof, y, err := p.Opening(&blobs[0])
	if err != nil {
		t.Fatal(err)
	}
	h := kzg4844.CalcBlobHashV1(sha256.New(), &commitment)
	z := p.Challenge(&blobs[0], h)
	if err := kzg4844.VerifyProof(commitment, z, y, proof); err != nil {
		t.Fatal(err)
	}
	public := bytes.Join([][]byte{p.Network[:], p.Settlement[:], p.Batch[:], binary.BigEndian.AppendUint32(nil, p.Index), h[:], binary.BigEndian.AppendUint32(nil, uint32(len(segment))), z[:], y[:], crypto.Keccak256(raw)}, nil)
	profile, err := jsonfile.Read[struct{ BlockIDDomain common.Hash }]("../genesis/profile.json")
	if err != nil {
		t.Fatal(err)
	}
	plain, _, err := BuildBatch([][]byte{record}, common.HexToHash("0x04"), protocol.BlockIDDomain(profile.BlockIDDomain))
	if err != nil {
		t.Fatal(err)
	}
	compressed := plain
	compressed.EncodedLength = uint64(len(segment))
	compressed.BlobVersionedHashes = []common.Hash{h}
	id, err := compressed.ID()
	if err != nil {
		t.Fatal(err)
	}
	plainID, err := plain.ID()
	if err != nil || plainID == id {
		t.Fatal("codec must change carrier identity", err)
	}
	position := Position{Network: protocol.NetworkInstanceID(compressed.NetworkInstanceID), Settlement: p.Settlement, Batch: id}
	point := position.Challenge(&blobs[0], h)
	opening, claim, err := kzg4844.ComputeProof(&blobs[0], point)
	if err != nil {
		t.Fatal(err)
	}
	if err = kzg4844.VerifyProof(commitment, point, claim, opening); err != nil {
		t.Fatal(err)
	}
	fixture, err := json.MarshalIndent(struct {
		Manifest                                     BatchManifest
		Batch, Settlement, BlockDomain, Point, Claim common.Hash
	}{compressed, id, p.Settlement, profile.BlockIDDomain, common.Hash(point), common.Hash(claim)}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	dir := os.Getenv("METIS_BLOB_INPUT")
	files := map[string][]byte{"public.bin": public, "blob.bin": blobs[0][:], "manifest.json": append(fixture, '\n')}
	for name, value := range files {
		if dir != "" {
			if err := os.WriteFile(filepath.Join(dir, name), value, 0600); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile("../spec/testvectors/da/segment/" + name)
		if err != nil || !bytes.Equal(want, value) {
			t.Fatalf("changed segment %s: %v", name, err)
		}
	}
}

// Exercise both carrier choices on the largest signed Record, including the
// recovery notice. The recovered bytes must identify the very same liability.
func TestMaximumRecoveryCarriers(t *testing.T) {
	file, err := os.Open("../spec/testvectors/requests/TestMaximumRecoveryRecords.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	zipped, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = zipped.Close() }()
	var vector struct {
		Steps []struct{ Record hexutil.Bytes }
	}
	if err = json.NewDecoder(zipped).Decode(&vector); err != nil {
		t.Fatal(err)
	}
	raw := vector.Steps[len(vector.Steps)-1].Record
	if len(raw) != 1053625 {
		t.Fatalf("maximum record: %d", len(raw))
	}
	profile, err := jsonfile.Read[struct{ BlockIDDomain common.Hash }]("../genesis/profile.json")
	if err != nil {
		t.Fatal(err)
	}
	domain := protocol.BlockIDDomain(profile.BlockIDDomain)
	base, err := replayManifest([][]byte{raw}, common.HexToHash("0x04"), domain)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		compress bool
		codec    uint16
		blobs    int
	}{{false, codecNone, 9}, {true, codecZstd, 1}} {
		var encoder segmentEncoder
		if err = encoder.append(raw, c.compress); err != nil {
			t.Fatal(err)
		}
		sealed, err := encoder.seal(nil)
		if err != nil || binary.LittleEndian.Uint16(sealed) != c.codec {
			t.Fatal("codec selection", err)
		}
		m, blobs, err := packManifest(base, sealed)
		if err != nil || len(blobs) != c.blobs {
			t.Fatal("blob count", len(blobs), err)
		}
		id, err := m.ID()
		if err != nil {
			t.Fatal(err)
		}
		for i := range blobs {
			p := Position{Network: protocol.NetworkInstanceID(m.NetworkInstanceID), Settlement: common.HexToHash("0x02"), Batch: id, Index: uint32(i)}
			commitment, proof, y, err := p.Opening(&blobs[i])
			if err != nil {
				t.Fatal(err)
			}
			if err = kzg4844.VerifyProof(commitment, p.Challenge(&blobs[i], m.BlobVersionedHashes[i]), y, proof); err != nil {
				t.Fatal(err)
			}
		}
		rows, err := RecoverBatch(m, blobs, domain)
		if err != nil || len(rows) != 1 || !bytes.Equal(rows[0], raw) {
			t.Fatal("recovered maximum record", err)
		}
		t.Logf("codec=%d record=%d sealed=%d openings=%d", c.codec, len(raw), len(sealed), len(blobs))
	}
}
