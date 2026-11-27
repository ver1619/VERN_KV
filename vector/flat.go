// Contiguous float32 exact brute-force vector index supporting O(1) swap-remove deletes, metadata filters, and TTL expiration.
package vector

import (
	"fmt"
	"sort"
	"sync"
)

// FlatIndex implements exact brute-force vector search over a contiguous float32 slab.
type FlatIndex struct {
	mu        sync.RWMutex
	dim       int
	metric    Metric
	data      []float32
	ids       []string
	idToSlot  map[string]int
	metas     []map[string]any
	expiresAt []int64
}

// NewFlatIndex creates an exact vector index with the given dimension (0 = infer on first Add) and metric.
func NewFlatIndex(dim int, metric Metric) *FlatIndex {
	return &FlatIndex{
		dim:      dim,
		metric:   metric,
		idToSlot: make(map[string]int),
	}
}

func (f *FlatIndex) Add(id string, vec []float32, meta map[string]any, expiresAtNano int64) error {
	if id == "" {
		return fmt.Errorf("%w: empty vector id", ErrInvalidVector)
	}
	if err := validateVector(vec); err != nil {
		return err
	}

	normVec := cloneVector(vec, f.metric == MetricCosine)
	metaCopy := cloneMeta(meta)

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.dim == 0 {
		f.dim = len(normVec)
	} else if len(normVec) != f.dim {
		return fmt.Errorf("%w: expected %d, got %d", ErrDimensionMismatch, f.dim, len(normVec))
	}

	if slot, exists := f.idToSlot[id]; exists {
		off := slot * f.dim
		copy(f.data[off:off+f.dim], normVec)
		f.metas[slot] = metaCopy
		f.expiresAt[slot] = expiresAtNano
		return nil
	}

	slot := len(f.ids)
	f.idToSlot[id] = slot
	f.ids = append(f.ids, id)
	f.data = append(f.data, normVec...)
	f.metas = append(f.metas, metaCopy)
	f.expiresAt = append(f.expiresAt, expiresAtNano)
	return nil
}

func (f *FlatIndex) Delete(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	slot, exists := f.idToSlot[id]
	if !exists {
		return false
	}
	last := len(f.ids) - 1
	if slot != last {
		lastID := f.ids[last]
		f.ids[slot] = lastID
		f.idToSlot[lastID] = slot
		copy(f.data[slot*f.dim:(slot+1)*f.dim], f.data[last*f.dim:(last+1)*f.dim])
		f.metas[slot] = f.metas[last]
		f.expiresAt[slot] = f.expiresAt[last]
	}

	delete(f.idToSlot, id)
	f.ids = f.ids[:last]
	f.data = f.data[:last*f.dim]
	f.metas[last] = nil
	f.metas = f.metas[:last]
	f.expiresAt = f.expiresAt[:last]
	return true
}

func (f *FlatIndex) Search(query []float32, topK int, filter Filter, nowNano int64) ([]SearchResult, error) {
	if topK <= 0 {
		return nil, nil
	}
	if err := validateVector(query); err != nil {
		return nil, err
	}

	qVec := cloneVector(query, f.metric == MetricCosine)

	f.mu.RLock()
	defer f.mu.RUnlock()

	if f.dim == 0 || len(f.ids) == 0 {
		return nil, nil
	}
	if len(qVec) != f.dim {
		return nil, fmt.Errorf("%w: expected %d, got %d", ErrDimensionMismatch, f.dim, len(qVec))
	}

	h := make(minScoreHeap, 0, topK)
	dim := f.dim
	data := f.data

	for slot := 0; slot < len(f.ids); slot++ {
		if exp := f.expiresAt[slot]; exp > 0 && nowNano > exp {
			continue
		}
		if !MatchFilter(f.metas[slot], filter) {
			continue
		}
		off := slot * dim
		score, _ := scoreAndDist(f.metric, qVec, data[off:off+dim])
		if len(h) < topK {
			h = append(h, scoredSlot{slot: slot, score: score})
			if len(h) == topK {
				ensureHeapInit(&h)
			}
		} else if score > h[0].score {
			h[0] = scoredSlot{slot: slot, score: score}
			fixMinHeap(&h, 0)
		}
	}

	if len(h) == 0 {
		return nil, nil
	}
	sort.Slice(h, func(i, j int) bool {
		if h[i].score == h[j].score {
			return f.ids[h[i].slot] < f.ids[h[j].slot]
		}
		return h[i].score > h[j].score
	})

	results := make([]SearchResult, len(h))
	for i, item := range h {
		results[i] = SearchResult{
			ID:    f.ids[item.slot],
			Score: item.score,
			Meta:  cloneMeta(f.metas[item.slot]),
		}
	}
	return results, nil
}

func (f *FlatIndex) Count() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return len(f.ids)
}

func (f *FlatIndex) Dim() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.dim
}

func (f *FlatIndex) Metric() Metric {
	return f.metric
}

func (f *FlatIndex) Type() IndexType {
	return IndexFlat
}

func fixMinHeap(h *minScoreHeap, i int) {
	n := len(*h)
	for {
		left := 2*i + 1
		if left >= n || left < 0 {
			break
		}
		smallest := left
		if right := left + 1; right < n && (*h)[right].score < (*h)[left].score {
			smallest = right
		}
		if (*h)[i].score <= (*h)[smallest].score {
			break
		}
		(*h)[i], (*h)[smallest] = (*h)[smallest], (*h)[i]
		i = smallest
	}
}
