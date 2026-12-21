package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func (f *fakeBackend) UpdateProject(_ context.Context, name string, p Project, by string, version int64) (Project, error) {
	return p, f.record("update project %s by %s at version %d: repo %s github %s pack %s base %s checks %q", name, by, version,
		p.Options.Repo, p.Options.GitHubRepo, p.Pack, p.Options.Base, p.Options.Checks)
}

func TestPutProjectChangesOnlyTheFieldsItNames(t *testing.T) {
	tests := []struct {
		name, body, want string
	}{
		{"base and checks", `{"by":"ann","base":"develop","checks":["make lint","make test"]}`,
			`update project afm by ann at version 3: repo /repo github o/r pack /packs/me base develop checks ["make lint" "make test"]`},
		{"repo, GitHub repo and pack", `{"by":"ann","repo":"/src/afm","github_repo":"me/afm","pack":"/packs/other"}`,
			`update project afm by ann at version 3: repo /src/afm github me/afm pack /packs/other base main checks ["make lint" "make test"]`},
		{"no checks", `{"by":"ann","checks":[]}`,
			`update project afm by ann at version 3: repo /repo github o/r pack /packs/me base main checks []`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBackend{}
			got := call(t, newTestServer(t, b), "PUT", "/projects/afm", tt.body)
			if got.code != http.StatusOK {
				t.Fatalf("status = %d, body %s", got.code, got.body)
			}
			if c := b.lastCall(); c != tt.want {
				t.Fatalf("backend call = %q, want %q", c, tt.want)
			}
		})
	}
}

func TestPutProjectRefusesWithTheFieldAndReason(t *testing.T) {
	tests := []struct {
		name, body, field, reason string
	}{
		{"nobody", `{"base":"main"}`, "by", "who"},
		{"no repo", `{"by":"ann","repo":" "}`, "repo", "required"},
		{"no GitHub repo", `{"by":"ann","github_repo":""}`, "github_repo", "required"},
		{"no base branch", `{"by":"ann","base":""}`, "base", "required"},
		{"checks that are not a list", `{"by":"ann","checks":"make test"}`, "checks", "list"},
		{"an empty check", `{"by":"ann","checks":["make test"," "]}`, "checks", "empty"},
		{"a setting", `{"by":"ann","builders":3}`, "builders", "settings"},
		{"its name", `{"by":"ann","name":"web"}`, "name", "not a project field"},
		{"a pack that is not text", `{"by":"ann","pack":3}`, "pack", "text"},
		{"not an object", `[1]`, "", "read request"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBackend{}
			e := refusal(t, call(t, newTestServer(t, b), "PUT", "/projects/afm", tt.body))
			if e.Field != tt.field || !strings.Contains(e.Error, tt.reason) {
				t.Fatalf("answer %+v, want field %q and a reason with %q", e, tt.field, tt.reason)
			}
			if len(b.calls) != 0 {
				t.Fatalf("backend was called: %v", b.calls)
			}
		})
	}
}

// A project's other repos are its own field: a change replaces them, each
// with its folder, base and checks, and a bad one is refused by field.
func TestPutProjectChangesItsOtherRepos(t *testing.T) {
	b := &fakeBackend{}
	body := `{"by":"ann","other_repos":[{"GitHubRepo":"o/web","Repo":"/src/web","Base":"develop","Checks":["npm test"]}]}`
	got := call(t, newTestServer(t, b), "PUT", "/projects/afm", body)
	if got.code != http.StatusOK {
		t.Fatalf("status = %d, body %s", got.code, got.body)
	}
	var p Project
	if err := json.Unmarshal([]byte(got.body), &p); err != nil {
		t.Fatal(err)
	}
	want := []RepoOptions{{GitHubRepo: "o/web", Repo: "/src/web", Base: "develop", Checks: []string{"npm test"}}}
	if !reflect.DeepEqual(p.Options.OtherRepos, want) {
		t.Errorf("other repos = %+v, want %+v", p.Options.OtherRepos, want)
	}
	for _, bad := range []string{
		`{"by":"ann","other_repos":[{"GitHubRepo":"o/web"}]}`,
		`{"by":"ann","other_repos":[{"GitHubRepo":"o/r","Repo":"/src/r"}]}`,
		`{"by":"ann","other_repos":[{"GitHubRepo":"o/web","Repo":"/src/web","Checks":[" "]}]}`,
		`{"by":"ann","other_repos":"o/web"}`,
	} {
		if e := refusal(t, call(t, newTestServer(t, b), "PUT", "/projects/afm", bad)); e.Field != "other_repos" {
			t.Errorf("PUT %s: answer %+v, want other_repos refused", bad, e)
		}
	}
	was := fakeProject()
	now := was
	now.Options.OtherRepos = want
	if ch := was.Changes(now); len(ch) != 1 || ch[0].Field != "other_repos" || !strings.Contains(ch[0].To, "o/web") {
		t.Errorf("Changes = %+v, want other_repos changed to o/web", ch)
	}
}

