package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// The fake keeps one project, "afm", whose options run once an epic is
// named.
func fakeProject() Project {
	o := validRun()
	o.Project, o.Team = "", ""
	o.Builders, o.MaxAgents = 3, 8
	o.BuilderAllow = []string{"Bash(npm *)"}
	return Project{Name: "afm", Pack: "/packs/me", Options: o, Version: 3}
}

func (f *fakeBackend) Projects(context.Context) ([]Project, error) {
	return []Project{fakeProject()}, f.record("projects")
}

func (f *fakeBackend) CreateProject(_ context.Context, p Project) (Project, error) {
	return p, f.record("create project %s %s", p.Name, p.Options.GitHubRepo)
}

func (f *fakeBackend) Project(_ context.Context, name string) (Project, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch name {
	case "afm":
		return fakeProject(), nil
	case "zero":
		// usage_max set to 0, the default, through PUT settings.
		p := fakeProject()
		p.Name, p.Options.UsageMax = "zero", 0
		return p, nil
	case "old":
		// Kept before projects refused the options that bypass afm's rules.
		p := fakeProject()
		p.Name, p.Options.AllowDevBuild, p.Options.AutoApprovePlan = "old", true, true
		return p, nil
	}
	return Project{}, errors.Join(errors.New("project "+name), ErrNotFound)
}

func (f *fakeBackend) SetProjectSettings(_ context.Context, name string, s Settings, by string, version int64) (Settings, error) {
	return s, f.record("settings %s by %s at version %d: builders %d max_agents %d poll %s", name, by, version, s.Builders, s.MaxAgents,
		time.Duration(s.Poll))
}

func (f *fakeBackend) DeleteProject(_ context.Context, name, by string) error {
	return f.record("remove project %s by %s", name, by)
}

func (f *fakeBackend) ProjectHistory(_ context.Context, name string) ([]ProjectChange, error) {
	return []ProjectChange{{ID: 1, Project: name, By: "ann", Changes: []SettingChange{{Field: "qa", From: "0", To: "2"}}}},
		f.record("history %s", name)
}

func (f *fakeBackend) TicketAgents(_ context.Context, run RunRef, key string) ([]AgentSession, error) {
	return []AgentSession{{Session: "s-1", Ticket: key, Role: "builder", Turns: 2}}, f.record("agents %s %s", run, key)
}

func (f *fakeBackend) TicketTracker(_ context.Context, run RunRef, key string) (TrackerTicket, error) {
	return TrackerTicket{Key: key, Title: "a title", Status: "In Review", AfterMerge: []string{"repair one row"}},
		f.record("tracker %s %s", run, key)
}

func (f *fakeBackend) AgentOutput(_ context.Context, session string, p Page) (OutputPage, error) {
	return OutputPage{Session: session, Items: []OutputItem{{ID: 5, Kind: "text", Text: "hello"}}, Next: 5},
		f.record("output %s after %d limit %d", session, p.After, p.Limit)
}

func (f *fakeBackend) RunLog(_ context.Context, run RunRef, p Page, lf LogFilter) (LogPage, error) {
	call := fmt.Sprintf("log %s after %d limit %d", run, p.After, p.Limit)
	if lf != (LogFilter{}) {
		call += fmt.Sprintf(" level %q ticket %q", lf.Level, lf.Ticket)
	}
	return LogPage{Lines: []LogLine{{ID: 9, Level: "WARN", Message: "slow"}}, Next: 9}, f.record("%s", call)
}

