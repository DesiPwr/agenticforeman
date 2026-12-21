package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
)

// fakeMCPClaude is a claude whose mcp get connects only when run in the
// folder $FAKE_TRUSTED, and elsewhere says, as Claude Code does, that it
// did not check a server in a folder it does not trust.
const fakeMCPClaude = `#!/bin/sh
if [ "$(pwd -P)" = "$FAKE_TRUSTED" ]; then status="✓ Connected"; else status="not checked (folder not trusted)"; fi
printf '%s:\n  Scope: Local config\n  Status: %s\n  Type: stdio\n' "$3" "$status"
`

// trustingClaude writes the fake claude and an operator's Claude config
// trusting trusted and naming untrusted as not trusted, and returns the
// MCP probe that runs it and the config's folder.
func trustingClaude(t *testing.T, trusted, untrusted string) (func(context.Context, string, string) error, string) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte(fakeMCPClaude), 0o700); err != nil { //nolint:gosec // G306: a test's own script, run by it
		t.Fatal(err)
	}
	config := t.TempDir()
	b, err := json.Marshal(map[string]any{"projects": map[string]any{
		trusted:   map[string]bool{"hasTrustDialogAccepted": true},
		untrusted: map[string]bool{"hasTrustDialogAccepted": false},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, mcpConfigFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
	probe := func(ctx context.Context, dir, server string) error {
		r, err := claudecli.New(claudecli.Config{Bin: bin, TimeCap: probeLimit, UsageMax: 1,
			Env: append(os.Environ(), "FAKE_TRUSTED="+mustEvalDir(t, trusted))})
		if err != nil {
			return err
		}
		return r.ProbeMCP(ctx, dir, server)
	}
	return probe, config
}

func mustEvalDir(t *testing.T, dir string) string {
	t.Helper()
	got, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// The probe's folder is the first candidate Claude trusts, a folder inside
// a trusted one counting; else a trusted folder still on disk; else the
// first candidate, as before.
func TestTrustedProbeDir(t *testing.T) {
	t.Parallel()
	repo, home, trusted := t.TempDir(), t.TempDir(), t.TempDir()
	gone := filepath.Join(t.TempDir(), "gone")
	for _, tt := range []struct {
		name    string
		trusted []string
		want    string
	}{
		{"the repo trusted", []string{trusted, repo}, repo},
		{"the repo inside a trusted folder", []string{filepath.Dir(repo)}, repo},
		{"only home trusted", []string{home}, home},
		{"another folder trusted", []string{gone, trusted}, trusted},
		{"nothing trusted", nil, repo},
		{"only a folder since deleted", []string{gone}, repo},
	} {
		if got := trustedProbeDir([]string{repo, home}, tt.trusted); got != tt.want {
			t.Errorf("%s: probe dir = %s, want %s", tt.name, got, tt.want)
		}
	}
	if got := trustedFolders(t.TempDir()); got != nil {
		t.Errorf("trusted folders with no config = %v, want none", got)
	}
}

// The MCP connection is probed from a folder Claude trusts: claude mcp get
// checks no server in a folder it does not trust, so a probe from the
// kept project's untrusted clone showed a connected server as down.
// A kept clone Claude trusts is still the one probed from.
func TestTheMCPProbeRunsFromAFolderClaudeTrusts(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name        string
		keptTrusted bool
	}{
		{"the kept clone is not trusted", false},
		{"the kept clone is trusted", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newBackendFixture(t)
			clone, other := t.TempDir(), t.TempDir()
			trusted, untrusted := other, clone
			if tt.keptTrusted {
				trusted, untrusted = clone, other
			}
			keepRaw(t, f.st, api.RunOptions{GitHubRepo: "o/r", Repo: clone, Base: "main", Checks: []string{"make test"}})
			f.b.cfg.Pack.Build.BuilderTools = []string{"mcp__staging__query"}
			probes := (&fakeProbes{}).probes()
			probes.MCP, probes.ClaudeDir = trustingClaude(t, trusted, untrusted)
			f.b.cfg.Probes = probes
			got, err := f.b.Connections(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(got, func(c api.Connection) bool { return c.Name == "mcp:staging" })
			if i < 0 || got[i].State != api.ConnUp {
				t.Fatalf("connections = %+v; want mcp:staging up, probed from the folder Claude trusts", got)
			}
		})
	}
}
