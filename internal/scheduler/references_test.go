package scheduler

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/reference"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
)

func refGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// protoRepo is a clone with two commits of calls/reasons.md, returning it
// and the first commit.
func protoRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	refGit(t, dir, "init", "-q", "-b", "main")
	var first string
	for i, text := range []string{"v1 reasons\n", "v2 reasons\n"} {
		if err := os.MkdirAll(filepath.Join(dir, "calls"), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "calls", "reasons.md"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		refGit(t, dir, "add", ".")
		refGit(t, dir, "commit", "-q", "-m", "reasons")
		if i == 0 {
			first = refGit(t, dir, "rev-parse", "HEAD")
		}
	}
	return dir, first
}

// A builder resumed by a job made fresh, as a CI fix, requested changes, a
// rework or a refused commit make one, keeps read access to the ticket's
// reference copies its brief named.
func TestAResumedBuilderStillReadsItsReferenceCopies(t *testing.T) {
	t.Parallel()
	src, first := protoRepo(t)
	refRoot := t.TempDir()
	t.Cleanup(func() {
		_ = filepath.WalkDir(refRoot, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(p, 0o750)
			}
			return nil
		})
	})
	r := newRig(t)
	r.refs = []reference.Repo{{Repo: "acme/proto", Path: src}}
	r.refRoot = refRoot
	tk := readyTicket("DEV-1")
	tk.Description = "Take call reasons from acme/proto at " + first[:8] + ".\n\n" + criteria
	j := &job{s: r.scheduler(t, 1), t: tk, sb: sandbox.Sandbox{Key: "DEV-1", Dir: "/wt/DEV-1"}, session: "sess-DEV-1"}

	if _, err := j.resume(context.Background(), "CI failed; fix it."); err != nil {
		t.Fatalf("resume: %v", err)
	}
	dir := filepath.Join(refRoot, "acme", "proto", first)
	args := r.builder.resumes[0].Args
	if i := slices.Index(args, "--add-dir"); i < 0 || args[i+1] != dir {
		t.Errorf("resumed builder args = %q, want --add-dir %s", args, dir)
	}
}

// A ticket's criteria took call reasons from a prototypes repo at a
// commit the builder could not read. A listed
// reference repo is copied at the ticket's ref, stated in the builder's
// brief, readable by its file tools, and handed to QA the same way.
func TestABuilderReadsAListedReferenceRepoAtTheTicketsRef(t *testing.T) {
	t.Parallel()
	src, first := protoRepo(t)
	refRoot := t.TempDir()
	t.Cleanup(func() { // the copies are read-only; let the test remove them
		_ = filepath.WalkDir(refRoot, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(p, 0o750)
			}
			return nil
		})
	})
	r := newRig(t)
	tk := readyTicket("DEV-1")
	tk.Description = "Take call reasons from acme/proto at " + first[:8] + ".\n\n" + criteria
	r.tracker.add(tk)
	r.refs = []reference.Repo{{Repo: "acme/proto", Path: src}}
	r.refRoot = refRoot

	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 1 {
		t.Fatalf("%d builders started, want one", len(r.builder.starts))
	}
	req := r.builder.starts[0]
	dir := filepath.Join(refRoot, "acme", "proto", first)
	if !strings.Contains(req.Brief, dir) || !strings.Contains(req.Brief, "read-only") {
		t.Errorf("brief does not state the copy at %s:\n%s", dir, req.Brief)
	}
	if i := slices.Index(req.Args, "--add-dir"); i < 0 || req.Args[i+1] != dir {
		t.Errorf("builder args = %q, want --add-dir %s", req.Args, dir)
	}
	text, err := os.ReadFile(filepath.Join(dir, "calls", "reasons.md"))
	if err != nil || string(text) != "v1 reasons\n" {
		t.Errorf("reference file = %q, %v; want the ticket's ref", text, err)
	}
	if len(r.gate.inputs) != 1 || !slices.Equal(r.gate.inputs[0].ReadDirs, []string{dir}) ||
		!strings.Contains(r.gate.inputs[0].References, dir) {
		t.Errorf("gate inputs = %+v, want QA given the copy", r.gate.inputs)
	}
}

// commitAPI writes text to api.md in the clone at dir, commits it and
// returns the commit.
func commitAPI(t *testing.T, dir, text string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "api.md"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	refGit(t, dir, "add", ".")
	refGit(t, dir, "commit", "-q", "-m", "api")
	return refGit(t, dir, "rev-parse", "HEAD")
}

// A producer ticket merged in a repo after the consumer's run started,
// and QA judged the consumer against the repo its clone had before. A producer merged in the remote after the consumer's run
// starts is in the copy QA reads.
func TestQAReadsAProducerMergedAfterTheConsumerStarted(t *testing.T) {
	t.Parallel()
	remote, seed, merger, clone := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	refGit(t, remote, "init", "-q", "--bare", "-b", "main")
	refGit(t, seed, "init", "-q", "-b", "main")
	commitAPI(t, seed, "no endpoint\n")
	refGit(t, seed, "push", "-q", remote, "main")
	refGit(t, clone, "clone", "-q", remote, ".")
	refGit(t, merger, "clone", "-q", remote, ".")
	refRoot := t.TempDir()
	t.Cleanup(func() {
		_ = filepath.WalkDir(refRoot, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(p, 0o750)
			}
			return nil
		})
	})
	r := newRig(t)
	tk := readyTicket("DEV-2")
	tk.Description = "Call the endpoint acme/orbit adds.\n\n" + criteria
	r.tracker.add(tk)
	r.refs = []reference.Repo{{Repo: "acme/orbit", Path: clone}}
	r.refRoot = refRoot
	merged := make(chan string, 1)
	r.builder.onStart = func(string) { // the producer merges while the consumer builds
		c := commitAPI(t, merger, "the endpoint\n")
		refGit(t, merger, "push", "-q", "origin", "main")
		merged <- c
	}

	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	commit := <-merged
	if len(r.gate.inputs) != 1 || len(r.gate.inputs[0].ReadDirs) != 1 {
		t.Fatalf("gate inputs = %+v, want one review given one copy", r.gate.inputs)
	}
	text, err := os.ReadFile(filepath.Join(r.gate.inputs[0].ReadDirs[0], "api.md"))
	if err != nil || string(text) != "the endpoint\n" {
		t.Errorf("QA read %q, %v; want the producer's merged code", text, err)
	}
	if !strings.Contains(r.gate.inputs[0].References, commit) {
		t.Errorf("QA's brief = %q, want the merged commit %s", r.gate.inputs[0].References, commit)
	}
}
