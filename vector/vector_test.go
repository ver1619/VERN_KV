package vector

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/ver1619/VERN_KV/engine"
)

func TestFlatAndHNSWSearchAndFilter(t *testing.T) {
	for _, tc := range []struct {
		name      string
		indexType IndexType
	}{
		{name: "flat", indexType: IndexFlat},
		{name: "hnsw", indexType: IndexHNSW},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var idx VectorIndex
			if tc.indexType == IndexFlat {
				idx = NewFlatIndex(4, MetricCosine)
			} else {
				idx = NewHNSWIndex(4, MetricCosine)
			}

			if err := idx.Add("doc1", []float32{1, 0, 0, 0}, map[string]any{"source": "a.pdf", "page": 1}, 0); err != nil {
				t.Fatal(err)
			}
			if err := idx.Add("doc2", []float32{0.9, 0.1, 0, 0}, map[string]any{"source": "b.pdf", "page": 5}, 0); err != nil {
				t.Fatal(err)
			}
			if err := idx.Add("doc3", []float32{0, 1, 0, 0}, map[string]any{"source": "a.pdf", "page": 3}, 0); err != nil {
				t.Fatal(err)
			}
			if err := idx.Add("expired", []float32{1, 0, 0, 0}, map[string]any{"source": "a.pdf"}, 1); err != nil {
				t.Fatal(err)
			}

			// Dimension mismatch
			if err := idx.Add("bad", []float32{1, 0}, nil, 0); err == nil {
				t.Fatal("expected dimension mismatch error")
			}

			now := int64(1000)
			res, err := idx.Search([]float32{1, 0, 0, 0}, 2, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			if len(res) != 2 || res[0].ID != "doc1" || res[1].ID != "doc2" {
				t.Fatalf("unexpected search results: %+v", res)
			}

			// Filtered search with range + exact equality
			res, err = idx.Search([]float32{1, 0, 0, 0}, 2, Filter{"source": "a.pdf", "page": map[string]any{"$gte": 2}}, now)
			if err != nil {
				t.Fatal(err)
			}
			if len(res) != 1 || res[0].ID != "doc3" {
				t.Fatalf("unexpected filtered search results: %+v", res)
			}

			// Upsert overwrite + delete
			if err := idx.Add("doc3", []float32{0.99, 0.01, 0, 0}, map[string]any{"source": "a.pdf", "page": 4}, 0); err != nil {
				t.Fatal(err)
			}
			res, err = idx.Search([]float32{1, 0, 0, 0}, 1, Filter{"source": "a.pdf", "page": map[string]any{"$gte": 2}}, now)
			if err != nil || len(res) != 1 || res[0].ID != "doc3" || res[0].Score < 0.99 {
				t.Fatalf("unexpected upserted search result: %+v err=%v", res, err)
			}
			if !idx.Delete("doc1") {
				t.Fatal("expected Delete(doc1) = true")
			}
			res, err = idx.Search([]float32{1, 0, 0, 0}, 3, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range res {
				if r.ID == "doc1" {
					t.Fatal("deleted doc1 appeared in results")
				}
			}
		})
	}
}

func TestStorePersistenceRecoveryAndTTL(t *testing.T) {
	dir := t.TempDir()
	opts := engine.DefaultConfig()
	opts.SyncWrites = false

	db, err := engine.Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}

	store, err := OpenStore(db)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}

	err = store.Upsert("rag", IndexOptions{Metric: MetricCosine, IndexType: IndexHNSW, MetricSet: true, TypeSet: true}, []Item{
		{ID: "chunk:1", Vector: []float32{1, 0, 0}, Meta: map[string]any{"tag": "core"}, Doc: "VernKV is an LSM KV store."},
		{ID: "chunk:2", Vector: []float32{0, 1, 0}, Meta: map[string]any{"tag": "ai"}, Doc: "Pure Go vector search."},
		{ID: "temp:1", Vector: []float32{0.95, 0.05, 0}, Doc: "ephemeral", TTLSeconds: 1},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Wait past TTL for temp:1
	time.Sleep(1100 * time.Millisecond)
	res, err := store.Search("rag", SearchRequest{
		Vector:      []float32{1, 0, 0},
		TopK:        5,
		IncludeDoc:  true,
		IncludeMeta: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].ID != "chunk:1" || res[0].Doc != "VernKV is an LSM KV store." {
		t.Fatalf("unexpected results after TTL expiry: %+v", res)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen DB and verify recovery
	db2, err := engine.Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	store2, err := OpenStore(db2)
	if err != nil {
		t.Fatal(err)
	}
	info, ok := store2.Info("rag")
	if !ok || info.Count != 2 || info.Dim != 3 || info.Type != "hnsw" {
		t.Fatalf("unexpected recovered index info: ok=%v info=%+v", ok, info)
	}

	res2, err := store2.Search("rag", SearchRequest{
		Vector:      []float32{0, 1, 0},
		TopK:        1,
		Filter:      Filter{"tag": map[string]any{"$in": []string{"ai"}}},
		IncludeDoc:  true,
		IncludeMeta: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res2) != 1 || res2[0].ID != "chunk:2" || res2[0].Doc != "Pure Go vector search." {
		t.Fatalf("unexpected recovered search result: %+v", res2)
	}

	deleted, err := store2.Delete("rag", "chunk:2")
	if err != nil || !deleted {
		t.Fatalf("Delete failed: deleted=%v err=%v", deleted, err)
	}
	if info, _ := store2.Info("rag"); info.Count != 1 {
		t.Fatalf("expected count 1 after delete, got %d", info.Count)
	}
}

func BenchmarkFlatSearch384d10k(b *testing.B) {
	benchmarkSearch(b, IndexFlat, 384, 10000)
}

func BenchmarkHNSWSearch384d10k(b *testing.B) {
	benchmarkSearch(b, IndexHNSW, 384, 10000)
}

func benchmarkSearch(b *testing.B, typ IndexType, dim, count int) {
	rng := rand.New(rand.NewSource(1))
	var idx VectorIndex
	if typ == IndexFlat {
		idx = NewFlatIndex(dim, MetricCosine)
	} else {
		idx = NewHNSWIndex(dim, MetricCosine)
	}
	vec := make([]float32, dim)
	for i := 0; i < count; i++ {
		var s float64
		for j := 0; j < dim; j++ {
			v := rng.Float32()*2 - 1
			vec[j] = v
			s += float64(v * v)
		}
		inv := float32(1.0 / math.Sqrt(s))
		for j := range vec {
			vec[j] *= inv
		}
		if err := idx.Add(fmt.Sprintf("id-%d", i), vec, nil, 0); err != nil {
			b.Fatal(err)
		}
	}
	query := make([]float32, dim)
	for j := range query {
		query[j] = rng.Float32()*2 - 1
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := idx.Search(query, 10, nil, 0); err != nil {
			b.Fatal(err)
		}
	}
}
