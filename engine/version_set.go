// Thread-safe LSM level table registry (L0..L6), file metadata tracking, and obsolete SSTable reference counting.
package engine

import (
	"bytes"
	"errors"
	"sort"
	"sync"

	"github.com/ver1619/VERN_KV/internal"
)

const NumLevels = 7

type SSTableMeta struct {
	FileNum     uint64
	Level       uint32
	SmallestSeq uint64
	LargestSeq  uint64
	SmallestKey []byte
	LargestKey  []byte
	FileSize    int64
}

type VersionSet struct {
	mu sync.RWMutex

	// Levels[0] overlaps; L1+ are sorted.
	Levels [NumLevels][]SSTableMeta

	Obsolete     map[uint64]bool
	WALCutoffSeq uint64
}

func NewVersionSet() *VersionSet {
	return &VersionSet{
		Levels:   [NumLevels][]SSTableMeta{},
		Obsolete: make(map[uint64]bool),
	}
}

func (v *VersionSet) AddTable(meta SSTableMeta) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if meta.Level >= NumLevels {
		return errors.New("invalid level")
	}

	v.Levels[meta.Level] = append(v.Levels[meta.Level], meta)

	// Sort L1+ by key.
	if meta.Level > 0 {
		sort.Slice(v.Levels[meta.Level], func(i, j int) bool {
			return compareMetaKeys(v.Levels[meta.Level][i].SmallestKey, v.Levels[meta.Level][j].SmallestKey) < 0
		})
	}

	return nil
}

func (v *VersionSet) RemoveTable(fileNum uint64) {
	v.mu.Lock()
	defer v.mu.Unlock()

	v.Obsolete[fileNum] = true

	// Remove table from level.
	for l := 0; l < NumLevels; l++ {
		files := v.Levels[l]
		for i, t := range files {
			if t.FileNum == fileNum {
				// Remove
				v.Levels[l] = append(files[:i], files[i+1:]...)
				return
			}
		}
	}
}

func (v *VersionSet) SetWALCutoff(seq uint64) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if seq > v.WALCutoffSeq {
		v.WALCutoffSeq = seq
	}
}

func (v *VersionSet) GetAllTables() []SSTableMeta {
	v.mu.RLock()
	defer v.mu.RUnlock()

	var all []SSTableMeta
	for _, files := range v.Levels {
		all = append(all, files...)
	}
	return all
}

// PickCompaction identifies level needing compaction.
func (v *VersionSet) PickCompaction(l0Trigger int, l1MaxBytes int64) (int, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()

	bestScore := 0.0
	bestLevel := -1

	// L0 score.
	score := float64(len(v.Levels[0])) / float64(l0Trigger)
	if score > bestScore {
		bestScore = score
		bestLevel = 0
	}

	// L1+ score.
	for l := 1; l < NumLevels-1; l++ {
		targetSize := float64(l1MaxBytes) * float64(int64(1)<<(l-1))
		var currentSize float64
		for _, t := range v.Levels[l] {
			if t.FileSize > 0 {
				currentSize += float64(t.FileSize)
			} else {
				currentSize += 2 * 1024 * 1024 // Estimate 2MB.
			}
		}

		s := currentSize / targetSize
		if s > bestScore {
			bestScore = s
			bestLevel = l
		}
	}

	if bestScore >= 1.0 {
		return bestLevel, true
	}

	return -1, false
}

func (v *VersionSet) GetOverlappingInputs(level int, start, end []byte) []SSTableMeta {
	v.mu.RLock()
	defer v.mu.RUnlock()

	var inputs []SSTableMeta
	for _, t := range v.Levels[level] {
		if compareMetaUserKeys(t.LargestKey, start) < 0 || compareMetaUserKeys(t.SmallestKey, end) > 0 {
			continue // No overlap.
		}
		inputs = append(inputs, t)
	}
	return inputs
}

// GetOverlappingUserKeyInputs finds tables at level overlapping the user-key range [userStart, userEnd].
func (v *VersionSet) GetOverlappingUserKeyInputs(level int, userStart, userEnd []byte) []SSTableMeta {
	v.mu.RLock()
	defer v.mu.RUnlock()

	var inputs []SSTableMeta
	for _, t := range v.Levels[level] {
		tSmall := extractTableUserKey(t.SmallestKey)
		tLarge := extractTableUserKey(t.LargestKey)
		if bytes.Compare(tLarge, userStart) < 0 || bytes.Compare(tSmall, userEnd) > 0 {
			continue
		}
		inputs = append(inputs, t)
	}
	return inputs
}

func compareMetaKeys(a, b []byte) int {
	if len(a) >= 8 && len(b) >= 8 {
		return (internal.Comparator{}).Compare(a, b)
	}
	return bytes.Compare(a, b)
}

func compareMetaUserKeys(a, b []byte) int {
	return bytes.Compare(extractTableUserKey(a), extractTableUserKey(b))
}

func extractTableUserKey(k []byte) []byte {
	if len(k) >= 8 {
		return internal.ExtractUserKey(k)
	}
	return k
}
