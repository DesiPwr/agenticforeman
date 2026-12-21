package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLockLetsOneHolderAtATime(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "afm.db")
	unlock, err := Lock(path, "pid 1 on 127.0.0.1:7777")
	if err != nil {
		t.Fatal(err)
	}
	_, err = Lock(path, "pid 2 on 127.0.0.1:7778")
	if !errors.Is(err, ErrLocked) || !strings.Contains(err.Error(), "pid 1 on 127.0.0.1:7777") {
		t.Fatalf("second Lock: %v, want ErrLocked naming the first holder", err)
	}
	if err := unlock(); err != nil {
		t.Fatal(err)
	}
	unlock, err = Lock(path, "pid 3")
	if err != nil {
		t.Fatalf("Lock after unlock: %v", err)
	}
	defer func() { _ = unlock() }()
	got, err := os.ReadFile(path + ".lock")
	if err != nil || strings.TrimSpace(string(got)) != "pid 3" {
		t.Fatalf("lock file = %q, %v; want the new holder only", got, err)
	}
}

func TestLockInAMissingDirectoryFails(t *testing.T) {
	t.Parallel()
	if _, err := Lock(filepath.Join(t.TempDir(), "no", "afm.db"), "x"); err == nil || errors.Is(err, ErrLocked) {
		t.Fatalf("Lock in a missing directory: %v, want an open error", err)
	}
}
