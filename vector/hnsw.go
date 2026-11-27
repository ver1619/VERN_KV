// Pure-Go Hierarchical Navigable Small World (HNSW) approximate nearest-neighbor vector index with tombstone compaction and exact filtered fallback.
package vector

import (
	"container/heap"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"sync"
)

const (
	defaultHNSWM              = 16
	defaultHNSWEfConstruction = 200
	defaultHNSWEfSearch       = 64
)

type hnswNode struct {
	id        string
	vec       []float32
	meta      map[string]any
	expiresAt int64
	deleted   bool
	level     int
	neighbors [][]int // neighbors[layer] = list of node IDs
}

// HNSWIndex implements pure-Go Hierarchical Navigable Small World approximate nearest-neighbor search
// with exact filtered fallback when metadata filters are highly selective.
type HNSWIndex struct {
	mu             sync.RWMutex
	dim            int
	metric         Metric
	m              int
	m0             int
	efConstruction int
	efSearch       int
	mL             float64

	nodes      []hnswNode
	idToNode   map[string]int
	liveCount  int
	entryPoint int
	maxLevel   int
	rng        *rand.Rand
}

// NewHNSWIndex creates an HNSW index with the given dimension (0 = infer on first Add) and metric.
func NewHNSWIndex(dim int, metric Metric) *HNSWIndex {
	m := defaultHNSWM
	return &HNSWIndex{
		dim:            dim,
		metric:         metric,
		m:              m,
		m0:             m * 2,
		efConstruction: defaultHNSWEfConstruction,
		efSearch:       defaultHNSWEfSearch,
		mL:             1.0 / math.Log(float64(m)),
		idToNode:       make(map[string]int),
		entryPoint:     -1,
		maxLevel:       -1,
		rng:            rand.New(rand.NewSource(42)),
	}
}

func (h *HNSWIndex) Add(id string, vec []float32, meta map[string]any, expiresAtNano int64) error {
	if id == "" {
		return fmt.Errorf("%w: empty vector id", ErrInvalidVector)
	}
	if err := validateVector(vec); err != nil {
		return err
	}

	normVec := cloneVector(vec, h.metric == MetricCosine)
	metaCopy := cloneMeta(meta)

	h.mu.Lock()
	defer h.mu.Unlock()

	if h.dim == 0 {
		h.dim = len(normVec)
	} else if len(normVec) != h.dim {
		return fmt.Errorf("%w: expected %d, got %d", ErrDimensionMismatch, h.dim, len(normVec))
	}

	// Mark existing version deleted on upsert so graph edges stay valid without in-place corruption.
	if oldIdx, exists := h.idToNode[id]; exists {
		h.nodes[oldIdx].deleted = true
		h.nodes[oldIdx].meta = nil
		h.liveCount--
	}

	level := h.randomLevel()
	newIdx := len(h.nodes)
	node := hnswNode{
		id:        id,
		vec:       normVec,
		meta:      metaCopy,
		expiresAt: expiresAtNano,
		level:     level,
		neighbors: make([][]int, level+1),
	}
	h.nodes = append(h.nodes, node)
	h.idToNode[id] = newIdx
	h.liveCount++

	if h.entryPoint == -1 {
		h.entryPoint = newIdx
		h.maxLevel = level
		return nil
	}

	currObj := h.entryPoint
	_, currDist := scoreAndDist(h.metric, normVec, h.nodes[currObj].vec)

	for l := h.maxLevel; l > level; l-- {
		changed := true
		for changed {
			changed = false
			for _, nb := range h.nodes[currObj].neighbors[l] {
				_, d := scoreAndDist(h.metric, normVec, h.nodes[nb].vec)
				if d < currDist {
					currDist = d
					currObj = nb
					changed = true
				}
			}
		}
	}

	topAttach := level
	if h.maxLevel < topAttach {
		topAttach = h.maxLevel
	}
	for l := topAttach; l >= 0; l-- {
		cands := h.searchLayerLocked(normVec, currObj, h.efConstruction, l)
		maxLinks := h.m
		if l == 0 {
			maxLinks = h.m0
		}
		chosen := selectNeighbors(cands, maxLinks)
		h.nodes[newIdx].neighbors[l] = chosen

		for _, nb := range chosen {
			h.nodes[nb].neighbors[l] = append(h.nodes[nb].neighbors[l], newIdx)
			if len(h.nodes[nb].neighbors[l]) > maxLinks {
				h.shrinkNeighborsLocked(nb, l, maxLinks)
			}
		}
		if len(cands) > 0 {
			currObj = cands[0].node
		}
	}

	if level > h.maxLevel {
		h.maxLevel = level
		h.entryPoint = newIdx
	}

	// Rebuild cleanly if tombstones grow large.
	if len(h.nodes) > 1024 && h.liveCount*2 < len(h.nodes) {
		h.compactLocked()
	}

	return nil
}

