package setup

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestShellRunsInItsDirWithItsEnvironment(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "here"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	sh := Shell{Dir: dir, Env: []string{"AFM_SETUP_TEST=yes"}}
	tests := []struct {
		command string
		ok      bool
	}{
		{"true", true},
		{"false", false},
		{"test -f here", true},
		{`test "$AFM_SETUP_TEST" = yes`, true},
		{"echo noisy; echo noisier >&2", true},
		{"read line", false}, // no terminal to read from: nothing is asked of the person
	}
	for _, tt := range tests {
		if err := sh.Run(t.Context(), tt.command); (err == nil) != tt.ok {
			t.Errorf("Run(%q) = %v, want ok %v", tt.command, err, tt.ok)
		}
	}
}

func TestShellStopsACommandThatHangs(t *testing.T) {
	sh := Shell{Timeout: 100 * time.Millisecond}
	start := time.Now()
	if err := sh.Run(t.Context(), "sleep 5"); err == nil {
		t.Fatal("Run(sleep 5) = nil, want a time-out")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("Run took %v, want it stopped near its timeout", d)
	}
}
