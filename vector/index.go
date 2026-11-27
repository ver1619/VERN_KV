// Core vector similarity interfaces, distance/dot-product math kernels (cosine, dot, L2), normalization helpers, and metadata filter evaluation.
package vector

import (
	"container/heap"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
)

var (
	ErrIndexNotFound     = errors.New("vector index not found")
	ErrDimensionMismatch = errors.New("vector dimension mismatch")
	ErrInvalidVector     = errors.New("invalid vector payload")
	ErrInvalidIndexName  = errors.New("invalid vector index name")
	ErrInvalidMetric     = errors.New("unsupported vector metric")
	ErrInvalidIndexType  = errors.New("unsupported vector index type")
)

// Metric defines the similarity/distance metric used by a vector index.
type Metric uint8

const (
	MetricCosine Metric = iota
	MetricDot
	MetricL2
)

func ParseMetric(s string) (Metric, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "cosine":
		return MetricCosine, nil
	case "dot", "ip", "inner_product":
		return MetricDot, nil
	case "l2", "euclidean":
		return MetricL2, nil
	default:
		return MetricCosine, fmt.Errorf("%w: %s", ErrInvalidMetric, s)
	}
}

func (m Metric) String() string {
	switch m {
	case MetricCosine:
		return "cosine"
	case MetricDot:
		return "dot"
	case MetricL2:
		return "l2"
	default:
		return "unknown"
	}
}

// IndexType defines the underlying index algorithm.
type IndexType uint8

const (
	IndexFlat IndexType = iota
	IndexHNSW
)

func ParseIndexType(s string) (IndexType, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "flat", "exact":
		return IndexFlat, nil
	case "hnsw":
		return IndexHNSW, nil
	default:
		return IndexFlat, fmt.Errorf("%w: %s", ErrInvalidIndexType, s)
	}
}

func (t IndexType) String() string {
	switch t {
	case IndexFlat:
		return "flat"
	case IndexHNSW:
		return "hnsw"
	default:
		return "unknown"
	}
}

// Filter expresses metadata equality/range/membership predicates on stored metadata maps.
type Filter map[string]any

// SearchResult is a single matched vector item ordered by descending Score (higher is better).
type SearchResult struct {
	ID    string         `json:"id"`
	Score float32        `json:"score"`
	Meta  map[string]any `json:"meta,omitempty"`
	Doc   string         `json:"doc,omitempty"`
}

// VectorIndex is the common interface implemented by pure-Go vector indexes.
type VectorIndex interface {
	Add(id string, vec []float32, meta map[string]any, expiresAtNano int64) error
	Delete(id string) bool
	Search(query []float32, topK int, filter Filter, nowNano int64) ([]SearchResult, error)
	Count() int
	Dim() int
	Metric() Metric
	Type() IndexType
}

// DotProduct computes the dot product of equal-length float32 slices using an unrolled loop.
func DotProduct(a, b []float32) float32 {
	n := len(a)
	var sum0, sum1, sum2, sum3 float32
	i := 0
	for ; i+7 < n; i += 8 {
		sum0 += a[i]*b[i] + a[i+4]*b[i+4]
		sum1 += a[i+1]*b[i+1] + a[i+5]*b[i+5]
		sum2 += a[i+2]*b[i+2] + a[i+6]*b[i+6]
		sum3 += a[i+3]*b[i+3] + a[i+7]*b[i+7]
	}
	sum := (sum0 + sum1) + (sum2 + sum3)
	for ; i < n; i++ {
		sum += a[i] * b[i]
	}
	return sum
}

// L2Squared computes the squared Euclidean distance between equal-length float32 slices.
func L2Squared(a, b []float32) float32 {
	n := len(a)
	var sum0, sum1, sum2, sum3 float32
	i := 0
	for ; i+7 < n; i += 8 {
		d0 := a[i] - b[i]
		d1 := a[i+1] - b[i+1]
		d2 := a[i+2] - b[i+2]
		d3 := a[i+3] - b[i+3]
		d4 := a[i+4] - b[i+4]
		d5 := a[i+5] - b[i+5]
		d6 := a[i+6] - b[i+6]
		d7 := a[i+7] - b[i+7]
		sum0 += d0*d0 + d4*d4
		sum1 += d1*d1 + d5*d5
		sum2 += d2*d2 + d6*d6
		sum3 += d3*d3 + d7*d7
	}
	sum := (sum0 + sum1) + (sum2 + sum3)
	for ; i < n; i++ {
		d := a[i] - b[i]
		sum += d * d
	}
	return sum
}

