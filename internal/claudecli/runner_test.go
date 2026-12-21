package claudecli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(fakeMode); mode != "" {
		os.Exit(fakeClaude(mode))
	}
	os.Exit(m.Run())
}

// testRunner returns a runner whose CLI is the fake, plus the directory the
// fake records into. LINEAR_API_KEY is in its environment so tests can check
// that afm's own keys are withheld from agents.
func testRunner(t *testing.T, timeCap time.Duration) (*Runner, string) {
	t.Helper()
	rec := t.TempDir()
	r, err := New(Config{
		Bin:       os.Args[0],
		Model:     "claude-test",
		ExtraArgs: []string{"--permission-mode", "acceptEdits"},
		TimeCap:   timeCap,
		UsageMax:  0.8,
		Env: []string{
			fakeMode + "=run", "FAKE_RECORD=" + rec, "HOME=" + os.Getenv("HOME"),
			"LINEAR_API_KEY=lin_secret", "GH_TOKEN=gh_secret", "GITHUB_TOKEN=gh_secret2",
			// Under -race the fake otherwise sleeps a second as it exits,
			// which a test's short time cap would count.
			"GORACE=atexit_sleep_ms=0",
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return r, rec
}

func readRecord(t *testing.T, rec, tag string) fakeRecord {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(rec, tag+".json"))
	if err != nil {
		t.Fatalf("the fake CLI left no record for %s: %v", tag, err)
	}
	var fr fakeRecord
	if err := json.Unmarshal(b, &fr); err != nil {
		t.Fatalf("decode record: %v", err)
	}
	return fr
}

func TestStart(t *testing.T) {
	r, rec := testRunner(t, 10*time.Second)
	dir := t.TempDir()

	res, err := r.Start(context.Background(), Request{Dir: dir, Brief: "You are a builder.", Prompt: "ok start"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	want := Result{
		SessionID: "sess-new",
		Text:      "Done.\n\n```afm-report\n{\"status\":\"done\",\"summary\":\"built it\"}\n```",
		Report:    &Report{Status: "done", Summary: "built it"},
		Usage:     0.37,
		Tokens:    runtime.Tokens{Input: 3, CacheWrite: 200, CacheRead: 4000, Output: 50, CostUSD: 0.0125},
	}
	if res.SessionID != want.SessionID || res.Text != want.Text || res.Usage != want.Usage || res.Tokens != want.Tokens {
		t.Errorf("Start = %+v, want %+v", res, want)
	}
	if res.Report == nil || *res.Report != *want.Report {
		t.Errorf("Report = %+v, want %+v", res.Report, want.Report)
	}

	fr := readRecord(t, rec, "start")
	wantArgs := []string{
		"-p", "--output-format", "stream-json", "--verbose",
		"--model", "claude-test", "--append-system-prompt", "You are a builder.",
		"--permission-mode", "acceptEdits",
	}
	if !slices.Equal(fr.Args, wantArgs) {
		t.Errorf("args = %q\nwant %q", fr.Args, wantArgs)
	}
	if fr.Stdin != "ok start" {
		t.Errorf("stdin = %q, want the prompt", fr.Stdin)
	}
	assertSameDir(t, fr.Dir, dir)
}

func TestResume(t *testing.T) {
	r, rec := testRunner(t, 10*time.Second)
	dir := t.TempDir()

	res, err := r.Resume(context.Background(), Request{Dir: dir, SessionID: "sess-42", Prompt: "ok resume"})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if res.SessionID != "sess-42" {
		t.Errorf("SessionID = %q, want sess-42", res.SessionID)
	}
	fr := readRecord(t, rec, "resume")
	if i := slices.Index(fr.Args, "--resume"); i < 0 || i+1 >= len(fr.Args) || fr.Args[i+1] != "sess-42" {
		t.Errorf("args = %q, want --resume sess-42", fr.Args)
	}
	if slices.Contains(fr.Args, "--append-system-prompt") {
		t.Errorf("args = %q, want no brief when none is given", fr.Args)
	}
	assertSameDir(t, fr.Dir, dir)
}

func TestRequestArgsFollowConfigArgs(t *testing.T) {
	r, rec := testRunner(t, 10*time.Second)
	req := Request{Dir: t.TempDir(), Prompt: "ok args", Args: []string{"--allowedTools", "Read,Grep"}}
	if _, err := r.Start(context.Background(), req); err != nil {
		t.Fatalf("Start: %v", err)
	}
	fr := readRecord(t, rec, "args")
	tail := fr.Args[len(fr.Args)-4:]
	want := []string{"--permission-mode", "acceptEdits", "--allowedTools", "Read,Grep"}
	if !slices.Equal(tail, want) {
		t.Errorf("args end %q, want %q", tail, want)
	}
}

func TestPackRulesFollowTheBriefAndPluginsLoadEveryTurn(t *testing.T) {
	r, rec := testRunner(t, 10*time.Second)
	r.cfg.Rules = "Test first.\n\nShort commits."
	r.cfg.PluginDirs = []string{"/pack/plugins/a", "/pack/plugins/b"}
	if _, err := r.Start(context.Background(), Request{Dir: t.TempDir(), Brief: "You are QA.", Prompt: "ok packstart"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := r.Resume(context.Background(), Request{Dir: t.TempDir(), SessionID: "s", Prompt: "ok packresume"}); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	plugins := []string{"--plugin-dir", "/pack/plugins/a", "--plugin-dir", "/pack/plugins/b"}
	start := readRecord(t, rec, "packstart").Args
	i := slices.Index(start, "--append-system-prompt")
	if i < 0 || start[i+1] != "You are QA.\n\nTest first.\n\nShort commits." {
		t.Errorf("start args = %q, want the role brief then the pack's rules", start)
	}
	if !containsRun(start, plugins) {
		t.Errorf("start args = %q, want %q", start, plugins)
	}
	resume := readRecord(t, rec, "packresume").Args
	if slices.Contains(resume, "--append-system-prompt") {
		t.Errorf("resume args = %q, want no brief and so no rules", resume)
	}
	if !containsRun(resume, plugins) {
		t.Errorf("resume args = %q, want %q", resume, plugins)
	}
}

func containsRun(s, run []string) bool {
	for i := range s {
		if i+len(run) <= len(s) && slices.Equal(s[i:i+len(run)], run) {
			return true
		}
	}
	return false
}

func TestResumeNeedsSessionID(t *testing.T) {
	r, _ := testRunner(t, 10*time.Second)
	if _, err := r.Resume(context.Background(), Request{Dir: t.TempDir(), Prompt: "ok x"}); err == nil {
		t.Error("Resume without a session id succeeded, want an error")
	}
}

func TestTimeCapKillsTheProcessGroup(t *testing.T) {
	r, rec := testRunner(t, 500*time.Millisecond)

	began := time.Now()
	res, err := r.Start(context.Background(), Request{Dir: t.TempDir(), Prompt: "hang cap"})
	if !errors.Is(err, ErrTimeCap) {
		t.Fatalf("err = %v, want ErrTimeCap", err)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("Start took %v after a 500ms cap", took)
	}
	if res.SessionID != "sess-new" {
		t.Errorf("SessionID = %q, want it kept so the agent can be resumed", res.SessionID)
	}

	// The fake started a child of its own; the cap must kill it too.
	b, err := os.ReadFile(filepath.Join(rec, "cap.child"))
	if err != nil {
		t.Fatalf("fake recorded no child: %v", err)
	}
	pid, _ := strconv.Atoi(string(b))
	if !eventually(func() bool { return syscall.Kill(pid, 0) != nil }) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Errorf("child process %d outlived the time cap", pid)
	}
}

func TestAuthFailureStopsTheWholeRun(t *testing.T) {
	r, rec := testRunner(t, 30*time.Second)
	ctx := context.Background()

	// An agent already working when another hits an auth failure.
	busy := make(chan error, 1)
	go func() {
		_, err := r.Start(ctx, Request{Dir: t.TempDir(), Prompt: "hang busy"})
		busy <- err
	}()
	if !eventually(func() bool { _, err := os.Stat(filepath.Join(rec, "busy.child")); return err == nil }) {
		t.Fatal("busy agent never started")
	}

	if _, err := r.Start(ctx, Request{Dir: t.TempDir(), Prompt: "auth login"}); !errors.Is(err, ErrAuth) {
		t.Fatalf("err = %v, want ErrAuth", err)
	}
	select {
	case err := <-busy:
		if !errors.Is(err, ErrAuth) {
			t.Errorf("busy agent err = %v, want ErrAuth", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("busy agent was not stopped by the auth failure")
	}

	// Nothing else starts or resumes, and the CLI is not even launched.
	if _, err := r.Start(ctx, Request{Dir: t.TempDir(), Prompt: "ok after"}); !errors.Is(err, ErrAuth) {
		t.Errorf("Start after auth failure: err = %v, want ErrAuth", err)
	}
	if _, err := r.Resume(ctx, Request{Dir: t.TempDir(), SessionID: "s", Prompt: "ok after2"}); !errors.Is(err, ErrAuth) {
		t.Errorf("Resume after auth failure: err = %v, want ErrAuth", err)
	}
	for _, tag := range []string{"after", "after2"} {
		if _, err := os.Stat(filepath.Join(rec, tag+".json")); err == nil {
			t.Errorf("the CLI was launched for %s after the auth failure", tag)
		}
	}
}

func TestUsageOverThresholdStartsNothingNew(t *testing.T) {
	r, rec := testRunner(t, 10*time.Second)
	ctx := context.Background()

	res, err := r.Start(ctx, Request{Dir: t.TempDir(), Prompt: "usage90 high"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if res.Usage != 0.9 {
		t.Errorf("Usage = %v, want 0.9 (the highest window)", res.Usage)
	}

	if _, err := r.Start(ctx, Request{Dir: t.TempDir(), Prompt: "ok next"}); !errors.Is(err, ErrUsageCap) {
		t.Errorf("Start over the threshold: err = %v, want ErrUsageCap", err)
	}
	if _, err := os.Stat(filepath.Join(rec, "next.json")); err == nil {
		t.Error("the CLI was launched over the usage threshold")
	}

	// Work already under way may still finish its turns.
	if _, err := r.Resume(ctx, Request{Dir: t.TempDir(), SessionID: "s", Prompt: "ok cont"}); err != nil {
		t.Errorf("Resume over the threshold: %v, want it allowed", err)
	}
}

func TestPlanUsageIsWhatTheLastTurnsReported(t *testing.T) {
	r, _ := testRunner(t, 10*time.Second)
	ctx := context.Background()
	if cur, week := r.PlanUsage(); cur != 0 || week != 0 {
		t.Errorf("PlanUsage before any turn = %v, %v; want 0, 0 (nothing reported yet)", cur, week)
	}
	if _, err := r.Start(ctx, Request{Dir: t.TempDir(), Prompt: "ok first"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if cur, week := r.PlanUsage(); cur != 0.37 || week != 0.37 {
		t.Errorf("PlanUsage = %v, %v; want 0.37, 0.37 (seven-day is the highest window)", cur, week)
	}
	if _, err := r.Start(ctx, Request{Dir: t.TempDir(), Prompt: "fivehour busy"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if cur, week := r.PlanUsage(); cur != 0.6 || week != 0.2 {
		t.Errorf("PlanUsage = %v, %v; want 0.6 (five-hour), 0.2 (seven-day)", cur, week)
	}
	// The live CLI on some plans reports only a seven-day window.
	r, _ = testRunner(t, 10*time.Second)
	if _, err := r.Start(ctx, Request{Dir: t.TempDir(), Prompt: "sevenonly hi"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if cur, week := r.PlanUsage(); cur != 0.69 || week != 0.69 {
		t.Errorf("PlanUsage with only a seven-day window = %v, %v; want 0.69, 0.69", cur, week)
	}
	if _, err := r.Start(ctx, Request{Dir: t.TempDir(), Prompt: "usage90past old"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if cur, week := r.PlanUsage(); cur != 0 || week != 0 {
		t.Errorf("PlanUsage after the windows reset = %v, %v; want 0, 0", cur, week)
	}
}

func TestUsageInAResetWindowDoesNotBlock(t *testing.T) {
	r, _ := testRunner(t, 10*time.Second)
	ctx := context.Background()
	if _, err := r.Start(ctx, Request{Dir: t.TempDir(), Prompt: "usage90past old"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := r.Start(ctx, Request{Dir: t.TempDir(), Prompt: "ok next"}); err != nil {
		t.Errorf("Start after the window reset: %v, want it allowed", err)
	}
}

func TestUsageRejected(t *testing.T) {
	r, _ := testRunner(t, 10*time.Second)
	ctx := context.Background()
	if _, err := r.Start(ctx, Request{Dir: t.TempDir(), Prompt: "rejected limit"}); !errors.Is(err, ErrUsageCap) {
		t.Fatalf("err = %v, want ErrUsageCap", err)
	}
	if _, err := r.Start(ctx, Request{Dir: t.TempDir(), Prompt: "ok next"}); !errors.Is(err, ErrUsageCap) {
		t.Errorf("Start after a rejection: err = %v, want ErrUsageCap", err)
	}
}

func TestAgentFailures(t *testing.T) {
	tests := []struct {
		prompt  string
		wantErr string
	}{
		{prompt: "errorresult e", wantErr: "something failed"},
		{prompt: "crash c", wantErr: "boom: the CLI fell over"},
	}
	for _, tt := range tests {
		t.Run(tt.prompt, func(t *testing.T) {
			r, _ := testRunner(t, 10*time.Second)
			_, err := r.Start(context.Background(), Request{Dir: t.TempDir(), Prompt: tt.prompt})
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want it to contain %q", err, tt.wantErr)
			}
			if errors.Is(err, ErrAuth) || errors.Is(err, ErrUsageCap) || errors.Is(err, ErrTimeCap) {
				t.Errorf("err = %v, want an ordinary failure", err)
			}
		})
	}
}

// A turn that failed was still paid for, so its use comes back with the error.
func TestFailedTurnKeepsItsTokens(t *testing.T) {
	r, _ := testRunner(t, 10*time.Second)
	res, err := r.Start(context.Background(), Request{Dir: t.TempDir(), Prompt: "errorresult e"})
	if err == nil {
		t.Fatal("Start: no error")
	}
	if want := (runtime.Tokens{Input: 3, CacheWrite: 200, CacheRead: 4000, Output: 50, CostUSD: 0.0125}); res.Tokens != want {
		t.Errorf("Tokens = %+v, want %+v", res.Tokens, want)
	}
}

func TestNoReport(t *testing.T) {
	r, _ := testRunner(t, 10*time.Second)
	res, err := r.Start(context.Background(), Request{Dir: t.TempDir(), Prompt: "noreport n"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if res.Report != nil {
		t.Errorf("Report = %+v, want nil when the agent did not report", res.Report)
	}
}

func TestCallerCancel(t *testing.T) {
	r, _ := testRunner(t, 30*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	_, err := r.Start(ctx, Request{Dir: t.TempDir(), Prompt: "hang cancel"})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if errors.Is(err, ErrTimeCap) {
		t.Errorf("err = %v, a caller's cancel is not the time cap", err)
	}
}

func TestMissingBinary(t *testing.T) {
	r, err := New(Config{Bin: filepath.Join(t.TempDir(), "no-claude"), TimeCap: time.Second, UsageMax: 0.8})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := r.Start(context.Background(), Request{Dir: t.TempDir(), Prompt: "x"}); err == nil {
		t.Error("Start with a missing binary succeeded, want an error")
	}
}

func TestNewValidates(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
	}{
		{name: "no time cap", cfg: Config{UsageMax: 0.8}},
		{name: "no usage threshold", cfg: Config{TimeCap: time.Second}},
		{name: "threshold over 1", cfg: Config{TimeCap: time.Second, UsageMax: 80}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := New(tt.cfg); err == nil {
				t.Error("New succeeded, want an error")
			}
		})
	}
	r, err := New(Config{TimeCap: time.Second, UsageMax: 0.8})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if r.cfg.Bin != "claude" {
		t.Errorf("default Bin = %q, want claude", r.cfg.Bin)
	}
}

func TestAfmKeysAreWithheld(t *testing.T) {
	r, rec := testRunner(t, 10*time.Second)
	if _, err := r.Start(context.Background(), Request{Dir: t.TempDir(), Prompt: "ok env"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	fr := readRecord(t, rec, "env")
	for _, kv := range fr.Env {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains([]string{"LINEAR_API_KEY", "GH_TOKEN", "GITHUB_TOKEN"}, name) {
			t.Errorf("agent environment has %s", name)
		}
	}
	if !slices.Contains(fr.Env, "HOME="+os.Getenv("HOME")) {
		t.Error("agent environment lost HOME, which the CLI needs to find its own login")
	}
}

func TestRequestEnvReachesTheAgent(t *testing.T) {
	r, rec := testRunner(t, 10*time.Second)
	req := Request{Dir: t.TempDir(), Prompt: "ok env", Env: []string{"COMPOSE_PROJECT_NAME=afm1-dev-76", "GH_TOKEN=leak"}}
	if _, err := r.Start(context.Background(), req); err != nil {
		t.Fatalf("Start: %v", err)
	}
	fr := readRecord(t, rec, "env")
	if !slices.Contains(fr.Env, "COMPOSE_PROJECT_NAME=afm1-dev-76") {
		t.Error("agent environment lacks the request's COMPOSE_PROJECT_NAME")
	}
	if slices.Contains(fr.Env, "GH_TOKEN=leak") {
		t.Error("a request's env got an afm key past the filter")
	}
}

func assertSameDir(t *testing.T, got, want string) {
	t.Helper()
	g, _ := filepath.EvalSymlinks(got)
	w, _ := filepath.EvalSymlinks(want)
	if g != w {
		t.Errorf("ran in %q, want %q", got, want)
	}
}

// eventually polls cond for up to two minutes, far above any real wait even
// under the race detector on a loaded runner.
func eventually(cond func() bool) bool {
	deadline := time.Now().Add(2 * time.Minute)
	for !cond() {
		if time.Now().After(deadline) {
			return false
		}
		// Polls state: the sleep sets how often cond is read, never what
		// the test sees, so it cannot race.
		time.Sleep(50 * time.Millisecond)
	}
	return true
}

func TestLiveListsRunningTurnsWithTheirProcessGroups(t *testing.T) {
	r, _ := testRunner(t, 30*time.Second)
	if got := r.Live(); len(got) != 0 {
		t.Fatalf("Live before any turn = %+v", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := runtime.Agent{Role: "reviewer", Ticket: "DEV-1"}
	done := make(chan struct{})
	go func() {
		// The driver strips a reviewer's Agent, so it has no hub, and keeps
		// who it is in Owner.
		_, _ = r.Start(ctx, Request{Dir: t.TempDir(), Prompt: "hang live", Owner: a})
		close(done)
	}()
	var live []LiveTurn
	if !eventually(func() bool { live = r.Live(); return len(live) == 1 }) {
		t.Fatalf("Live during a turn = %+v, want one", live)
	}
	if live[0].Agent != a || live[0].PGID <= 0 {
		t.Errorf("Live = %+v, want %+v with its process group", live[0], a)
	}
	// The process leads its own group, so the group's ID is its PID.
	if pgid, err := syscall.Getpgid(live[0].PGID); err != nil || pgid != live[0].PGID {
		t.Errorf("group %d: getpgid %d, %v", live[0].PGID, pgid, err)
	}
	cancel()
	<-done
	if got := r.Live(); len(got) != 0 {
		t.Errorf("Live after the turn = %+v, want none", got)
	}
}

func TestStartReportsTheTurnsProcess(t *testing.T) {
	r, _ := testRunner(t, 30*time.Second)
	var pid atomic.Int64
	_, err := r.Start(context.Background(), Request{Dir: t.TempDir(), Prompt: "ok",
		OnStart: func(p int) { pid.Store(int64(p)) }})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if pid.Load() <= 0 {
		t.Errorf("OnStart got pid %d, want the turn's process", pid.Load())
	}
}
