// Binary serialization and CRC-checked decoding for MANIFEST version edit records.
package manifest

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
)

var ErrInvalidRecord = errors.New("invalid manifest record")

// Record represents an entry in the manifest.
type Record struct {
	Type uint8
	Data any
}

// AddSSTable defines the metadata for a new SSTable.
type AddSSTable struct {
	FileNum     uint64
	Level       uint32
	SmallestSeq uint64
	LargestSeq  uint64
	SmallestKey []byte
	LargestKey  []byte
	FileSize    int64
}

// RemoveSSTable specifies the file number to remove.
type RemoveSSTable struct {
	FileNum uint64
}

// SetWALCutoff defines the sequence threshold for WAL truncation.
type SetWALCutoff struct {
	Seq uint64
}

func EncodeRecord(rec Record) ([]byte, error) {
	var payload bytes.Buffer

	switch rec.Type {
	case RecordTypeAddSSTable:
		r := rec.Data.(AddSSTable)
		binary.Write(&payload, binary.LittleEndian, r.FileNum)
		binary.Write(&payload, binary.LittleEndian, r.Level)
		binary.Write(&payload, binary.LittleEndian, r.SmallestSeq)
		binary.Write(&payload, binary.LittleEndian, r.LargestSeq)

		binary.Write(&payload, binary.LittleEndian, uint32(len(r.SmallestKey)))
		payload.Write(r.SmallestKey)

		binary.Write(&payload, binary.LittleEndian, uint32(len(r.LargestKey)))
		payload.Write(r.LargestKey)

		binary.Write(&payload, binary.LittleEndian, r.FileSize)

	case RecordTypeRemoveSSTable:
		r := rec.Data.(RemoveSSTable)
		binary.Write(&payload, binary.LittleEndian, r.FileNum)

	case RecordTypeSetWALCutoff:
		r := rec.Data.(SetWALCutoff)
		binary.Write(&payload, binary.LittleEndian, r.Seq)

	default:
		return nil, ErrInvalidRecord
	}

	header := []byte{
		rec.Type,
		0, // Flags.
		0, 0,
	}

	length := uint32(len(header) + payload.Len())

	buf := bytes.NewBuffer(nil)
	binary.Write(buf, binary.LittleEndian, uint32(0)) // CRC placeholder.
	binary.Write(buf, binary.LittleEndian, length)
	buf.Write(header)
	buf.Write(payload.Bytes())

	raw := buf.Bytes()
	crc := crc32.ChecksumIEEE(raw[4:])
	binary.LittleEndian.PutUint32(raw[0:], crc)

	return raw, nil
}

func DecodeRecord(data []byte) (Record, int, error) {
	if len(data) < 12 {
		return Record{}, 0, ErrInvalidRecord
	}

	wantCRC := binary.LittleEndian.Uint32(data[0:4])
	length := binary.LittleEndian.Uint32(data[4:8])
	total := int(8 + length)

	if len(data) < total {
		return Record{}, 0, ErrInvalidRecord
	}

	if crc32.ChecksumIEEE(data[4:total]) != wantCRC {
		return Record{}, 0, ErrInvalidRecord
	}

	h := data[8:12]
	if h[1] != 0 {
		return Record{}, 0, ErrInvalidRecord
	}

	payload := data[12:total]
	rec := Record{Type: h[0]}

	switch rec.Type {
	case RecordTypeAddSSTable:
		var out AddSSTable
		rd := bytes.NewReader(payload)
		if err := binary.Read(rd, binary.LittleEndian, &out.FileNum); err != nil {
			return Record{}, 0, ErrInvalidRecord
		}
		if err := binary.Read(rd, binary.LittleEndian, &out.Level); err != nil {
			return Record{}, 0, ErrInvalidRecord
		}
		if err := binary.Read(rd, binary.LittleEndian, &out.SmallestSeq); err != nil {
			return Record{}, 0, ErrInvalidRecord
		}
		if err := binary.Read(rd, binary.LittleEndian, &out.LargestSeq); err != nil {
			return Record{}, 0, ErrInvalidRecord
		}

		var n uint32
		if err := binary.Read(rd, binary.LittleEndian, &n); err != nil || int(n) > rd.Len() {
			return Record{}, 0, ErrInvalidRecord
		}
		out.SmallestKey = make([]byte, n)
		if _, err := io.ReadFull(rd, out.SmallestKey); err != nil {
			return Record{}, 0, ErrInvalidRecord
		}

		if err := binary.Read(rd, binary.LittleEndian, &n); err != nil || int(n) > rd.Len() {
			return Record{}, 0, ErrInvalidRecord
		}
		out.LargestKey = make([]byte, n)
		if _, err := io.ReadFull(rd, out.LargestKey); err != nil {
			return Record{}, 0, ErrInvalidRecord
		}

		if err := binary.Read(rd, binary.LittleEndian, &out.FileSize); err != nil {
			return Record{}, 0, ErrInvalidRecord
		}

		rec.Data = out

	case RecordTypeRemoveSSTable:
		var out RemoveSSTable
		if err := binary.Read(bytes.NewReader(payload), binary.LittleEndian, &out.FileNum); err != nil {
			return Record{}, 0, ErrInvalidRecord
		}
		rec.Data = out

	case RecordTypeSetWALCutoff:
		var out SetWALCutoff
		if err := binary.Read(bytes.NewReader(payload), binary.LittleEndian, &out.Seq); err != nil {
			return Record{}, 0, ErrInvalidRecord
		}
		rec.Data = out

	default:
		return Record{}, 0, ErrInvalidRecord
	}

	return rec, total, nil
}
