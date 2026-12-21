package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// cleanupTail is the end of a job's log after its tests: the runner's own
// git cleanup, as a main log ends.
const cleanupTail = "##[error]Process completed with exit code 1.\nPost job cleanup.\n[command]/usr/bin/git version\ngit version 2.47.1\n" +
	"[command]/usr/bin/git config --local --name-only --get-regexp core.sshCommand\n" +
	"[command]/usr/bin/git config --local --unset-all http.https://github.com/.extraheader\n" +
	"[command]/usr/bin/git submodule foreach --recursive true\nTemporarily overriding HOME\nCleaning up orphan processes\n"

// slowLog is a Go test timing out inside the test on CI, as
// TestConsumersWithOpenPullRequestsGoBackToBuildingOnV2 did.
const slowLog = "--- FAIL: TestConsumersGoBackToBuilding (30.00s)\n    contracts_test.go:88: timed out after 30s waiting for building\n" +
	"FAIL\nFAIL\tgithub.com/o/r/internal/app\t31.2s\n" + cleanupTail

// The decision quotes the failing tests and their messages, not the log's
// last lines when those are the runner's cleanup.
func TestTheRepairDecisionQuotesTheFailLinesNotTheCleanup(t *testing.T) {
	t.Parallel()
	f := newRepairFixture(t, fixReply)
	f.prs.set(func(p *fakePRs) {
		p.logs = map[string][]github.FailedCheck{"mh8": {{Name: "test", JobID: 7,
			Log: "--- FAIL: TestInvoiceTotals (0.01s)\n    invoice_test.go:12: want 1050, got 1049.99\nFAIL\nFAIL\tgithub.com/o/r/billing\t0.2s\n" + cleanupTail}}}
	})
	f.b.repairBases(context.Background())
	d := f.repairDecision(t)
	for _, want := range []string{"--- FAIL: TestInvoiceTotals", "want 1050, got 1049.99", "FAIL\tgithub.com/o/r/billing"} {
		if !strings.Contains(d.Text, want) {
			t.Errorf("decision lacks %q:\n%s", want, d.Text)
		}
	}
	if strings.Contains(d.Text, "Cleaning up orphan processes") {
		t.Errorf("decision quotes the cleanup lines:\n%s", d.Text)
	}
}

// The diagnosis architect runs under a time cap like every other turn: the
// Claude CLI runner refuses to start without one.
func TestTheDiagnosisArchitectHasATimeCap(t *testing.T) {
	t.Parallel()
	if cfg := architectConfig(pack.Default()); cfg.TimeCap <= 0 || cfg.UsageMax <= 0 {
		t.Errorf("architect config = %+v, want a time cap and a usage threshold", cfg)
	}
	b := &backend{cfg: backendConfig{Pack: pack.Default()}}
	if _, err := b.architect(); err != nil {
		t.Errorf("the architect could not start: %v", err)
	}
}

// flakyArchitect fails its first fails starts, then answers reply.
type flakyArchitect struct {
	mu     sync.Mutex
	fails  int
	starts int
	reply  string
}

func (a *flakyArchitect) Start(context.Context, runtime.Request) (runtime.Result, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.starts++
	if a.starts <= a.fails {
		return runtime.Result{}, errors.New("claude exited 1: overloaded")
	}
	return runtime.Result{Text: a.reply}, nil
}

// lockedLog is a log any goroutine may write to.
type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p) //nolint:wrapcheck // a buffer's write
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// An architect that fails to start is retried once, its cause logged, and
// named in the decision when the retry fails too.
func TestADiagnosisThatFailsToStartIsRetriedOnce(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		fails  int
		starts int
		draft  bool
	}{
		{name: "first start fails", fails: 1, starts: 2, draft: true},
		{name: "both starts fail", fails: 5, starts: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newRepairFixture(t, fixReply)
			arch := &flakyArchitect{fails: tt.fails, reply: fixReply}
			f.b.cfg.Architect = func() (plan.Runner, error) { return arch, nil }
			var logged lockedLog
			f.b.cfg.Log = slog.New(slog.NewTextHandler(&logged, nil))
			f.b.repairBases(context.Background())
			if arch.starts != tt.starts {
				t.Errorf("architect started %d times, want %d", arch.starts, tt.starts)
			}
			d := f.repairDecision(t)
			if got := strings.HasPrefix(d.Options[0], "Create the fix ticket"); got != tt.draft {
				t.Errorf("options = %q, want a drafted fix %v", d.Options, tt.draft)
			}
			if !tt.draft && !strings.Contains(d.Text, "overloaded") {
				t.Errorf("decision = %s, want the cause of the failed start", d.Text)
			}
			if !strings.Contains(logged.String(), "overloaded") {
				t.Errorf("log lacks the cause of the failed start:\n%s", logged.String())
			}
		})
	}
}

