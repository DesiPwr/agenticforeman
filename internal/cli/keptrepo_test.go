package cli

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// sent are the API calls besides the lookup of the project kept for
// --github-repo, which afm plan, run and start make first.
func sent(calls []string) []string {
	return slices.DeleteFunc(slices.Clone(calls), func(c string) bool { return c == "projects" })
}

// A plan for a GitHub repo a kept project keeps takes that project, its
// folder included (the server fills it in), wherever afm is run from, and
// says so.
func TestPlanUsesTheProjectKeptForItsGitHubRepo(t *testing.T) {
	b := &apiBackend{}
	app, stdout, stderr := planApp(t, b)
	if code := app.Run(context.Background(), []string{"plan", "--github-repo", "O/AFM", "--ticket", "XY-1"}); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr())
	}
	if b.plan.ProjectName != "afm" || b.plan.Repo != "/r" || b.plan.Team != "DEV" {
		t.Errorf("plan project %q in %q, team %q; want afm's, in its folder /r", b.plan.ProjectName, b.plan.Repo, b.plan.Team)
	}
	if !strings.Contains(stdout(), "Using project afm") || !strings.Contains(stdout(), "/r") {
		t.Errorf("stdout %q does not say which project and folder it used", stdout())
	}
}

// A folder given still wins over the project's: the server then refuses
// it if its remote is another repo.
func TestPlanKeepsTheFolderGivenOverTheKeptProjects(t *testing.T) {
	b := &apiBackend{}
	app, stdout, stderr := planApp(t, b)
	if code := app.Run(context.Background(), []string{"plan", "--github-repo", "o/afm", "--repo", "/mine"}); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr())
	}
	if b.plan.ProjectName != "afm" || b.plan.Repo != "/mine" {
		t.Errorf("plan project %q in %q, want afm in /mine", b.plan.ProjectName, b.plan.Repo)
	}
	if !strings.Contains(stdout(), "folder /mine") {
		t.Errorf("stdout %q does not name the folder given", stdout())
	}
}

// A repo no project keeps plans as before, from the folder afm runs in.
func TestPlanWithoutAKeptProjectUsesTheCurrentFolder(t *testing.T) {
	b := &apiBackend{}
	app, stdout, stderr := planApp(t, b)
	if code := app.Run(context.Background(), []string{"plan", "--project", "P", "--team", "T", "--github-repo", "o/other"}); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr())
	}
	here, err := absolute(".")
	if err != nil {
		t.Fatal(err)
	}
	if b.plan.ProjectName != "" || b.plan.Repo != here || strings.Contains(stdout(), "Using project") {
		t.Errorf("plan project %q in %q, stdout %q; want none, in %s", b.plan.ProjectName, b.plan.Repo, stdout(), here)
	}
}

func TestPlanTakesTheNamedProjectFlag(t *testing.T) {
	b := &apiBackend{}
	app, _, stderr := planApp(t, b)
	if code := app.Run(context.Background(), []string{"plan", "--named-project", "afm", "--ticket", "XY-4166"}); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr())
	}
	if b.plan.ProjectName != "afm" || b.plan.Repo != "/r" || b.plan.GitHubRepo != "o/afm" || b.plan.Mode != PlanMake {
		t.Errorf("plan = %+v, want afm's repo and folder", b.plan)
	}
	if slices.Contains(b.seen(), "projects") {
		t.Errorf("API calls = %q, want no lookup with the project named", b.seen())
	}
}

// afm run and afm start take the project kept for their GitHub repo too.
func TestRunUsesTheProjectKeptForItsGitHubRepo(t *testing.T) {
	for _, cmd := range []string{"run", "start"} {
		b := &apiBackend{ended: "finished"}
		a, stdout, stderr := apiApp(t, b)
		if code := a.Run(context.Background(), []string{cmd, "--project", "P", "--github-repo", "o/afm"}); code != exitOK {
			t.Fatalf("afm %s: exit %d, stderr %q", cmd, code, stderr.String())
		}
		if b.start.ProjectName != "afm" || b.start.Repo != "/r" || b.start.Team != "DEV" {
			t.Errorf("afm %s: project %q in %q, team %q; want afm's, in /r", cmd, b.start.ProjectName, b.start.Repo, b.start.Team)
		}
		if !strings.Contains(stdout.String(), "Using project afm") {
			t.Errorf("afm %s: stdout %q does not say which project it used", cmd, stdout.String())
		}
	}
	if got := runWith(t, "--named-project", "afm", "--project", "P"); got.ProjectName != "afm" {
		t.Errorf("--named-project sent project %q, want afm", got.ProjectName)
	}
}
