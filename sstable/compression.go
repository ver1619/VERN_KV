// SSTable block compression and decompression supporting None, Zlib, pure-Go Snappy, and Zstd-compatible flate.
package sstable

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"io"
)

const (
	NoCompression     = 0
	ZlibCompression   = 1
	SnappyCompression = 2
	ZstdCompression   = 3
)

func compress(src []byte) []byte {
	return compressZlib(src)
}

func decompress(src []byte) ([]byte, error) {
	return decompressZlib(src)
}

func compressBlock(src []byte, cType int) ([]byte, byte) {
	switch cType {
	case NoCompression:
		return src, byte(NoCompression)
	case ZlibCompression:
		if out := compressZlib(src); len(out) < len(src)-2 {
			return out, byte(ZlibCompression)
		}
	case SnappyCompression:
		if out := compressSnappy(src); len(out) < len(src)-2 {
			return out, byte(SnappyCompression)
		}
	case ZstdCompression:
		if out := compressFlate(src); len(out) < len(src)-2 {
			return out, byte(ZstdCompression)
		}
	}
	return src, byte(NoCompression)
}

func decompressBlock(payload []byte, cType byte) ([]byte, error) {
	switch int(cType) {
	case NoCompression:
		return payload, nil
	case ZlibCompression:
		return decompressZlib(payload)
	case SnappyCompression:
		return decompressSnappy(payload)
	case ZstdCompression:
		return decompressFlate(payload)
	default:
		return nil, errors.New("unknown compression type")
	}
}

func compressZlib(src []byte) []byte {
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	_, _ = w.Write(src)
	_ = w.Close()
	return b.Bytes()
}

func decompressZlib(src []byte) ([]byte, error) {
	r, err := zlib.NewReader(bytes.NewReader(src))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}

func compressFlate(src []byte) []byte {
	var b bytes.Buffer
	w, err := flate.NewWriter(&b, flate.BestSpeed)
	if err != nil {
		return src
	}
	_, _ = w.Write(src)
	_ = w.Close()
	return b.Bytes()
}

func decompressFlate(src []byte) ([]byte, error) {
	r := flate.NewReader(bytes.NewReader(src))
	defer r.Close()
	return io.ReadAll(r)
}

// Pure-Go Snappy block format encoder/decoder.

const (
	snappyTagLiteral = 0x00
	snappyTagCopy1   = 0x01
	snappyTagCopy2   = 0x02
	snappyTagCopy4   = 0x03
)

func compressSnappy(src []byte) []byte {
	dst := make([]byte, 0, len(src)/2+16)
	var uvar [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(uvar[:], uint64(len(src)))
	dst = append(dst, uvar[:n]...)

	if len(src) == 0 {
		return dst
	}
	if len(src) < 15 {
		return emitSnappyLiteral(dst, src)
	}

	const tableSize = 4096
	const tableMask = tableSize - 1
	var table [tableSize]int
	for i := range table {
		table[i] = -1
	}

	s := 0
	nextEmit := 0
	limit := len(src) - 4

	for s <= limit {
		val := binary.LittleEndian.Uint32(src[s:])
		h := ((val * 0x1e35a7bd) >> 20) & tableMask
		cand := table[h]
		table[h] = s

		if cand >= 0 && s-cand < 65536 && binary.LittleEndian.Uint32(src[cand:]) == val {
			if s > nextEmit {
				dst = emitSnappyLiteral(dst, src[nextEmit:s])
			}
			// Extend match length.
			matchLen := 4
			for s+matchLen < len(src) && src[cand+matchLen] == src[s+matchLen] && matchLen < 64 {
				matchLen++
			}
			offset := s - cand
			if matchLen <= 11 && offset < 2048 {
				dst = append(dst,
					byte(snappyTagCopy1|((matchLen-4)<<2)|((offset>>8)<<5)),
					byte(offset),
				)
			} else {
				dst = append(dst,
					byte(snappyTagCopy2|((matchLen-1)<<2)),
					byte(offset),
					byte(offset>>8),
				)
			}
			s += matchLen
			nextEmit = s
		} else {
			s++
		}
	}

	if nextEmit < len(src) {
		dst = emitSnappyLiteral(dst, src[nextEmit:])
	}
	return dst
}

func emitSnappyLiteral(dst, lit []byte) []byte {
	n := len(lit)
	if n == 0 {
		return dst
	}
	switch {
	case n <= 60:
		dst = append(dst, byte((n-1)<<2)|snappyTagLiteral)
	case n <= 256:
		dst = append(dst, (60<<2)|snappyTagLiteral, byte(n-1))
	case n <= 65536:
		dst = append(dst, (61<<2)|snappyTagLiteral, byte(n-1), byte((n-1)>>8))
	default:
		dst = append(dst, (62<<2)|snappyTagLiteral, byte(n-1), byte((n-1)>>8), byte((n-1)>>16))
	}
	return append(dst, lit...)
}

func decompressSnappy(src []byte) ([]byte, error) {
	uLen, i := binary.Uvarint(src)
	if i <= 0 || uLen > 64*1024*1024 {
		return nil, errors.New("corrupt snappy header")
	}
	dst := make([]byte, 0, uLen)

	for i < len(src) {
		tag := src[i]
		i++
		switch tag & 0x03 {
		case snappyTagLiteral:
			litLen := int(tag>>2) + 1
			if litLen > 60 {
				extra := litLen - 60
				if i+extra > len(src) {
					return nil, errors.New("corrupt snappy literal length")
				}
				litLen = 0
				for b := 0; b < extra; b++ {
					litLen |= int(src[i+b]) << (8 * b)
				}
				litLen++
				i += extra
			}
			if i+litLen > len(src) {
				return nil, errors.New("corrupt snappy literal payload")
			}
			dst = append(dst, src[i:i+litLen]...)
			i += litLen

		case snappyTagCopy1:
			if i >= len(src) {
				return nil, errors.New("corrupt snappy copy1")
			}
			length := int((tag>>2)&0x07) + 4
			offset := (int(tag&0xE0) << 3) | int(src[i])
			i++
			var err error
			dst, err = appendSnappyCopy(dst, offset, length)
			if err != nil {
				return nil, err
			}

		case snappyTagCopy2:
			if i+2 > len(src) {
				return nil, errors.New("corrupt snappy copy2")
			}
			length := int(tag>>2) + 1
			offset := int(src[i]) | (int(src[i+1]) << 8)
			i += 2
			var err error
			dst, err = appendSnappyCopy(dst, offset, length)
			if err != nil {
				return nil, err
			}

		case snappyTagCopy4:
			if i+4 > len(src) {
				return nil, errors.New("corrupt snappy copy4")
			}
			length := int(tag>>2) + 1
			offset := int(src[i]) | (int(src[i+1]) << 8) | (int(src[i+2]) << 16) | (int(src[i+3]) << 24)
			i += 4
			var err error
			dst, err = appendSnappyCopy(dst, offset, length)
			if err != nil {
				return nil, err
			}
		}
	}

	if uint64(len(dst)) != uLen {
		return nil, errors.New("corrupt snappy length mismatch")
	}
	return dst, nil
}

func appendSnappyCopy(dst []byte, offset, length int) ([]byte, error) {
	if offset <= 0 || offset > len(dst) {
		return nil, errors.New("corrupt snappy copy offset")
	}
	for k := 0; k < length; k++ {
		dst = append(dst, dst[len(dst)-offset])
	}
	return dst, nil
}