func (h *HNSWIndex) Delete(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	idx, exists := h.idToNode[id]
	if !exists {
		return false
	}
	h.nodes[idx].deleted = true
	h.nodes[idx].meta = nil
	delete(h.idToNode, id)
	h.liveCount--

	if len(h.nodes) > 1024 && h.liveCount*2 < len(h.nodes) {
		h.compactLocked()
	}
	return true
}

func (h *HNSWIndex) Search(query []float32, topK int, filter Filter, nowNano int64) ([]SearchResult, error) {
	if topK <= 0 {
		return nil, nil
	}
	if err := validateVector(query); err != nil {
		return nil, err
	}

	qVec := cloneVector(query, h.metric == MetricCosine)

	h.mu.RLock()
	defer h.mu.RUnlock()

	if h.dim == 0 || h.liveCount == 0 || h.entryPoint == -1 {
		return nil, nil
	}
	if len(qVec) != h.dim {
		return nil, fmt.Errorf("%w: expected %d, got %d", ErrDimensionMismatch, h.dim, len(qVec))
	}

	currObj := h.entryPoint
	_, currDist := scoreAndDist(h.metric, qVec, h.nodes[currObj].vec)
	for l := h.maxLevel; l > 0; l-- {
		changed := true
		for changed {
			changed = false
			for _, nb := range h.nodes[currObj].neighbors[l] {
				_, d := scoreAndDist(h.metric, qVec, h.nodes[nb].vec)
				if d < currDist {
					currDist = d
					currObj = nb
					changed = true
				}
			}
		}
	}

	ef := h.efSearch
	if topK > ef {
		ef = topK
	}
	if len(filter) > 0 && ef < topK*8 {
		ef = topK * 8
	}

	cands := h.searchLayerLocked(qVec, currObj, ef, 0)
	seen := make(map[int]struct{}, len(cands))
	results := make([]SearchResult, 0, topK)

	for _, c := range cands {
		seen[c.node] = struct{}{}
		n := &h.nodes[c.node]
		if n.deleted {
			continue
		}
		if n.expiresAt > 0 && nowNano > n.expiresAt {
			continue
		}
		if !MatchFilter(n.meta, filter) {
			continue
		}
		score, _ := scoreAndDist(h.metric, qVec, n.vec)
		results = append(results, SearchResult{
			ID:    n.id,
			Score: score,
			Meta:  cloneMeta(n.meta),
		})
		if len(results) >= topK {
			break
		}
	}

	// Exact filtered fallback so selective metadata filters never under-return matches.
	if len(filter) > 0 && len(results) < topK {
		for idx := range h.nodes {
			if _, ok := seen[idx]; ok {
				continue
			}
			n := &h.nodes[idx]
			if n.deleted {
				continue
			}
			if n.expiresAt > 0 && nowNano > n.expiresAt {
				continue
			}
			if !MatchFilter(n.meta, filter) {
				continue
			}
			score, _ := scoreAndDist(h.metric, qVec, n.vec)
			results = append(results, SearchResult{
				ID:    n.id,
				Score: score,
				Meta:  cloneMeta(n.meta),
			})
		}
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].Score == results[j].Score {
			return results[i].ID < results[j].ID
		}
		return results[i].Score > results[j].Score
	})
	if len(results) > topK {
		results = results[:topK]
	}
	return results, nil
}

func (h *HNSWIndex) Count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.liveCount
}

func (h *HNSWIndex) Dim() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.dim
}

func (h *HNSWIndex) Metric() Metric {
	return h.metric
}

func (h *HNSWIndex) Type() IndexType {
	return IndexHNSW
}

func (h *HNSWIndex) randomLevel() int {
	u := h.rng.Float64()
	if u < 1e-12 {
		u = 1e-12
	}
	lvl := int(math.Floor(-math.Log(u) * h.mL))
	if lvl > 16 {
		lvl = 16
	}
	return lvl
}

func (h *HNSWIndex) shrinkNeighborsLocked(nodeIdx, layer, maxLinks int) {
	n := &h.nodes[nodeIdx]
	nbs := n.neighbors[layer]
	cands := make([]distNode, len(nbs))
	for i, nb := range nbs {
		_, d := scoreAndDist(h.metric, n.vec, h.nodes[nb].vec)
		cands[i] = distNode{node: nb, dist: d}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].dist < cands[j].dist })
	out := make([]int, maxLinks)
	for i := 0; i < maxLinks; i++ {
		out[i] = cands[i].node
	}
	n.neighbors[layer] = out
}

