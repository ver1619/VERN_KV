package crash

import (
	"testing"

	"github.com/ver1619/VERN_KV/engine"
)

func TestTruncationIdempotence(t *testing.T) {
	dir := t.TempDir()

	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	db.Put([]byte("a"), []byte("1"))
	_ = db.Close()

	// simulate restart
	db2, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	val, err := db2.Get([]byte("a"))
	if err != nil || string(val) != "1" {
		t.Fatalf("data lost after truncation/restart")
	}
}
