package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Every run flag names the field it sets, so a flag given on top of a
// project is sent even at its zero value.
func TestEveryRunFlagNamesItsField(t *testing.T) {
	var usage bytes.Buffer
	if _, _, err := runFlags("afm start", []string{"-h"}, &usage, true); err == nil {
		t.Fatal("-h parsed")
	}
	n := 0
	for line := range strings.Lines(usage.String()) {
		name, ok := strings.CutPrefix(strings.TrimSpace(line), "-")
		if !ok {
			continue
		}
		name, _, _ = strings.Cut(name, " ")
		n++
		if _, ok := reflect.TypeFor[RunOptions]().FieldByName(runFlagField(name)); !ok {
			t.Errorf("--%s names %q, which is not a RunOptions field", name, runFlagField(name))
		}
	}
	if n < 30 {
		t.Fatalf("read %d flags from the usage, want them all:\n%s", n, usage.String())
	}
}

func appWith() (App, *bytes.Buffer, *bytes.Buffer) {
	var stdout, stderr bytes.Buffer
	return App{Version: "v0", Stdout: &stdout, Stderr: &stderr}, &stdout, &stderr
}

// runWith runs `afm run` with args against a server whose run ends as
// ended, and returns the options the server was sent.
func runWith(t *testing.T, args ...string) RunOptions {
	t.Helper()
	b := &apiBackend{ended: "finished"}
	a, _, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), append([]string{"run"}, args...)); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	return b.start
}

func TestRunCommand(t *testing.T) {
	got := runWith(t, "--project", "AgenticForeman 0.1", "--team", "DEV", "--github-repo", "o/r", "--builders", "3",
		"--check", "make lint", "--check", "make test", "--time-cap", "45m", "--lease-idle", "0",
		"--qa", "1", "--reviewers", "1", "--max-agents", "8")
	if got.LeaseIdle != 0 {
		t.Errorf("lease idle = %v, want 0 (no idle expiry)", got.LeaseIdle)
	}
	if got.QA != 1 || got.Reviewers != 1 || got.MaxAgents != 8 {
		t.Errorf("pools: QA %d, reviewers %d, max agents %d", got.QA, got.Reviewers, got.MaxAgents)
	}
	if got.Project != "AgenticForeman 0.1" || got.Team != "DEV" || got.GitHubRepo != "o/r" || got.Builders != 3 {
		t.Errorf("options = %+v", got)
	}
	if !slices.Equal(got.Checks, []string{"make lint", "make test"}) || got.TimeCap != 45*time.Minute {
		t.Errorf("checks %q, time cap %v", got.Checks, got.TimeCap)
	}
}

func TestRunCommandTestCommand(t *testing.T) {
	got := runWith(t, "--project", "P", "--team", "T", "--github-repo", "o/r", "--test-command", "go test -count=1 -run {test} {package}")
	if got.TestCommand != "go test -count=1 -run {test} {package}" {
		t.Errorf("test command = %q", got.TestCommand)
	}
	if got := runWith(t, "--project", "P", "--team", "T", "--github-repo", "o/r", "--test-command", ""); got.TestCommand != "" {
		t.Errorf("test command = %q, want none", got.TestCommand)
	}
}

func TestRunCommandStack(t *testing.T) {
	got := runWith(t, "--project", "P", "--team", "T", "--github-repo", "o/r",
		"--compose", "compose.yaml", "--compose", "compose.test.yaml", "--setup-service", "app", "--setup", "make migrate")
	if !slices.Equal(got.Compose, []string{"compose.yaml", "compose.test.yaml"}) || got.SetupService != "app" || got.Setup != "make migrate" {
		t.Errorf("stack options = %q, %q, %q", got.Compose, got.SetupService, got.Setup)
	}
}

func TestRunCommandInStackChecks(t *testing.T) {
	got := runWith(t, "--project", "P", "--team", "T", "--github-repo", "o/r", "--compose", "compose.yaml",
		"--stack-image", "golang:1.25", "--stack-egress",
		"--stack-check", "cd tests/integration && go test -tags=integration -p 1 ./convoy/...", "--stack-check", "make e2e",
		"--stack-test-command", "go -C tests/integration test -run {test} {package}")
	want := []string{"cd tests/integration && go test -tags=integration -p 1 ./convoy/...", "make e2e"}
	if !slices.Equal(got.StackChecks, want) || got.StackImage != "golang:1.25" || !got.StackEgress ||
		got.StackTestCommand != "go -C tests/integration test -run {test} {package}" {
		t.Errorf("in-stack options = %q, %q, %v, %q", got.StackChecks, got.StackImage, got.StackEgress, got.StackTestCommand)
	}
	for flag, field := range map[string]string{"stack-check": "StackChecks", "stack-image": "StackImage",
		"stack-egress": "StackEgress", "stack-test-command": "StackTestCommand"} {
		if got := runFlagField(flag); got != field {
			t.Errorf("runFlagField(%q) = %q, want %q", flag, got, field)
		}
	}
}

