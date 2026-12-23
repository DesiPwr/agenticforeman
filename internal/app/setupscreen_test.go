package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Each switch is at its default until set, then as set, with who set it;
// an unknown one is refused.
func TestSwitchesKeepWhatTheOperatorSet(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	got, err := f.b.Switches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(api.SwitchDefs) || got[0].Name != api.SwitchMerge || got[0].On || !got[1].On {
		t.Fatalf("switches = %+v; want every switch at its default: merging off, re-runs on", got)
	}
	if _, err := f.b.SetSwitch(ctx, api.SwitchRerun, false, "ann"); err != nil {
		t.Fatal(err)
	}
	got, _ = f.b.Switches(ctx)
	if got[1].On || got[1].By != "ann" || got[1].At == nil {
		t.Errorf("re-runs = %+v; want off, set by ann", got[1])
	}
	if switchOn(ctx, f.st, api.SwitchRerun) {
		t.Error("the scheduler reads re-runs as on after they were switched off")
	}
	if _, err := f.b.SetSwitch(ctx, "approve_plans", true, "ann"); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("an unknown switch: %v; want not found", err)
	}
}

// With automatic merging off, as it is until the operator turns it on, a
// ready pull request is a Merge item put to them.
func TestWithAutomaticMergingOffAReadyPullRequestIsAMergeItem(t *testing.T) {
	t.Parallel()
	k := newEveryKind(t)
	ctx := context.Background()
	if switchOn(ctx, k.st, api.SwitchMerge) {
		t.Fatal("automatic merging is on before anyone turned it on")
	}
	f, err := k.b.Feed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(f.Items, func(it api.FeedItem) bool { return it.Kind == "merge" && it.Ticket == "DEV-31" }) {
		t.Errorf("feed items = %+v; want DEV-31's ready pull request as a Merge item", f.Items)
	}
}

