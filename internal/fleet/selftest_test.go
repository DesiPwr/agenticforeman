package fleet

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

func bytesFree(n int64, err error) func(context.Context) (int64, error) {
	return func(context.Context) (int64, error) { return n, err }
}

// A docker command that is not there fails Docker and skips the stack;
// short disk or memory fail their checks; each says what it found.
func TestASelfTestNamesWhatFails(t *testing.T) {
	t.Parallel()
	s := SelfTester{
		Docker: filepath.Join(t.TempDir(), "no-docker"),
		Disk:   func(context.Context, string) (int64, error) { return 1e9, nil },
		Memory: bytesFree(0, errors.New("vm_stat failed")),
		Dir:    t.TempDir(),
	}
	got := map[string]workerproto.Check{}
	for _, c := range s.Run(context.Background()) {
		got[c.Name] = c
	}
	for _, name := range []string{CheckDocker, CheckStack, CheckDisk, CheckMemory} {
		if got[name].OK {
			t.Errorf("%s passed: %+v", name, got[name])
		}
	}
	if !strings.Contains(got[CheckStack].Detail, "not tried") || !strings.Contains(got[CheckDisk].Detail, "1.0 GB free") ||
		!strings.Contains(got[CheckMemory].Detail, "vm_stat") {
		t.Errorf("checks = %+v; want the stack not tried, the disk's free space and the memory's error", got)
	}
	if f := failures(s.Run(context.Background())); !strings.Contains(f, "Docker does not answer") || !strings.Contains(f, "disk is short") {
		t.Errorf("failures = %q; want Docker and disk named", f)
	}
}

// A working machine passes every check, read from the machine itself.
func TestASelfTestPassesOnAWorkingMachine(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "docker")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 27.1.1\n"), 0o755); err != nil { //nolint:gosec // G306: an executable test fake
		t.Fatal(err)
	}
	s := SelfTester{Docker: bin, Dir: dir, MinDisk: 1, MinMemory: 1}
	st := workerproto.SelfTest{Checks: s.Run(context.Background())}
	if !st.Passed() {
		t.Errorf("checks = %+v; want every one passed", st.Checks)
	}
	if failures([]workerproto.Check{{Name: "odd"}}) != "odd failed: " || failures(nil) == "" {
		t.Error("failures does not name an unknown check, or names nothing for none")
	}
}
