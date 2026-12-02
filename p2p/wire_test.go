package p2p

import (
	"bufio"
	"bytes"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

func TestFrameBoundaries(t *testing.T) {
	var out bytes.Buffer
	raw := bytes.Repeat([]byte("original"), 512)
	if err := writeFrame(&out, responseFrame, raw, candidateLimit, true); err != nil {
		t.Fatal(err)
	}
	valid := out.Bytes()
	for _, tc := range []struct {
		name  string
		data  []byte
		allow bool
		limit uint32
	}{
		{"truncated", valid[:len(valid)-1], true, candidateLimit}, {"compression forbidden", valid, false, candidateLimit}, {"declared original exceeds limit", valid, true, 512}, {"nonminimal prefix", append([]byte{valid[0] | 128, 0}, valid[1:]...), true, candidateLimit}, {"overflow", bytes.Repeat([]byte{255}, 10), true, candidateLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := readFrame(bufio.NewReader(bytes.NewReader(tc.data)), responseFrame, tc.limit, tc.allow); err == nil {
				t.Fatal("accepted invalid frame")
			}
		})
	}
	a := Content(common.Hash{}, 1, 1, raw)
	if a.Hash == Content(common.Hash{1}, 1, 1, raw).Hash || a.Hash == Content(common.Hash{}, 2, 1, raw).Hash || a.ChunkHash(0, raw) == a.ChunkHash(1, raw) {
		t.Fatal("content or chunk domain collision")
	}
}

func TestTransactionResponseFrames(t *testing.T) {
	for _, size := range []int{0, TxChunkSize - 1, TxChunkSize, TxChunkSize + 1, TxResponseLimit} {
		raw := bytes.Repeat([]byte{0x23}, size)
		var frames bytes.Buffer
		if err := writeTransactions(&frames, raw); err != nil {
			t.Fatal(err)
		}
		wire := frames.Bytes()
		got, err := readTransactions(bufio.NewReader(bytes.NewReader(wire)), nil)
		if err != nil || !bytes.Equal(raw, got) {
			t.Fatalf("size %d: %v", size, err)
		}
		if _, err := readTransactions(bufio.NewReader(bytes.NewReader(wire[:len(wire)-1])), nil); err == nil {
			t.Fatalf("accepted truncated response at %d", size)
		}
	}
	if err := writeTransactions(new(bytes.Buffer), make([]byte, TxResponseLimit+1)); err == nil {
		t.Fatal("oversize response accepted")
	}
}
