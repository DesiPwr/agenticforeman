package cli

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// The fake keeps one project, afm; its settings change as a PUT says.
func (b *apiBackend) Projects(context.Context) ([]api.Project, error) {
	if b.empty {
		return nil, b.record("projects")
	}
	return []api.Project{b.afm()}, b.record("projects")
}

func (b *apiBackend) afm() api.Project {
	return api.Project{Name: "afm", Pack: "/packs/me", Options: api.RunOptions{GitHubRepo: "o/afm", Repo: "/r", Team: "DEV", MaxAgents: 8,
		TimeCap: time.Hour, CheckTimeout: time.Minute, Poll: time.Minute, ReviewRounds: 2, ReadyState: "Ready",
		InProgressState: "Doing", ReviewState: "Review", DoneState: "Done", Base: "main", Remote: "origin",
		Checks: []string{"make test"}, UsageMax: 0.8, MemoryFloorMB: 1024, CILocalOnly: b.localOnly, TestCommands: b.testCommands}, Version: 4}
}

func (b *apiBackend) CreateProject(_ context.Context, p api.Project) (api.Project, error) {
	b.created = p
	return p, b.record("create project %s", p.Name)
}

func (b *apiBackend) Project(_ context.Context, name string) (api.Project, error) {
	if name != "afm" {
		return api.Project{}, api.ErrNotFound
	}
	return b.afm(), nil
}

func (b *apiBackend) SetProjectSettings(_ context.Context, name string, s api.Settings, by string, version int64) (api.Settings, error) {
	b.mu.Lock()
	b.set = s
	b.mu.Unlock()
	return s, b.record("settings %s by %s at version %d: max_agents %d poll %s", name, by, version, s.MaxAgents, s.Poll)
}

func (b *apiBackend) UpdateProject(_ context.Context, name string, p api.Project, by string, version int64) (api.Project, error) {
	if p.Options.Base != "main" {
		return p, b.record("update project %s by %s at version %d: checks %q base %s", name, by, version, p.Options.Checks, p.Options.Base)
	}
	if !maps.Equal(p.Options.TestCommands, b.testCommands) {
		return p, b.record("update project %s by %s at version %d: test_commands %s", name, by, version, api.NamedList(p.Options.TestCommands))
	}
	if p.Options.CILocalOnly != nil {
		return p, b.record("update project %s by %s at version %d: checks %q ci_local_only %q", name, by, version, p.Options.Checks, p.Options.CILocalOnly)
	}
	return p, b.record("update project %s by %s at version %d: checks %q", name, by, version, p.Options.Checks)
}

func (b *apiBackend) DeleteProject(_ context.Context, name, by string) error {
	if name != "afm" {
		return api.ErrNotFound
	}
	return b.record("remove project %s by %s", name, by)
}

func (b *apiBackend) ProjectHistory(_ context.Context, name string) ([]api.ProjectChange, error) {
	if b.empty {
		return nil, b.record("history %s", name)
	}
	at := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
	return []api.ProjectChange{{ID: 1, Project: name, By: "ann", At: at, Changes: []api.SettingChange{{Field: "max_agents", From: "8", To: "9"}}}},
		b.record("history %s", name)
}

func (b *apiBackend) TicketAgents(_ context.Context, r api.RunRef, key string) ([]api.AgentSession, error) {
	if b.empty {
		return nil, b.record("agents %s %s", r, key)
	}
	at := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
	return []api.AgentSession{{Session: "s-1", Ticket: key, Role: "builder", StartedAt: at, EndedAt: at.Add(5 * time.Minute), Turns: 3,
		Usage: api.Usage{CostUSD: 1.25}}, {Session: "s-2", Ticket: key, Role: "builder", StartedAt: at.Add(time.Hour),
		EndedAt: at.Add(time.Hour + time.Minute), Running: true, Turns: 1, Usage: api.Usage{CostUSD: 0.10}}}, b.record("agents %s %s", r, key)
}

// AgentOutput hands out two pages of one item each.
func (b *apiBackend) AgentOutput(_ context.Context, session string, p api.Page) (api.OutputPage, error) {
	err := b.record("output %s after %d", session, p.After)
	if p.After == 0 {
		return api.OutputPage{Session: session, Items: []api.OutputItem{{ID: 4, Kind: "text", Text: "reading the ticket"}}, Next: 4, More: true}, err
	}
	return api.OutputPage{Session: session, Items: []api.OutputItem{{ID: 7, Kind: "tool_use", Tool: "Edit",
		Input: json.RawMessage(`{"file_path":"a.go"}`)}}, Next: 7}, err
}

