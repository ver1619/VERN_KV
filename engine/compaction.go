// Background LSM-tree compaction merges overlapping SSTables, deduplicates MVCC versions, and drops expired TTL/tombstone entries.
package engine

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/ver1619/VERN_KV/internal"
	"github.com/ver1619/VERN_KV/iterators"
	"github.com/ver1619/VERN_KV/sstable"
)

// PickCompaction picks a compaction.
func (db *DB) PickCompaction() (int, bool) {
	return db.version.PickCompaction(db.opts.L0CompactionTrigger, db.opts.L1MaxBytes)
}

// Run compaction for this level.
func (db *DB) CompactLevel(level int) error {
	db.compactionMu.Lock()
	defer db.compactionMu.Unlock()
	return db.compactLevelLocked(level)
}

func (db *DB) compactLevelLocked(level int) error {
	db.activeCompactions.Add(1)
	defer db.activeCompactions.Add(-1)

	db.stats.CompactCount.Add(1)
	if level >= NumLevels-1 {
		return fmt.Errorf("cannot compact max level")
	}

	// Pick inputs (hold lock).
	db.mu.Lock()
	oldestSnapshotSeq := db.getOldestSnapshotSeq()
	var inputs []SSTableMeta

	if level == 0 {
		// L0 to L1.
		l0 := db.version.Levels[0]
		if len(l0) == 0 {
			db.mu.Unlock()
			return nil
		}

		// Grab all L0, plus overlapping L1.
		inputs = append(inputs, l0...)

		// Find L0 range.
		var smallest, largest []byte
		first := true
		cmp := internal.Comparator{}

		for _, f := range l0 {
			if first {
				smallest = f.SmallestKey
				largest = f.LargestKey
				first = false
				continue
			}
			if cmp.Compare(f.SmallestKey, smallest) < 0 {
				smallest = f.SmallestKey
			}
			if cmp.Compare(f.LargestKey, largest) > 0 {
				largest = f.LargestKey
			}
		}

		// Get L1 overlaps.
		l1 := db.version.GetOverlappingInputs(1, smallest, largest)
		inputs = append(inputs, l1...)
	} else {
		// Pick the table in `level` with minimum overlapping bytes in `level+1` (tie-break largest FileSize).
		currentLevel := db.version.Levels[level]
		if len(currentLevel) == 0 {
			db.mu.Unlock()
			return nil
		}
		bestIdx := 0
		bestOverlapBytes := int64(math.MaxInt64)
		var bestOverlaps []SSTableMeta
		for i, cand := range currentLevel {
			overlaps := db.version.GetOverlappingInputs(level+1, cand.SmallestKey, cand.LargestKey)
			var overlapBytes int64
			for _, ov := range overlaps {
				overlapBytes += ov.FileSize
			}
			if overlapBytes < bestOverlapBytes ||
				(overlapBytes == bestOverlapBytes && cand.FileSize > currentLevel[bestIdx].FileSize) {
				bestOverlapBytes = overlapBytes
				bestIdx = i
				bestOverlaps = overlaps
			}
		}
		inputs = append(inputs, currentLevel[bestIdx])
		inputs = append(inputs, bestOverlaps...)
	}

	db.mu.Unlock()

	// Spin up iterators.
	var iters []iterators.InternalIterator
	var sstIters []*sstable.TableIterator
	closeInputIters := func() {
		for _, it := range sstIters {
			_ = it.Close()
		}
		sstIters = nil
	}
	defer closeInputIters()

	for _, meta := range inputs {
		path := filepath.Join(db.dir, fmt.Sprintf("%06d.sst", meta.FileNum))
		sstIt, err := sstable.NewIterator(path, db.cache)
		if err != nil {
			return err
		}
		sstIters = append(sstIters, sstIt)
		iters = append(iters, sstIt)
	}

	merge := iterators.NewMergeIterator(iters, false)
	merge.SeekToFirst()

	// Next level down.
	targetLevel := level + 1
	if level == 0 {
		targetLevel = 1
	}

	var newFiles []SSTableMeta

	// Out file state.
	var (
		builder     *sstable.Builder
		currentMeta SSTableMeta
		first       bool
	)

	// Close current file.
	finishFile := func() error {
		if builder == nil {
			return nil
		}
		if err := builder.Close(); err != nil {
			return err
		}

		// Get size.
		path := filepath.Join(db.dir, fmt.Sprintf("%06d.sst", currentMeta.FileNum))
		if info, err := os.Stat(path); err == nil {
			currentMeta.FileSize = info.Size()
		}

		newFiles = append(newFiles, currentMeta)
		builder = nil
		return nil
	}

	// Make new file.
	startFile := func() error {
		db.mu.Lock()
		fileNum := db.nextFileNum
		db.nextFileNum++
		db.mu.Unlock()

		path := filepath.Join(db.dir, fmt.Sprintf("%06d.sst", fileNum))
		b, err := sstable.NewBuilderWithOptions(path, sstable.BuilderOptions{
			BlockSize:       db.opts.BlockSize,
			CompressionType: db.opts.CompressionType,
		})
		if err != nil {
			return err
		}

		builder = b
		currentMeta = SSTableMeta{
			FileNum:     fileNum,
			Level:       uint32(targetLevel),
			SmallestSeq: math.MaxUint64,
		}
		first = true
		return nil
	}

	var lastUserKey []byte
	var seenAtOrBelowSnap bool

	for merge.Valid() {
		key := merge.Key()
		val := merge.Value()

		seq, typ, _ := internal.ExtractTrailer(key)
		userKey := internal.ExtractUserKey(key)

		if !bytes.Equal(userKey, lastUserKey) {
			lastUserKey = append(lastUserKey[:0], userKey...)
			seenAtOrBelowSnap = false
		}

		// Convert expired TTL records to tombstones
		if typ == internal.RecordTypeTTLValue {
			_, expired := CheckTTL(typ, val)
			if expired {
				typ = internal.RecordTypeTombstone
				val = nil
				key = internal.EncodeInternalKey(userKey, seq, typ)
			}
		}

		// Deduplicate overwritten versions invisible to any active snapshot.
		if seq <= oldestSnapshotSeq {
			if seenAtOrBelowSnap {
				merge.Next()
				continue
			}
			seenAtOrBelowSnap = true
		}

		// GC Tombstones.
		// Drop if bottom-most AND invisible to snapshots.
		if typ == internal.RecordTypeTombstone && seq <= oldestSnapshotSeq {
			isBottom := true
			for l := targetLevel + 1; l < NumLevels; l++ {
				overlaps := db.version.GetOverlappingUserKeyInputs(l, userKey, userKey)
				if len(overlaps) > 0 {
					// Has overlap below? Keep it.
					isBottom = false
					break
				}
			}
			if isBottom {
				// Safe to drop.
				// Also skip shadowed versions.
				for {
					merge.Next()
					if !merge.Valid() {
						break
					}
					nextKey := internal.ExtractUserKey(merge.Key())
					if !bytes.Equal(userKey, nextKey) {
						break
					}
					// Drop shadowed.
				}
				continue
			}
		}

		if builder == nil {
			if err := startFile(); err != nil {
				return err
			}
		} else if builder.Size() >= 20*1024*1024 { // 20MB split.
			if err := finishFile(); err != nil {
				return err
			}
			if err := startFile(); err != nil {
				return err
			}
		}

		if err := builder.Add(key, val); err != nil {
			return err
		}

		if first {
			currentMeta.SmallestKey = make([]byte, len(key))
			copy(currentMeta.SmallestKey, key)
			first = false
		}
		currentMeta.LargestKey = make([]byte, len(key))
		copy(currentMeta.LargestKey, key)

		// Update seq bounds.
		if seq < currentMeta.SmallestSeq {
			currentMeta.SmallestSeq = seq
		}
		if seq > currentMeta.LargestSeq {
			currentMeta.LargestSeq = seq
		}

		merge.Next()
	}

	if err := finishFile(); err != nil {
		return err
	}

	// Close input SSTable iterators before deleting obsolete files (required on Windows).
	closeInputIters()

	// Update manifest.
	db.mu.Lock()

	// Apply deletions.
	for _, in := range inputs {
		db.version.RemoveTable(in.FileNum)
		if db.tableCache != nil {
			db.tableCache.Evict(in.FileNum)
		}
	}

	// Apply additions.
	for _, meta := range newFiles {
		if err := db.version.AddTable(meta); err != nil {
			db.mu.Unlock()
			return err
		}
	}

	// Atomically rewrite manifest.
	if err := db.rewriteManifest(); err != nil {
		db.mu.Unlock()
		return err
	}
	db.mu.Unlock()

	db.cleanupObsoleteFiles()
	return nil
}

func (db *DB) MaybeScheduleCompaction() {
	db.compactionMu.Lock()
	defer db.compactionMu.Unlock()

	db.mu.RLock()
	level, needs := db.PickCompaction()
	db.mu.RUnlock()

	if needs {
		if err := db.compactLevelLocked(level); err != nil {
			db.setBackgroundError(err)
		}
	}
}