func (h *HNSWIndex) compactLocked() {
	type liveItem struct {
		id        string
		vec       []float32
		meta      map[string]any
		expiresAt int64
	}
	items := make([]liveItem, 0, h.liveCount)
	for _, n := range h.nodes {
		if !n.deleted {
			items = append(items, liveItem{
				id:        n.id,
				vec:       n.vec,
				meta:      n.meta,
				expiresAt: n.expiresAt,
			})
		}
	}
	h.nodes = nil
	h.idToNode = make(map[string]int, len(items))
	h.liveCount = 0
	h.entryPoint = -1
	h.maxLevel = -1
	h.rng = rand.New(rand.NewSource(42))

	for _, it := range items {
		lvl := h.randomLevel()
		idx := len(h.nodes)
		h.nodes = append(h.nodes, hnswNode{
			id:        it.id,
			vec:       it.vec,
			meta:      it.meta,
			expiresAt: it.expiresAt,
			level:     lvl,
			neighbors: make([][]int, lvl+1),
		})
		h.idToNode[it.id] = idx
		h.liveCount++
		if h.entryPoint == -1 {
			h.entryPoint = idx
			h.maxLevel = lvl
			continue
		}
		currObj := h.entryPoint
		_, currDist := scoreAndDist(h.metric, it.vec, h.nodes[currObj].vec)
		for l := h.maxLevel; l > lvl; l-- {
			changed := true
			for changed {
				changed = false
				for _, nb := range h.nodes[currObj].neighbors[l] {
					_, d := scoreAndDist(h.metric, it.vec, h.nodes[nb].vec)
					if d < currDist {
						currDist = d
						currObj = nb
						changed = true
					}
				}
			}
		}
		topAttach := lvl
		if h.maxLevel < topAttach {
			topAttach = h.maxLevel
		}
		for l := topAttach; l >= 0; l-- {
			cands := h.searchLayerLocked(it.vec, currObj, h.efConstruction, l)
			maxLinks := h.m
			if l == 0 {
				maxLinks = h.m0
			}
			chosen := selectNeighbors(cands, maxLinks)
			h.nodes[idx].neighbors[l] = chosen
			for _, nb := range chosen {
				h.nodes[nb].neighbors[l] = append(h.nodes[nb].neighbors[l], idx)
				if len(h.nodes[nb].neighbors[l]) > maxLinks {
					h.shrinkNeighborsLocked(nb, l, maxLinks)
				}
			}
			if len(cands) > 0 {
				currObj = cands[0].node
			}
		}
		if lvl > h.maxLevel {
			h.maxLevel = lvl
			h.entryPoint = idx
		}
	}
}

func (h *HNSWIndex) searchLayerLocked(query []float32, entry int, ef int, layer int) []distNode {
	visited := make(map[int]struct{}, ef*2)
	visited[entry] = struct{}{}

	_, entryDist := scoreAndDist(h.metric, query, h.nodes[entry].vec)
	candHeap := &minDistHeap{{node: entry, dist: entryDist}}
	resHeap := &maxDistHeap{{node: entry, dist: entryDist}}
	heap.Init(candHeap)
	heap.Init(resHeap)

	for candHeap.Len() > 0 {
		curr := heap.Pop(candHeap).(distNode)
		furthest := (*resHeap)[0]
		if curr.dist > furthest.dist && resHeap.Len() >= ef {
			break
		}
		for _, nb := range h.nodes[curr.node].neighbors[layer] {
			if _, ok := visited[nb]; ok {
				continue
			}
			visited[nb] = struct{}{}
			_, d := scoreAndDist(h.metric, query, h.nodes[nb].vec)
			if resHeap.Len() < ef || d < (*resHeap)[0].dist {
				item := distNode{node: nb, dist: d}
				heap.Push(candHeap, item)
				heap.Push(resHeap, item)
				if resHeap.Len() > ef {
					heap.Pop(resHeap)
				}
			}
		}
	}

	out := make([]distNode, resHeap.Len())
	for i := len(out) - 1; i >= 0; i-- {
		out[i] = heap.Pop(resHeap).(distNode)
	}
	return out
}

func selectNeighbors(cands []distNode, maxM int) []int {
	n := len(cands)
	if n > maxM {
		n = maxM
	}
	out := make([]int, n)
	for i := 0; i < n; i++ {
		out[i] = cands[i].node
	}
	return out
}

type distNode struct {
	node int
	dist float32
}

type minDistHeap []distNode

func (h minDistHeap) Len() int           { return len(h) }
func (h minDistHeap) Less(i, j int) bool { return h[i].dist < h[j].dist }
func (h minDistHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *minDistHeap) Push(x any)        { *h = append(*h, x.(distNode)) }
func (h *minDistHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

type maxDistHeap []distNode

func (h maxDistHeap) Len() int           { return len(h) }
func (h maxDistHeap) Less(i, j int) bool { return h[i].dist > h[j].dist }
func (h maxDistHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *maxDistHeap) Push(x any)        { *h = append(*h, x.(distNode)) }
func (h *maxDistHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}
