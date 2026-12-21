package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/linear"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/commandtracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/filetracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/githubtracker"
)

func noEnv(string) string { return "" }

// filePack writes a pack whose tracker is a file tracker in the pack's own
// tickets directory, with extra appended to its [tracker] section.
func filePack(t *testing.T, extra string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "tickets"), 0o750); err != nil {
		t.Fatal(err)
	}
	body := "[tracker]\nkind = \"file\"\ndir = \"tickets\"\nprefix = \"T\"\nteam = \"T\"\n" + extra +
		"\n[[setup]]\nname = \"Tickets\"\ninstructions = \"Write your tickets into tickets/.\"\n"
	if err := os.WriteFile(filepath.Join(dir, pack.FileName), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// linearPack is a pack naming Linear, as a team on Linear keeps.
func linearPack() pack.Pack {
	p := pack.Default()
	p.Tracker = pack.Tracker{Kind: pack.KindLinear, Team: "J"}
	return p
}

func TestOpenTracker(t *testing.T) {
	t.Parallel()
	if _, err := openTracker(pack.Default(), noEnv); !errors.Is(err, ErrNoGitHubRepo) {
		t.Errorf("no pack and no repository: %v, want ErrNoGitHubRepo", err)
	}
	tr, err := openTracker(pack.Default().ForRepo("o/web", ""), noEnv)
	if _, ok := tr.(*githubtracker.Tracker); err != nil || !ok {
		t.Errorf("no pack: %T, %v; want the repository's GitHub issues, with no Linear key needed", tr, err)
	}
	gh := pack.Pack{Tracker: pack.Tracker{Kind: pack.KindGitHub, Repo: "o/web", Prefix: "web"}}
	if _, err := openTracker(gh, noEnv); err == nil {
		t.Error("a GitHub tracker with a lower case prefix opened")
	}
	if _, err := openTracker(linearPack(), noEnv); !errors.Is(err, ErrNoLinearKey) {
		t.Errorf("Linear with no key: %v, want ErrNoLinearKey", err)
	}
	tr, err = openTracker(linearPack(), func(k string) string { return map[string]string{"LINEAR_API_KEY": "lin"}[k] })
	if _, ok := tr.(*linear.Client); err != nil || !ok {
		t.Errorf("Linear: %T, %v; want a Linear client", tr, err)
	}
	p, err := pack.Load(filePack(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	tr, err = openTracker(p, noEnv)
	if _, ok := tr.(*filetracker.Tracker); err != nil || !ok {
		t.Errorf("file: %T, %v; want a file tracker, with no Linear key needed", tr, err)
	}
	cmd := pack.Pack{Tracker: pack.Tracker{Kind: pack.KindCommand, Program: "/bin/true", Team: "J"}}
	tr, err = openTracker(cmd, noEnv)
	if _, ok := tr.(*commandtracker.Tracker); err != nil || !ok {
		t.Errorf("command: %T, %v; want a command tracker, with no Linear key needed", tr, err)
	}
	cmd.Tracker.Program = "relative"
	if _, err := openTracker(cmd, noEnv); err == nil {
		t.Error("a command tracker with a relative program opened")
	}
	if _, err := openTracker(pack.Pack{Tracker: pack.Tracker{Kind: "jira"}}, noEnv); err == nil {
		t.Error("an unknown tracker kind opened")
	}
}

// A server's Linear clients wait on one rate limit: Linear limits the API
// key, so a limit one meets holds them all.
func TestAServersLinearClientsShareOneRateLimit(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "afm.db")
	b := newBackend(seededStore(t, path), backendConfig{StorePath: path, Pack: linearPack(), Events: (&fakeEvents{}).source,
		PlanUsage: (&fakeUsage{answers: []usageAnswer{{weekly: 0.38}}}).read(time.Now)})
	t.Cleanup(b.Close)
	key := func(k string) string { return map[string]string{"LINEAR_API_KEY": "lin"}[k] }
	for range 2 {
		tr, err := openSharedTracker(b.cfg.Pack, key, b.cfg.Linear)
		c, ok := tr.(*linear.Client)
		if err != nil || !ok {
			t.Fatalf("openSharedTracker = %T, %v; want a Linear client", tr, err)
		}
		if c.Limiter() != b.cfg.Linear {
			t.Error("a server's Linear client has a rate limit of its own, want the server's")
		}
	}
	if b.cfg.Linear == nil {
		t.Error("a backend made without a limiter has none, want one of its own")
	}
}

// statusTracker answers ListReady and Statuses as told; nothing else.
type statusTracker struct {
	tracker.Tracker
	listErr   error
	statuses  []string
	statusErr error
	asked     tracker.Query
}

func (s *statusTracker) ListReady(_ context.Context, q tracker.Query) (tracker.ReadySet, error) {
	s.asked = q
	return tracker.ReadySet{}, s.listErr
}

func (s *statusTracker) Statuses(context.Context, string) ([]string, error) {
	return s.statuses, s.statusErr
}

func TestCheckPack(t *testing.T) {
	t.Parallel()
	p := pack.Pack{
		Tracker:  pack.Tracker{Kind: pack.KindCommand, Team: "J", Project: "Pay"},
		Statuses: pack.Statuses{Ready: "To Do", Building: "Doing", Review: "Review", Done: "Closed", QAFailed: "QA Failed"},
	}
	all := []string{"To Do", "Doing", "Review", "Closed", "QA Failed"}
	tests := []struct {
		name string
		tr   *statusTracker
		want []string
	}{
		{"passes", &statusTracker{statuses: all}, nil},
		{"unknown statuses", &statusTracker{statuses: []string{"To Do", "Closed"}},
			[]string{`building status "Doing" is not one of team J's statuses`, `in review status "Review"`, `QA failed status "QA Failed"`}},
		{"no ListReady", &statusTracker{listErr: errors.New("jira is down"), statuses: all},
			[]string{`ListReady of team J's "To Do" tickets`, "jira is down"}},
		{"no statuses", &statusTracker{statusErr: errors.New("forbidden")}, []string{"list team J's statuses", "forbidden"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertFailures(t, errors.Join(checkPack(context.Background(), p, tt.tr)...), tt.want)
			if !reflect.DeepEqual(tt.tr.asked, tracker.Query{Team: "J", Project: "Pay", State: "To Do"}) {
				t.Errorf("ListReady asked %+v, want the pack's team, project and ready status", tt.tr.asked)
			}
		})
	}
}

// assertFailures checks got says each of want, or is nil when want is empty.
func assertFailures(t *testing.T, got error, want []string) {
	t.Helper()
	if len(want) == 0 && got != nil {
		t.Errorf("checkPack = %v, want no failures", got)
	}
	for _, w := range want {
		if got == nil || !strings.Contains(got.Error(), w) {
			t.Errorf("checkPack = %v, want a failure saying %s", got, w)
		}
	}
}

func TestPackCheckPrintsSetupThenPasses(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	// A file pack needs nothing from the environment, so PackCheck's own
	// os.Getenv is safe here.
	if err := PackCheck(context.Background(), filePack(t, ""), &out); err != nil {
		t.Fatalf("packCheck: %v", err)
	}
	got := out.String()
	setup := strings.Index(got, "Tickets: Write your tickets into tickets/.")
	passed := strings.Index(got, "passed")
	if setup < 0 || passed < setup {
		t.Errorf("output = %q, want the setup steps, then that the checks passed", got)
	}
}

func TestPackCheckShowsASampleTicketsNames(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, extra string
		want        []string
	}{
		{name: "the pack's shapes",
			extra: "[git]\nbranch = \"{type}/{KEY}-{slug}\"\npr_title = \"{type}({scope}): {KEY} {summary}\"\ncommit = \"{type}({scope}): {summary} ({KEY})\"\n",
			want: []string{
				"T-123 \"fix(api): Unlock keeps the badge\"",
				"branch:  fix/T-123-unlock-keeps-the-badge",
				"title:   fix(api): T-123 Unlock keeps the badge",
				"commit:  type(scope): summary (KEY)",
			}},
		{name: "afm's own",
			want: []string{
				"branch:  afm/t-123-fix-api-unlock-keeps-the-badge",
				"title:   fix(api): Unlock keeps the badge (T-123)",
				"commit:  not set",
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := packCheck(context.Background(), filePack(t, tt.extra), noEnv, &composeConfig{}, &out); err != nil {
				t.Fatalf("packCheck: %v", err)
			}
			for _, want := range tt.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output lacks %q:\n%s", want, out.String())
				}
			}
		})
	}
}