func TestPutProjectOnAMissingProjectIsNotFound(t *testing.T) {
	got := call(t, newTestServer(t, &fakeBackend{}), "PUT", "/projects/nope", `{"by":"ann","base":"x"}`)
	if got.code != http.StatusNotFound {
		t.Fatalf("status = %d %s, want 404", got.code, got.body)
	}
}

func TestProjectChangesListWhatDiffers(t *testing.T) {
	was := fakeProject()
	now := was
	if ch := was.Changes(now); len(ch) != 0 {
		t.Fatalf("nothing changed: %+v", ch)
	}
	now.Pack, now.Options.Base, now.Options.Checks = "/packs/b", "develop", []string{"make test"}
	want := []SettingChange{
		{Field: "pack", From: "/packs/me", To: "/packs/b"},
		{Field: "base", From: "main", To: "develop"},
		{Field: "checks", From: `["make lint" "make test"]`, To: `["make test"]`},
	}
	if got := was.Changes(now); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("Changes = %+v, want %+v", got, want)
	}
}

// A project's own repo's name, description and stack are project fields,
// changed like its base and listed in its history.
func TestAProjectsRepoIsDescribed(t *testing.T) {
	p := fakeProject()
	got, by, err := applyProjectUpdate(p, []byte(`{"by":"ann","repo_name":"backend","repo_description":"The API, its jobs","repo_stack":"Go"}`))
	if err != nil || by != "ann" {
		t.Fatalf("applyProjectUpdate = %v, %q", err, by)
	}
	if got.Options.RepoName != "backend" || got.Options.RepoDescription != "The API, its jobs" || got.Options.RepoStack != "Go" {
		t.Fatalf("options = %+v, want the repo named, described and its stack", got.Options)
	}
	ch := p.Changes(got)
	if fmt.Sprint(ch) != fmt.Sprint([]SettingChange{{Field: "repo_name", To: "backend"}, {Field: "repo_description", To: "The API, its jobs"},
		{Field: "repo_stack", To: "Go"}}) {
		t.Errorf("Changes = %+v, want the three fields", ch)
	}
	was, now := got, got
	now.Options.OtherRepos = []RepoOptions{{GitHubRepo: "o/web", Repo: "/src/web", Name: "ui", Description: "The web app"}}
	was.Options.OtherRepos = []RepoOptions{{GitHubRepo: "o/web", Repo: "/src/web"}}
	if ch := was.Changes(now); len(ch) != 1 || !strings.Contains(ch[0].To, `name="ui"`) || !strings.Contains(ch[0].To, "The web app") {
		t.Errorf("Changes = %+v, want other_repos naming and describing o/web", ch)
	}
}

func TestClientUpdatesAProject(t *testing.T) {
	b := &fakeBackend{}
	c := newTestClient(t, b, testToken)
	if _, err := c.UpdateProject(context.Background(), "afm", "ann", map[string]any{"base": "develop"}); err != nil {
		t.Fatal(err)
	}
	if got := b.lastCall(); !strings.Contains(got, "by ann at version 3") || !strings.Contains(got, "base develop") {
		t.Fatalf("backend call = %q", got)
	}
}

