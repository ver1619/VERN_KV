// Time-To-Live (TTL) write helpers and expiry decoders prefixing values with 8-byte nanosecond expiration timestamps.
package engine

import (
	"encoding/binary"
	"time"
	"github.com/ver1619/VERN_KV/internal"
	"github.com/ver1619/VERN_KV/wal"
)

// PutWithTTL inserts a key-value pair that expires after the given duration.
func (db *DB) PutWithTTL(key, value []byte, ttl time.Duration) error {
	if len(key) > db.opts.MaxKeySize || len(value) > db.opts.MaxValueSize {
		return ErrPayloadTooLarge
	}
	
	expiry := time.Now().Add(ttl).UnixNano()

	// Value format for TTL: [8-byte expiry][actual value]
	encoded := make([]byte, 8+len(value))
	binary.LittleEndian.PutUint64(encoded[0:8], uint64(expiry))
	copy(encoded[8:], value)

	db.stats.PutCount.Add(1)
	return db.submitWrite([]wal.LogicalRecord{
		{
			Key:   key,
			Value: encoded,
			Type:  wal.LogicalTypeTTL,
		},
	})
}

// CheckTTL verifies if a value has expired, given the record type and raw value.
// It returns (actual_value, is_expired).
func CheckTTL(typ internal.RecordType, raw []byte) ([]byte, bool) {
	if typ != internal.RecordTypeTTLValue {
		return raw, false
	}
	if len(raw) < 8 {
		return raw, true // Malformed, treat as expired
	}

	expiry := int64(binary.LittleEndian.Uint64(raw[:8]))
	if time.Now().UnixNano() > expiry {
		return nil, true
	}

	// Copy the underlying value to avoid pointing to the internal buffer forever
	val := make([]byte, len(raw)-8)
	copy(val, raw[8:])
	return val, false
}
