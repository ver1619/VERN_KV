// LSM-backed persistent vector store coordinating atomic batch writes (_vec:, _vmeta:, _vdoc:, _vcfg:), TTL cleanup, and boot-time index recovery.
package vector

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ver1619/VERN_KV/engine"
)

const (
	vecPrefix  = "_vec:"
	metaPrefix = "_vmeta:"
	docPrefix  = "_vdoc:"
	cfgPrefix  = "_vcfg:"

	vecEncodingVersion = 1
	vecHeaderBytes     = 16 // [ver:1][metric:1][indexType:1][reserved:1][dim:4][expiresAt:8]
	maxTTLSeconds      = math.MaxInt64 / int64(time.Second)
)

// IndexOptions configures a newly created vector index.
type IndexOptions struct {
	Metric    Metric
	IndexType IndexType
	MetricSet bool
	TypeSet   bool
}

// Item represents a single vector upsert entry.
type Item struct {
	ID         string         `json:"id"`
	Vector     []float32      `json:"vector"`
	Meta       map[string]any `json:"meta,omitempty"`
	Doc        string         `json:"doc,omitempty"`
	TTLSeconds int64          `json:"ttl_seconds,omitempty"`
}

// SearchRequest specifies parameters for a vector similarity search.
type SearchRequest struct {
	Vector      []float32 `json:"vector"`
	TopK        int       `json:"top_k"`
	Filter      Filter    `json:"filter,omitempty"`
	IncludeDoc  bool      `json:"include_doc,omitempty"`
	IncludeMeta bool      `json:"include_meta,omitempty"`
}

// IndexInfo summarizes a vector index.
type IndexInfo struct {
	Name   string `json:"name"`
	Count  int    `json:"count"`
	Dim    int    `json:"dim"`
	Metric string `json:"metric"`
	Type   string `json:"type"`
}

type indexConfigDisk struct {
	Name      string `json:"name"`
	Metric    string `json:"metric"`
	IndexType string `json:"type"`
	Dim       int    `json:"dim"`
}

// Store persists vectors, metadata, and optional document chunks inside *engine.DB
// while maintaining fast in-memory VectorIndex instances for search.
type Store struct {
	db      *engine.DB
	mu      sync.RWMutex
	indexes map[string]VectorIndex
}

