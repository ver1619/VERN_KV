package query_test

import (
	"testing"
	"github.com/ver1619/VERN_KV/engine"
	"github.com/ver1619/VERN_KV/query"
)

func TestDBQueryIntegration(t *testing.T) {
	dir := t.TempDir()

	db, err := engine.Open(dir)
	if err != nil {
		t.Fatalf("Failed to open DB: %v", err)
	}
	defer db.Close()

	// Insert test data
	db.Put([]byte("user:1"), []byte("Alice"))
	db.Put([]byte("user:2"), []byte("Bob"))
	db.Put([]byte("user:3"), []byte("Charlie"))
	db.Put([]byte("org:1"), []byte("Acme"))
	db.Put([]byte("org:2"), []byte("Global"))

	// Query: All users
	stream, _ := db.Prefix([]byte("user:"))
	users := stream.Collect()
	if len(users) != 3 {
		t.Errorf("Expected 3 users, got %d", len(users))
	}
	if string(users[0].Key) != "user:1" || string(users[0].Value) != "Alice" {
		t.Errorf("Unexpected user: %v", users[0])
	}

	// Query: Users with long names
	stream2, _ := db.Prefix([]byte("user:"))
	longNameUsers := stream2.
		Map(func(kv query.KV) query.KV {
			return query.KV{Key: kv.Key, Value: []byte("MODIFIED")}
		}).
		Take(1).
		Collect()

	if len(longNameUsers) != 1 {
		t.Errorf("Expected 1 long name user, got %d", len(longNameUsers))
	}
	if string(longNameUsers[0].Value) != "MODIFIED" {
		t.Errorf("Unexpected long name user: %v", longNameUsers[0])
	}

	// Query: Aggregate count of orgs
	stream1, _ := db.Prefix([]byte("org:"))
	orgCount := stream1.Count()
	if orgCount != 2 {
		t.Errorf("Expected 2 orgs, got %d", orgCount)
	}

	// Query: Limit and Offset
	stream4, _ := db.All()
	limited := stream4.Offset(1).Limit(2).Collect()
	if len(limited) != 2 {
		t.Errorf("Expected 2 elements, got %d", len(limited))
	}
	// All data: org:1, org:2, user:1, user:2, user:3 (sorted)
	if string(limited[0].Key) != "org:2" || string(limited[1].Key) != "user:1" {
		t.Errorf("Unexpected limited results: %v", limited)
	}
}