// With asking reviewers again switched on, a pull request still waiting
// on review has them asked again each time the wait passes.
func TestTheReaskSwitchAsksReviewersAgainEachWait(t *testing.T) {
	t.Parallel()
	f := reviewFixture(t)
	ctx := context.Background()
	f.prs.owners = "* @carol\n"
	now := time.Now()
	f.b.cfg.Now = func() time.Time { return now }
	if _, err := f.b.SetSwitch(ctx, api.SwitchReask, true, "ann"); err != nil {
		t.Fatal(err)
	}
	for _, step := range []time.Duration{2*time.Hour + time.Minute, time.Minute, 2*time.Hour + time.Minute} {
		now = now.Add(step)
		if err := f.b.watchPRs(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.prs.askedOf(); len(got) != 2 {
		t.Fatalf("asked %v; want twice, once per wait", got)
	}
}

// fakeProbes answer each connection's check from what they hold.
type fakeProbes struct {
	tracker, github, claude error
	mcp                     map[string]error
}

func (p *fakeProbes) probes() connProbes {
	return connProbes{
		Tracker: func(context.Context, pack.Pack) error { return p.tracker },
		GitHub:  func(context.Context) error { return p.github },
		Claude:  func(context.Context) error { return p.claude },
		MCP:     func(_ context.Context, _, server string) error { return p.mcp[server] },
	}
}

// Every connection is listed with a live state: the tracker, the code
// host, each MCP server the pack names and the operator's Claude session;
// a down one says what to do.
func TestConnectionsSayWhichAreDownAndWhatToDo(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.b.cfg.Pack.Tracker.Kind = pack.KindLinear
	f.b.cfg.Pack.Build.BuilderTools = []string{"mcp__jira__get_issue"}
	f.b.cfg.Pack.Review.GateTools = []string{"mcp__figma__get_file", "mcp__jira__search"}
	p := &fakeProbes{github: errors.New("not logged in"), mcp: map[string]error{"figma": errors.New("Failed to connect")}}
	f.b.cfg.Probes = p.probes()
	got, err := f.b.Connections(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	state := map[string]api.Connection{}
	for _, c := range got {
		names = append(names, c.Name)
		state[c.Name] = c
	}
	if want := []string{"tracker", "github", "mcp:figma", "mcp:jira", "claude"}; !slices.Equal(names, want) {
		t.Fatalf("connections = %v, want %v", names, want)
	}
	for name, up := range map[string]bool{"tracker": true, "github": false, "mcp:figma": false, "mcp:jira": true, "claude": true} {
		c := state[name]
		if (c.State == api.ConnUp) != up || c.CheckedAt.IsZero() || c.Label == "" {
			t.Errorf("%s = %+v; want up %v, with a label and when it was checked", name, c, up)
		}
		if !up && (c.Fix == "" || c.Detail == "") {
			t.Errorf("%s is down but says no fix or detail: %+v", name, c)
		}
	}
	if !strings.Contains(state["mcp:figma"].Fix, "VPN") {
		t.Errorf("figma's fix = %q; want it to ask for the VPN and the server", state["mcp:figma"].Fix)
	}
}

// addressedRepo makes a bare repository whose path ends in owner/name.git, its
// default branch base, holding files, as a repository address names one.
func addressedRepo(t *testing.T, base string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	remote := filepath.Join(dir, "acme", "gadgets.git")
	work := filepath.Join(dir, "work")
	for _, d := range []string{remote, work} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	run := func(cwd string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = cwd
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t",
			"GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run(remote, "init", "--bare", "-b", base)
	run(work, "init", "-b", base)
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(work, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run(work, "add", ".")
	run(work, "commit", "-m", "start")
	run(work, "remote", "add", "origin", remote)
	run(work, "push", "-u", "origin", base)
	return remote
}

// Adding a repo by its address clones it where afm keeps clones and reads
// its default branch, the checks its Makefile has and its test setup.
func TestInspectRepoReadsBaseChecksAndTestSetup(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	addr := addressedRepo(t, "trunk", map[string]string{
		"Makefile":       "lint:\n\tgolangci-lint run\ntest:\n\tgo test ./...\nbuild:\n\tgo build\n",
		"go.mod":         "module example.com/gadgets\n",
		"compose.yaml":   "services: {}\n",
		"README.md":      "gadgets\n",
		"docker-compose": "not a compose file\n",
	})
	got, err := f.b.InspectRepo(context.Background(), addr)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "gadgets" || got.GitHubRepo != "acme/gadgets" || got.Base != "trunk" {
		t.Errorf("inspection = %+v; want gadgets, acme/gadgets on trunk", got)
	}
	if !slices.Equal(got.Checks, []string{"make lint", "make test"}) || got.TestCommand != "go test -run {test} {package}" ||
		!slices.Equal(got.Compose, []string{"compose.yaml"}) {
		t.Errorf("inspection = %+v; want make lint and make test, the Go one-test command and compose.yaml", got)
	}
	if _, err := os.Stat(filepath.Join(got.Clone, "Makefile")); err != nil {
		t.Errorf("no clone at %s: %v", got.Clone, err)
	}
	again, err := f.b.InspectRepo(context.Background(), addr)
	if err != nil || again.Clone != got.Clone {
		t.Errorf("a second read = %+v, %v; want the same clone, kept", again, err)
	}
	bare := addressedRepo(t, "main", map[string]string{"README.md": "no make\n"})
	f.b.cfg.Clones = t.TempDir()
	none, err := f.b.InspectRepo(context.Background(), bare)
	if err != nil || len(none.Checks) != 0 || len(none.Notes) == 0 {
		t.Errorf("a repo with no Makefile = %+v, %v; want no checks and a note saying to give them", none, err)
	}
	var fe *api.FieldError
	if _, err := f.b.InspectRepo(context.Background(), filepath.Join(t.TempDir(), "nothing")); !errors.As(err, &fe) {
		t.Errorf("an address that is no repository: %v; want a field error on the address", err)
	}
}

// An address that does not name a repository inside the clones folder is
// refused, and a clone that fails leaves alone any directory it did not
// make: reading a repo never deletes the operator's files.
func TestInspectRepoTouchesNothingOutsideItsOwnClones(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	root := t.TempDir()
	f.b.cfg.Clones = filepath.Join(root, "clones")
	keep := func(path string) {
		t.Helper()
		if err := os.MkdirAll(path, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "notes.txt"), []byte("mine\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A directory already in the clones folder that is no clone: git refuses
	// to clone into it, and it must survive that.
	taken := filepath.Join(f.b.cfg.Clones, "acme", "taken")
	keep(taken)
	keep(filepath.Join(root, "precious"))
	for _, address := range []string{
		filepath.Join(root, "clones", "x", "..", ".."),
		"/nowhere/../..",
		"acme/..",
		"../precious",
		"https://example.com/acme/taken.git",
	} {
		var fe *api.FieldError
		if _, err := f.b.InspectRepo(context.Background(), address); !errors.As(err, &fe) {
			t.Errorf("address %q: %v; want a field error on the address", address, err)
		}
	}
	for _, path := range []string{filepath.Join(taken, "notes.txt"), filepath.Join(root, "precious", "notes.txt")} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s is gone after reading repos: %v", path, err)
		}
	}
}

// fakeMachine reads a fixed machine.
type fakeMachine struct{ m capacity.Machine }

func (f fakeMachine) Read(context.Context) (capacity.Machine, error) { return f.m, nil }

// Capacity holds each project's builder limits, at afm's defaults where
// it sets none, and what the machine allows now.
func TestCapacityListsEachProjectsLimitsAndTheMachine(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if _, err := f.st.CreateProject(ctx, store.Project{Name: "widgets", Options: `{"Builders":2,"GitHubRepo":"o/w"}`}); err != nil {
		t.Fatal(err)
	}
	f.b.cfg.Machine = fakeMachine{capacity.Machine{FreeMemory: 8 << 30, Load: 1, CPUIdle: 80}}
	got, err := f.b.Capacity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	floor, _ := capacity.IdleFloor(runtime.GOOS, 0, false, 0)
	want := api.ProjectLimits{Name: "widgets", Builders: 2, QA: 2, Reviewers: 1, MaxAgents: 6, CPUIdleFloor: floor, CPUIdleFloorDefault: true}
	if len(got.Projects) != 1 || got.Projects[0] != want {
		t.Errorf("projects = %+v; want widgets at 2 builders and the defaults", got.Projects)
	}
	if got.Machine.CPUs <= 0 || got.Machine.FreeMemoryMB != 8192 || !got.Machine.Room || got.Machine.LoadCap <= 0 {
		t.Errorf("machine = %+v; want its CPUs, 8192 MB free and room for one more", got.Machine)
	}
	f.b.cfg.Machine = fakeMachine{capacity.Machine{FreeMemory: 100 << 20, Load: 1, CPUIdle: 80}}
	if got, _ = f.b.Capacity(ctx); got.Machine.Room || got.Machine.Why == "" {
		t.Errorf("machine short of memory = %+v; want no room, saying why", got.Machine)
	}
}

// An epic's row says the prototype commit its requirements pin, for the
// Setup screen's list of documents followed.
func TestAnEpicRowSaysItsPinnedPrototype(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	pinned := strings.Replace(shopV10, "A cart holds items.", "A cart holds items, as the prototype at commit ff0a78ee shows.", 1)
	publishDoc(t, f.origin, pinned)
	gitIn(t, filepath.Dir(filepath.Dir(f.path)), "pull", "-q")
	if e := f.start(t); e.Prototype != "ff0a78ee" {
		t.Errorf("epic prototype = %q; want ff0a78ee", e.Prototype)
	}
}
