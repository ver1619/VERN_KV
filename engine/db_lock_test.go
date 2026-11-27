package engine

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestOpenLockContentionHelper(t *testing.T) {
	dir := os.Getenv("VERNKV_LOCK_HELPER_DIR")
	if dir == "" {
		return
	}
	opts := DefaultConfig()
	opts.SyncWrites = false
	db, err := Open(dir, opts)
	if err != nil {
		fmt.Printf("OPEN_ERR:%v\n", err)
		if errors.Is(err, ErrDBLocked) {
			os.Exit(2)
		}
		os.Exit(1)
	}
	defer db.Close()

	if os.Getenv("VERNKV_LOCK_HELPER_HOLD") == "1" {
		fmt.Println("LOCKED")
		// Wait until stdin closes before releasing and exiting.
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		return
	}
	fmt.Println("OPENED")
}

func TestOpenLockContention(t *testing.T) {
	dir := t.TempDir()

	// Process 1 opens and holds the DB lock.
	holder := exec.Command(os.Args[0], "-test.run=^TestOpenLockContentionHelper$")
	holder.Env = append(os.Environ(),
		"VERNKV_LOCK_HELPER_DIR="+dir,
		"VERNKV_LOCK_HELPER_HOLD=1",
	)
	stdin, err := holder.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = stdin.Close()
		_ = holder.Wait()
	}()

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || !strings.Contains(line, "LOCKED") {
		t.Fatalf("holder did not lock DB cleanly: line=%q err=%v", line, err)
	}

	// Process 2 must be rejected with ErrDBLocked while Process 1 holds the lock.
	challenger := exec.Command(os.Args[0], "-test.run=^TestOpenLockContentionHelper$")
	challenger.Env = append(os.Environ(), "VERNKV_LOCK_HELPER_DIR="+dir)
	out, err := challenger.CombinedOutput()
	if err == nil {
		t.Fatalf("expected second process Open to fail while locked; output=%s", string(out))
	}
	if !strings.Contains(string(out), ErrDBLocked.Error()) {
		t.Fatalf("expected ErrDBLocked in output, got err=%v output=%s", err, string(out))
	}

	// Release Process 1 lock and verify Process 3 opens cleanly.
	_ = stdin.Close()
	if err := holder.Wait(); err != nil {
		t.Fatalf("holder exited with error: %v", err)
	}

	reopen := exec.Command(os.Args[0], "-test.run=^TestOpenLockContentionHelper$")
	reopen.Env = append(os.Environ(), "VERNKV_LOCK_HELPER_DIR="+dir)
	out, err = reopen.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "OPENED") {
		t.Fatalf("expected Open to succeed after lock release: err=%v output=%s", err, string(out))
	}
}