func TestPackCheckNamesEachFailure(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	// A Linear pack with no key cannot even be asked.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, pack.FileName), []byte("[tracker]\nkind = \"linear\"\nteam = \"DEV\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := packCheck(context.Background(), dir, noEnv, &composeConfig{}, &out)
	if err == nil || !strings.Contains(err.Error(), "LINEAR_API_KEY") {
		t.Errorf("packCheck = %v, want a failure naming LINEAR_API_KEY", err)
	}
	if err := packCheck(context.Background(), t.TempDir(), noEnv, &composeConfig{}, &out); err == nil || !strings.Contains(err.Error(), "pack.toml") {
		t.Errorf("packCheck of no pack = %v, want a failure naming pack.toml", err)
	}
}

// A team keeps tickets in statuses the pack does not name, such as Backlog;
// they must not fail the check or the list.
func TestFilePackReadsTicketsInAnyStatus(t *testing.T) {
	t.Parallel()
	dir := filePack(t, "")
	ticket := "---\ntitle: Later\nstatus: Backlog\n---\nBuild it.\n\n## Acceptance criteria\n\n* It works\n"
	if err := os.WriteFile(filepath.Join(dir, "tickets", "T-1.md"), []byte(ticket), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := packCheck(context.Background(), dir, noEnv, &composeConfig{}, &out); err != nil {
		t.Errorf("packCheck with a Backlog ticket = %v, want it passed", err)
	}
}

func TestPackCheckAndServeRefuseRulesTooLarge(t *testing.T) {
	t.Parallel()
	dir := filePack(t, "")
	if err := os.Mkdir(filepath.Join(dir, "rules"), 0o750); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("x", pack.MaxRuleBytes+1)
	if err := os.WriteFile(filepath.Join(dir, "rules", "big.md"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	size, limit := strconv.Itoa(pack.MaxRuleBytes+1), strconv.Itoa(pack.MaxRuleBytes)
	var out bytes.Buffer
	if err := packCheck(context.Background(), dir, noEnv, &composeConfig{}, &out); err == nil || !strings.Contains(err.Error(), size) || !strings.Contains(err.Error(), limit) {
		t.Errorf("packCheck = %v, want a refusal naming %s bytes and the %s limit", err, size, limit)
	}
	home := t.TempDir()
	o := cli.ServeOptions{Addr: "127.0.0.1:0", Store: filepath.Join(home, "afm.db"), TokenFile: filepath.Join(home, "tok"), Pack: dir}
	if err := serve(context.Background(), o, noEnv, home); err == nil || !strings.Contains(err.Error(), size) {
		t.Errorf("serve = %v, want a refusal naming %s bytes", err, size)
	}
}

func TestPackCheckSaysTeamMustEqualPrefix(t *testing.T) {
	t.Parallel()
	dir := filePack(t, "")
	body := "[tracker]\nkind = \"file\"\ndir = \"tickets\"\nprefix = \"T\"\nteam = \"Eng\"\n"
	if err := os.WriteFile(filepath.Join(dir, pack.FileName), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := packCheck(context.Background(), dir, noEnv, &composeConfig{}, &out); err == nil || !strings.Contains(err.Error(), "must equal prefix") {
		t.Errorf("packCheck = %v, want it to say team must equal prefix", err)
	}
}

func TestLoadPackRefusesAFailingPack(t *testing.T) {
	t.Parallel()
	// The file tracker's directory is gone, so the tracker cannot open.
	dir := filePack(t, "")
	if err := os.Remove(filepath.Join(dir, "tickets")); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPack(context.Background(), dir, noEnv); err == nil || !strings.Contains(err.Error(), "tickets") {
		t.Errorf("loadPack = %v, want a refusal naming the missing tickets directory", err)
	}
	p, err := loadPack(context.Background(), filePack(t, "ready = \"Ready\"\n"), noEnv)
	if err != nil || p.Statuses.Ready != "Ready" {
		t.Errorf("loadPack = %+v, %v; want the pack, checked", p, err)
	}
}

// With no pack the server is as it was: Linear and the status names each
// call gives. With a pack, its status names are the ones used.
func TestBackendUsesThePacksStatusNames(t *testing.T) {
	t.Parallel()
	runOpts := cli.RunOptions{Project: "P", ReadyState: "Todo", InProgressState: "In Progress", ReviewState: "In Review", DoneState: "Done"}
	planOpts := cli.PlanOptions{Mode: cli.PlanMake, Project: "P", ReadyState: "Todo"}
	custom := pack.Pack{Dir: "/packs/acme", Tracker: pack.Tracker{Kind: pack.KindCommand},
		Statuses: pack.Statuses{Ready: "To Do", Building: "Doing", Review: "Code Review", Done: "Closed"}}
	tests := []struct {
		name     string
		p        pack.Pack
		wantRun  [4]string
		wantPlan string
	}{
		{"no pack", pack.Pack{}, [4]string{"Todo", "In Progress", "In Review", "Done"}, "Todo"},
		{"default pack", pack.Default(), [4]string{"Todo", "In Progress", "In Review", "Done"}, "Todo"},
		{"loaded pack", custom, [4]string{"To Do", "Doing", "Code Review", "Closed"}, "To Do"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newBackendFixture(t)
			f.b.cfg.Pack = tt.p
			var gotRun cli.RunOptions
			var gotPlan cli.PlanOptions
			f.b.start = func(_ context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
				gotRun = o
				return store.Run{}, nil, errors.New("stop here")
			}
			f.b.plan = func(_ context.Context, o cli.PlanOptions, _ io.Writer) error { gotPlan = o; return nil }
			_, _ = f.b.StartRun(context.Background(), runOpts)
			if _, err := f.b.Plan(context.Background(), planOpts); err != nil {
				t.Fatal(err)
			}
			got := [4]string{gotRun.ReadyState, gotRun.InProgressState, gotRun.ReviewState, gotRun.DoneState}
			if got != tt.wantRun || gotPlan.ReadyState != tt.wantPlan {
				t.Errorf("run states %q, plan state %q; want %q and %q", got, gotPlan.ReadyState, tt.wantRun, tt.wantPlan)
			}
		})
	}
}

// A run from a pack whose tracker is not Linear, or from no pack, needs no
// LINEAR_API_KEY: it gets past the key to the next refusal, the missing plan.
func TestRunFromAPackNeedsNoLinearKey(t *testing.T) {
	t.Parallel()
	p, err := pack.Load(filePack(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	o := cli.RunOptions{Project: "P", Team: "T", GitHubRepo: "o/r", Repo: t.TempDir(), Version: "v0.1.0"}
	_, _, err = prepare(context.Background(), o, p, noEnv, t.TempDir())
	if errors.Is(err, ErrNoLinearKey) || !errors.Is(err, ErrRefused) {
		t.Errorf("prepare = %v, want the no-plan refusal, not a missing Linear key", err)
	}
	_, _, err = prepare(context.Background(), o, pack.Default(), noEnv, t.TempDir())
	if errors.Is(err, ErrNoLinearKey) || !errors.Is(err, ErrRefused) {
		t.Errorf("prepare with no pack = %v, want the no-plan refusal: its tickets are o/r's issues", err)
	}
	_, _, err = prepare(context.Background(), o, linearPack(), noEnv, t.TempDir())
	if !errors.Is(err, ErrNoLinearKey) {
		t.Errorf("prepare with a Linear pack = %v, want ErrNoLinearKey", err)
	}
}

// A run that gets past its plan records the branch it builds on, for the
// run board, whether or not the rest of its start succeeds.
func TestPrepareRecordsTheRunsBase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p, err := pack.Load(filePack(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "afm.db")
	st := seededStore(t, path)
	r, err := st.CreateRun(ctx, store.Run{Epic: "P", StartedBy: "n", State: store.RunPlanned, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	savePlan(t, st, r)
	if err := st.ApprovePlan(ctx, r.ID, "n"); err != nil {
		t.Fatal(err)
	}
	dir := gitRepo(t, "o/r", "upstream")
	o := cli.RunOptions{Project: "P", Team: "T", GitHubRepo: "o/r", Repo: dir, Store: path, Base: "develop", Remote: "upstream",
		Worktrees: "/wt", Version: "v0.1.0"}
	_, _, _ = prepare(ctx, o, p, noEnv, t.TempDir())
	got, err := st.GetRun(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Base != "develop" {
		t.Errorf("Base = %q, want develop", got.Base)
	}
	// The run records its one repo whole.
	repos, err := st.RunRepos(ctx, r.ID)
	want := []store.RunRepo{{Repo: "o/r", Dir: dir, Remote: "upstream", Base: "develop", Worktrees: "/wt"}}
	if err != nil || !slices.Equal(repos, want) {
		t.Errorf("RunRepos = %+v, %v; want %+v", repos, err, want)
	}
	// Limits left out are recorded as the defaults the run enforces.
	if got.UsageMax != capacity.DefaultUsageMax || got.WeeklyCap != capacity.DefaultWeeklyCap {
		t.Errorf("limits = %v, %v; want the defaults", got.UsageMax, got.WeeklyCap)
	}
}

func TestAgentsGetThePacksRulesAndPlugins(t *testing.T) {
	t.Parallel()
	p := pack.Pack{Rules: []pack.Rule{{Name: "a.md", Text: "Test first."}}, PluginDirs: []string{"/pack/plugins/jira"}}
	cfg := runnerConfig("m", time.Minute, 0.5, p)
	if cfg.Rules != "Test first." || !slices.Equal(cfg.PluginDirs, p.PluginDirs) || cfg.Model != "m" || cfg.TimeCap != time.Minute || cfg.UsageMax != 0.5 {
		t.Errorf("runnerConfig = %+v", cfg)
	}
	if cfg := runnerConfig("", time.Minute, 0.5, pack.Default()); cfg.Rules != "" || cfg.PluginDirs != nil {
		t.Errorf("runnerConfig with no pack = %+v, want no rules or plugins", cfg)
	}
}

func TestServeRefusesAFailingPack(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, pack.FileName), []byte("[tracker]\nkind = \"linear\"\nteam = \"DEV\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	o := cli.ServeOptions{Addr: "127.0.0.1:0", Store: filepath.Join(dir, "afm.db"), TokenFile: filepath.Join(dir, "tok"), Pack: bad}
	err := serve(context.Background(), o, noEnv, dir)
	if err == nil || !strings.Contains(err.Error(), "fails its checks") || !strings.Contains(err.Error(), "LINEAR_API_KEY") {
		t.Errorf("serve = %v, want a refusal naming what failed", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "afm.db")); err == nil {
		t.Error("serve opened its store before checking the pack")
	}
}