func (b *apiBackend) RunLog(_ context.Context, r api.RunRef, p api.Page, _ api.LogFilter) (api.LogPage, error) {
	if b.empty {
		return api.LogPage{}, b.record("log %s after %d", r, p.After)
	}
	return api.LogPage{Lines: []api.LogLine{{ID: 2, Level: "WARN", Message: "slow", Attrs: map[string]string{"ticket": "DEV-1"}}}, Next: 2},
		b.record("log %s after %d", r, p.After)
}

func TestProjectAndLogsCommandsAreAPICalls(t *testing.T) {
	tests := []struct {
		args     []string
		wantCall []string
		wantOut  string
	}{
		{[]string{"project", "list"}, []string{"projects"}, "afm  o/afm  /r"},
		{[]string{"project", "show", "afm"}, nil, `"name": "afm"`},
		{[]string{"project", "settings", "afm"}, nil, "max_agents      8"},
		{[]string{"project", "set", "afm", "max_agents=9", "poll=30s"}, []string{"settings afm by ann at version 4: max_agents 9 poll 30s"},
			"max_agents      9"},
		{[]string{"project", "history", "afm"}, []string{"history afm"}, "  ann  max_agents  8 -> 9"},
		{[]string{"project", "set", "afm", "check=make lint", "check=go test ./..."},
			[]string{`update project afm by ann at version 4: checks ["make lint" "go test ./..."]`}, "Changed afm's checks"},
		{[]string{"project", "remove", "afm"}, []string{"remove project afm by ann"}, "Removed project afm."},
		{[]string{"project", "add", "web", "--github-repo", "o/web", "--pack", "/packs/me"}, []string{"create project web"}, "Kept project web."},
		{[]string{"logs", "--run", "4"}, []string{"log 4 after 0"}, "WARN  slow  ticket=DEV-1"},
		{[]string{"logs", "--ticket", "DEV-1"}, []string{"agents latest DEV-1"}, "s-1  builder  ended  3 turns  $1.25"},
		{[]string{"logs", "--ticket", "DEV-1"}, []string{"agents latest DEV-1"}, "s-2  builder  running  1 turns  $0.10"},
		{[]string{"logs", "--session", "s-1"}, []string{"output s-1 after 0", "output s-1 after 4"}, `Edit {"file_path":"a.go"}`},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			b := &apiBackend{}
			a, stdout, stderr := apiApp(t, b)
			a.Getenv = func(k string) string { return map[string]string{"USER": "ann"}[k] }
			if code := a.Run(context.Background(), tt.args); code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			if strings.Join(b.seen(), "|") != strings.Join(tt.wantCall, "|") {
				t.Fatalf("API calls = %q, want %q", b.seen(), tt.wantCall)
			}
			if !strings.Contains(stdout.String(), tt.wantOut) {
				t.Fatalf("stdout %q does not contain %q", stdout.String(), tt.wantOut)
			}
		})
	}
}

func TestProjectAddSendsTheRunFlagsWithTheirDefaults(t *testing.T) {
	b := &apiBackend{}
	a, _, stderr := apiApp(t, b)
	args := []string{"project", "add", "web", "--github-repo", "o/web", "--repo", ".", "--check", "make test", "--max-agents", "7"}
	if code := a.Run(context.Background(), args); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	o := b.created.Options
	if o.GitHubRepo != "o/web" || !strings.HasPrefix(o.Repo, "/") || o.MaxAgents != 7 || o.ReadyState != "Todo" ||
		len(o.Checks) != 1 || o.Checks[0] != "make test" || o.TimeCap != 90*time.Minute {
		t.Fatalf("project options = %+v", o)
	}
}

func TestStartAndPlanNameAProject(t *testing.T) {
	b := &apiBackend{}
	a, _, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"start", "--use", "afm", "--project", "Epic", "--team", "DEV"}); code != exitOK {
		t.Fatalf("start: exit %d, stderr %q", code, stderr.String())
	}
	o := b.start
	// The project's options come from the server; only what was given here
	// is sent, so the flags' defaults do not hide them.
	if o.ProjectName != "afm" || o.Project != "Epic" || o.Team != "DEV" || o.Repo != "/r" || o.ReadyState != "Ready" || o.TimeCap != time.Hour {
		t.Fatalf("start options = %+v", o)
	}
	// A flag given as zero holds over the project's value.
	args := []string{"start", "--use", "afm", "--project", "Epic", "--max-agents", "0", "--review-rounds", "0"}
	if code := a.Run(context.Background(), args); code != exitOK {
		t.Fatalf("start: exit %d, stderr %q", code, stderr.String())
	}
	if o := b.start; o.MaxAgents != 0 || o.ReviewRounds != 0 || o.TimeCap != time.Hour {
		t.Fatalf("start options = %+v; want the zeros given and the project's time cap", o)
	}
	if code := a.Run(context.Background(), []string{"plan", "--use", "afm", "--project", "Epic", "--show"}); code != exitOK {
		t.Fatalf("plan: exit %d, stderr %q", code, stderr.String())
	}
	if p := b.plan; p.ProjectName != "afm" || p.GitHubRepo != "o/afm" || p.Repo != "/r" || p.Mode != PlanShow {
		t.Fatalf("plan options = %+v", p)
	}
}

