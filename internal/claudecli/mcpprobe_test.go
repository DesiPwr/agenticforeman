package claudecli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeMCPGet answers `claude mcp get <server>` as the scenario in
// $FAKE_MCP says, recording its arguments and directory to
// $FAKE_RECORD/mcp.json.
func fakeMCPGet(server, scenario string) int {
	dir, _ := os.Getwd()
	if b, err := json.Marshal(fakeRecord{Args: os.Args[1:], Dir: dir, Env: os.Environ()}); err == nil {
		_ = os.WriteFile(filepath.Join(os.Getenv("FAKE_RECORD"), "mcp.json"), b, 0o600)
	}
	switch scenario {
	case "connected":
		fmt.Printf("%s:\n  Scope: User config (available in all your projects)\n  Status: ✓ Connected\n  Type: stdio\n", server)
	case "failed":
		fmt.Printf("%s:\n  Scope: User config (available in all your projects)\n  Status: ✗ Failed to connect\n  Type: stdio\n", server)
	case "missing":
		fmt.Fprintf(os.Stderr, "No MCP server found with name: %s\n", server)
		return 1
	default:
		fmt.Printf("%s:\n  Type: stdio\n", server)
	}
	return 0
}

// A probe of an MCP server runs claude mcp get in the repo, so the
// server is found as the agents find it, and succeeds only when the CLI
// says it connected.
func TestProbeMCPReadsWhetherTheServerConnected(t *testing.T) {
	for _, tt := range []struct {
		scenario string
		ok       bool
		want     string
	}{
		{"connected", true, ""},
		{"failed", false, "Failed to connect"},
		{"missing", false, "No MCP server found"},
		{"no status", false, "no status"},
	} {
		r, rec := testRunner(t, 10*time.Second)
		r.cfg.Env = append(slices.Clone(r.cfg.Env), "FAKE_MCP="+tt.scenario)
		dir := t.TempDir()
		err := r.ProbeMCP(context.Background(), dir, "staging")
		if (err == nil) != tt.ok || (err != nil && !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s: ProbeMCP = %v, want ok %v naming %q", tt.scenario, err, tt.ok, tt.want)
		}
		fr := readRecord(t, rec, "mcp")
		if !slices.Equal(fr.Args, []string{"mcp", "get", "staging"}) {
			t.Errorf("%s: args = %q, want mcp get staging", tt.scenario, fr.Args)
		}
		if got, _ := filepath.EvalSymlinks(fr.Dir); got != mustEval(t, dir) {
			t.Errorf("%s: ran in %s, want the repo %s", tt.scenario, fr.Dir, dir)
		}
	}
}

func mustEval(t *testing.T, p string) string {
	t.Helper()
	got, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return got
}