// A failure that is only a test timing out offers a re-run of the failed
// job first, with a fix ticket drafted for the slow test; once the re-run
// is green, main counts as green and merges go on.
func TestATimeoutOnlyFailureOffersAReRun(t *testing.T) {
	t.Parallel()
	f := newRepairFixture(t, "I could not tell.")
	f.prs.set(func(p *fakePRs) {
		p.logs = map[string][]github.FailedCheck{"mh8": {{Name: "test", JobID: 7, Log: slowLog}}}
	})
	ctx := context.Background()
	f.b.repairBases(ctx)

	d := f.repairDecision(t)
	if len(d.Options) != 4 || d.Options[0] != "Re-run the failed job once (looks flaky)" || !strings.HasPrefix(d.Options[1], "Create the fix ticket") {
		t.Fatalf("options = %q, want re-run first, then the fix ticket for the slow test", d.Options)
	}
	for _, want := range []string{"TestConsumersGoBackToBuilding", "timed out", "Make TestConsumersGoBackToBuilding pass reliably on CI"} {
		if !strings.Contains(d.Text, want) {
			t.Errorf("decision lacks %q:\n%s", want, d.Text)
		}
	}
	if pd, err := f.b.Decision(ctx, d.Decision); err != nil || pd.Recommended != 1 {
		t.Errorf("decision = %+v, %v; want the re-run recommended", pd, err)
	}

	if _, err := f.b.AnswerDecision(ctx, d.Decision, api.AnswerOptions{Option: "1", By: "naresh"}); err != nil {
		t.Fatal(err)
	}
	f.b.repairBases(ctx)
	f.prs.mu.Lock()
	reruns := slices.Clone(f.prs.reruns)
	f.prs.mu.Unlock()
	if !slices.Equal(reruns, []int64{7}) {
		t.Errorf("reruns = %v, want job 7 once", reruns)
	}
	if _, err := f.tr.Get(ctx, "BILL-1"); err == nil {
		t.Error("a fix ticket was created for a re-run")
	}
	if got := f.repairLines(t); len(got) != 1 || !strings.Contains(got[0], "re-ran the failed job") {
		t.Errorf("epic page repairs = %q, want the re-run named", got)
	}
	f.assertGreenEndsIt(t, repairGate{st: f.st, runID: f.run.ID})
}

// Choosing the drafted fix for a slow test creates it as any fix is.
func TestTheSlowTestsFixCanBeCreatedInstead(t *testing.T) {
	t.Parallel()
	f := newRepairFixture(t, "I could not tell.")
	f.prs.set(func(p *fakePRs) {
		p.logs = map[string][]github.FailedCheck{"mh8": {{Name: "test", JobID: 7, Log: slowLog}}}
	})
	ctx := context.Background()
	f.b.repairBases(ctx)
	d := f.repairDecision(t)
	if _, err := f.b.AnswerDecision(ctx, d.Decision, api.AnswerOptions{Option: "2", By: "naresh"}); err != nil {
		t.Fatal(err)
	}
	fix, err := f.tr.Get(ctx, "BILL-1")
	if err != nil || !strings.Contains(fix.Title, "TestConsumersGoBackToBuilding") {
		t.Fatalf("fix ticket = %+v, %v; want one for the slow test", fix, err)
	}
}