func TestUsageLimitsAreSettings(t *testing.T) {
	tests := []struct {
		body, want string
	}{
		{`{"by":"ann","usage_max":0.7}`, `"usage_max":0.7`},
		{`{"by":"ann","weekly_cap":0.9}`, `"weekly_cap":0.9`},
		{`{"by":"ann","usage_max":0}`, `"usage_max":0`}, // 0 is the default
	}
	for _, tt := range tests {
		got := call(t, newTestServer(t, &fakeBackend{}), "PUT", "/projects/afm/settings", tt.body)
		if got.code != http.StatusOK || !strings.Contains(got.body, tt.want) {
			t.Fatalf("PUT %s = %d %s, want %s", tt.body, got.code, got.body, tt.want)
		}
	}
	refused := []struct {
		body, field, reason string
	}{
		{`{"by":"ann","usage_max":-0.1}`, "usage_max", "from 0 to 1"},
		{`{"by":"ann","usage_max":1.5}`, "usage_max", "from 0 to 1"},
		{`{"by":"ann","weekly_cap":-0.1}`, "weekly_cap", "from 0 to 1"},
		{`{"by":"ann","weekly_cap":"lots"}`, "weekly_cap", "a number"},
	}
	for _, tt := range refused {
		e := refusal(t, call(t, newTestServer(t, &fakeBackend{}), "PUT", "/projects/afm/settings", tt.body))
		if e.Field != tt.field || !strings.Contains(e.Reason, tt.reason) {
			t.Fatalf("PUT %s = %+v, want field %s with %q", tt.body, e, tt.field, tt.reason)
		}
	}
	o := validRun()
	o.WeeklyCap = 0.9
	s := o.Settings()
	if s.UsageMax != 0.8 || s.WeeklyCap != 0.9 {
		t.Fatalf("Settings() = %+v, want the usage limits", s)
	}
	s.UsageMax = 0.5
	if got := o.WithSettings(s); got.UsageMax != 0.5 || got.WeeklyCap != 0.9 {
		t.Fatalf("WithSettings = %+v", got)
	}
}

// A project whose usage_max is 0 runs and plans at the default, as the
// settings form says, rather than being refused at every start.
func TestAZeroUsageMaxStartsRunsAndPlansAtTheDefault(t *testing.T) {
	var run RunOptions
	var plan PlanOptions
	b := &capturingBackend{fakeBackend: &fakeBackend{}, start: &run, plan: &plan}
	ts := newTestServer(t, b)
	if a := call(t, ts, "POST", "/runs", `{"ProjectName":"zero","Project":"Epic","Team":"DEV"}`); a.code != http.StatusOK {
		t.Fatalf("POST /runs = %d %s, want the run started", a.code, a.body)
	}
	if run.UsageMax != 0.8 {
		t.Fatalf("run usage_max = %v, want the default 0.8", run.UsageMax)
	}
	if a := call(t, ts, "POST", "/plans", `{"ProjectName":"zero","Mode":"make","Project":"Epic"}`); a.code != http.StatusOK {
		t.Fatalf("POST /plans = %d %s", a.code, a.body)
	}
	if plan.UsageMax != 0.8 {
		t.Fatalf("plan usage_max = %v, want the default 0.8", plan.UsageMax)
	}
	// A run that gives its own limit keeps it.
	if a := call(t, ts, "POST", "/runs", `{"ProjectName":"zero","Project":"Epic","Team":"DEV","UsageMax":0.5}`); a.code != http.StatusOK ||
		run.UsageMax != 0.5 {
		t.Fatalf("POST /runs with 0.5 = %d %s, usage_max %v; want 0.5", a.code, a.body, run.UsageMax)
	}
}

func TestNewProjectTakesTheDefaultUsageMax(t *testing.T) {
	p, err := Project{Name: "a", Options: RunOptions{GitHubRepo: "o/r", Repo: "/r"}}.Prepare()
	if err != nil || p.Options.UsageMax != 0.8 {
		t.Fatalf("Prepare = %+v, %v; want usage_max 0.8", p.Options, err)
	}
	if p.Options.TimeCap != 90*time.Minute {
		t.Fatalf("turn timeout %s, want the default", p.Options.TimeCap)
	}
}
