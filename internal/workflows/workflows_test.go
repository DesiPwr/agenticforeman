package workflows

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseTrigger(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		yaml string
		onPR bool
	}{
		{"scalar schedule", "on: schedule\njobs:\n  a:\n    runs-on: x\n", false},
		{"scalar pull_request", "on: pull_request\njobs:\n  a:\n    runs-on: x\n", true},
		{"flow list", "on: [push, pull_request]\njobs:\n  a:\n    runs-on: x\n", true},
		{"flow list target", "on: [pull_request_target]\n", true},
		{"block map", "on:\n  pull_request:\n    branches: [main]\n  push:\n", true},
		{"block map dispatch only", "on:\n  workflow_dispatch:\n    inputs:\n      pull_request:\n        type: string\n", false},
		{"block list", "on:\n  - push\n  - pull_request\n", true},
		{"quoted on", "\"on\":\n  workflow_dispatch:\n", false},
		{"quoted on with pr", "'on': pull_request\n", true},
		{"yaml 1.1 true key", "true:\n  pull_request:\n", true},
		{"comment mentions pr", "on: # not pull_request\n  workflow_dispatch:\n", false},
		{"merge group", "on:\n  merge_group:\n", false},
		// A push with no branch or tag filter runs on the pull request's
		// branch too, so it reports on its head.
		{"scalar push reports on the head", "on: push\n", true},
		{"flow list push", "on: [push, workflow_dispatch]\n", true},
		{"block push, no filter", "on:\n  push:\n  workflow_dispatch:\n", true},
		{"block push, paths only", "on:\n  push:\n    paths: ['web/**']\n", true},
		{"block push, branches-ignore", "on:\n  push:\n    branches-ignore: [main]\n", true},
		{"block push, main only", "on:\n  push:\n    branches: [main]\n", false},
		{"block push, tags only", "on:\n  push:\n    tags: ['v*']\n", false},
		{"list push", "on:\n  - push\n", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := Parse("w.yml", tt.yaml).OnPR; got != tt.onPR {
				t.Errorf("OnPR = %v, want %v", got, tt.onPR)
			}
		})
	}
}

func TestParseNamesAndJobs(t *testing.T) {
	t.Parallel()
	w := Parse("e2e.yml", `name: E2E
on:
  workflow_dispatch:
jobs:
  e2e:
    runs-on: ubuntu-latest
    steps:
      - name: not a job name
        run: make e2e
  smoke:
    name: Smoke tests
    runs-on: ubuntu-latest
`)
	if w.Name != "E2E" {
		t.Errorf("Name = %q, want E2E", w.Name)
	}
	if want := []string{"e2e", "Smoke tests"}; len(w.Jobs) != 2 || w.Jobs[0] != want[0] || w.Jobs[1] != want[1] {
		t.Errorf("Jobs = %q, want %q", w.Jobs, want)
	}
	if Parse("ci.yml", "on: push\n").Name != "ci.yml" {
		t.Error("a workflow with no name is named by its file, as GitHub shows it")
	}
}

func TestSetRunsOnPR(t *testing.T) {
	t.Parallel()
	s := Set{
		Parse("ci.yml", "name: CI\non: [pull_request]\njobs:\n  test:\n    runs-on: x\n  lint:\n    runs-on: x\n"),
		Parse("e2e.yml", "name: E2E\non:\n  workflow_dispatch:\njobs:\n  e2e:\n    runs-on: x\n  test:\n    runs-on: x\n"),
	}
	tests := []struct {
		check       string
		onPR, known bool
	}{
		{"test", true, true},            // a PR workflow runs a job of that name, so it runs on PRs
		{"CI / lint", true, true},       // the form GitHub shows
		{"e2e", false, true},            // only a dispatch workflow runs it
		{"E2E / e2e", false, true},      // the same, as GitHub shows it
		{"E2E / test", false, true},     // the workflow is named: its dispatch-only job
		{"Vercel", false, false},        // no workflow: an app's check, not afm's to judge
		{"CI / e2e", false, false},      // CI has no e2e job
		{"E2E", false, true},            // the workflow by name
		{"make e2e", false, false},      // a command, not a check
		{"", false, false},              // nothing named
		{"ci.yml / test", false, false}, // a named workflow is not shown by its file
	}
	for _, tt := range tests {
		onPR, known := s.RunsOnPR(tt.check)
		if onPR != tt.onPR || known != tt.known {
			t.Errorf("RunsOnPR(%q) = %v, %v; want %v, %v", tt.check, onPR, known, tt.onPR, tt.known)
		}
	}
}

func TestReadAndNotOnPR(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	wf := filepath.Join(dir, ".github", "workflows")
	if err := os.MkdirAll(wf, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"ci.yml":    "name: CI\non: pull_request\njobs:\n  test:\n    runs-on: x\n",
		"e2e.yaml":  "name: E2E\non:\n  workflow_dispatch:\njobs:\n  e2e:\n    runs-on: x\n",
		"notes.txt": "on: push\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(wf, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(s) != 2 {
		t.Fatalf("read %d workflows, want 2 (only .yml and .yaml)", len(s))
	}
	if got := s.NotOnPR(); len(got) != 2 || got[0] != "E2E" || got[1] != "e2e" {
		t.Errorf("NotOnPR = %q, want [E2E e2e]", got)
	}
	none, err := Read(t.TempDir())
	if err != nil || len(none) != 0 {
		t.Errorf("a repo with no workflows reads as none, got %v, %v", none, err)
	}
}
