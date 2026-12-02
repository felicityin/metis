package da

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/crypto/kzg4844"
	"github.com/ethereum/go-ethereum/params"

	"github.com/metisl2/metis/protocol"
)

// The second uncompressed segment crosses a blob boundary inside a signed Record.
func TestTwoBlobOpening(t *testing.T) {
	file, err := os.Open("../spec/testvectors/normal-history.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = gz.Close() }()
	entries := tar.NewReader(gz)
	const recordsPerSegment = 50
	records := make([][]byte, 2*recordsPerSegment)
	for {
		h, err := entries.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(h.Name, ".ssz") {
			continue
		}
		height, err := strconv.Atoi(strings.TrimSuffix(h.Name, ".ssz"))
		if err != nil || height < 1 || height > len(records) {
			t.Fatalf("unexpected record %s", h.Name)
		}
		record, err := io.ReadAll(entries)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := protocol.DecodeRecord(record)
		if err != nil || decoded.Header.Height != uint64(height) {
			t.Fatalf("invalid record %d: %v", height, err)
		}
		records[height-1] = record
	}
	var stream, all []byte
	crossHeight := 0
	for start := 0; start < len(records); start += recordsPerSegment {
		var raw []byte
		for j, rec := range records[start : start+recordsPerSegment] {
			if len(rec) == 0 {
				t.Fatal("missing record")
			}
			offset := len(stream) + 22 + len(raw) + 4
			if offset < BlobCapacity && offset+len(rec) > BlobCapacity {
				crossHeight = start + j + 1
			}
			raw = binary.LittleEndian.AppendUint32(raw, uint32(len(rec)))
			raw = append(raw, rec...)
		}
		stream = binary.LittleEndian.AppendUint16(stream, 0)
		stream = binary.LittleEndian.AppendUint32(stream, recordsPerSegment)
		stream = binary.LittleEndian.AppendUint64(stream, uint64(len(raw)))
		stream = binary.LittleEndian.AppendUint64(stream, uint64(len(raw)))
		stream = append(stream, raw...)
		all = append(all, raw...)
	}
	blobs, err := Pack(stream)
	if err != nil || len(blobs) != 2 || crossHeight == 0 {
		t.Fatalf("expected a split record: %d, %v", len(blobs), err)
	}
	pos := Position{Network: protocol.NetworkInstanceID(common.HexToHash("0x01")), Settlement: common.HexToHash("0x02"), Batch: common.HexToHash("0x03")}
	context := bytes.Join([][]byte{pos.Network[:], pos.Settlement[:], pos.Batch[:]}, nil)
	var claims []byte
	precompile := vm.PrecompiledContractsCancun[common.BytesToAddress([]byte{0x0a})]
	for i := range blobs {
		pos.Index = uint32(i)
		c, opening, y, err := pos.Opening(&blobs[i])
		if err != nil {
			t.Fatal(err)
		}
		h := kzg4844.CalcBlobHashV1(sha256.New(), &c)
		z := pos.Challenge(&blobs[i], h)
		encoded := bytes.Join([][]byte{h[:], z[:], y[:], c[:], opening[:]}, nil)
		if _, err = precompile.Run(encoded); err != nil || precompile.RequiredGas(encoded) != params.BlobTxPointEvaluationPrecompileGas {
			t.Fatal("point evaluation", err)
		}
		wrong := pos.Challenge(&blobs[1-i], h)
		copy(encoded[32:64], wrong[:])
		if _, err = precompile.Run(encoded); err == nil {
			t.Fatal("opening accepted substituted blob")
		}
		context = append(context, h[:]...)
		claims = append(claims, z[:]...)
		claims = append(claims, y[:]...)
	}
	context = binary.BigEndian.AppendUint32(context, uint32(len(stream)-BlobCapacity))
	public := bytes.Join([][]byte{context, claims, crypto.Keccak256(all)}, nil)
	dir := os.Getenv("METIS_BLOB_PAIR_INPUT")
	for name, value := range map[string][]byte{"blob.bin": bytes.Join([][]byte{blobs[0][:], blobs[1][:]}, nil), "public.bin": public} {
		if dir != "" {
			if err := os.WriteFile(filepath.Join(dir, name), value, 0600); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(filepath.Join("../spec/testvectors/da/pair", name))
		if err != nil || !bytes.Equal(want, value) {
			t.Fatalf("changed pair %s: %v", name, err)
		}
	}
	t.Logf("encoded %d bytes, H%d crosses the boundary, precompile gas %d", len(stream), crossHeight, 2*params.BlobTxPointEvaluationPrecompileGas)
}