// OpenStore initializes a vector Store from db, recovering any persisted vector indexes.
func OpenStore(db *engine.DB) (*Store, error) {
	s := &Store{
		db:      db,
		indexes: make(map[string]VectorIndex),
	}
	if err := s.loadFromDB(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) loadFromDB() error {
	// 1. Load declared index configs first (handles empty or configured indexes cleanly).
	cfgIt, err := s.db.NewPrefixIterator([]byte(cfgPrefix), nil)
	if err != nil {
		return err
	}
	for cfgIt.SeekToFirst(); cfgIt.Valid(); cfgIt.Next() {
		name := strings.TrimPrefix(string(cfgIt.Key()), cfgPrefix)
		var cfg indexConfigDisk
		if err := json.Unmarshal(cfgIt.Value(), &cfg); err != nil {
			continue
		}
		m, err := ParseMetric(cfg.Metric)
		if err != nil {
			m = MetricCosine
		}
		t, err := ParseIndexType(cfg.IndexType)
		if err != nil {
			t = IndexFlat
		}
		s.indexes[name] = newVectorIndex(cfg.Dim, m, t)
	}
	_ = cfgIt.Close()

	// 2. Load metadata entries keyed by "<index>:<id>".
	metaMap := make(map[string]map[string]any)
	metaIt, err := s.db.NewPrefixIterator([]byte(metaPrefix), nil)
	if err != nil {
		return err
	}
	for metaIt.SeekToFirst(); metaIt.Valid(); metaIt.Next() {
		suffix := strings.TrimPrefix(string(metaIt.Key()), metaPrefix)
		var m map[string]any
		if err := json.Unmarshal(metaIt.Value(), &m); err == nil {
			metaMap[suffix] = m
		}
	}
	_ = metaIt.Close()

	// 3. Load vectors and insert into their indexes.
	now := time.Now().UnixNano()
	vecIt, err := s.db.NewPrefixIterator([]byte(vecPrefix), nil)
	if err != nil {
		return err
	}
	defer vecIt.Close()

	for vecIt.SeekToFirst(); vecIt.Valid(); vecIt.Next() {
		suffix := strings.TrimPrefix(string(vecIt.Key()), vecPrefix)
		indexName, id, ok := strings.Cut(suffix, ":")
		if !ok || indexName == "" || id == "" {
			continue
		}
		metric, idxType, expiresAt, vec, err := decodeVectorRecord(vecIt.Value())
		if err != nil {
			continue
		}
		if expiresAt > 0 && now > expiresAt {
			continue
		}
		idx, exists := s.indexes[indexName]
		if !exists {
			idx = newVectorIndex(len(vec), metric, idxType)
			s.indexes[indexName] = idx
		}
		_ = idx.Add(id, vec, metaMap[suffix], expiresAt)
	}
	return nil
}

// Upsert validates and atomically persists items into the DB and updates the in-memory index.
func (s *Store) Upsert(index string, opts IndexOptions, items []Item) error {
	if err := ValidateIndexName(index); err != nil {
		return err
	}
	if len(items) == 0 {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	idx, exists := s.indexes[index]
	var metric Metric
	var idxType IndexType
	var expectedDim int

	if exists {
		metric = idx.Metric()
		idxType = idx.Type()
		expectedDim = idx.Dim()
		if opts.MetricSet && opts.Metric != metric {
			return fmt.Errorf("%w: index %q uses %s, requested %s", ErrInvalidMetric, index, metric, opts.Metric)
		}
		if opts.TypeSet && opts.IndexType != idxType {
			return fmt.Errorf("%w: index %q uses %s, requested %s", ErrInvalidIndexType, index, idxType, opts.IndexType)
		}
	} else {
		metric = opts.Metric
		idxType = opts.IndexType
	}

	now := time.Now().UnixNano()
	wb := engine.NewWriteBatch()

	type preparedItem struct {
		id        string
		vec       []float32
		meta      map[string]any
		expiresAt int64
	}
	prepared := make([]preparedItem, 0, len(items))

	for _, item := range items {
		if item.ID == "" {
			return fmt.Errorf("%w: empty item id", ErrInvalidVector)
		}
		if err := validateVector(item.Vector); err != nil {
			return err
		}
		if expectedDim == 0 {
			expectedDim = len(item.Vector)
		} else if len(item.Vector) != expectedDim {
			return fmt.Errorf("%w: expected %d, got %d", ErrDimensionMismatch, expectedDim, len(item.Vector))
		}
		if item.TTLSeconds < 0 || item.TTLSeconds > maxTTLSeconds {
			return fmt.Errorf("%w: invalid ttl_seconds", ErrInvalidVector)
		}

		var expiresAt int64
		var ttl time.Duration
		if item.TTLSeconds > 0 {
			ttl = time.Duration(item.TTLSeconds) * time.Second
			expiresAt = now + ttl.Nanoseconds()
		}

		vecPayload := encodeVectorRecord(metric, idxType, expiresAt, item.Vector)
		vKey := vecKey(index, item.ID)
		mKey := metaKey(index, item.ID)
		dKey := docKey(index, item.ID)

		if ttl > 0 {
			wb.PutWithTTL(vKey, vecPayload, ttl)
		} else {
			wb.Put(vKey, vecPayload)
		}

		if len(item.Meta) > 0 {
			mBytes, err := json.Marshal(item.Meta)
			if err != nil {
				return err
			}
			if ttl > 0 {
				wb.PutWithTTL(mKey, mBytes, ttl)
			} else {
				wb.Put(mKey, mBytes)
			}
		} else {
			wb.Delete(mKey)
		}

		if item.Doc != "" {
			if ttl > 0 {
				wb.PutWithTTL(dKey, []byte(item.Doc), ttl)
			} else {
				wb.Put(dKey, []byte(item.Doc))
			}
		} else {
			wb.Delete(dKey)
		}

		prepared = append(prepared, preparedItem{
			id:        item.ID,
			vec:       item.Vector,
			meta:      item.Meta,
			expiresAt: expiresAt,
		})
	}

	if !exists {
		cfgBytes, err := json.Marshal(indexConfigDisk{
			Name:      index,
			Metric:    metric.String(),
			IndexType: idxType.String(),
			Dim:       expectedDim,
		})
		if err != nil {
			return err
		}
		wb.Put(cfgKey(index), cfgBytes)
	}

	if err := s.db.CommitBatch(wb); err != nil {
		return err
	}

	if !exists {
		idx = newVectorIndex(expectedDim, metric, idxType)
		s.indexes[index] = idx
	}
	for _, p := range prepared {
		if err := idx.Add(p.id, p.vec, p.meta, p.expiresAt); err != nil {
			return err
		}
	}
	return nil
}

// Search executes similarity search on the named index.
func (s *Store) Search(index string, req SearchRequest) ([]SearchResult, error) {
	if err := ValidateIndexName(index); err != nil {
		return nil, err
	}
	if req.TopK <= 0 {
		req.TopK = 10
	}

	s.mu.RLock()
	idx, exists := s.indexes[index]
	s.mu.RUnlock()
	if !exists {
		return nil, fmt.Errorf("%w: %s", ErrIndexNotFound, index)
	}

	results, err := idx.Search(req.Vector, req.TopK, req.Filter, time.Now().UnixNano())
	if err != nil {
		return nil, err
	}

	for i := range results {
		if !req.IncludeMeta {
			results[i].Meta = nil
		}
		if req.IncludeDoc {
			docBytes, err := s.db.Get(docKey(index, results[i].ID))
			if err == nil {
				results[i].Doc = string(docBytes)
			} else if !errors.Is(err, engine.ErrNotFound) {
				return nil, err
			}
		}
	}
	return results, nil
}

// Delete removes an ID from the named index and its backing KV keys.
func (s *Store) Delete(index, id string) (bool, error) {
	if err := ValidateIndexName(index); err != nil {
		return false, err
	}
	if id == "" {
		return false, fmt.Errorf("%w: empty item id", ErrInvalidVector)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	idx, exists := s.indexes[index]
	if !exists {
		return false, nil
	}

	wb := engine.NewWriteBatch()
	wb.Delete(vecKey(index, id))
	wb.Delete(metaKey(index, id))
	wb.Delete(docKey(index, id))
	if err := s.db.CommitBatch(wb); err != nil {
		return false, err
	}
	return idx.Delete(id), nil
}

// ListIndexes returns sorted summaries of all vector indexes.
func (s *Store) ListIndexes() []IndexInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]IndexInfo, 0, len(s.indexes))
	for name, idx := range s.indexes {
		out = append(out, IndexInfo{
			Name:   name,
			Count:  idx.Count(),
			Dim:    idx.Dim(),
			Metric: idx.Metric().String(),
			Type:   idx.Type().String(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Info returns summary metadata for one vector index.
func (s *Store) Info(index string) (IndexInfo, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	idx, ok := s.indexes[index]
	if !ok {
		return IndexInfo{}, false
	}
	return IndexInfo{
		Name:   index,
		Count:  idx.Count(),
		Dim:    idx.Dim(),
		Metric: idx.Metric().String(),
		Type:   idx.Type().String(),
	}, true
}

// ValidateIndexName enforces unambiguous index naming without path/protocol/control characters.
func ValidateIndexName(name string) error {
	if name == "" || strings.ContainsAny(name, ":/ \t\r\n") {
		return fmt.Errorf("%w: %q", ErrInvalidIndexName, name)
	}
	for i := 0; i < len(name); i++ {
		if name[i] < 0x20 || name[i] == 0x7f {
			return fmt.Errorf("%w: control character in index name", ErrInvalidIndexName)
		}
	}
	return nil
}

// EncodeFloat32LE packs float32 values into compact little-endian IEEE-754 bytes.
func EncodeFloat32LE(vec []float32) []byte {
	buf := make([]byte, len(vec)*4)
	for i, v := range vec {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	return buf
}

// DecodeFloat32LE unpacks compact little-endian float32 bytes.
func DecodeFloat32LE(b []byte) ([]float32, error) {
	if len(b) == 0 || len(b)%4 != 0 {
		return nil, fmt.Errorf("%w: packed float32 byte length %d must be non-empty multiple of 4", ErrInvalidVector, len(b))
	}
	n := len(b) / 4
	vec := make([]float32, n)
	for i := 0; i < n; i++ {
		vec[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return vec, nil
}

func newVectorIndex(dim int, metric Metric, idxType IndexType) VectorIndex {
	switch idxType {
	case IndexHNSW:
		return NewHNSWIndex(dim, metric)
	default:
		return NewFlatIndex(dim, metric)
	}
}

func encodeVectorRecord(metric Metric, idxType IndexType, expiresAt int64, vec []float32) []byte {
	buf := make([]byte, vecHeaderBytes+len(vec)*4)
	buf[0] = vecEncodingVersion
	buf[1] = byte(metric)
	buf[2] = byte(idxType)
	buf[3] = 0
	binary.LittleEndian.PutUint32(buf[4:8], uint32(len(vec)))
	binary.LittleEndian.PutUint64(buf[8:16], uint64(expiresAt))
	for i, v := range vec {
		binary.LittleEndian.PutUint32(buf[vecHeaderBytes+i*4:], math.Float32bits(v))
	}
	return buf
}

func decodeVectorRecord(raw []byte) (Metric, IndexType, int64, []float32, error) {
	if len(raw) < vecHeaderBytes || raw[0] != vecEncodingVersion {
		return 0, 0, 0, nil, ErrInvalidVector
	}
	metric := Metric(raw[1])
	idxType := IndexType(raw[2])
	dim := int(binary.LittleEndian.Uint32(raw[4:8]))
	expiresAt := int64(binary.LittleEndian.Uint64(raw[8:16]))
	if dim <= 0 || len(raw) != vecHeaderBytes+dim*4 {
		return 0, 0, 0, nil, ErrInvalidVector
	}
	vec := make([]float32, dim)
	for i := 0; i < dim; i++ {
		vec[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[vecHeaderBytes+i*4:]))
	}
	return metric, idxType, expiresAt, vec, nil
}

func vecKey(index, id string) []byte  { return []byte(vecPrefix + index + ":" + id) }
func metaKey(index, id string) []byte { return []byte(metaPrefix + index + ":" + id) }
func docKey(index, id string) []byte  { return []byte(docPrefix + index + ":" + id) }
func cfgKey(index string) []byte      { return []byte(cfgPrefix + index) }