func TestServerRoutesProjectAndOutputCalls(t *testing.T) {
	tests := []struct {
		method, path, body string
		wantCall           string
		wantBody           string
	}{
		{"GET", "/projects", "", "projects", `"name":"afm"`},
		{"POST", "/projects", `{"name":"web","options":{"GitHubRepo":"o/web","Repo":"/web"}}`, "create project web o/web", `"name":"web"`},
		{"GET", "/projects/afm/settings", "", "", `"max_agents":8`},
		{"PUT", "/projects/afm/settings", `{"by":"ann","max_agents":9}`, "settings afm by ann at version 3: builders 3 max_agents 9 poll 1m0s",
			`"max_agents":9`},
		{"PUT", "/projects/afm/settings", `{"by":"ann","poll":"30s"}`, "settings afm by ann at version 3: builders 3 max_agents 8 poll 30s",
			`"poll":"30s"`},
		{"GET", "/projects/afm/history", "", "history afm", `"changes":[{"field":"qa","from":"0","to":"2"}]`},
		{"GET", "/tickets/DEV-9/agents?run=4", "", "agents 4 DEV-9", `"session":"s-1"`},
		{"GET", "/tickets/DEV-9/tracker?run=4", "", "tracker 4 DEV-9", `"after_merge":["repair one row"]`},
		{"GET", "/agents/s-1/output", "", "output s-1 after 0 limit 100", `"text":"hello"`},
		{"GET", "/agents/s-1/output?after=4&limit=2", "", "output s-1 after 4 limit 2", `"next":5`},
		{"GET", "/runs/4/log", "", "log 4 after 0 limit 100", `"level":"WARN"`},
		{"GET", "/runs/latest/log?after=3&limit=1000", "", "log latest after 3 limit 1000", `"message":"slow"`},
		{"GET", "/runs/4/log?level=warn&ticket=DEV-1", "", `log 4 after 0 limit 100 level "WARN" ticket "DEV-1"`, `"level":"WARN"`},
		{"GET", "/runs/4/log?level=&ticket=", "", "log 4 after 0 limit 100", `"level":"WARN"`},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			b := &fakeBackend{}
			ts := newTestServer(t, b)
			got := call(t, ts, tt.method, tt.path, tt.body)
			if got.code != http.StatusOK {
				t.Fatalf("status = %d, body %s", got.code, got.body)
			}
			if c := b.lastCall(); c != tt.wantCall {
				t.Fatalf("backend call = %q, want %q", c, tt.wantCall)
			}
			if !strings.Contains(got.body, tt.wantBody) {
				t.Fatalf("body %s does not contain %s", got.body, tt.wantBody)
			}
		})
	}
}

func TestGetProjectReturnsItOrNotFound(t *testing.T) {
	ts := newTestServer(t, &fakeBackend{})
	got := call(t, ts, "GET", "/projects/afm", "")
	if got.code != http.StatusOK || !strings.Contains(got.body, `"pack":"/packs/me"`) {
		t.Fatalf("GET /projects/afm = %d %s", got.code, got.body)
	}
	if got := call(t, ts, "GET", "/projects/nope", ""); got.code != http.StatusNotFound {
		t.Fatalf("GET /projects/nope = %d %s, want 404", got.code, got.body)
	}
	if got := call(t, ts, "GET", "/projects/nope/settings", ""); got.code != http.StatusNotFound {
		t.Fatalf("GET /projects/nope/settings = %d %s, want 404", got.code, got.body)
	}
}

