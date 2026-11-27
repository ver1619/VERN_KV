package crash

import (
	"os"
	"os/exec"
	"testing"

	"github.com/ver1619/VERN_KV/engine"
)

func TestCrashHelperProcess(t *testing.T) {
	if os.Getenv("VERN_CRASH_HELPER") != "1" {
		return
	}
	dir := os.Getenv("VERN_CRASH_DIR")
	db, err := engine.Open(dir)
	if err != nil {
		os.Exit(2)
	}
	if err := db.Put([]byte("a"), []byte("1")); err != nil {
		os.Exit(3)
	}
	// Simulate immediate abrupt exit (no db.Close()) after synced Put.
	os.Exit(0)
}

func TestCrashBeforeWALFsync(t *testing.T) {
	dir := t.TempDir()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(exe, "-test.run=^TestCrashHelperProcess$")
	cmd.Env = append(os.Environ(),
		"VERN_CRASH_HELPER=1",
		"VERN_CRASH_DIR="+dir,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("crash helper subprocess failed: %v\n%s", err, out)
	}

	// Restart engine and verify WAL recovery.
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	val, err := db.Get([]byte("a"))
	if err != nil || string(val) != "1" {
		t.Fatalf("expected recovered value '1', got %q (err=%v)", val, err)
	}
}