func TestProjectAndLogsCommandsRefuseBadLines(t *testing.T) {
	for _, args := range [][]string{
		{"project"},
		{"project", "nope"},
		{"project", "show"},
		{"project", "settings"},
		{"project", "history"},
		{"project", "history", "afm", "extra"},
		{"project", "set", "afm"},
		{"project", "set", "afm", "max_agents"},
		{"project", "add"},
		{"project", "add", "web"}, // no --github-repo
		{"logs", "extra"},
		{"logs", "--ticket", "DEV-1", "--session", "s-1"},
		{"logs", "--limit", "0"},
		{"start", "--use", "afm", "extra"},
		{"plan", "--use", "afm", "--show", "extra"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			b := &apiBackend{}
			a, _, _ := apiApp(t, b)
			if code := a.Run(context.Background(), args); code != exitUsage {
				t.Fatalf("exit %d, want %d", code, exitUsage)
			}
			if len(b.seen()) != 0 {
				t.Fatalf("API was called: %v", b.seen())
			}
		})
	}
}

// Capacity is configuration: the load cap, memory floor and CPU idle floor
// are settings, set with a decimal where one fits, and shown with the rest.
func TestProjectSetsAndShowsCapacitySettings(t *testing.T) {
	b := &apiBackend{}
	a, stdout, stderr := apiApp(t, b)
	a.Getenv = func(string) string { return "ann" }
	args := []string{"project", "set", "afm", "load_cap=20.5", "memory_floor_mb=4096", "cpu_idle_floor=15", "usage_max=0.7"}
	if code := a.Run(context.Background(), args); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if b.set.LoadCap != 20.5 || b.set.MemoryFloorMB != 4096 || b.set.CPUIdleFloor != 15 || b.set.UsageMax != 0.7 {
		t.Fatalf("settings kept = %+v", b.set)
	}
	for _, want := range []string{"load_cap        20.5", "memory_floor_mb 4096", "cpu_idle_floor  15"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout %q lacks %q", stdout.String(), want)
		}
	}
	a, stdout, stderr = apiApp(t, &apiBackend{})
	if code := a.Run(context.Background(), []string{"project", "settings", "afm"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "memory_floor_mb 1024") {
		t.Errorf("project settings %q, want the memory floor shown", stdout.String())
	}
}