// A failing test that passes when afm runs it locally on main's tip offers
// the re-run too; one that fails locally as well does not.
func TestAFailureThatPassesLocallyOffersAReRun(t *testing.T) {
	t.Parallel()
	for _, passes := range []bool{true, false} {
		f := newRepairFixture(t, fixReply)
		f.prs.set(func(p *fakePRs) {
			p.logs = map[string][]github.FailedCheck{"mh8": {{Name: "test", JobID: 7,
				Log: "--- FAIL: TestInvoiceTotals (0.01s)\n    want 1050, got 1049.99\nFAIL\nFAIL\tgithub.com/o/r/billing\t0.2s\n"}}}
		})
		var asked []string
		f.b.cfg.LocalTest = func(_ context.Context, _ cli.RunOptions, sha, test, pkg string) (bool, error) {
			asked = append(asked, sha+" "+test+" "+pkg)
			return passes, nil
		}
		f.b.repairBases(context.Background())
		if !slices.Equal(asked, []string{"mh8 TestInvoiceTotals github.com/o/r/billing"}) {
			t.Errorf("local runs = %q, want TestInvoiceTotals in its package on main's tip", asked)
		}
		d := f.repairDecision(t)
		if got := d.Options[0] == "Re-run the failed job once (looks flaky)"; got != passes {
			t.Errorf("passes locally %v: options = %q", passes, d.Options)
		}
		if passes && !strings.Contains(d.Text, "passes when afm runs it locally") {
			t.Errorf("decision = %s, want it to say the test passes locally", d.Text)
		}
	}
}

func TestReadFailures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		log     string
		tests   []failedTest
		timeout bool
	}{
		{name: "timeout in a test", log: slowLog, tests: []failedTest{{"TestConsumersGoBackToBuilding", "github.com/o/r/internal/app"}}, timeout: true},
		{name: "go test timeout", log: "panic: test timed out after 30s\n\trunning tests:\n\t\tTestSlow (30s)\n\ngoroutine 1 [running]:\nFAIL\tgithub.com/o/r/x\t30.1s\n",
			tests: []failedTest{{"TestSlow", "github.com/o/r/x"}}, timeout: true},
		{name: "assertion", log: "--- FAIL: TestA (0.01s)\n    a_test.go:3: want 1, got 2\nFAIL\nFAIL\tm/a\t0.1s\n", tests: []failedTest{{"TestA", "m/a"}}},
		{name: "subtest timeout", log: "--- FAIL: TestA (5.00s)\n    --- FAIL: TestA/slow (5.00s)\n        a_test.go:9: context deadline exceeded\nFAIL\tm/a\t5s\n",
			tests: []failedTest{{"TestA", "m/a"}}, timeout: true},
		{name: "timeout and assertion", log: "--- FAIL: TestA (30.00s)\n    timed out\n--- FAIL: TestB (0.00s)\n    want 1, got 2\nFAIL\tm/a\t30s\n",
			tests: []failedTest{{"TestA", "m/a"}, {"TestB", "m/a"}}},
		{name: "no test", log: "make: *** [lint] Error 1\n##[error]Process completed with exit code 2.\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := readFailures([]github.FailedCheck{{Name: "test", Log: tt.log}})
			if !slices.Equal(got.tests, tt.tests) || got.timeout != tt.timeout {
				t.Errorf("readFailures = %+v, want tests %v timeout %v", got, tt.tests, tt.timeout)
			}
		})
	}
}

// testAt runs the one-test command in a worktree of the repo at the commit,
// and says whether it passed.
func TestTestAtRunsTheTestOnTheCommit(t *testing.T) {
	t.Parallel()
	repo := gitRepo(t, "o/r", "origin")
	for _, name := range []string{"TestX", "pkg"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-qm", "c1")
	sha := revParse(t, repo, "HEAD")
	// TestX is gone at the clone's tip: the test runs on sha, not on the
	// clone's checkout.
	gitIn(t, repo, "rm", "-q", "TestX")
	gitIn(t, repo, "commit", "-qm", "c2")
	ctx := context.Background()
	tests := []struct {
		name, cmd string
		passed    bool
		err       bool
	}{
		{name: "passes", cmd: "cat {test} {package}", passed: true},
		{name: "fails", cmd: "false {test} {package}"},
		{name: "no command", err: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			passed, err := testAt(ctx, cli.RunOptions{Repo: repo, TestCommand: tt.cmd}, sha, "TestX", "./pkg")
			if passed != tt.passed || (err != nil) != tt.err {
				t.Errorf("testAt = %v, %v; want %v, error %v", passed, err, tt.passed, tt.err)
			}
		})
	}
	out, err := exec.CommandContext(ctx, "git", "-C", repo, "worktree", "list").Output()
	if err != nil || strings.Count(string(out), "\n") != 1 {
		t.Errorf("worktrees = %s, %v; want only the clone, none left behind", out, err)
	}
}

func revParse(t *testing.T, dir, ref string) string {
	t.Helper()
	out, err := exec.CommandContext(context.Background(), "git", "-C", dir, "rev-parse", ref).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}