func TestRunCommandBuilderAllow(t *testing.T) {
	got := runWith(t, "--project", "P", "--team", "T", "--github-repo", "o/r",
		"--builder-allow", "Bash(npm *)", "--builder-allow", "Bash(npx *)")
	if !slices.Equal(got.BuilderAllow, []string{"Bash(npm *)", "Bash(npx *)"}) {
		t.Errorf("BuilderAllow = %q", got.BuilderAllow)
	}
	if got := runWith(t, "--project", "P", "--team", "T", "--github-repo", "o/r"); got.BuilderAllow != nil {
		t.Errorf("BuilderAllow with none given = %q, want none", got.BuilderAllow)
	}
	if f := runFlagField("builder-allow"); f != "BuilderAllow" {
		t.Errorf("runFlagField(builder-allow) = %q", f)
	}
}

// The command line names no checks of its own: the server picks the
// repo's recipe's, or its make targets if it has them.
func TestRunSendsNoDefaultChecks(t *testing.T) {
	o, err := parseRun("afm run", []string{"--project", "P", "--team", "T", "--github-repo", "o/r"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if o.Checks != nil {
		t.Errorf("checks = %q, want none", o.Checks)
	}
}

func TestRunDefaults(t *testing.T) {
	got := runWith(t, "--project", "P", "--team", "T", "--github-repo", "o/r")
	repo, err := absolute(".")
	if err != nil {
		t.Fatal(err)
	}
	want := RunOptions{
		Project: "P", Team: "T", GitHubRepo: "o/r",
		ReadyState: "Todo", InProgressState: "In Progress", ReviewState: "In Review", DoneState: "Done",
		// No base: the run takes the one its plan recorded, the repo's default.
		Repo: repo, Base: "", Remote: "origin",
		Checks: []string{"make lint", "make test"}, TimeCap: 90 * time.Minute, CheckTimeout: 30 * time.Minute,
		UsageMax: 0.8, ReviewRounds: 2, Poll: time.Minute, LeaseIdle: 3 * time.Hour, StalledKeep: 7 * 24 * time.Hour, Version: "v9",
		TestCommand: "go test -run {test} {package}",
		MaxSandbox:  4, MemoryFloorMB: 1024, SandboxMemoryMB: 600, WeeklyCap: 0.95,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("defaults =\n%+v\nwant\n%+v", got, want)
	}
}

func TestRunPassesTheVersion(t *testing.T) {
	got := runWith(t, "--project", "P", "--team", "T", "--github-repo", "o/r", "--allow-dev-build")
	if got.Version != "v9" || !got.AllowDevBuild {
		t.Errorf("Version %q, AllowDevBuild %v; want v9 and true", got.Version, got.AllowDevBuild)
	}
}

func TestRunFollowsTheRunToItsEnd(t *testing.T) {
	b := &apiBackend{ended: "finished"}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"run", "--project", "P", "--team", "T", "--github-repo", "o/r"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	for _, want := range []string{"Started run 7 for P", "ticket_state  DEV-1  building", "Run 7 finished."} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout %q lacks %q", stdout.String(), want)
		}
	}
	if calls := sent(b.seen()); calls[0] != "start P" || !strings.HasPrefix(calls[1], "events 7 ") {
		t.Errorf("API calls = %q, want start then the run's events", b.seen())
	}
}

// afm run on a run approving its plan already started says it follows it.
func TestRunSaysItFollowsAStartedRun(t *testing.T) {
	b := &apiBackend{ended: "finished", following: true}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"run", "--project", "P", "--team", "T", "--github-repo", "o/r"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Run 7 for P had started already") || strings.Contains(stdout.String(), "Started run") {
		t.Errorf("stdout %q; want it to say run 7 had started and is followed", stdout.String())
	}
}

// afm run --continue continues a stopped run on the server and follows it
// to its new end, not the end it had before.
func TestRunContinueContinuesAStoppedRunAndFollowsIt(t *testing.T) {
	b := &apiBackend{ended: "stopped: afm serve stopped", later: "finished"}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"run", "--continue", "6"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	for _, want := range []string{"Continued run 6 for P", "Run 6 finished."} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout %q lacks %q", stdout.String(), want)
		}
	}
	if b.seen()[0] != "continue 6" || b.seen()[1] != "events 6 2" {
		t.Errorf("API calls = %q, want continue then the run's events", b.seen())
	}
}