// base=<branch> changes the project's base through the project's
// own fields, before any setting given with it; an empty one is refused.
func TestProjectSetChangesItsBase(t *testing.T) {
	b := &apiBackend{}
	a, stdout, stderr := apiApp(t, b)
	a.Getenv = func(k string) string { return map[string]string{"USER": "ann"}[k] }
	if code := a.Run(context.Background(), []string{"project", "set", "afm", "base=develop", "max_agents=9"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	want := []string{`update project afm by ann at version 4: checks ["make test"] base develop`,
		"settings afm by ann at version 4: max_agents 9 poll 1m0s"}
	if strings.Join(b.seen(), "|") != strings.Join(want, "|") {
		t.Fatalf("API calls = %q, want %q", b.seen(), want)
	}
	if !strings.Contains(stdout.String(), "Changed afm's base to develop") {
		t.Fatalf("stdout %q does not say the base changed", stdout.String())
	}
	a, _, stderr = apiApp(t, &apiBackend{})
	if code := a.Run(context.Background(), []string{"project", "set", "afm", "base="}); code == exitOK || !strings.Contains(stderr.String(), "base= needs a branch") {
		t.Fatalf("an empty base: exit %d, stderr %q; want it refused", code, stderr.String())
	}
}

func TestProjectSetSaysWhichSettingWasRefused(t *testing.T) {
	a, _, stderr := apiApp(t, &apiBackend{})
	a.Getenv = func(string) string { return "ann" }
	if code := a.Run(context.Background(), []string{"project", "set", "afm", "max_agents=2"}); code != exitFailed {
		t.Fatalf("exit %d, want %d", code, exitFailed)
	}
	if !strings.Contains(stderr.String(), "max_agents must be at least 4") {
		t.Fatalf("stderr %q does not name the setting and why", stderr.String())
	}
}

func TestLogsSaysWhenThereIsNothing(t *testing.T) {
	for args, want := range map[string]string{"logs": "No log lines.", "logs --ticket DEV-1": "No agent sessions.",
		"project history afm": "No changes."} {
		a, stdout, stderr := apiApp(t, &apiBackend{empty: true})
		if code := a.Run(context.Background(), strings.Fields(args)); code != exitOK {
			t.Fatalf("%s: exit %d, stderr %q", args, code, stderr.String())
		}
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("%s: stdout %q, want %q", args, stdout.String(), want)
		}
	}
	a, stdout, _ := apiApp(t, &apiBackend{empty: true})
	if code := a.Run(context.Background(), []string{"project", "list"}); code != exitOK || !strings.Contains(stdout.String(), "No projects.") {
		t.Fatalf("project list with none: exit %d, stdout %q", code, stdout.String())
	}
}

// a project names a one-test command per test runner with
// test_command.<name>=, each added to those it has; an empty value drops
// that name, and settings lists them with the repeat cap.
func TestProjectSetsAndShowsNamedOneTestCommands(t *testing.T) {
	goCmd := map[string]string{"go": "go test -run {test} {package}"}
	tests := []struct {
		name     string
		args     []string
		kept     map[string]string
		wantCall []string
		wantOut  string
	}{
		{"add one", []string{"project", "set", "afm", "test_command.e2e=npx playwright test -g {test} {package}"}, goCmd,
			[]string{`update project afm by ann at version 4: test_commands ["e2e=npx playwright test -g {test} {package}" "go=go test -run {test} {package}"]`},
			`Changed afm's one-test commands to ["e2e=npx playwright test -g {test} {package}" "go=go test -run {test} {package}"]`},
		{"drop one", []string{"project", "set", "afm", "test_command.go="}, goCmd,
			[]string{`update project afm by ann at version 4: test_commands []`}, "Changed afm's one-test commands to []"},
		{"settings", []string{"project", "settings", "afm"}, goCmd, nil, `test_commands   ["go=go test -run {test} {package}"]`},
		{"repeat cap", []string{"project", "settings", "afm"}, nil, nil, "check_repeat_max 0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &apiBackend{testCommands: tt.kept}
			a, stdout, stderr := apiApp(t, b)
			a.Getenv = func(k string) string { return map[string]string{"USER": "ann"}[k] }
			if code := a.Run(context.Background(), tt.args); code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			if strings.Join(b.seen(), "|") != strings.Join(tt.wantCall, "|") {
				t.Fatalf("API calls = %q, want %q", b.seen(), tt.wantCall)
			}
			if !strings.Contains(stdout.String(), tt.wantOut) {
				t.Fatalf("stdout %q does not contain %q", stdout.String(), tt.wantOut)
			}
		})
	}
}

// a project without a pack names its local-only checks with
// ci_local_only=, repeated like check=; an empty value clears them, and
// settings and show list them.
func TestProjectSetsAndShowsItsLocalOnlyChecks(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		kept     []string
		wantCall []string
		wantOut  string
	}{
		{"set", []string{"project", "set", "afm", "ci_local_only=make e2e", "ci_local_only=make smoke"}, nil,
			[]string{`update project afm by ann at version 4: checks ["make test"] ci_local_only ["make e2e" "make smoke"]`},
			`Changed afm's local-only checks to ["make e2e" "make smoke"]`},
		{"clear", []string{"project", "set", "afm", "ci_local_only="}, []string{"make e2e"},
			[]string{`update project afm by ann at version 4: checks ["make test"] ci_local_only []`}, "Changed afm's local-only checks to []"},
		{"settings", []string{"project", "settings", "afm"}, []string{"make e2e"}, nil, `ci_local_only   ["make e2e"]`},
		{"settings with none", []string{"project", "settings", "afm"}, nil, nil, `ci_local_only   []`},
		{"show", []string{"project", "show", "afm"}, []string{"make e2e"}, nil, `"CILocalOnly": [`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &apiBackend{localOnly: tt.kept}
			a, stdout, stderr := apiApp(t, b)
			a.Getenv = func(k string) string { return map[string]string{"USER": "ann"}[k] }
			if code := a.Run(context.Background(), tt.args); code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			if strings.Join(b.seen(), "|") != strings.Join(tt.wantCall, "|") {
				t.Fatalf("API calls = %q, want %q", b.seen(), tt.wantCall)
			}
			if !strings.Contains(stdout.String(), tt.wantOut) {
				t.Fatalf("stdout %q does not contain %q", stdout.String(), tt.wantOut)
			}
		})
	}
}