// NormalizeCopy returns a newly allocated unit-normalized copy for cosine similarity.
// If the norm is zero, a zero copy is returned.
func NormalizeCopy(v []float32) []float32 {
	out := make([]float32, len(v))
	copy(out, v)
	var normSq float64
	for _, x := range out {
		normSq += float64(x) * float64(x)
	}
	if normSq > 0 {
		inv := float32(1.0 / math.Sqrt(normSq))
		for i := range out {
			out[i] *= inv
		}
	}
	return out
}

func cloneVector(v []float32, normalize bool) []float32 {
	if normalize {
		return NormalizeCopy(v)
	}
	out := make([]float32, len(v))
	copy(out, v)
	return out
}

func validateVector(v []float32) error {
	if len(v) == 0 {
		return ErrInvalidVector
	}
	for _, x := range v {
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return fmt.Errorf("%w: non-finite float value", ErrInvalidVector)
		}
	}
	return nil
}

// scoreAndDist returns (similarityScore, minHeapDistance).
// Higher similarityScore is always better; lower minHeapDistance is always closer.
func scoreAndDist(metric Metric, a, b []float32) (float32, float32) {
	switch metric {
	case MetricCosine, MetricDot:
		dot := DotProduct(a, b)
		return dot, -dot
	case MetricL2:
		l2 := L2Squared(a, b)
		return -l2, l2
	default:
		dot := DotProduct(a, b)
		return dot, -dot
	}
}

func cloneMeta(m map[string]any) map[string]any {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// MatchFilter evaluates whether meta satisfies all predicates in filter.
// Supports exact equality ({"source": "a.pdf"}) and operator maps
// ({"page": {"$gte": 2, "$lte": 5}}, {"tag": {"$in": ["ai", "rag"]}}).
func MatchFilter(meta map[string]any, filter Filter) bool {
	if len(filter) == 0 {
		return true
	}
	if len(meta) == 0 {
		return false
	}
	for key, cond := range filter {
		val, exists := meta[key]
		if ops, ok := cond.(map[string]any); ok && isOperatorMap(ops) {
			for op, target := range ops {
				if !evalOperator(op, val, exists, target) {
					return false
				}
			}
			continue
		}
		if !exists || !valuesEqual(val, cond) {
			return false
		}
	}
	return true
}

func isOperatorMap(m map[string]any) bool {
	if len(m) == 0 {
		return false
	}
	for k := range m {
		if !strings.HasPrefix(k, "$") {
			return false
		}
	}
	return true
}

func evalOperator(op string, val any, exists bool, target any) bool {
	switch op {
	case "$eq":
		return exists && valuesEqual(val, target)
	case "$ne":
		return !exists || !valuesEqual(val, target)
	case "$in":
		if !exists {
			return false
		}
		rv := reflect.ValueOf(target)
		if rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array {
			return false
		}
		for i := 0; i < rv.Len(); i++ {
			if valuesEqual(val, rv.Index(i).Interface()) {
				return true
			}
		}
		return false
	case "$gt", "$gte", "$lt", "$lte":
		if !exists {
			return false
		}
		lv, ok1 := toFloat64(val)
		rv, ok2 := toFloat64(target)
		if !ok1 || !ok2 {
			return false
		}
		switch op {
		case "$gt":
			return lv > rv
		case "$gte":
			return lv >= rv
		case "$lt":
			return lv < rv
		case "$lte":
			return lv <= rv
		}
	}
	return false
}

func valuesEqual(a, b any) bool {
	fa, oka := toFloat64(a)
	fb, okb := toFloat64(b)
	if oka && okb {
		return fa == fb
	}
	return reflect.DeepEqual(a, b)
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int8:
		return float64(n), true
	case int16:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint8:
		return float64(n), true
	case uint16:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	case float32:
		return float64(n), true
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

type scoredSlot struct {
	slot  int
	score float32
}

// minScoreHeap keeps the top-K highest scores at the end by popping the lowest score on top.
type minScoreHeap []scoredSlot

func (h minScoreHeap) Len() int           { return len(h) }
func (h minScoreHeap) Less(i, j int) bool { return h[i].score < h[j].score }
func (h minScoreHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *minScoreHeap) Push(x any)        { *h = append(*h, x.(scoredSlot)) }
func (h *minScoreHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

func ensureHeapInit(h *minScoreHeap) {
	heap.Init(h)
}
