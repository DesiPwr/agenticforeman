package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// validRun is what afm start sends with its defaults and the required flags.
func validRun() RunOptions {
	return RunOptions{Project: "Epic", Team: "DEV", GitHubRepo: "o/r", Builders: 1,
		ReadyState: "Todo", InProgressState: "In Progress", ReviewState: "In Review", DoneState: "Done",
		Repo: "/repo", Base: "main", Remote: "origin", TimeCap: time.Hour, CheckTimeout: time.Minute,
		UsageMax: 0.8, ReviewRounds: 2, Poll: time.Minute, LeaseIdle: time.Hour, Checks: []string{"make lint", "make test"}}
}

func runBody(t *testing.T, o RunOptions) string {
	t.Helper()
	b, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestValidRunOptionsPass(t *testing.T) {
	if err := validRun().Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
	o := validRun()
	o.LeaseIdle, o.ReviewRounds = 0, 0 // no idle limit on leases, and no fix rounds in review
	o.Compose, o.SetupService, o.Setup = []string{"compose.yaml"}, "app", "make migrate"
	o.TestCommand = "go test -run {test} {package}"
	if err := o.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
	o.StackImage, o.StackEgress = "golang:1.25", true
	o.StackChecks = []string{"cd tests/integration && go test -tags=integration -p 1 ./convoy/..."}
	o.StackTestCommand = "go -C tests/integration test -tags=integration -run {test} {package}"
	if err := o.Validate(); err != nil {
		t.Fatalf("Validate() with in-stack checks = %v", err)
	}
	o.BuilderAllow = []string{"Bash(npm *)", "Bash(npx *)"}
	if err := o.Validate(); err != nil {
		t.Fatalf("Validate() with builder patterns = %v", err)
	}
}

// A run of named tickets needs no tracker project: the server takes it
// from the tickets. One of no tickets still needs it.
func TestRunOptionsNeedAProjectOnlyWithoutTickets(t *testing.T) {
	tests := []struct {
		name    string
		tickets []string
		wantErr string
	}{
		{"tickets with no project", []string{"XY-4573"}, ""},
		{"tickets under two epics", []string{"XY-4573", "XY-12"}, ""},
		{"no tickets and no project", nil, "run option --project is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := validRun()
			o.Project, o.Tickets = "", tt.tickets
			err := o.Validate()
			if tt.wantErr == "" && err != nil {
				t.Fatalf("Validate() = %v, want it accepted", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("Validate() = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestServerRefusesBadRunOptions(t *testing.T) {
	tests := []struct {
		name   string
		change func(*RunOptions)
		want   string
	}{
		{"no poll interval", func(o *RunOptions) { o.Poll = 0 }, "--poll"},
		{"negative poll interval", func(o *RunOptions) { o.Poll = -time.Second }, "--poll"},
		{"no project", func(o *RunOptions) { o.Project = "" }, "--project"},
		{"no team", func(o *RunOptions) { o.Team = " " }, "--team"},
		{"no GitHub repository", func(o *RunOptions) { o.GitHubRepo = "" }, "--github-repo"},
		{"no repository", func(o *RunOptions) { o.Repo = "" }, "--repo"},
		{"negative builders", func(o *RunOptions) { o.Builders = -1 }, "--builders"},
		{"negative QA", func(o *RunOptions) { o.QA = -1 }, "--qa"},
		{"negative reviewers", func(o *RunOptions) { o.Reviewers = -1 }, "--reviewers"},
		{"negative agent cap", func(o *RunOptions) { o.MaxAgents = -1 }, "--max-agents"},
		{"no ready state", func(o *RunOptions) { o.ReadyState = "" }, "--ready-state"},
		{"no in-progress state", func(o *RunOptions) { o.InProgressState = "" }, "--in-progress-state"},
		{"no review state", func(o *RunOptions) { o.ReviewState = "" }, "--review-state"},
		{"no done state", func(o *RunOptions) { o.DoneState = "" }, "--done-state"},
		{"no remote", func(o *RunOptions) { o.Remote = "" }, "--remote"},
		// A run leaving out its time cap or usage threshold gets afm start's;
		// one below zero is still refused.
		{"negative time cap", func(o *RunOptions) { o.TimeCap = -time.Second }, "--time-cap"},
		{"negative check timeout", func(o *RunOptions) { o.CheckTimeout = -time.Second }, "--check-timeout"},
		{"no check timeout", func(o *RunOptions) { o.CheckTimeout = 0 }, "--check-timeout"},
		{"no checks", func(o *RunOptions) { o.Checks = nil }, "--check"},
		{"a blank check", func(o *RunOptions) { o.Checks = []string{"make test", " "} }, "--check"},
		{"negative usage threshold", func(o *RunOptions) { o.UsageMax = -0.1 }, "--usage-max"},
		{"usage threshold over 1", func(o *RunOptions) { o.UsageMax = 1.5 }, "--usage-max"},
		{"negative review rounds", func(o *RunOptions) { o.ReviewRounds = -1 }, "--review-rounds"},
		{"negative lease idle", func(o *RunOptions) { o.LeaseIdle = -time.Second }, "--lease-idle"},
		{"negative stalled keep", func(o *RunOptions) { o.StalledKeep = -time.Second }, "--stalled-keep"},
		{"setup service without a stack", func(o *RunOptions) { o.SetupService = "app" }, "--setup-service"},
		{"a test command with no package", func(o *RunOptions) { o.TestCommand = "go test -run {test}" }, "--test-command"},
		{"a test command with a pipe", func(o *RunOptions) { o.TestCommand = "go test -run {test} {package} | tee x" }, "--test-command"},
		{"a named test command with no test", func(o *RunOptions) { o.TestCommands = map[string]string{"e2e": "npx playwright test {package}"} }, "test_commands e2e"},
		{"a negative repeat cap", func(o *RunOptions) { o.CheckRepeatMax = -1 }, "check_repeat_max"},
		{"setup without a service", func(o *RunOptions) { o.Compose, o.Setup = []string{"c.yaml"}, "make migrate" }, "--setup"},
		{"a stack image without a stack", func(o *RunOptions) { o.StackImage = "golang:1.25" }, "--stack-image"},
		{"in-stack checks without an image", func(o *RunOptions) { o.Compose, o.StackChecks = []string{"c.yaml"}, []string{"go test ./..."} }, "--stack-check"},
		{"a blank in-stack check", func(o *RunOptions) {
			o.Compose, o.StackImage, o.StackChecks = []string{"c.yaml"}, "golang:1.25", []string{" "}
		}, "--stack-check"},
		{"an in-stack test command without an image", func(o *RunOptions) {
			o.Compose, o.StackTestCommand = []string{"c.yaml"}, "go test -run {test} {package}"
		}, "--stack-test-command"},
		{"an in-stack test command that does not parse", func(o *RunOptions) {
			o.Compose, o.StackImage, o.StackTestCommand = []string{"c.yaml"}, "golang:1.25", "cd x && go test -run {test} {package}"
		}, "--stack-test-command"},
		{"egress without an image", func(o *RunOptions) { o.Compose, o.StackEgress = []string{"c.yaml"}, true }, "--stack-egress"},
		{"a builder pattern that could push", func(o *RunOptions) { o.BuilderAllow = []string{"Bash(npm *)", "Bash(git push *)"} }, "--builder-allow"},
		{"a builder pattern that is not a command", func(o *RunOptions) { o.BuilderAllow = []string{"WebFetch"} }, "Bash(...)"},
		{"negative max sandbox", func(o *RunOptions) { o.MaxSandbox = -1 }, "--max-sandbox"},
		{"negative memory floor", func(o *RunOptions) { o.MemoryFloorMB = -1 }, "--memory-floor-mb"},
		{"negative sandbox memory", func(o *RunOptions) { o.SandboxMemoryMB = -1 }, "--sandbox-memory-mb"},
		{"negative load cap", func(o *RunOptions) { o.LoadCap = -1 }, "--load-cap"},
		{"CPU idle floor over 100", func(o *RunOptions) { o.CPUIdleFloor = 101 }, "--cpu-idle-floor"},
		{"weekly cap over 1", func(o *RunOptions) { o.WeeklyCap = 1.5 }, "--weekly-cap"},
		{"negative weekly cap", func(o *RunOptions) { o.WeeklyCap = -0.1 }, "--weekly-cap"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := validRun()
			tt.change(&o)
			b := &fakeBackend{}
			ts := newTestServer(t, b)
			got := call(t, ts, "POST", "/runs", runBody(t, o))
			if got.code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %s)", got.code, got.body)
			}
			if !strings.Contains(got.body, tt.want) {
				t.Fatalf("body %s does not name %s", got.body, tt.want)
			}
			if len(b.calls) != 0 {
				t.Fatalf("backend was called: %v", b.calls)
			}
		})
	}
}
