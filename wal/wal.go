// Segmented Write-Ahead Log manager coordinating log rotation, optional fsync durability, and replay discovery.
package wal

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

const (
	defaultSegmentSize       = 64 * 1024 * 1024 // 64MB
	LogicalTypePut     uint8 = 0x01
	LogicalTypeDelete  uint8 = 0x02
	LogicalTypeTTL     uint8 = 0x03
)

// WAL manages write-ahead log segments.
type WAL struct {
	mu           sync.Mutex
	dir          string
	maxSegmentSz int64
	syncWrites   bool
	active       *Segment
	activeNum    uint64
	segments     map[uint64]*Segment
}

// OpenWAL opens or creates a WAL with configurable syncWrites option.
func OpenWAL(dir string, maxSegmentSize int64, syncWrites bool) (*WAL, error) {
	if maxSegmentSize <= 0 {
		maxSegmentSize = defaultSegmentSize
	}

	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}

	w := &WAL{
		dir:          dir,
		maxSegmentSz: maxSegmentSize,
		syncWrites:   syncWrites,
		segments:     make(map[uint64]*Segment),
	}

	if err := w.loadExistingSegments(); err != nil {
		return nil, err
	}

	if w.active == nil {
		if err := w.createNewSegment(); err != nil {
			return nil, err
		}
	}

	return w, nil
}

// Append writes a batch to the log and optionally syncs to disk if syncWrites is enabled.
func (w *WAL) Append(batch Batch) error {
	record, err := EncodeRecord(batch)
	if err != nil {
		return err
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	// Rotate if needed.
	if w.active.Size()+int64(len(record)) > w.maxSegmentSz {
		if err := w.rotate(); err != nil {
			return err
		}
	}

	if err := w.active.Append(record); err != nil {
		return err
	}

	if w.syncWrites {
		return w.active.Sync()
	}
	return nil
}

// Sync flushes the active segment.
func (w *WAL) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.active.Sync()
}

// SetSyncWrites dynamically updates the sync mode.
func (w *WAL) SetSyncWrites(enabled bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.syncWrites = enabled
}

// Close closes all segments.
func (w *WAL) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	for _, seg := range w.segments {
		if err := seg.Close(); err != nil {
			return err
		}
	}
	return nil
}

// Segments returns sorted WAL file paths.
func (w *WAL) Segments() []string {
	w.mu.Lock()
	defer w.mu.Unlock()

	var nums []uint64
	for n := range w.segments {
		nums = append(nums, n)
	}
	sort.Slice(nums, func(i, j int) bool { return nums[i] < nums[j] })

	var paths []string
	for _, n := range nums {
		paths = append(paths, w.segmentPath(n))
	}
	return paths
}

// WALStats holds WAL metrics.
type WALStats struct {
	SegmentCount int
	TotalSize    int64
	ActiveName   string
	SyncWrites   bool
}

// Stats returns WAL operational stats.
func (w *WAL) Stats() WALStats {
	w.mu.Lock()
	defer w.mu.Unlock()

	var totalSize int64
	for _, seg := range w.segments {
		totalSize += seg.Size()
	}

	activeName := ""
	if w.active != nil {
		activeName = fmt.Sprintf("wal_%06d.log", w.activeNum)
	}

	return WALStats{
		SegmentCount: len(w.segments),
		TotalSize:    totalSize,
		ActiveName:   activeName,
		SyncWrites:   w.syncWrites,
	}
}

// Truncate safely closes and removes non-active WAL segments whose records are all <= cutoffSeq.
func (w *WAL) Truncate(cutoffSeq uint64) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	var nums []uint64
	for n := range w.segments {
		if n == w.activeNum {
			continue
		}
		nums = append(nums, n)
	}
	sort.Slice(nums, func(i, j int) bool { return nums[i] < nums[j] })

	var removed bool
	for _, n := range nums {
		path := w.segmentPath(n)
		maxSeq, ok, err := segmentMaxSeq(path)
		if err != nil {
			return err
		}
		if !ok {
			// Stop on corruption to avoid dropping unrecovered records.
			break
		}
		if maxSeq <= cutoffSeq {
			seg := w.segments[n]
			_ = seg.Close()
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
			delete(w.segments, n)
			removed = true
		} else {
			break
		}
	}

	if !removed {
		return nil
	}

	return syncDir(w.dir)
}

func syncDir(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

/* ---------- Internal Helpers ---------- */

func (w *WAL) loadExistingSegments() error {
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		return err
	}

	var nums []uint64
	for _, e := range entries {
		var n uint64
		if _, err := fmt.Sscanf(e.Name(), "wal_%06d.log", &n); err == nil {
			nums = append(nums, n)
		}
	}

	if len(nums) == 0 {
		return nil
	}

	sort.Slice(nums, func(i, j int) bool { return nums[i] < nums[j] })

	for _, n := range nums {
		seg, err := OpenSegment(w.segmentPath(n))
		if err != nil {
			return err
		}
		w.segments[n] = seg
		w.active = seg
		w.activeNum = n
	}

	return nil
}

func (w *WAL) rotate() error {
	if err := w.active.Close(); err != nil {
		return err
	}
	return w.createNewSegment()
}

func (w *WAL) createNewSegment() error {
	w.activeNum++
	path := w.segmentPath(w.activeNum)

	seg, err := OpenSegment(path)
	if err != nil {
		return err
	}

	w.segments[w.activeNum] = seg
	w.active = seg
	return nil
}

func (w *WAL) segmentPath(n uint64) string {
	return filepath.Join(w.dir, fmt.Sprintf("wal_%06d.log", n))
}

// IsWALFile checks format.
func IsWALFile(name string) bool {
	return strings.HasPrefix(name, "wal_") && strings.HasSuffix(name, ".log")
}

// PathJoin helper.
func PathJoin(dir, name string) string {
	return filepath.Join(dir, name)
}
