package workerjoin

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// answers runs a command by its name and arguments, from a table.
func answers(t map[string]string) Run {
	return func(_ context.Context, name string, args ...string) (string, error) {
		out, ok := t[name+" "+strings.Join(args, " ")]
		if !ok {
			return "", errors.New(name + " failed")
		}
		return out, nil
	}
}

// tools is a machine whose Claude, GitHub and Docker all answer.
func tools(t *testing.T) Machine {
	t.Helper()
	return Machine{Home: t.TempDir(), Run: answers(map[string]string{
		"claude auth status":                 "Logged in",
		"claude -p /usage":                   "Current week (all models): 12% used · resets Jan 1 at 8am",
		"gh auth status":                     "github.com\n  ✓ Logged in to github.com account ann (keyring)",
		"gh api repos/acme/a":                `{"permissions":{"push":true}}`,
		"gh api repos/acme/b":                `{"permissions":{"push":false}}`,
		"docker info --format {{.MemTotal}}": "8589934592\n",
		"claude mcp list":                    "Checking MCP server health...\n\nlinear: npx linear-mcp - ✓ Connected\ngithub: gh-mcp - ✓ Connected\n",
	})}
}

func TestMachineReadsItsLogins(t *testing.T) {
	m := tools(t)
	ctx := context.Background()
	if err := m.ClaudeLogin(ctx); err != nil {
		t.Fatal(err)
	}
	if u, err := m.PlanUsage(ctx); err != nil || u != 0.12 {
		t.Fatalf("PlanUsage = %v, %v", u, err)
	}
	if l, err := m.GitHubLogin(ctx); err != nil || l != "ann" {
		t.Fatalf("GitHubLogin = %q, %v", l, err)
	}
	if ok, err := m.CanPush(ctx, "acme/a"); err != nil || !ok {
		t.Fatalf("CanPush(a) = %v, %v", ok, err)
	}
	if ok, err := m.CanPush(ctx, "acme/b"); err != nil || ok {
		t.Fatalf("CanPush(b) = %v, %v", ok, err)
	}
}

func TestMachineReadsItsResources(t *testing.T) {
	m := tools(t)
	ctx := context.Background()
	if mb, err := m.DockerMemoryMB(ctx); err != nil || mb != 8192 {
		t.Fatalf("DockerMemoryMB = %d, %v", mb, err)
	}
	if c, err := m.Connectors(ctx); err != nil || !slices.Equal(c, []string{"linear", "github"}) {
		t.Fatalf("Connectors = %v, %v", c, err)
	}
	if mb, err := m.DiskFreeMB(ctx); err != nil || mb <= 0 {
		t.Fatalf("DiskFreeMB = %d, %v", mb, err)
	}
	if m.CPUs() < 1 {
		t.Fatal("no CPUs")
	}
}

func TestMachineWithItsToolsDown(t *testing.T) {
	ctx := context.Background()
	off := Machine{Run: answers(nil)}
	if _, err := off.DockerMemoryMB(ctx); err == nil {
		t.Fatal("Docker down read as up")
	}
	if err := off.ClaudeLogin(ctx); err == nil {
		t.Fatal("no Claude login read as logged in")
	}
}
