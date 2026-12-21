package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/servers"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/githubtracker"
)

func TestTheGitHubWorkflowIsThePacksStatuses(t *testing.T) {
	t.Parallel()
	p := pack.Default()
	p.Statuses.QAFailed, p.Statuses.Closed = "QA Failed", []string{"WONT DO"}
	got := githubConfig(p)
	if !slices.Equal(got.Statuses, []string{"Todo", "In Progress", "In Review", "QA Failed"}) || got.Done != "Done" ||
		!slices.Equal(got.Closed, []string{"WONT DO"}) {
		t.Errorf("githubConfig = %+v", got)
	}
	p.Statuses.Review = "Done"
	if got := githubConfig(p); slices.Contains(got.Statuses, "Done") {
		t.Errorf("the done status is an open one too: %+v", got.Statuses)
	}
}

func TestAServerWithNoPackRoutesGitHubTicketsByItsProjects(t *testing.T) {
	t.Parallel()
	st := storeKeeping(t, map[string]api.RunOptions{
		"web": {GitHubRepo: "acme/web"}, "api": {GitHubRepo: "acme/api", Team: "SRV"}, "none": {},
	})
	ctx := context.Background()
	tr, err := openServerTracker(pack.Default(), noEnv, nil, st)
	if _, ok := tr.(*githubtracker.Router); err != nil || !ok {
		t.Fatalf("openServerTracker = %T, %v; want a router", tr, err)
	}
	resolve := keptRepoOf(st)
	for prefix, want := range map[string]string{"WEB": "acme/web", "SRV": "acme/api"} {
		if got, err := resolve(ctx, prefix); err != nil || got != want {
			t.Errorf("resolve(%s) = %q, %v; want %s", prefix, got, err, want)
		}
	}
	for _, prefix := range []string{"API", "NONE", ""} {
		if _, err := resolve(ctx, prefix); !errors.Is(err, tracker.ErrNotFound) {
			t.Errorf("resolve(%q) = %v, want ErrNotFound", prefix, err)
		}
	}
	tr, err = openServerTracker(pack.Default().ForRepo("acme/web", ""), noEnv, nil, st)
	if _, ok := tr.(*githubtracker.Tracker); err != nil || !ok {
		t.Errorf("a pack naming its repo: %T, %v; want one repository's tracker", tr, err)
	}
	if _, err := openServerTracker(linearPack(), noEnv, nil, st); !errors.Is(err, ErrNoLinearKey) {
		t.Errorf("a Linear pack: %v, want ErrNoLinearKey", err)
	}
}

// storeKeeping is a store keeping a project of each name, with its options.
func storeKeeping(t *testing.T, projects map[string]api.RunOptions) *store.Store {
	t.Helper()
	st := seededStore(t, filepath.Join(t.TempDir(), "afm.db"))
	for name, o := range projects {
		body, err := json.Marshal(o)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.CreateProject(context.Background(), store.Project{Name: name, Options: string(body)}); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

type failingProjects struct{}

func (failingProjects) ListProjects(context.Context) ([]store.Project, error) {
	return nil, errors.New("store gone")
}

func TestARoutedRepoFailsWhenTheProjectsCannotBeRead(t *testing.T) {
	t.Parallel()
	if _, err := keptRepoOf(failingProjects{})(context.Background(), "WEB"); err == nil || !strings.Contains(err.Error(), "store gone") {
		t.Errorf("resolve = %v, want the store's error", err)
	}
}

func TestTheTrackerConnectionOfAServerWithNoPackIsGhsLogin(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ghDown := errors.New("gh is logged out")
	pr := connProbes{
		Tracker: func(context.Context, pack.Pack) error { return errors.New("read the tracker") },
		GitHub:  func(context.Context) error { return ghDown },
	}
	if err := trackerCheck(pack.Default(), pr)(ctx); !errors.Is(err, ghDown) {
		t.Errorf("no pack: %v, want gh's login checked", err)
	}
	if err := trackerCheck(pack.Default().ForRepo("o/r", ""), pr)(ctx); err == nil || errors.Is(err, ghDown) {
		t.Errorf("a named repo: %v, want its tickets read", err)
	}
	if fix := trackerFix(pack.Default()); !strings.Contains(fix, "gh auth login") {
		t.Errorf("no pack's fix = %q, want gh auth login", fix)
	}
	if fix := trackerFix(linearPack()); !strings.Contains(fix, "LINEAR_API_KEY") {
		t.Errorf("Linear's fix = %q", fix)
	}
}

func TestSetupChecksTheTrackersRepository(t *testing.T) {
	t.Parallel()
	names := func(p pack.Pack) []string {
		var out []string
		for _, n := range ownNeeds(p, servers.Server{}, noEnv, setupDeps{}) {
			out = append(out, n.Name)
		}
		return out
	}
	p := pack.Default().ForRepo("acme/tickets", "")
	if got := names(p); !slices.Contains(got, "GitHub account reaches the tracker's acme/tickets") || slices.ContainsFunc(got, func(n string) bool {
		return strings.Contains(n, "LINEAR_API_KEY")
	}) {
		t.Errorf("needs = %v; want the repository checked and no Linear key", got)
	}
	if got := names(pack.Default()); slices.ContainsFunc(got, func(n string) bool { return strings.Contains(n, "tracker's") }) {
		t.Errorf("no pack's needs = %v; want only gh's login", got)
	}
	if got := names(linearPack()); !slices.Contains(got, "LINEAR_API_KEY set for the tracker") {
		t.Errorf("Linear's needs = %v", got)
	}
}
