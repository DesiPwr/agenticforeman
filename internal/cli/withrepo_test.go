package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

func TestRunAndStartTakeOtherRepos(t *testing.T) {
	web, err := filepath.Abs("../web")
	if err != nil {
		t.Fatal(err)
	}
	want := []api.RepoOptions{{GitHubRepo: "o/web", Repo: web, Base: "develop"}, {GitHubRepo: "o/docs", Repo: "/src/docs", Worktrees: "/wt/docs"}}
	flags := []string{"--project", "P", "--team", "T", "--github-repo", "o/r",
		"--with-repo", "o/web=../web,base=develop", "--with-repo", "o/docs=/src/docs,worktrees=/wt/docs"}
	if got := runWith(t, flags...); !reflect.DeepEqual(got.OtherRepos, want) {
		t.Fatalf("run other repos = %+v, want %+v", got.OtherRepos, want)
	}
	b := &apiBackend{}
	a, _, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), append([]string{"start"}, flags...)); code != exitOK {
		t.Fatalf("start: exit %d, stderr %q", code, stderr.String())
	}
	if !reflect.DeepEqual(b.start.OtherRepos, want) {
		t.Fatalf("start other repos = %+v, want %+v", b.start.OtherRepos, want)
	}
	// None given sends none, as before.
	if got := runWith(t, "--project", "P", "--team", "T", "--github-repo", "o/r"); got.OtherRepos != nil {
		t.Fatalf("no --with-repo sent %+v", got.OtherRepos)
	}
}

func TestStartWithAProjectReplacesItsOtherReposOnlyWhenGiven(t *testing.T) {
	b := &apiBackend{}
	a, _, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"start", "--use", "afm", "--project", "E", "--with-repo", "o/web=/src/web"}); code != exitOK {
		t.Fatalf("start: exit %d, stderr %q", code, stderr.String())
	}
	if len(b.start.OtherRepos) != 1 || b.start.OtherRepos[0].GitHubRepo != "o/web" {
		t.Fatalf("start other repos = %+v, want o/web", b.start.OtherRepos)
	}
}

func TestPlanTakesOtherRepos(t *testing.T) {
	b := &apiBackend{}
	app, _, stderr := planApp(t, b)
	args := []string{"plan", "--project", "P", "--team", "T", "--github-repo", "o/r", "--with-repo", "o/web=/src/web,remote=up"}
	if code := app.Run(context.Background(), args); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr())
	}
	want := []api.RepoOptions{{GitHubRepo: "o/web", Repo: "/src/web", Remote: "up"}}
	if !reflect.DeepEqual(b.plan.OtherRepos, want) {
		t.Fatalf("plan other repos = %+v, want %+v", b.plan.OtherRepos, want)
	}
}

func TestProjectAddKeepsOtherRepos(t *testing.T) {
	b := &apiBackend{}
	a, _, stderr := apiApp(t, b)
	args := []string{"project", "add", "orbit", "--github-repo", "o/api", "--repo", "/src/api", "--with-repo", "o/web=/src/web"}
	if code := a.Run(context.Background(), args); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	want := []api.RepoOptions{{GitHubRepo: "o/web", Repo: "/src/web"}}
	if !reflect.DeepEqual(b.created.Options.OtherRepos, want) {
		t.Fatalf("project other repos = %+v, want %+v", b.created.Options.OtherRepos, want)
	}
}

// A project's repos each carry a name, what they hold and their stack,
// which the architect routes tickets by.
func TestProjectAddDescribesEachRepo(t *testing.T) {
	b := &apiBackend{}
	a, _, stderr := apiApp(t, b)
	args := []string{"project", "add", "orbit", "--github-repo", "o/api", "--repo", "/src/api",
		"--repo-name", "backend", "--repo-description", "The API, its jobs and database", "--repo-stack", "Go",
		"--with-repo", "o/web=/src/web,name=ui,stack=Next.js,description=The web app, its pages"}
	if code := a.Run(context.Background(), args); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	o := b.created.Options
	if o.RepoName != "backend" || o.RepoDescription != "The API, its jobs and database" || o.RepoStack != "Go" {
		t.Errorf("own repo = %q %q %q, want it named, described and its stack", o.RepoName, o.RepoDescription, o.RepoStack)
	}
	want := []api.RepoOptions{{GitHubRepo: "o/web", Repo: "/src/web", Name: "ui", Stack: "Next.js", Description: "The web app, its pages"}}
	if !reflect.DeepEqual(o.OtherRepos, want) {
		t.Errorf("project other repos = %+v, want %+v", o.OtherRepos, want)
	}
}

