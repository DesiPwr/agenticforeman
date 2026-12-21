package api

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestParseRepoSpec(t *testing.T) {
	cases := []struct {
		in      string
		want    RepoOptions
		wantErr string
	}{
		{in: "o/web=/src/web", want: RepoOptions{GitHubRepo: "o/web", Repo: "/src/web"}},
		{in: "o/web=/src/web,base=dev,remote=up,worktrees=/wt/web",
			want: RepoOptions{GitHubRepo: "o/web", Repo: "/src/web", Base: "dev", Remote: "up", Worktrees: "/wt/web"}},
		{in: " o/web = ../web ", want: RepoOptions{GitHubRepo: "o/web", Repo: "../web"}},
		// A description runs to the end, so it may hold commas.
		{in: "o/web=/src/web,name=ui,stack=Next.js,description=The web app, its pages and styles",
			want: RepoOptions{GitHubRepo: "o/web", Repo: "/src/web", Name: "ui", Stack: "Next.js", Description: "The web app, its pages and styles"}},
		{in: "o/web=/src/web,description=", wantErr: "description"},
		{in: "o/web", wantErr: "owner/name=dir"},
		{in: "=/src/web", wantErr: "owner/name"},
		{in: "web=/src/web", wantErr: "owner/name"},
		{in: "o/web=", wantErr: "folder"},
		{in: "o/web=/src/web,colour=red", wantErr: "colour"},
		{in: "o/web=/src/web,base", wantErr: "key=value"},
		{in: "o/web=/src/web,base=", wantErr: "base"},
	}
	for _, c := range cases {
		got, err := ParseRepoSpec(c.in)
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) || !strings.Contains(err.Error(), strings.TrimSpace(c.in)) {
				t.Errorf("ParseRepoSpec(%q) = %+v, %v; want an error naming the value and %q", c.in, got, err, c.wantErr)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("ParseRepoSpec(%q) = %+v, %v; want %+v", c.in, got, err, c.want)
		}
	}
}

func TestAllReposIsTheRunsOwnThenTheOthers(t *testing.T) {
	o := RunOptions{GitHubRepo: "o/api", Repo: "/src/api", Base: "main", Remote: "origin", Worktrees: "/wt/api", Checks: []string{"make test"},
		OtherRepos: []RepoOptions{{GitHubRepo: "o/web", Repo: "/src/web"}}}
	want := []RepoOptions{{GitHubRepo: "o/api", Repo: "/src/api", Base: "main", Remote: "origin", Worktrees: "/wt/api", Checks: []string{"make test"}},
		{GitHubRepo: "o/web", Repo: "/src/web"}}
	if got := o.AllRepos(); !reflect.DeepEqual(got, want) {
		t.Fatalf("AllRepos = %+v, want %+v", got, want)
	}
	o.RepoName, o.RepoDescription, o.RepoStack = "backend", "The API and its database", "Go"
	if got := o.AllRepos()[0]; got.Name != "backend" || got.Description != "The API and its database" || got.Stack != "Go" {
		t.Fatalf("AllRepos' own repo = %+v, want its name, description and stack", got)
	}
	if got := (RunOptions{}).AllRepos(); len(got) != 0 {
		t.Fatalf("no repo: AllRepos = %+v, want none", got)
	}
}

func TestValidateRefusesBadOtherRepos(t *testing.T) {
	for name, other := range map[string]RepoOptions{
		"no name":      {Repo: "/src/web"},
		"no folder":    {GitHubRepo: "o/web"},
		"the run's":    {GitHubRepo: "O/R", Repo: "/src/r"},
		"twice listed": {GitHubRepo: "o/web", Repo: "/src/web"},
	} {
		o := validRun()
		o.OtherRepos = []RepoOptions{other}
		if name == "twice listed" {
			o.OtherRepos = append(o.OtherRepos, other)
		}
		if err := o.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Validate = %v, want ErrInvalid", name, err)
		}
	}
	o := validRun()
	o.OtherRepos = []RepoOptions{{GitHubRepo: "o/web", Repo: "/src/web"}}
	if err := o.Validate(); err != nil {
		t.Fatalf("a good other repo: Validate = %v", err)
	}
}

func TestATwoRepoProjectRoundTrips(t *testing.T) {
	p := fakeProject()
	p.Options.OtherRepos = []RepoOptions{{GitHubRepo: "o/web", Repo: "/src/web", Base: "dev"}}
	p, err := p.Prepare()
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var back Project
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Options.OtherRepos, p.Options.OtherRepos) {
		t.Fatalf("other repos read back as %+v, want %+v", back.Options.OtherRepos, p.Options.OtherRepos)
	}
	if len(back.Repos) != 2 || back.Repos[0].GitHubRepo != "o/r" || back.Repos[1].GitHubRepo != "o/web" || back.Repos[1].Base != "dev" {
		t.Fatalf("repos = %+v, want the project's own then o/web", back.Repos)
	}
}

func TestAnExistingProjectReadsBackAsOneRepo(t *testing.T) {
	// A project kept before projects held several repos has no OtherRepos.
	b, err := json.Marshal(fakeProject())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "OtherRepos") {
		t.Fatalf("a one-repo project sends OtherRepos: %s", b)
	}
	var back Project
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if len(back.Repos) != 1 || back.Repos[0].GitHubRepo != "o/r" || back.Repos[0].Repo != "/repo" {
		t.Fatalf("repos = %+v, want its one repo", back.Repos)
	}
}

func TestPrepareRefusesBadOtherRepos(t *testing.T) {
	p := fakeProject()
	p.Options.OtherRepos = []RepoOptions{{GitHubRepo: "o/web"}}
	if _, err := p.Prepare(); err == nil {
		t.Fatal("Prepare kept an other repo with no folder")
	}
}

func TestPlanWithProjectTakesItsBase(t *testing.T) {
	p := fakeProject()
	p.Options.Base, p.Options.Remote = "master", "upstream"
	if got := (PlanOptions{}).WithProject(p); got.Base != "master" || got.Remote != "upstream" {
		t.Fatalf("plan took %s/%s, want the project's upstream/master", got.Remote, got.Base)
	}
	if got := (PlanOptions{Base: "dev"}).WithProject(p); got.Base != "dev" {
		t.Fatalf("plan took base %s, want its own dev", got.Base)
	}
}

func TestPlanWithProjectTakesItsOtherRepos(t *testing.T) {
	p := fakeProject()
	p.Options.OtherRepos = []RepoOptions{{GitHubRepo: "o/web", Repo: "/src/web"}}
	if got := (PlanOptions{}).WithProject(p); len(got.OtherRepos) != 1 || got.OtherRepos[0].GitHubRepo != "o/web" {
		t.Fatalf("plan took %+v, want the project's other repos", got.OtherRepos)
	}
	own := []RepoOptions{{GitHubRepo: "o/docs", Repo: "/src/docs"}}
	if got := (PlanOptions{OtherRepos: own}).WithProject(p); !reflect.DeepEqual(got.OtherRepos, own) {
		t.Fatalf("plan took %+v, want its own other repos", got.OtherRepos)
	}
}
