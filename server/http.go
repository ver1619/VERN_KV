// HTTP JSON REST API handlers for health/stats, text and base64 KV operations, atomic batches, range/prefix scans, compaction, and vector endpoints.
package server

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ver1619/VERN_KV/engine"
	"github.com/ver1619/VERN_KV/vector"
)

const maxHTTPBodyBytes = 16 * 1024 * 1024 // 16 MB

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxHTTPBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "request body exceeds maximum allowed size")
			return false
		}
		writeJSONError(w, http.StatusBadRequest, "invalid JSON payload")
		return false
	}
	return true
}

// HTTPHandler returns the HTTP JSON REST handler for VernKV.
func (s *Server) HTTPHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("GET /stats", s.withAuth(s.handleStats))
	mux.HandleFunc("GET /kv/", s.withAuth(s.handleKVGet))
	mux.HandleFunc("PUT /kv/", s.withAuth(s.handleKVPut))
	mux.HandleFunc("DELETE /kv/", s.withAuth(s.handleKVDelete))
	mux.HandleFunc("POST /batch", s.withAuth(s.handleBatch))
	mux.HandleFunc("GET /scan", s.withAuth(s.handleScan))
	mux.HandleFunc("POST /compact", s.withAuth(s.handleCompact))

	mux.HandleFunc("GET /vectors", s.withAuth(s.handleVectorList))
	mux.HandleFunc("GET /vectors/{index}", s.withAuth(s.handleVectorInfo))
	mux.HandleFunc("POST /vectors/{index}/add", s.withAuth(s.handleVectorAdd))
	mux.HandleFunc("POST /vectors/{index}/search", s.withAuth(s.handleVectorSearch))
	mux.HandleFunc("DELETE /vectors/{index}/{id...}", s.withAuth(s.handleVectorDelete))
	return mux
}

func (s *Server) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.requiresAuth() {
			user, pass, ok := r.BasicAuth()
			if !ok || !s.verifyCredentials(user, pass) {
				w.Header().Set("WWW-Authenticate", `Basic realm="vernkv"`)
				writeJSONError(w, http.StatusUnauthorized, "authentication required")
				return
			}
		}
		next(w, r)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleStats(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.db.Stats())
}

func extractHTTPKey(path string) (string, bool) {
	raw := strings.TrimPrefix(path, "/kv/")
	if raw == "" {
		return "", false
	}
	key, err := url.PathUnescape(raw)
	if err != nil || key == "" {
		return "", false
	}
	return key, true
}