func TestWithRepoRefusesBadValues(t *testing.T) {
	base := map[string][]string{
		"run":         {"run", "--project", "P", "--team", "T", "--github-repo", "o/r"},
		"start":       {"start", "--project", "P", "--team", "T", "--github-repo", "o/r"},
		"plan":        {"plan", "--project", "P", "--team", "T", "--github-repo", "o/r"},
		"project add": {"project", "add", "orbit", "--github-repo", "o/r"},
	}
	for cmd, line := range base {
		for _, bad := range [][]string{
			{"--with-repo", "o/web"},
			{"--with-repo", "web=/src/web"},
			{"--with-repo", "o/web="},
			{"--with-repo", "o/web=/src/web,colour=red"},
			{"--with-repo", "o/web=/src/web,base"},
			{"--with-repo", "o/web=/src/web", "--with-repo", "O/Web=/src/web2"},
			{"--with-repo", "o/r=/src/r"},
		} {
			t.Run(cmd+" "+strings.Join(bad, " "), func(t *testing.T) {
				b := &apiBackend{}
				a, _, stderr := apiApp(t, b)
				args := append(slices.Clone(line), bad...)
				if code := a.Run(context.Background(), args); code != exitUsage {
					t.Fatalf("exit %d, want %d; stderr %q", code, exitUsage, stderr.String())
				}
				if len(b.seen()) != 0 {
					t.Fatalf("API was called: %v", b.seen())
				}
				if !strings.Contains(stderr.String(), "--with-repo") {
					t.Fatalf("stderr %q does not name --with-repo", stderr.String())
				}
			})
		}
	}
}

func TestProjectListShowsEveryRepo(t *testing.T) {
	var out bytes.Buffer
	ps := []api.Project{
		{Name: "afm", Options: api.RunOptions{GitHubRepo: "o/r", Repo: "/r"}},
		{Name: "orbit", Options: api.RunOptions{GitHubRepo: "o/api", Repo: "/src/api",
			OtherRepos: []api.RepoOptions{{GitHubRepo: "o/web", Repo: "/src/web"}}}},
	}
	if err := writeProjects(&out, ps); err != nil {
		t.Fatal(err)
	}
	want := "afm  o/r  /r\norbit  o/api  /src/api  o/web  /src/web\n"
	if out.String() != want {
		t.Fatalf("list =\n%q\nwant\n%q", out.String(), want)
	}
}

// afm plan takes several repos as --repo owner/name=dir, repeated: the one
// --github-repo names, else the first, is the run's own; a plain folder
// is the run's own clone, as before.
func TestPlanTakesSeveralReposAsRepo(t *testing.T) {
	here, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		flags  []string
		gh     string
		repo   string
		others []api.RepoOptions
	}{
		{"first is the run's own", []string{"--repo", "o/api=/src/api", "--repo", "o/web=/src/web"},
			"o/api", "/src/api", []api.RepoOptions{{GitHubRepo: "o/web", Repo: "/src/web"}}},
		{"--github-repo picks the run's own", []string{"--github-repo", "o/web", "--repo", "o/api=/src/api", "--repo", "o/web=/src/web"},
			"o/web", "/src/web", []api.RepoOptions{{GitHubRepo: "o/api", Repo: "/src/api"}}},
		{"with --with-repo", []string{"--repo", "o/api=/src/api", "--with-repo", "o/web=/src/web"},
			"o/api", "/src/api", []api.RepoOptions{{GitHubRepo: "o/web", Repo: "/src/web"}}},
		{"a plain folder", []string{"--github-repo", "o/r", "--repo", "."}, "o/r", here, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &apiBackend{}
			app, _, stderr := planApp(t, b)
			if code := app.Run(context.Background(), append([]string{"plan", "--project", "P", "--team", "T"}, tt.flags...)); code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, stderr())
			}
			if b.plan.GitHubRepo != tt.gh || b.plan.Repo != tt.repo || !reflect.DeepEqual(b.plan.OtherRepos, tt.others) {
				t.Errorf("plan = %s %s %+v, want %s %s %+v", b.plan.GitHubRepo, b.plan.Repo, b.plan.OtherRepos, tt.gh, tt.repo, tt.others)
			}
		})
	}
}

func TestPlanRefusesBadRepos(t *testing.T) {
	for _, bad := range [][]string{
		{"--repo", "o/web="},
		{"--repo", "/a", "--repo", "/b"},
		{"--repo", "o/api=/src/api", "--repo", "O/API=/src/api2"},
		{"--repo", "o/api=/src/api", "--with-repo", "o/api=/src/api"},
	} {
		t.Run(strings.Join(bad, " "), func(t *testing.T) {
			b := &apiBackend{}
			a, _, stderr := apiApp(t, b)
			if code := a.Run(context.Background(), append([]string{"plan", "--project", "P", "--team", "T"}, bad...)); code != exitUsage {
				t.Fatalf("exit %d, want %d; stderr %q", code, exitUsage, stderr.String())
			}
			if len(b.seen()) != 0 {
				t.Fatalf("API was called: %v", b.seen())
			}
			if !strings.Contains(stderr.String(), "repo") {
				t.Fatalf("stderr %q does not name the repo", stderr.String())
			}
		})
	}
}
