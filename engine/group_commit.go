// Write group-commit batching coalescing concurrent Put/Delete/Batch writers into single WAL writes and sequence assignments.
package engine

import (
	"github.com/ver1619/VERN_KV/internal"
	"github.com/ver1619/VERN_KV/wal"
)

const maxGroupCommitOps = 64

type writeTask struct {
	records []wal.LogicalRecord
	done    chan error
}

// submitWrite submits records through the WAL group-commit pipeline.
// Multiple concurrent writers coalesce into a single WAL append/fsync while
// keeping db.mu unlocked during disk I/O so readers are never blocked by fsync.
func (db *DB) submitWrite(records []wal.LogicalRecord) error {
	if len(records) == 0 {
		return nil
	}
	for _, r := range records {
		if len(r.Key) > db.opts.MaxKeySize || len(r.Value) > db.opts.MaxValueSize {
			return ErrPayloadTooLarge
		}
	}
	if err := db.checkBackgroundError(); err != nil {
		return err
	}

	task := &writeTask{
		records: records,
		done:    make(chan error, 1),
	}

	db.writeQueueMu.Lock()
	if db.closed.Load() {
		db.writeQueueMu.Unlock()
		return ErrDBClosed
	}
	db.writeWg.Add(1)
	db.writeQueue = append(db.writeQueue, task)
	isLeader := !db.writeActive
	if isLeader {
		db.writeActive = true
	}
	db.writeQueueMu.Unlock()

	if isLeader {
		db.runGroupCommitLeader()
	}

	err := <-task.done
	db.writeWg.Done()
	return err
}

func (db *DB) runGroupCommitLeader() {
	db.commitMu.Lock()
	defer db.commitMu.Unlock()

	for {
		db.writeQueueMu.Lock()
		if len(db.writeQueue) == 0 {
			db.writeActive = false
			db.writeQueueMu.Unlock()
			return
		}

		// Coalesce pending write tasks up to maxGroupCommitOps.
		take := 0
		totalRecords := 0
		for take < len(db.writeQueue) {
			n := len(db.writeQueue[take].records)
			if take > 0 && totalRecords+n > maxGroupCommitOps {
				break
			}
			totalRecords += n
			take++
		}
		batchTasks := db.writeQueue[:take]
		db.writeQueue = db.writeQueue[take:]
		db.writeQueueMu.Unlock()

		// Build combined WAL batch.
		combined := make([]wal.LogicalRecord, 0, totalRecords)
		for _, t := range batchTasks {
			combined = append(combined, t.records...)
		}

		db.mu.RLock()
		seqStart := db.nextSeq
		db.mu.RUnlock()

		walBatch := wal.Batch{
			SeqStart: seqStart,
			Records:  combined,
		}

		// Perform WAL append (and optional fsync) WITHOUT holding db.mu.
		if err := db.wal.Append(walBatch); err != nil {
			for _, t := range batchTasks {
				t.done <- err
			}
			continue
		}

		// Apply to memtable under brief db.mu lock.
		db.mu.Lock()
		seq := seqStart
		mt := db.memtable.Load()
		for _, r := range combined {
			switch r.Type {
			case wal.LogicalTypeDelete:
				ikey := internal.EncodeInternalKey(r.Key, seq, internal.RecordTypeTombstone)
				mt.Insert(ikey, nil)
			case wal.LogicalTypePut:
				ikey := internal.EncodeInternalKey(r.Key, seq, internal.RecordTypeValue)
				mt.Insert(ikey, r.Value)
			case wal.LogicalTypeTTL:
				ikey := internal.EncodeInternalKey(r.Key, seq, internal.RecordTypeTTLValue)
				mt.Insert(ikey, r.Value)
			}
			seq++
		}
		db.nextSeq = seq

		if mt.ApproximateSize() >= db.opts.MemtableSizeLimit {
			db.rotateMemtableLocked()
			db.scheduleFlushAsync()
		}
		db.mu.Unlock()

		for _, t := range batchTasks {
			t.done <- nil
		}
	}
}