func (s *Server) handleKVGet(w http.ResponseWriter, r *http.Request) {
	key, ok := extractHTTPKey(r.URL.Path)
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "missing key")
		return
	}
	val, err := s.db.Get([]byte(key))
	if errors.Is(err, engine.ErrNotFound) {
		writeJSONError(w, http.StatusNotFound, "key not found")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	forceB64 := r.URL.Query().Get("encoding") == "base64"
	if forceB64 || !utf8.Valid(val) {
		writeJSON(w, http.StatusOK, map[string]string{
			"key":       key,
			"value_b64": base64.StdEncoding.EncodeToString(val),
			"encoding":  "base64",
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"key":   key,
		"value": string(val),
	})
}

type putRequest struct {
	Value      *string `json:"value,omitempty"`
	ValueB64   string  `json:"value_b64,omitempty"`
	TTLSeconds int64   `json:"ttl_seconds,omitempty"`
}

func decodePayload(val *string, valB64 string) ([]byte, error) {
	if val != nil && valB64 != "" {
		return nil, errors.New("specify either value or value_b64, not both")
	}
	if valB64 != "" {
		return base64.StdEncoding.DecodeString(valB64)
	}
	if val != nil {
		return []byte(*val), nil
	}
	return []byte{}, nil
}

func (s *Server) handleKVPut(w http.ResponseWriter, r *http.Request) {
	key, ok := extractHTTPKey(r.URL.Path)
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "missing key")
		return
	}
	var req putRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.TTLSeconds < 0 || req.TTLSeconds > maxTTLSeconds {
		writeJSONError(w, http.StatusBadRequest, "invalid ttl_seconds")
		return
	}
	payload, err := decodePayload(req.Value, req.ValueB64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.TTLSeconds > 0 {
		err = s.db.PutWithTTL([]byte(key), payload, time.Duration(req.TTLSeconds)*time.Second)
	} else {
		err = s.db.Put([]byte(key), payload)
	}
	if errors.Is(err, engine.ErrPayloadTooLarge) {
		writeJSONError(w, http.StatusRequestEntityTooLarge, err.Error())
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleKVDelete(w http.ResponseWriter, r *http.Request) {
	key, ok := extractHTTPKey(r.URL.Path)
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "missing key")
		return
	}
	if err := s.db.Delete([]byte(key)); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type batchOp struct {
	Op         string  `json:"op"`
	Key        string  `json:"key"`
	Value      *string `json:"value,omitempty"`
	ValueB64   string  `json:"value_b64,omitempty"`
	TTLSeconds int64   `json:"ttl_seconds,omitempty"`
}

type batchRequest struct {
	Ops []batchOp `json:"ops"`
}

func (s *Server) handleBatch(w http.ResponseWriter, r *http.Request) {
	var req batchRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if len(req.Ops) == 0 {
		writeJSONError(w, http.StatusBadRequest, "empty batch")
		return
	}

	wb := engine.NewWriteBatch()
	for _, op := range req.Ops {
		if op.Key == "" {
			writeJSONError(w, http.StatusBadRequest, "empty key in batch")
			return
		}
		if op.TTLSeconds < 0 || op.TTLSeconds > maxTTLSeconds {
			writeJSONError(w, http.StatusBadRequest, "invalid ttl_seconds in batch")
			return
		}
		switch strings.ToLower(op.Op) {
		case "put":
			payload, err := decodePayload(op.Value, op.ValueB64)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			if op.TTLSeconds > 0 {
				wb.PutWithTTL([]byte(op.Key), payload, time.Duration(op.TTLSeconds)*time.Second)
			} else {
				wb.Put([]byte(op.Key), payload)
			}
		case "delete":
			wb.Delete([]byte(op.Key))
		default:
			writeJSONError(w, http.StatusBadRequest, "unsupported batch op: "+op.Op)
			return
		}
	}

	if err := s.db.CommitBatch(wb); err != nil {
		if errors.Is(err, engine.ErrPayloadTooLarge) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, err.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "committed": wb.Count()})
}

type scanItem struct {
	Key      string  `json:"key"`
	Value    *string `json:"value,omitempty"`
	ValueB64 string  `json:"value_b64,omitempty"`
	Encoding string  `json:"encoding,omitempty"`
}

func (s *Server) handleScan(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	prefix := q.Get("prefix")
	start := q.Get("start")
	end := q.Get("end")
	forceB64 := q.Get("encoding") == "base64"

	limit := 100
	if lStr := q.Get("limit"); lStr != "" {
		l, err := strconv.Atoi(lStr)
		if err != nil || l < 0 {
			writeJSONError(w, http.StatusBadRequest, "invalid limit")
			return
		}
		if l > 10000 {
			l = 10000
		}
		limit = l
	}

	offset := 0
	if oStr := q.Get("offset"); oStr != "" {
		o, err := strconv.Atoi(oStr)
		if err != nil || o < 0 {
			writeJSONError(w, http.StatusBadRequest, "invalid offset")
			return
		}
		offset = o
	}

	var it engine.Iterator
	var err error
	switch {
	case prefix != "":
		it, err = s.db.NewPrefixIterator([]byte(prefix), nil)
	case start != "" || end != "":
		var startB, endB []byte
		if start != "" {
			startB = []byte(start)
		}
		if end != "" {
			endB = []byte(end)
		}
		it, err = s.db.NewRangeIterator(startB, endB, nil)
	default:
		it, err = s.db.NewIterator(nil)
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer it.Close()

	items := make([]scanItem, 0)
	skipped := 0
	for it.SeekToFirst(); it.Valid(); it.Next() {
		if skipped < offset {
			skipped++
			continue
		}
		if len(items) >= limit {
			break
		}
		val := it.Value()
		item := scanItem{Key: string(it.Key())}
		if forceB64 || !utf8.Valid(val) {
			item.ValueB64 = base64.StdEncoding.EncodeToString(val)
			item.Encoding = "base64"
		} else {
			sVal := string(val)
			item.Value = &sVal
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"count": len(items),
		"items": items,
	})
}

func (s *Server) handleCompact(w http.ResponseWriter, _ *http.Request) {
	s.db.TriggerCompactionAsync()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "compaction scheduled"})
}

