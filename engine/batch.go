// Atomic multi-operation WriteBatch collector and CommitBatch validator applying mutations in a single WAL batch.
package engine

import (
	"encoding/binary"
	"time"

	"github.com/ver1619/VERN_KV/wal"
)

// WriteBatch collects mutations for atomic application.
type WriteBatch struct {
	ops []wal.LogicalRecord
}

// NewWriteBatch creates a new batch.
func NewWriteBatch() *WriteBatch {
	return &WriteBatch{}
}

// Put adds a put operation to the batch.
func (b *WriteBatch) Put(key, value []byte) {
	// Copy keys and values to ensure isolation from caller modifications
	k := make([]byte, len(key))
	copy(k, key)
	
	v := make([]byte, len(value))
	copy(v, value)
	
	b.ops = append(b.ops, wal.LogicalRecord{
		Key:   k,
		Value: v,
		Type:  wal.LogicalTypePut,
	})
}

// Delete adds a delete operation to the batch.
func (b *WriteBatch) Delete(key []byte) {
	k := make([]byte, len(key))
	copy(k, key)

	b.ops = append(b.ops, wal.LogicalRecord{
		Key:  k,
		Type: wal.LogicalTypeDelete,
	})
}

// PutWithTTL adds a TTL put operation to the batch.
func (b *WriteBatch) PutWithTTL(key, value []byte, ttl time.Duration) {
	k := make([]byte, len(key))
	copy(k, key)

	expiry := time.Now().Add(ttl).UnixNano()
	encoded := make([]byte, 8+len(value))
	binary.LittleEndian.PutUint64(encoded[0:8], uint64(expiry))
	copy(encoded[8:], value)

	b.ops = append(b.ops, wal.LogicalRecord{
		Key:   k,
		Value: encoded,
		Type:  wal.LogicalTypeTTL,
	})
}

// Count returns the number of operations in the batch.
func (b *WriteBatch) Count() int {
	return len(b.ops)
}

// CommitBatch atomically applies the batch to the database.
func (db *DB) CommitBatch(batch *WriteBatch) error {
	if batch.Count() == 0 {
		return nil
	}

	for _, rec := range batch.ops {
		if len(rec.Key) > db.opts.MaxKeySize {
			return ErrPayloadTooLarge
		}
		valLen := len(rec.Value)
		if rec.Type == wal.LogicalTypeTTL && valLen >= 8 {
			valLen -= 8
		}
		if valLen > db.opts.MaxValueSize {
			return ErrPayloadTooLarge
		}
	}

	wBatch := &wal.Batch{
		Records: batch.ops,
	}

	err := db.Write(wBatch)
	if err == nil {
		db.stats.BatchCount.Add(1)
		db.stats.BatchOpCount.Add(uint64(batch.Count()))
	}
	return err
}
