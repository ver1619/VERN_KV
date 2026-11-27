package crash

import (
	"testing"

	"github.com/ver1619/VERN_KV/engine"
)

func TestRecoveryIsDeterministic(t *testing.T) {
	dir := t.TempDir()

	db, _ := engine.Open(dir)
	db.Put([]byte("x"), []byte("1"))
	db.Put([]byte("y"), []byte("2"))
	db.Close()

	db1, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	v1, _ := db1.Get([]byte("x"))
	_ = db1.Close()

	db2, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	v2, _ := db2.Get([]byte("x"))

	if string(v1) != string(v2) {
		t.Fatalf("non-deterministic recovery")
	}
}