type vectorAddRequest struct {
	Metric     string         `json:"metric,omitempty"`
	Type       string         `json:"type,omitempty"`
	Items      []vector.Item  `json:"items,omitempty"`
	ID         string         `json:"id,omitempty"`
	Vector     []float32      `json:"vector,omitempty"`
	Meta       map[string]any `json:"meta,omitempty"`
	Doc        string         `json:"doc,omitempty"`
	TTLSeconds int64          `json:"ttl_seconds,omitempty"`
}

func (s *Server) handleVectorList(w http.ResponseWriter, _ *http.Request) {
	store, err := s.vectors()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"indexes": store.ListIndexes()})
}

func (s *Server) handleVectorInfo(w http.ResponseWriter, r *http.Request) {
	store, err := s.vectors()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	index, err := url.PathUnescape(r.PathValue("index"))
	if err != nil || index == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid index name")
		return
	}
	info, ok := store.Info(index)
	if !ok {
		writeJSONError(w, http.StatusNotFound, vector.ErrIndexNotFound.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleVectorAdd(w http.ResponseWriter, r *http.Request) {
	store, err := s.vectors()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	index, err := url.PathUnescape(r.PathValue("index"))
	if err != nil || index == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid index name")
		return
	}

	var req vectorAddRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}

	items := req.Items
	if len(items) == 0 && req.ID != "" {
		items = []vector.Item{{
			ID:         req.ID,
			Vector:     req.Vector,
			Meta:       req.Meta,
			Doc:        req.Doc,
			TTLSeconds: req.TTLSeconds,
		}}
	}
	if len(items) == 0 {
		writeJSONError(w, http.StatusBadRequest, "no vector items provided")
		return
	}

	opts := vector.IndexOptions{
		MetricSet: req.Metric != "",
		TypeSet:   req.Type != "",
	}
	if opts.Metric, err = vector.ParseMetric(req.Metric); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if opts.IndexType, err = vector.ParseIndexType(req.Type); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := store.Upsert(index, opts, items); err != nil {
		writeVectorError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "added": len(items)})
}

func (s *Server) handleVectorSearch(w http.ResponseWriter, r *http.Request) {
	store, err := s.vectors()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	index, err := url.PathUnescape(r.PathValue("index"))
	if err != nil || index == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid index name")
		return
	}

	var req vector.SearchRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}

	results, err := store.Search(index, req)
	if err != nil {
		writeVectorError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"index":   index,
		"count":   len(results),
		"results": results,
	})
}

func (s *Server) handleVectorDelete(w http.ResponseWriter, r *http.Request) {
	store, err := s.vectors()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	index, err := url.PathUnescape(r.PathValue("index"))
	if err != nil || index == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid index name")
		return
	}
	id, err := url.PathUnescape(r.PathValue("id"))
	if err != nil || id == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid vector id")
		return
	}

	deleted, err := store.Delete(index, id)
	if err != nil {
		writeVectorError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "deleted": deleted})
}

func writeVectorError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, vector.ErrIndexNotFound):
		writeJSONError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, engine.ErrPayloadTooLarge):
		writeJSONError(w, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, vector.ErrDimensionMismatch),
		errors.Is(err, vector.ErrInvalidVector),
		errors.Is(err, vector.ErrInvalidIndexName),
		errors.Is(err, vector.ErrInvalidMetric),
		errors.Is(err, vector.ErrInvalidIndexType):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	default:
		writeJSONError(w, http.StatusInternalServerError, err.Error())
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