// afm run --continue <run> --ticket <KEY> adds a ticket to a running run
// by hand, which takes it at its next poll, and to a stopped one, which it
// then continues and follows.
func TestRunContinueAddsANamedTicket(t *testing.T) {
	b := &apiBackend{addedState: "running"}
	a, stdout, stderr := apiApp(t, b)
	a.Getenv = func(k string) string { return map[string]string{"USER": "naresh"}[k] }
	if code := a.Run(context.Background(), []string{"run", "--continue", "6", "--ticket", "OPS-7", "--ticket", "OPS-8"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if !slices.Equal(b.seen(), []string{"add [OPS-7 OPS-8] to 6 by naresh"}) || !strings.Contains(stdout.String(), "Added OPS-7, OPS-8 to run 6") {
		t.Errorf("calls %q, stdout %q; want the tickets added to the running run and nothing else", b.seen(), stdout.String())
	}
	// It never promises a join: one that cannot join says why.
	if want := "each joins at its next poll, or afm status --run 6 --tickets says why it cannot"; !strings.Contains(stdout.String(), want) {
		t.Errorf("stdout %q, want %q", stdout.String(), want)
	}

	b = &apiBackend{addedState: "stopped", ended: "stopped: afm serve stopped", later: "finished"}
	a, stdout, stderr = apiApp(t, b)
	if code := a.Run(context.Background(), []string{"run", "--continue", "6", "--ticket", "OPS-7"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if len(b.seen()) < 2 || !strings.HasPrefix(b.seen()[0], "add [OPS-7] to 6") || b.seen()[1] != "continue 6" || !strings.Contains(stdout.String(), "Continued run 6") {
		t.Errorf("calls %q, stdout %q; want the ticket added, then the run continued", b.seen(), stdout.String())
	}
}

// afm run --continue <run> --first <KEY> adds each ticket marked first,
// apart from those --ticket adds unmarked, then continues the run.
func TestRunContinueFirstAddsTicketsMarkedFirst(t *testing.T) {
	b := &apiBackend{addedState: "stopped", ended: "stopped: afm serve stopped", later: "finished"}
	a, stdout, stderr := apiApp(t, b)
	args := []string{"run", "--continue", "6", "--ticket", "OPS-9", "--first", "OPS-7", "--first", "OPS-8"}
	if code := a.Run(context.Background(), args); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	seen := b.seen()
	if len(seen) < 3 || seen[0] != "add [OPS-9] to 6 by operator" || seen[1] != "add [OPS-7 OPS-8] to 6 by operator first" || seen[2] != "continue 6" {
		t.Errorf("calls %q, stdout %q; want OPS-9 added, OPS-7 and OPS-8 added first, then the run continued", seen, stdout.String())
	}

	b = &apiBackend{addedState: "running"}
	a, stdout, stderr = apiApp(t, b)
	if code := a.Run(context.Background(), []string{"run", "--continue", "6", "--first", "OPS-7"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if seen := b.seen(); len(seen) != 1 || seen[0] != "add [OPS-7] to 6 by operator first" ||
		!strings.Contains(stdout.String(), "Added OPS-7 to run 6, first:") {
		t.Errorf("calls %q, stdout %q; want OPS-7 added first to the running run, and no continue", seen, stdout.String())
	}
}

// afm run --continue takes the run's capacity flags, so the operator can
// change capacity without starting a new run; what it leaves out the run
// keeps.
func TestRunContinueTakesCapacityFlags(t *testing.T) {
	b := &apiBackend{ended: "stopped: afm serve stopped", later: "finished"}
	a, _, stderr := apiApp(t, b)
	args := []string{"run", "--continue", "6", "--load-cap", "20.5", "--memory-floor-mb", "4096", "--builders", "3", "--max-sandbox", "0",
		"--cpu-idle-floor", "15"}
	if code := a.Run(context.Background(), args); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	c := b.continued
	if c.LoadCap == nil || *c.LoadCap != 20.5 || c.MemoryFloorMB == nil || *c.MemoryFloorMB != 4096 || c.Builders == nil || *c.Builders != 3 ||
		c.MaxSandbox == nil || *c.MaxSandbox != 0 || c.CPUIdleFloor == nil || *c.CPUIdleFloor != 15 {
		t.Fatalf("continue sent %+v, want every flag given, max_sandbox 0 included", c)
	}
	b = &apiBackend{ended: "stopped: afm serve stopped", later: "finished"}
	a, _, stderr = apiApp(t, b)
	if code := a.Run(context.Background(), []string{"run", "--continue", "6", "--load-cap", "16"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if c := b.continued; c.LoadCap == nil || *c.LoadCap != 16 || c.MemoryFloorMB != nil || c.Builders != nil || c.MaxSandbox != nil {
		t.Fatalf("continue sent %+v, want only the load cap", c)
	}
}

func TestRunContinueTakesOnlyTheRun(t *testing.T) {
	for _, args := range [][]string{
		{"run", "--continue", "6", "--load-cap", "-1"},
		{"run", "--continue", "6", "--project", "P"},
		{"run", "--continue", "6", "--ticket", "a b"},
		{"run", "--continue", "latest"},
		{"run", "--continue", "6", "extra"},
	} {
		a, _, stderr := apiApp(t, &apiBackend{})
		if code := a.Run(context.Background(), args); code != exitUsage {
			t.Errorf("%q: exit %d, want %d (stderr %q)", args, code, exitUsage, stderr.String())
		}
	}
}

func TestRunReportsARunThatStopped(t *testing.T) {
	a, _, stderr := apiApp(t, &apiBackend{ended: "stopped: linear down"})
	if code := a.Run(context.Background(), []string{"run", "--project", "P", "--team", "T", "--github-repo", "o/r"}); code != exitFailed {
		t.Fatalf("exit %d, want %d", code, exitFailed)
	}
	if !strings.Contains(stderr.String(), "afm run: run 7 stopped: linear down") {
		t.Errorf("stderr %q", stderr.String())
	}
}

func TestRunInterruptedStopsTheRunAndWaitsForItsEnd(t *testing.T) {
	b := &apiBackend{}
	a, _, stderr := apiApp(t, b)
	stdout := &lockedBuffer{}
	a.Stdout = stdout
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int)
	go func() { done <- a.Run(ctx, []string{"run", "--project", "P", "--team", "T", "--github-repo", "o/r"}) }()
	deadline := time.After(5 * time.Second)
	for !strings.Contains(stdout.String(), "building") {
		select {
		case <-deadline:
			cancel()
			t.Fatalf("run never followed its events; stdout %q", stdout.String())
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	if code := <-done; code != exitFailed {
		t.Fatalf("exit %d, want %d (stderr %q)", code, exitFailed, stderr.String())
	}
	if !slices.Contains(b.seen(), "stop 7") {
		t.Errorf("API calls = %q, want stop 7", b.seen())
	}
	if !strings.Contains(stdout.String(), "Stopping run 7") || !strings.Contains(stderr.String(), "run 7 stopped") {
		t.Errorf("stdout %q, stderr %q", stdout.String(), stderr.String())
	}
}

func TestRunCommandErrors(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		err      error
		wantCode int
		wantErr  string
	}{
		{name: "missing project", args: []string{"run", "--team", "T", "--github-repo", "o/r"}, wantCode: 2, wantErr: "--project"},
		{name: "missing team", args: []string{"run", "--project", "P", "--github-repo", "o/r"}, wantCode: 2, wantErr: "--team"},
		{name: "missing repo", args: []string{"run", "--project", "P", "--team", "T"}, wantCode: 2, wantErr: "--github-repo"},
		{name: "bad flag", args: []string{"run", "--bogus"}, wantCode: 2, wantErr: "bogus"},
		{name: "negative builders", args: []string{"run", "--project", "P", "--team", "T", "--github-repo", "o/r", "--builders", "-1"}, wantCode: 2, wantErr: "--builders"},
		{name: "negative QA", args: []string{"run", "--project", "P", "--team", "T", "--github-repo", "o/r", "--qa", "-1"}, wantCode: 2, wantErr: "--qa"},
		{name: "zero poll", args: []string{"run", "--project", "P", "--team", "T", "--github-repo", "o/r", "--poll", "0s"}, wantCode: 2, wantErr: "--poll must be more than zero"},
		{name: "negative poll", args: []string{"run", "--project", "P", "--team", "T", "--github-repo", "o/r", "--poll", "-1m"}, wantCode: 2, wantErr: "--poll must be more than zero"},
		{name: "setup service with no stack", args: []string{"run", "--project", "P", "--team", "T", "--github-repo", "o/r", "--setup-service", "app"}, wantCode: 2, wantErr: "--compose"},
		{name: "setup with no service", args: []string{"run", "--project", "P", "--team", "T", "--github-repo", "o/r", "--compose", "c.yaml", "--setup", "migrate"}, wantCode: 2, wantErr: "--setup-service"},
		{name: "stray argument", args: []string{"run", "--project", "P", "--team", "T", "--github-repo", "o/r", "extra"}, wantCode: 2, wantErr: "extra"},
		{name: "server refuses", args: []string{"run", "--project", "P", "--team", "T", "--github-repo", "o/r"}, err: errors.New("linear down"), wantCode: 1, wantErr: "afm run: "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &apiBackend{err: tt.err, ended: "finished"}
			a, _, stderr := apiApp(t, b)
			code := a.Run(context.Background(), tt.args)
			if code != tt.wantCode || !strings.Contains(stderr.String(), tt.wantErr) {
				t.Errorf("exit %d, stderr %q; want %d and %q", code, stderr.String(), tt.wantCode, tt.wantErr)
			}
			// Only the lookup of a project kept for --github-repo, which
			// could have given what the flags lack.
			if tt.wantCode == 2 && len(sent(b.seen())) > 0 {
				t.Errorf("API called despite bad usage: %q", b.seen())
			}
		})
	}
}

func TestSelfUpdateCommand(t *testing.T) {
	var got SelfUpdateOptions
	app, _, stderr := appWith()
	app.SelfUpdateFn = func(_ context.Context, o SelfUpdateOptions, _ io.Writer) error { got = o; return nil }
	if code := app.Run(context.Background(), []string{"self-update", "--github-repo", "o/r", "--to", "/opt/afm"}); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	want := SelfUpdateOptions{Current: "v0", GitHubRepo: "o/r", Repo: ".", Remote: "origin", To: "/opt/afm"}
	if got != want {
		t.Errorf("options = %+v, want %+v", got, want)
	}

	app, _, _ = appWith()
	app.SelfUpdateFn = func(_ context.Context, o SelfUpdateOptions, _ io.Writer) error { got = o; return nil }
	if code := app.Run(context.Background(), []string{"self-update", "--github-repo", "o/r", "--no-ui"}); code != 0 || !got.NoUI {
		t.Errorf("--no-ui: exit %d, options %+v", code, got)
	}

	app, _, stderr = appWith()
	app.SelfUpdateFn = func(context.Context, SelfUpdateOptions, io.Writer) error { return errors.New("CI has not passed") }
	if code := app.Run(context.Background(), []string{"self-update", "--github-repo", "o/r"}); code != 1 || !strings.Contains(stderr.String(), "afm self-update: CI has not passed") {
		t.Errorf("exit %d, stderr %q", code, stderr.String())
	}
	app, _, stderr = appWith()
	if code := app.Run(context.Background(), []string{"self-update"}); code != 2 || !strings.Contains(stderr.String(), "--github-repo") {
		t.Errorf("exit %d, stderr %q; want usage naming --github-repo", code, stderr.String())
	}
}

// afm self-update --server installs into that server's binary, which the
// app reads from servers.toml, so --to would say a second place.
func TestSelfUpdateCommandForOneServer(t *testing.T) {
	var got SelfUpdateOptions
	app, _, stderr := appWith()
	app.SelfUpdateFn = func(_ context.Context, o SelfUpdateOptions, _ io.Writer) error { got = o; return nil }
	if code := app.Run(context.Background(), []string{"self-update", "--github-repo", "o/r", "--server", "team"}); code != 0 || got.Server != "team" {
		t.Fatalf("exit %d, options %+v, stderr %q; want server team", code, got, stderr.String())
	}
	app, _, stderr = appWith()
	app.SelfUpdateFn = func(context.Context, SelfUpdateOptions, io.Writer) error {
		t.Error("updated despite bad usage")
		return nil
	}
	if code := app.Run(context.Background(), []string{"self-update", "--github-repo", "o/r", "--server", "team", "--to", "/opt/afm"}); code != 2 ||
		!strings.Contains(stderr.String(), "--server installs into that server's bin") {
		t.Errorf("--server with --to: exit %d, stderr %q", code, stderr.String())
	}
}

func TestHelpListsCommands(t *testing.T) {
	app, stdout, _ := appWith()
	app.Run(context.Background(), []string{"help"})
	for _, cmd := range []string{"run", "status", "self-update", "version"} {
		if !strings.Contains(stdout.String(), "  "+cmd) {
			t.Errorf("help lacks %q:\n%s", cmd, stdout.String())
		}
	}
}