func TestServerRefusesBadProjects(t *testing.T) {
	tests := []struct {
		name, body, want string
	}{
		{"not json", `{`, "read request"},
		{"no name", `{"options":{"GitHubRepo":"o/r","Repo":"/r"}}`, `"field":"name"`},
		{"a name with a slash", `{"name":"a/b","options":{"GitHubRepo":"o/r","Repo":"/r"}}`, `"field":"name"`},
		{"no GitHub repository", `{"name":"a","options":{"Repo":"/r"}}`, `"field":"github_repo"`},
		{"no repository", `{"name":"a","options":{"GitHubRepo":"o/r"}}`, `"field":"repo"`},
		{"a bad setting", `{"name":"a","options":{"GitHubRepo":"o/r","Repo":"/r","MaxAgents":2}}`, `"field":"max_agents"`},
		{"a dev build allowed", `{"name":"a","options":{"GitHubRepo":"o/r","Repo":"/r","AllowDevBuild":true}}`, `"field":"allow_dev_build"`},
		{"a plan approved for it", `{"name":"a","options":{"GitHubRepo":"o/r","Repo":"/r","AutoApprovePlan":true}}`, `"field":"auto_approve_plan"`},
		{"a builder pattern that could push", `{"name":"a","options":{"GitHubRepo":"o/r","Repo":"/r","BuilderAllow":["Bash(git push *)"]}}`,
			`"field":"builder_allow"`},
		{"a webhook in the clear", `{"name":"a","options":{"GitHubRepo":"o/r","Repo":"/r","Webhook":"http://hooks.example/x"}}`,
			`"field":"webhook"`},
		{"a negative review wait", `{"name":"a","options":{"GitHubRepo":"o/r","Repo":"/r","ReviewWait":-1}}`, `"field":"review_wait"`},
		{"an unknown merge order", `{"name":"a","options":{"GitHubRepo":"o/r","Repo":"/r","MergeOrder":"first"}}`, `"field":"merge_order"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBackend{}
			got := call(t, newTestServer(t, b), "POST", "/projects", tt.body)
			if got.code != http.StatusBadRequest || !strings.Contains(got.body, tt.want) {
				t.Fatalf("status %d, body %s; want 400 naming %s", got.code, got.body, tt.want)
			}
			if len(b.calls) != 0 {
				t.Fatalf("backend was called: %v", b.calls)
			}
		})
	}
}

func TestPutSettingsRefusesAnInvalidValueWithTheFieldAndReason(t *testing.T) {
	tests := []struct {
		name, body, field, reason string
	}{
		{"nobody", `{"max_agents":9}`, "by", "who"},
		{"a negative pool", `{"by":"ann","builders":-1}`, "builders", "negative"},
		{"too few agents", `{"by":"ann","max_agents":3}`, "max_agents", "at least 4"},
		{"no turn timeout", `{"by":"ann","turn_timeout":"0s"}`, "turn_timeout", "more than zero"},
		{"a duration that is not one", `{"by":"ann","poll":"soon"}`, "poll", "duration"},
		{"a number for a duration", `{"by":"ann","check_timeout":60}`, "check_timeout", "duration"},
		{"a string for a number", `{"by":"ann","qa":"two"}`, "qa", "whole number"},
		{"negative review rounds", `{"by":"ann","review_rounds":-2}`, "review_rounds", "negative"},
		{"negative max sandbox", `{"by":"ann","max_sandbox":-1}`, "max_sandbox", "negative"},
		{"a negative load cap", `{"by":"ann","load_cap":-1}`, "load_cap", "negative"},
		{"a negative memory floor", `{"by":"ann","memory_floor_mb":-1}`, "memory_floor_mb", "negative"},
		{"a CPU idle floor over 100", `{"by":"ann","cpu_idle_floor":101}`, "cpu_idle_floor", "0 to 100"},
		{"a negative CPU idle floor", `{"by":"ann","cpu_idle_floor":-5}`, "cpu_idle_floor", "0 to 100"},
		{"an unknown setting", `{"by":"ann","colour":"red"}`, "colour", "not a setting"},
		{"a dev build allowed", `{"by":"ann","allow_dev_build":true}`, "allow_dev_build", "tagged release"},
		{"a plan approved for it", `{"by":"ann","auto_approve_plan":true}`, "auto_approve_plan", "approves the plan"},
		{"not an object", `[1]`, "", "read request"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBackend{}
			e := refusal(t, call(t, newTestServer(t, b), "PUT", "/projects/afm/settings", tt.body))
			if e.Field != tt.field || !strings.Contains(e.Error, tt.reason) {
				t.Fatalf("answer %+v, want field %q and a reason with %q", e, tt.field, tt.reason)
			}
			if tt.field != "" && !strings.Contains(e.Reason, tt.reason) {
				t.Fatalf("reason %q does not say %q", e.Reason, tt.reason)
			}
			if len(b.calls) != 0 {
				t.Fatalf("backend was called: %v", b.calls)
			}
		})
	}
}

// refusal reads a 400's answer.
func refusal(t *testing.T, got answer) errorResponse {
	t.Helper()
	if got.code != http.StatusBadRequest {
		t.Fatalf("status %d, body %s; want 400", got.code, got.body)
	}
	var e errorResponse
	if err := json.Unmarshal([]byte(got.body), &e); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestPagesAreBounded(t *testing.T) {
	for _, q := range []string{"limit=0", "limit=1001", "limit=x", "after=-1", "after=x"} {
		b := &fakeBackend{}
		ts := newTestServer(t, b)
		for _, path := range []string{"/agents/s-1/output?", "/runs/4/log?"} {
			if got := call(t, ts, "GET", path+q, ""); got.code != http.StatusBadRequest {
				t.Errorf("GET %s%s = %d %s, want 400", path, q, got.code, got.body)
			}
		}
		if len(b.calls) != 0 {
			t.Fatalf("backend was called: %v", b.calls)
		}
	}
}

func TestLogLevelMustBeKnown(t *testing.T) {
	b := &fakeBackend{}
	ts := newTestServer(t, b)
	e := refusal(t, call(t, ts, "GET", "/runs/4/log?level=loud", ""))
	if e.Field != "level" {
		t.Fatalf("refusal = %+v, want one naming level", e)
	}
	if len(b.calls) != 0 {
		t.Fatalf("backend was called: %v", b.calls)
	}
}

func TestStartRunNamingAProjectTakesItsOptions(t *testing.T) {
	var got RunOptions
	b := &capturingBackend{fakeBackend: &fakeBackend{}, start: &got}
	ts := newTestServer(t, b)
	// Only the epic and team, and a flag given on top of the project.
	body := `{"ProjectName":"afm","Project":"Epic","Team":"DEV","Builders":2}`
	if a := call(t, ts, "POST", "/runs", body); a.code != http.StatusOK {
		t.Fatalf("POST /runs = %d %s", a.code, a.body)
	}
	if got.ProjectName != "afm" || got.GitHubRepo != "o/r" || got.Repo != "/repo" || got.Builders != 2 || got.MaxAgents != 8 {
		t.Fatalf("started with %+v; want the project's options under the request's", got)
	}
	if a := call(t, ts, "POST", "/runs", `{"ProjectName":"nope","Project":"Epic","Team":"DEV"}`); a.code != http.StatusNotFound {
		t.Fatalf("an unknown project: %d %s, want 404", a.code, a.body)
	}
	// The project's options still pass the run's checks.
	if a := call(t, ts, "POST", "/runs", `{"ProjectName":"afm","Team":"DEV"}`); a.code != http.StatusBadRequest ||
		!strings.Contains(a.body, "--project") {
		t.Fatalf("no epic: %d %s, want 400 naming --project", a.code, a.body)
	}
}

// Checks a run takes from its project are marked filled, so a continue reads
// them from the project again; checks the run gives are not.
func TestWithProjectMarksTheChecksItFills(t *testing.T) {
	t.Parallel()
	p := Project{Name: "afm", Options: RunOptions{Checks: []string{"make lint"}, StackChecks: []string{"make e2e"},
		ChecksFilled: false, StackChecksFilled: false}}
	got := RunOptions{}.WithProject(p, map[string]bool{})
	if !got.ChecksFilled || !got.StackChecksFilled {
		t.Errorf("the project's checks: filled = %t, %t; want both", got.ChecksFilled, got.StackChecksFilled)
	}
	given := RunOptions{Checks: []string{"make ci"}, StackChecks: []string{"make it"}, ChecksFilled: true, StackChecksFilled: true}
	got = given.WithProject(p, map[string]bool{"Checks": true, "StackChecks": true})
	if got.ChecksFilled || got.StackChecksFilled {
		t.Errorf("the run's own checks: filled = %t, %t; want neither", got.ChecksFilled, got.StackChecksFilled)
	}
}

func TestProjectsCannotKeepTheOptionsThatBypassAfmsRules(t *testing.T) {
	for field, why := range map[string]string{"AllowDevBuild": "tagged release", "AutoApprovePlan": "approves the plan"} {
		b := &fakeBackend{}
		body := `{"name":"a","options":{"GitHubRepo":"o/r","Repo":"/r","` + field + `":true}}`
		e := refusal(t, call(t, newTestServer(t, b), "POST", "/projects", body))
		if !strings.Contains(e.Reason, why) || !strings.Contains(e.Reason, "the run") {
			t.Fatalf("%s refused with %q, want why (%q) and where it can be set", field, e.Reason, why)
		}
		if len(b.calls) != 0 {
			t.Fatalf("backend was called: %v", b.calls)
		}
	}
}

func TestNewProjectReviewRoundsDefaultLikeTheCommandLine(t *testing.T) {
	tests := []struct {
		name, options string
		want          int
	}{
		{"left out", `{"GitHubRepo":"o/r","Repo":"/r"}`, 2},
		{"given as zero", `{"GitHubRepo":"o/r","Repo":"/r","ReviewRounds":0}`, 0},
		{"given", `{"GitHubRepo":"o/r","Repo":"/r","ReviewRounds":5}`, 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got Project
			b := &capturingBackend{fakeBackend: &fakeBackend{}, created: &got}
			if a := call(t, newTestServer(t, b), "POST", "/projects", `{"name":"web","options":`+tt.options+`}`); a.code != http.StatusOK {
				t.Fatalf("POST /projects = %d %s", a.code, a.body)
			}
			if got.Options.ReviewRounds != tt.want {
				t.Fatalf("review rounds = %d, want %d", got.Options.ReviewRounds, tt.want)
			}
		})
	}
}

func TestStartRunNamingAProjectKeepsWhatTheRunGives(t *testing.T) {
	const run = `"Project":"Epic","Team":"DEV"`
	tests := []struct {
		name, body string
		check      func(RunOptions) bool
	}{
		{"a number set back to zero", `{"ProjectName":"afm",` + run + `,"Builders":0,"MaxAgents":0}`,
			func(o RunOptions) bool { return o.Builders == 0 && o.MaxAgents == 0 && o.Repo == "/repo" }},
		{"review rounds set to zero", `{"ProjectName":"afm",` + run + `,"ReviewRounds":0}`,
			func(o RunOptions) bool { return o.ReviewRounds == 0 && o.Builders == 3 }},
		{"left out, the project's", `{"ProjectName":"afm",` + run + `}`,
			func(o RunOptions) bool { return o.ReviewRounds == 2 && o.Builders == 3 && o.MaxAgents == 8 }},
		{"a kept project's bypasses turned off", `{"ProjectName":"old",` + run + `,"AllowDevBuild":false,"AutoApprovePlan":false}`,
			func(o RunOptions) bool { return !o.AllowDevBuild && !o.AutoApprovePlan }},
		{"a kept project's bypasses never taken", `{"ProjectName":"old",` + run + `}`,
			func(o RunOptions) bool { return !o.AllowDevBuild && !o.AutoApprovePlan && o.Builders == 3 }},
		{"set on the run itself", `{"ProjectName":"afm",` + run + `,"AllowDevBuild":true,"AutoApprovePlan":true}`,
			func(o RunOptions) bool { return o.AllowDevBuild && o.AutoApprovePlan }},
		{"keys in any case, as Go reads JSON", `{"ProjectName":"afm",` + run + `,"builders":0}`,
			func(o RunOptions) bool { return o.Builders == 0 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got RunOptions
			b := &capturingBackend{fakeBackend: &fakeBackend{}, start: &got}
			if a := call(t, newTestServer(t, b), "POST", "/runs", tt.body); a.code != http.StatusOK {
				t.Fatalf("POST /runs = %d %s", a.code, a.body)
			}
			if !tt.check(got) {
				t.Fatalf("started with %+v", got)
			}
		})
	}
}

func TestClientSendsOnlyTheOptionsARunNamingAProjectGives(t *testing.T) {
	var got RunOptions
	b := &capturingBackend{fakeBackend: &fakeBackend{}, start: &got}
	c := newTestClient(t, b, testToken)
	o := RunOptions{ProjectName: "afm", Project: "Epic", Team: "DEV", Given: []string{"Builders", "ReviewRounds"}}
	if _, err := c.StartRun(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got.Builders != 0 || got.ReviewRounds != 0 || got.MaxAgents != 8 || got.Repo != "/repo" {
		t.Fatalf("started with %+v; want the given zeros and the project's other options", got)
	}
}

func TestPlanNamingAProjectTakesItsOptions(t *testing.T) {
	var got PlanOptions
	b := &capturingBackend{fakeBackend: &fakeBackend{}, plan: &got}
	ts := newTestServer(t, b)
	if a := call(t, ts, "POST", "/plans", `{"ProjectName":"afm","Mode":"show","Project":"Epic"}`); a.code != http.StatusOK {
		t.Fatalf("POST /plans = %d %s", a.code, a.body)
	}
	if got.GitHubRepo != "o/r" || got.Repo != "/repo" || got.ReadyState != "Todo" || got.Project != "Epic" ||
		!slices.Equal(got.BuilderAllow, []string{"Bash(npm *)"}) {
		t.Fatalf("planned with %+v; want the project's options", got)
	}
	if a := call(t, ts, "POST", "/plans", `{"ProjectName":"nope","Mode":"show"}`); a.code != http.StatusNotFound {
		t.Fatalf("an unknown project: %d %s, want 404", a.code, a.body)
	}
}

func TestPlanRefusesABuilderPatternThatCouldPush(t *testing.T) {
	b := &fakeBackend{}
	a := call(t, newTestServer(t, b), "POST", "/plans", `{"Mode":"make","Project":"Epic","BuilderAllow":["Bash(git push *)"]}`)
	if a.code != http.StatusBadRequest || !strings.Contains(a.body, "--builder-allow") || !strings.Contains(a.body, "git push") {
		t.Fatalf("POST /plans = %d %s, want 400 naming --builder-allow and why", a.code, a.body)
	}
	if len(b.calls) != 0 {
		t.Fatalf("backend was called: %v", b.calls)
	}
}

// capturingBackend keeps what a run or plan was started with.
type capturingBackend struct {
	*fakeBackend
	start   *RunOptions
	plan    *PlanOptions
	created *Project
}

func (c *capturingBackend) CreateProject(ctx context.Context, p Project) (Project, error) {
	if c.created != nil {
		*c.created = p
	}
	return c.fakeBackend.CreateProject(ctx, p)
}

func (c *capturingBackend) StartRun(ctx context.Context, o RunOptions) (Run, error) {
	if c.start != nil {
		*c.start = o
	}
	return c.fakeBackend.StartRun(ctx, o)
}

func (c *capturingBackend) Plan(ctx context.Context, o PlanOptions) (PlanResult, error) {
	if c.plan != nil {
		*c.plan = o
	}
	return c.fakeBackend.Plan(ctx, o)
}

func TestSettingsRoundTripThroughRunOptions(t *testing.T) {
	o := validRun()
	s := Settings{Builders: 5, QA: 3, Reviewers: 2, MaxAgents: 12, MaxSandbox: 6, TurnTimeout: Duration(time.Hour),
		CheckTimeout: Duration(time.Minute), ReviewRounds: 4, Poll: Duration(30 * time.Second),
		LoadCap: 20.5, MemoryFloorMB: 4096, CPUIdleFloor: 15}
	o = o.WithSettings(s)
	if got := o.Settings(); got != s {
		t.Fatalf("Settings() = %+v, want %+v", got, s)
	}
	if o.TimeCap != time.Hour || o.Poll != 30*time.Second || o.MaxSandbox != 6 || o.LoadCap != 20.5 || o.MemoryFloorMB != 4096 ||
		o.CPUIdleFloor != 15 {
		t.Fatalf("options %+v do not carry the settings", o)
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"turn_timeout":"1h0m0s"`) {
		t.Fatalf("JSON %s: want durations written as text", b)
	}
	var back Settings
	if err := json.Unmarshal(b, &back); err != nil || back != s {
		t.Fatalf("read back %+v, %v", back, err)
	}
}

func TestOverlayTakesOnlyWhatChanged(t *testing.T) {
	run := Settings{Builders: 2, MaxAgents: 8, Poll: Duration(time.Minute)}
	was := Settings{Builders: 0, MaxAgents: 8, Poll: Duration(time.Minute)}
	now := was
	if got := run.Overlay(was, now); got != run {
		t.Fatalf("nothing changed: %+v, want the run's own %+v", got, run)
	}
	now.MaxAgents = 10
	want := run
	want.MaxAgents = 10
	if got := run.Overlay(was, now); got != want {
		t.Fatalf("max_agents changed: %+v, want %+v", got, want)
	}
	if ch := was.Changes(now); len(ch) != 1 || ch[0] != (SettingChange{Field: "max_agents", From: "8", To: "10"}) {
		t.Fatalf("Changes = %+v", ch)
	}
}

// checkHistory wants the fake's one change: ann setting qa to 2.
func checkHistory(h []ProjectChange, err error) error {
	if err == nil && (len(h) != 1 || h[0].By != "ann" || h[0].Changes[0].To != "2") {
		err = fmt.Errorf("history = %+v", h)
	}
	return err
}

func TestClientCallsProjectAndOutputRoutes(t *testing.T) {
	ctx := context.Background()
	b := &fakeBackend{}
	c := newTestClient(t, b, testToken)
	steps := []struct {
		name string
		do   func() error
		want string
	}{
		{"projects", func() error { _, err := c.Projects(ctx); return err }, "projects"},
		{"create", func() error {
			_, err := c.CreateProject(ctx, Project{Name: "web", Options: RunOptions{GitHubRepo: "o/web", Repo: "/web"}})
			return err
		}, "create project web o/web"},
		{"settings", func() error {
			_, err := c.SetProjectSettings(ctx, "afm", "ann", map[string]any{"builders": 4})
			return err
		}, "settings afm by ann at version 3: builders 4 max_agents 8 poll 1m0s"},
		{"history", func() error { return checkHistory(c.ProjectHistory(ctx, "afm")) }, "history afm"},
		{"agents", func() error { _, err := c.TicketAgents(ctx, 4, "DEV-2"); return err }, "agents 4 DEV-2"},
		{"tracker", func() error { _, err := c.TicketTracker(ctx, 4, "DEV-2"); return err }, "tracker 4 DEV-2"},
		{"output", func() error { _, err := c.AgentOutput(ctx, "s-1", Page{After: 3, Limit: 7}); return err }, "output s-1 after 3 limit 7"},
		{"log", func() error { _, err := c.RunLog(ctx, Latest, Page{}, LogFilter{}); return err }, "log latest after 0 limit 100"},
		{"filtered log", func() error {
			_, err := c.RunLog(ctx, 4, Page{After: 2}, LogFilter{Level: "ERROR", Ticket: "DEV-2"})
			return err
		}, `log 4 after 2 limit 100 level "ERROR" ticket "DEV-2"`},
	}
	for _, s := range steps {
		if err := s.do(); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if got := b.lastCall(); got != s.want {
			t.Fatalf("%s: backend call = %q, want %q", s.name, got, s.want)
		}
	}
	p, err := c.Project(ctx, "afm")
	if err != nil || p.Pack != "/packs/me" || p.Version != 3 {
		t.Fatalf("Project = %+v, %v", p, err)
	}
	// A 404 is ErrNotFound again on this side, so a caller can tell it apart.
	if _, err := c.Project(ctx, "nope"); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "project nope") {
		t.Fatalf("a missing project: %v; want ErrNotFound with the server's message", err)
	}
	s, err := c.ProjectSettings(ctx, "afm")
	if err != nil || s.MaxAgents != 8 {
		t.Fatalf("ProjectSettings = %+v, %v", s, err)
	}
	_, err = c.SetProjectSettings(ctx, "afm", "ann", map[string]any{"max_agents": 2})
	var fe *FieldError
	if !errors.As(err, &fe) || fe.Field != "max_agents" {
		t.Fatalf("a refused setting: %v; want a FieldError naming max_agents", err)
	}
}
