package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	// No token file: an API command must reach the real Connect, which says
	// to start the server.
	t.Setenv("AFM_API_TOKEN_FILE", filepath.Join(t.TempDir(), "none"))
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "version uses build info", args: []string{"version"}, wantCode: 0, wantStdout: "afm "},
		{name: "misuse exits 2", args: nil, wantCode: 2},
		{name: "plan calls the API", args: []string{"plan", "--show", "--project", "P", "--github-repo", "o/r"}, wantCode: 1, wantStderr: "afm serve"},
		{name: "pack check runs on its own", args: []string{"pack", "check", "--pack", t.TempDir()}, wantCode: 1, wantStderr: "pack.toml"},
		{name: "setup runs on its own", args: []string{"setup", "--check", "--pack", t.TempDir()}, wantCode: 1, wantStderr: "pack.toml"},
		{name: "run calls the API", args: []string{"run", "--project", "P", "--team", "T", "--github-repo", "o/r"}, wantCode: 1, wantStderr: "afm serve"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tt.args, &stdout, &stderr)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if !strings.HasPrefix(stdout.String(), tt.wantStdout) {
				t.Errorf("stdout = %q, want prefix %q", stdout.String(), tt.wantStdout)
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}
		})
	}
}
