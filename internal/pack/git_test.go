package pack

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/naming"
)

func TestLoadReadsTheGitShapes(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pack.toml"), `[tracker]
kind = "linear"
team = "J"

[git]
branch = "{type}/{KEY}-{slug}"
pr_title = "{type}({scope}): {KEY} {summary}"
commit = "{type}({scope}): {summary} ({KEY})"
`)
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := naming.Shapes{Branch: "{type}/{KEY}-{slug}", Title: "{type}({scope}): {KEY} {summary}", Commit: "{type}({scope}): {summary} ({KEY})"}
	if p.Git != want {
		t.Errorf("git = %+v, want %+v", p.Git, want)
	}
}

func TestLoadWithoutGitKeepsAfmsShapes(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pack.toml"), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n")
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if p.Git != (naming.Shapes{}) {
		t.Errorf("git = %+v, want none", p.Git)
	}
	if got, want := p.Git.BranchName("DEV-25", "Kernel: worktree sandbox"), "afm/dev-25-kernel-worktree-sandbox"; got != want {
		t.Errorf("branch = %q, want %q", got, want)
	}
	if got, want := p.Git.PRTitle("DEV-25", "Kernel: worktree sandbox"), "Kernel: worktree sandbox (DEV-25)"; got != want {
		t.Errorf("title = %q, want %q", got, want)
	}
}

func TestLoadRefusesBadGitShapes(t *testing.T) {
	const tr = "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[git]\n"
	for name, tc := range map[string]struct{ toml, want string }{
		"unknown key":        {tr + "title = \"{KEY}\"\n", `"title"`},
		"unknown field":      {tr + "pr_title = \"{ticket}\"\n", "pr_title"},
		"branch with no key": {tr + "branch = \"{type}/{slug}\"\n", "branch"},
		"blank commit":       {tr + "commit = \"\"\n", "commit"},
		"a list":             {tr + "branch = [\"{KEY}\"]\n", "branch"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "pack.toml"), tc.toml)
			_, err := Load(dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Load = %v, want an error naming %s", err, tc.want)
			}
		})
	}
}
