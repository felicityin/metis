package da

import (
	"encoding/binary"
	"errors"

	"github.com/ethereum/go-ethereum/crypto/kzg4844"

	"github.com/metisl2/metis/protocol"
)

// A NONE segment with one record has a 22-byte header and a uint32 record length.
const segmentHeaderSize = 22
const singleRecordPrefix = segmentHeaderSize + 4

func PackRecord(raw []byte) ([]kzg4844.Blob, int, error) {
	if _, err := protocol.DecodeRecord(raw); err != nil {
		return nil, 0, err
	}
	stream := appendRecordSegment(nil, raw)
	blobs, err := Pack(stream)
	return blobs, len(stream), err
}

func appendRecordSegment(stream, raw []byte) []byte {
	length := uint64(len(raw)) + 4
	stream = binary.LittleEndian.AppendUint16(stream, 0)
	stream = binary.LittleEndian.AppendUint32(stream, 1)
	stream = binary.LittleEndian.AppendUint64(stream, length)
	stream = binary.LittleEndian.AppendUint64(stream, length)
	stream = binary.LittleEndian.AppendUint32(stream, uint32(len(raw))) // #nosec G115 -- callers validate with DecodeRecord.
	return append(stream, raw...)
}

// UnpackRecord returns the canonical signed bytes for independent consensus import.
func UnpackRecord(blobs []kzg4844.Blob, length int) ([]byte, error) {
	if length <= singleRecordPrefix || length > singleRecordPrefix+protocol.MaxRecordBytes {
		return nil, errors.New("invalid single record extent")
	}
	stream, err := Unpack(blobs, length)
	if err != nil {
		return nil, err
	}
	le := binary.LittleEndian
	bodyLen := uint64(length - segmentHeaderSize) // #nosec G115 -- length checked above.
	if le.Uint16(stream[:2]) != 0 || le.Uint32(stream[2:6]) != 1 ||
		le.Uint64(stream[6:14]) != bodyLen || le.Uint64(stream[14:22]) != bodyLen ||
		uint64(le.Uint32(stream[segmentHeaderSize:singleRecordPrefix]))+4 != bodyLen {
		return nil, errors.New("invalid single record NONE segment")
	}
	raw := stream[singleRecordPrefix:]
	if _, err = protocol.DecodeRecord(raw); err != nil {
		return nil, err
	}
	return raw, nil
}
