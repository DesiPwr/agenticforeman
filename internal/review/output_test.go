package review

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
)

// A gate check that writes a log in the worktree leaves a record of it, so
// afm keeps the log out of the builder's next commit.
func TestGateRecordsTheFilesItsChecksWrote(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	var wrote []checkoutput.Wrote
	g, err := New(agents, Config{
		Checks:    []Check{{Name: "test", Command: "mkdir -p tests/.logs && echo log > tests/.logs/api.log"}},
		MaxRounds: 1, CheckTimeout: 10 * time.Second,
		Record: func(_ context.Context, key, kind, body string) {
			if kind != checkoutput.EventWrote {
				return
			}
			var w checkoutput.Wrote
			if err := json.Unmarshal([]byte(body), &w); err != nil || key != "DEV-26" {
				t.Errorf("record %s for %s: %v", body, key, err)
			}
			wrote = append(wrote, w)
		}})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := g.Run(context.Background(), in(t)); err != nil || !out.Passed {
		t.Fatalf("Run = %+v, %v", out, err)
	}
	if len(wrote) != 1 || wrote[0].Check != "test" || len(wrote[0].Files) != 1 || wrote[0].Files[0].Path != "tests/.logs/api.log" {
		t.Errorf("recorded = %+v, want the test check's log", wrote)
	}
}

// A gate check marks itself running with the gate's check timeout, so a
// mark a conductor that died mid-gate left behind holds a builder's
// commands for that timeout plus a minute, not two hours.
func TestGateMarksItsCheckWithItsTimeout(t *testing.T) {
	copied := filepath.Join(t.TempDir(), "mark.json")
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	g, err := New(agents, Config{
		Checks:    []Check{{Name: "test", Command: `cat "$(git rev-parse --absolute-git-dir)"/afm-checks/*.json > ` + copied}},
		MaxRounds: 1, CheckTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := g.Run(context.Background(), in(t)); err != nil || !out.Passed {
		t.Fatalf("Run = %+v, %v", out, err)
	}
	body, err := os.ReadFile(copied) //nolint:gosec // G304: the test's own file.
	if err != nil {
		t.Fatal(err)
	}
	var m checkoutput.Running
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("mark %q: %v", body, err)
	}
	limit := m.Started.Add(10*time.Second + checkoutput.HoldGrace)
	if m.Check != "test" || m.Timeout != 10*time.Second || m.Overdue(limit.Add(-time.Second)) || !m.Overdue(limit.Add(time.Second)) {
		t.Errorf("mark = %+v, want the test check holding until its 10s timeout plus a minute", m)
	}
}

func TestOutputFindings(t *testing.T) {
	tests := []struct {
		name     string
		paths    []string
		criteria string
		want     []string
	}{
		{name: "code only", paths: []string{"main.go", "internal/log/log.go", "docs/logging.md"}, criteria: "* it works"},
		{name: "logs", paths: []string{"tests/.logs/api.log", "server.log"}, criteria: "* it works",
			want: []string{"tests/.logs/api.log", "server.log"}},
		{name: "coverage", paths: []string{"coverage.out", "cover.out", "web/coverage/lcov.info", "lcov.info", ".coverage", "htmlcov/index.html", "c.coverprofile"},
			criteria: "* it works",
			want:     []string{"coverage.out", "cover.out", "web/coverage/lcov.info", "lcov.info", ".coverage", "htmlcov/index.html", "c.coverprofile"}},
		{name: "build output", paths: []string{"svc/__pycache__/a.cpython-312.pyc", "pkg.test", ".pytest_cache/v/x", "web/.nyc_output/a.json"},
			criteria: "* it works",
			want:     []string{"svc/__pycache__/a.cpython-312.pyc", "pkg.test", ".pytest_cache/v/x", "web/.nyc_output/a.json"}},
		{name: "the criteria ask for a log", paths: []string{"testdata/run.log"}, criteria: "* the parser reads a sample log file"},
		{name: "the criteria ask for coverage", paths: []string{"coverage.out"}, criteria: "* commit the coverage baseline"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := outputFindings(tt.paths, tt.criteria)
			if len(got) != len(tt.want) {
				t.Fatalf("findings = %+v, want files %q", got, tt.want)
			}
			for i, f := range got {
				if f.File != tt.want[i] || f.Severity != MustFix || !strings.Contains(f.Summary, "output") {
					t.Errorf("finding %d = %+v, want a must-fix on %s", i, f, tt.want[i])
				}
			}
		})
	}
}

// A branch carrying a log is held by the gate even though the reviewer
// found nothing, and the reviewer is told such files are must-fix.
func TestGateFlagsCommittedToolOutput(t *testing.T) {
	i := in(t)
	i.Base = "main"
	gitIn(t, i.Dir, "checkout", "-q", "-b", "ticket")
	if err := os.MkdirAll(filepath.Join(i.Dir, "tests/.logs"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(i.Dir, "tests/.logs/api.log"), []byte("log\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, i.Dir, "add", ".")
	gitIn(t, i.Dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "logs")
	agents := &fakeAgents{t: t, reviews: []string{clean, clean, clean}}
	out, err := gate(t, agents, passing()).Run(context.Background(), i)
	if err != nil {
		t.Fatal(err)
	}
	open := openFindings(out.Findings)
	if out.Passed || len(open) != 1 || open[0].File != "tests/.logs/api.log" {
		t.Errorf("outcome = %+v, want one must-fix on the log", out)
	}
	if !strings.Contains(reviewerBrief, "coverage") || !strings.Contains(reviewerBrief, "logs") {
		t.Error("the reviewer's brief does not say tool output is must-fix")
	}
}
