package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// crewPack is a pack whose crew starts three builders, so it needs a cap of
// at least six agents.
func crewPack(dir string) pack.Pack {
	p := pack.Default()
	p.Dir = dir
	p.Statuses.Ready, p.Statuses.Done = "Ready", "Shipped"
	p.Crew = map[string]int{"builder_min": 3, "builder_max": 4}
	return p
}

func withPacks(f *backendFixture) {
	f.b.cfg.LoadPack = func(_ context.Context, dir string) (pack.Pack, error) {
		if dir == "/bad" {
			return pack.Pack{}, errors.New("pack /bad fails its checks")
		}
		return crewPack(dir), nil
	}
}

func checked(t *testing.T, p api.Project) api.Project {
	t.Helper()
	p, err := p.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBackendKeepsProjects(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	ctx := context.Background()
	if ps, err := f.b.Projects(ctx); err != nil || len(ps) != 0 {
		t.Fatalf("Projects before any = %+v, %v", ps, err)
	}
	afm := checked(t, api.Project{Name: "afm", Pack: "/packs/me", Options: api.RunOptions{GitHubRepo: "o/r", Repo: "/r", Checks: []string{"make test"}}})
	got, err := f.b.CreateProject(ctx, afm)
	if err != nil || got.Name != "afm" || got.CreatedAt.IsZero() {
		t.Fatalf("CreateProject = %+v, %v", got, err)
	}
	if _, err := f.b.CreateProject(ctx, afm); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("a second afm: %v, want a conflict", err)
	}
	bad := afm
	bad.Name, bad.Pack = "other", "/bad"
	if _, err := f.b.CreateProject(ctx, bad); err == nil {
		t.Fatal("a pack that fails its checks: want a refusal")
	} else if fe, ok := api.AsFieldError(err); !ok || fe.Field != "pack" {
		t.Fatalf("a pack that fails its checks: %v, want a refusal naming pack", err)
	}
	// Three builders to start with need six agents; the pack decides that.
	tight := afm
	tight.Name, tight.Options.MaxAgents = "tight", 5
	if _, err := f.b.CreateProject(ctx, tight); err == nil || !strings.Contains(err.Error(), "max_agents") {
		t.Fatalf("pools the pack cannot fill: %v, want a refusal naming max_agents", err)
	}
	p, err := f.b.Project(ctx, "afm")
	if err != nil || p.Pack != "/packs/me" || p.Options.GitHubRepo != "o/r" || p.Options.Checks[0] != "make test" {
		t.Fatalf("Project = %+v, %v", p, err)
	}
	if _, err := f.b.Project(ctx, "nope"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("a missing project: %v, want not found", err)
	}
	if ps, err := f.b.Projects(ctx); err != nil || len(ps) != 1 {
		t.Fatalf("Projects = %+v, %v; want afm alone", ps, err)
	}
}

// startFake makes b.start record what it was given and build until stopped.
func startFake(t *testing.T, f *backendFixture) (*cli.RunOptions, chan struct{}) {
	t.Helper()
	var got cli.RunOptions
	built := make(chan struct{})
	f.b.start = func(ctx context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
		got = o
		r, err := f.st.CreateRun(ctx, store.Run{Epic: o.Project, StartedBy: "n", State: "running", Repo: o.GitHubRepo})
		return r, func(ctx context.Context) error {
			close(built)
			<-ctx.Done()
			return errors.Join(ctx.Err(), f.st.SetRunState(context.WithoutCancel(ctx), r.ID, "stopped"))
		}, err
	}
	return &got, built
}

func TestBackendRunsAProjectWithItsPack(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	ctx := context.Background()
	if _, err := f.b.CreateProject(ctx, checked(t, api.Project{Name: "afm", Pack: "/packs/me",
		Options: api.RunOptions{GitHubRepo: "o/r", Repo: "/r"}})); err != nil {
		t.Fatal(err)
	}
	got, built := startFake(t, f)
	r, err := f.b.StartRun(ctx, cli.RunOptions{ProjectName: "afm", Pack: "/packs/me", Project: "Next", GitHubRepo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	<-built
	if got.ReadyState != "Ready" || got.DoneState != "Shipped" {
		t.Fatalf("run options %+v; want the project pack's status names", *got)
	}
	// A settings change reaches the project's running run as an event
	// naming who changed what.
	p, _ := f.b.Project(ctx, "afm")
	s := p.Options.Settings()
	s.MaxAgents = 9
	if _, err := f.b.SetProjectSettings(ctx, "afm", s, "ann", p.Version); err != nil {
		t.Fatalf("SetProjectSettings: %v", err)
	}
	evs, err := f.st.ListSubjectEvents(ctx, r.ID, "afm", api.EventSettingsChanged)
	if err != nil || len(evs) != 1 {
		t.Fatalf("settings events in the run = %+v, %v; want one", evs, err)
	}
	var body api.SettingsChanged
	if err := json.Unmarshal([]byte(evs[0].Body), &body); err != nil {
		t.Fatal(err)
	}
	if body.By != "ann" || len(body.Changes) != 1 || body.Changes[0].Field != "max_agents" || body.Changes[0].To != "9" {
		t.Fatalf("event body %+v; want ann changing max_agents to 9", body)
	}
	if _, err := f.b.StartRun(ctx, cli.RunOptions{ProjectName: "afm", Pack: "/bad", Project: "X", GitHubRepo: "o/r"}); err == nil {
		t.Fatal("a run with a pack that fails its checks: want a refusal")
	}
}

func TestBackendSetProjectSettings(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	ctx := context.Background()
	if _, err := f.b.CreateProject(ctx, checked(t, api.Project{Name: "afm", Pack: "/packs/me",
		Options: api.RunOptions{GitHubRepo: "o/r", Repo: "/r", MaxAgents: 8}})); err != nil {
		t.Fatal(err)
	}
	p, _ := f.b.Project(ctx, "afm")
	s := p.Options.Settings()
	s.Poll = api.Duration(30 * time.Second)
	got, err := f.b.SetProjectSettings(ctx, "afm", s, "ann", p.Version)
	if err != nil || got != s {
		t.Fatalf("SetProjectSettings = %+v, %v", got, err)
	}
	after, _ := f.b.Project(ctx, "afm")
	if after.Options.Poll != 30*time.Second || after.UpdatedBy != "ann" || after.Options.GitHubRepo != "o/r" || after.Version != p.Version+1 {
		t.Fatalf("project after = %+v; want the new poll kept, by ann, the rest unchanged, at the next version", after)
	}
	bad := s
	bad.MaxAgents = 5 // under the pack's three starting builders
	if _, err := f.b.SetProjectSettings(ctx, "afm", bad, "ann", after.Version); err == nil {
		t.Fatal("pools the pack cannot fill: want a refusal")
	} else if fe, ok := api.AsFieldError(err); !ok || fe.Field != "max_agents" {
		t.Fatalf("pools the pack cannot fill: %v, want a refusal naming max_agents", err)
	}
	// A builder pool the pack cannot start is named as builders.
	bad = s
	bad.Builders = 2 // under the pack's three starting builders
	if _, err := f.b.SetProjectSettings(ctx, "afm", bad, "ann", after.Version); err == nil {
		t.Fatal("a builder pool under its minimum: want a refusal")
	} else if fe, ok := api.AsFieldError(err); !ok || fe.Field != "builders" {
		t.Fatalf("a builder pool under its minimum: %v, want a refusal naming builders", err)
	}
	// One worked out from the version before ann's change would undo it.
	stale := s
	stale.QA = 2
	if _, err := f.b.SetProjectSettings(ctx, "afm", stale, "bob", p.Version); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("a change from a stale version: %v, want a conflict", err)
	}
	if now, _ := f.b.Project(ctx, "afm"); now.Options.QA != 0 || now.Options.Poll != 30*time.Second || now.Version != after.Version {
		t.Fatalf("project after the stale change = %+v; want ann's change alone", now)
	}
	if _, err := f.b.SetProjectSettings(ctx, "nope", s, "ann", 1); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("a missing project: %v, want not found", err)
	}
}

// Every kept change is in the project's history, whether or not a run is
// going; one that changes nothing is not.
func TestBackendProjectHistory(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	ctx := context.Background()
	if _, err := f.b.CreateProject(ctx, checked(t, api.Project{Name: "afm", Pack: "/packs/me",
		Options: api.RunOptions{GitHubRepo: "o/r", Repo: "/r", MaxAgents: 8}})); err != nil {
		t.Fatal(err)
	}
	if h, err := f.b.ProjectHistory(ctx, "afm"); err != nil || len(h) != 0 {
		t.Fatalf("history before any change = %+v, %v; want none", h, err)
	}
	p, _ := f.b.Project(ctx, "afm")
	s := p.Options.Settings()
	s.MaxAgents, s.Poll = 9, api.Duration(30*time.Second)
	if _, err := f.b.SetProjectSettings(ctx, "afm", s, "ann", p.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.SetProjectSettings(ctx, "afm", s, "bob", p.Version+1); err != nil {
		t.Fatal(err) // the same settings again: nothing to record
	}
	h, err := f.b.ProjectHistory(ctx, "afm")
	if err != nil || len(h) != 1 {
		t.Fatalf("history = %+v, %v; want ann's change alone", h, err)
	}
	want := []api.SettingChange{{Field: "max_agents", From: "8", To: "9"}, {Field: "poll", From: "1m0s", To: "30s"}}
	if c := h[0]; c.By != "ann" || c.Project != "afm" || c.At.IsZero() || c.ID == 0 || !slices.Equal(c.Changes, want) {
		t.Fatalf("change = %+v; want ann changing %+v", c, want)
	}
	if _, err := f.b.ProjectHistory(ctx, "nope"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("history of a missing project: %v, want not found", err)
	}
}

// A project's repo, pack, base and checks change as a person says, are
// recorded in its history, and are refused when the pack fails or the
// version is stale.
func TestBackendUpdatesAProject(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	ctx := context.Background()
	// A new base must be a branch the remote has.
	repo := cloneOf(t, "main", "develop")
	if _, err := f.b.CreateProject(ctx, checked(t, api.Project{Name: "afm", Pack: "/packs/me",
		Options: api.RunOptions{GitHubRepo: "o/r", Repo: repo, Base: "main", Checks: []string{"make test"}}})); err != nil {
		t.Fatal(err)
	}
	p, _ := f.b.Project(ctx, "afm")
	next := p
	next.Pack, next.Options.Base, next.Options.Checks = "/packs/b", "develop", []string{"make lint", "make test"}
	got, err := f.b.UpdateProject(ctx, "afm", next, "ann", p.Version)
	if err != nil || got.Pack != "/packs/b" || got.Options.Base != "develop" || got.Version != p.Version+1 || got.UpdatedBy != "ann" {
		t.Fatalf("UpdateProject = %+v, %v", got, err)
	}
	if again, err := f.b.UpdateProject(ctx, "afm", got, "bob", got.Version); err != nil || again.Version != got.Version {
		t.Fatalf("nothing changed: %+v, %v; want the same version, nothing kept", again, err)
	}
	h, err := f.b.ProjectHistory(ctx, "afm")
	want := []api.SettingChange{{Field: "pack", From: "/packs/me", To: "/packs/b"}, {Field: "base", From: "main", To: "develop"},
		{Field: "checks", From: `["make test"]`, To: `["make lint" "make test"]`}}
	if err != nil || len(h) != 1 || h[0].By != "ann" || !slices.Equal(h[0].Changes, want) {
		t.Fatalf("history = %+v, %v; want ann's change %+v", h, err, want)
	}
	bad := got
	bad.Pack = "/bad"
	if _, err := f.b.UpdateProject(ctx, "afm", bad, "ann", got.Version); err == nil {
		t.Fatal("a pack that fails its checks: want a refusal")
	} else if fe, ok := api.AsFieldError(err); !ok || fe.Field != "pack" {
		t.Fatalf("a pack that fails its checks: %v, want a refusal naming pack", err)
	}
	if _, err := f.b.UpdateProject(ctx, "afm", next, "bob", p.Version); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("a change from a stale version: %v, want a conflict", err)
	}
	if _, err := f.b.UpdateProject(ctx, "nope", next, "ann", 1); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("a missing project: %v, want not found", err)
	}
}

// slowReads pauses after each project read, so two PUTs at once both work
// from the same read, as they could on a busy server.
type slowReads struct{ api.Backend }

func (s slowReads) Project(ctx context.Context, name string) (api.Project, error) {
	p, err := s.Backend.Project(ctx, name)
	// Only makes the PUTs overlap more often. It cannot race: the test
	// wants both changes kept whether they overlap or not.
	time.Sleep(10 * time.Millisecond)
	return p, err
}

// apiClient serves b over HTTP and returns a client of it.
func apiClient(t *testing.T, b api.Backend) *api.Client {
	t.Helper()
	s, err := api.NewServer(b, api.ServerConfig{Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	c, err := api.NewClient(ts.URL, "tok", ts.Client())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// resendUntilKept sends a change again while it is refused as stale, as a
// caller would.
func resendUntilKept(ctx context.Context, c *api.Client, changes map[string]any) error {
	for {
		_, err := c.SetProjectSettings(ctx, "afm", "ann", changes)
		if !errors.Is(err, api.ErrConflict) {
			return err //nolint:wrapcheck // the client's errors name the call
		}
	}
}

// Two PUTs at once through the API lose neither change: each is kept, or
// refused for its caller to send again.
func TestConcurrentSettingsChangesLoseNeither(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	ctx := context.Background()
	if _, err := f.b.CreateProject(ctx, checked(t, api.Project{Name: "afm", Pack: "/packs/me",
		Options: api.RunOptions{GitHubRepo: "o/r", Repo: "/r", MaxAgents: 8}})); err != nil {
		t.Fatal(err)
	}
	c := apiClient(t, slowReads{f.b})
	for round := range 10 {
		changes := []map[string]any{{"qa": round % 2}, {"review_rounds": 3 + round}}
		errs := make(chan error, len(changes))
		for _, ch := range changes {
			go func() { errs <- resendUntilKept(ctx, c, ch) }()
		}
		for range changes {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
		got, err := c.ProjectSettings(ctx, "afm")
		if err != nil || got.QA != round%2 || got.ReviewRounds != 3+round {
			t.Fatalf("round %d: settings = %+v, %v; want both changes kept", round, got, err)
		}
	}
}

// The tuner reads the project at each scaler tick and hands its settings to
// what runs the build.
func TestProjectTunerAppliesTheProjectsSettings(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	ctx := context.Background()
	if _, err := f.b.CreateProject(ctx, checked(t, api.Project{Name: "afm", Options: api.RunOptions{GitHubRepo: "o/r", Repo: "/r"}})); err != nil {
		t.Fatal(err)
	}
	p, _ := f.b.Project(ctx, "afm")
	// The run starts with two builders given on top of the project.
	started := cli.RunOptions{ProjectName: "afm", Builders: 2}.WithProject(p, map[string]bool{"ProjectName": true, "Builders": true})
	live := &fakeLive{}
	tune, err := projectTuner(ctx, f.st, started, pack.Default(), live, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	got, err := tune(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := scheduler.DefaultPools()
	want.Builder.Max = 2
	if got.Pools != want || got.Poll != time.Minute {
		t.Fatalf("tuning before any change = %+v; want the run's own %+v", got, want)
	}
	s := p.Options.Settings()
	s.MaxAgents, s.MaxSandbox, s.ReviewRounds = 7, 3, 1
	s.TurnTimeout, s.CheckTimeout, s.Poll = api.Duration(time.Hour), api.Duration(time.Minute), api.Duration(time.Second)
	s.UsageMax, s.WeeklyCap = 0.6, 0.9
	if _, err := f.b.SetProjectSettings(ctx, "afm", s, "ann", p.Version); err != nil {
		t.Fatal(err)
	}
	if got, err = tune(ctx); err != nil {
		t.Fatal(err)
	}
	want.MaxAgents = 7
	if got.Pools != want || got.Poll != time.Second {
		t.Fatalf("tuning = %+v; want %+v, still two builders, and a one-second poll", got, want)
	}
	// The plan usage limit is the server's setting, not the project's
	// usage_max; the weekly cap is still the project's.
	if live.timeCap != time.Hour || live.rounds != 1 || live.checkTimeout != time.Minute || live.sandboxes != 3 ||
		live.usageMax != 0.8 || live.weeklyCap != 0.9 {
		t.Fatalf("live settings = %+v", live)
	}
	if _, err := projectTuner(ctx, f.st, cli.RunOptions{ProjectName: "gone"}, pack.Default(), live, slog.New(slog.DiscardHandler)); err == nil {
		t.Fatal("a project that is gone: want an error")
	}
	if err := f.st.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := tune(ctx); err == nil {
		t.Fatal("a store that cannot be read: want an error")
	}
}

// A running run reads the server's plan usage limit at each
// scaler tick, so a change holds without a restart.
func TestProjectTunerReadsTheServersUsageLimitEachTick(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	ctx := context.Background()
	if _, err := f.b.CreateProject(ctx, checked(t, api.Project{Name: "afm", Options: api.RunOptions{GitHubRepo: "o/r", Repo: "/r"}})); err != nil {
		t.Fatal(err)
	}
	p, _ := f.b.Project(ctx, "afm")
	live := &fakeLive{}
	tune, err := projectTuner(ctx, f.st, cli.RunOptions{ProjectName: "afm"}.WithProject(p, map[string]bool{"ProjectName": true}),
		pack.Default(), live, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	for _, limit := range []float64{0.7, 0.9} {
		if _, err := f.b.SetUsageLimit(ctx, limit, "ann"); err != nil {
			t.Fatal(err)
		}
		if _, err := tune(ctx); err != nil {
			t.Fatal(err)
		}
		if live.usageMax != limit {
			t.Errorf("usage limit = %v after the server's setting changed to %v; want it read at the next tick", live.usageMax, limit)
		}
	}
}

type fakeLive struct {
	timeCap, checkTimeout time.Duration
	rounds, sandboxes     int
	usageMax, weeklyCap   float64
	loadCap, cpuIdleFloor float64
	memoryFloorMB         int
}

func (f *fakeLive) SetUsageLimits(_ context.Context, usageMax, weeklyCap float64) error {
	f.usageMax, f.weeklyCap = usageMax, weeklyCap
	return nil
}

func (f *fakeLive) SetTimeCap(d time.Duration) error { f.timeCap = d; return nil }
func (f *fakeLive) SetLimits(rounds int, checkTimeout time.Duration) {
	f.rounds, f.checkTimeout = rounds, checkTimeout
}
func (f *fakeLive) SetMaxSandbox(n int) { f.sandboxes = n }
func (f *fakeLive) SetMachineLimits(loadCap float64, memoryFloorMB int, cpuIdleFloor float64) {
	f.loadCap, f.memoryFloorMB, f.cpuIdleFloor = loadCap, memoryFloorMB, cpuIdleFloor
}

// A running run reads the project's capacity settings at each scaler tick,
// so a change applies without restarting it, and logs the new values once.
func TestProjectTunerAppliesCapacityLiveAndLogsItOnce(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	ctx := context.Background()
	if _, err := f.b.CreateProject(ctx, checked(t, api.Project{Name: "afm", Options: api.RunOptions{GitHubRepo: "o/r", Repo: "/r",
		LoadCap: 14, MemoryFloorMB: 1024}})); err != nil {
		t.Fatal(err)
	}
	p, _ := f.b.Project(ctx, "afm")
	started := cli.RunOptions{ProjectName: "afm"}.WithProject(p, map[string]bool{"ProjectName": true})
	live := &fakeLive{}
	var logs strings.Builder
	tune, err := projectTuner(ctx, f.st, started, pack.Default(), live, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tune(ctx); err != nil {
		t.Fatal(err)
	}
	if live.loadCap != 14 || live.memoryFloorMB != 1024 || live.cpuIdleFloor != 0 {
		t.Fatalf("live capacity before any change = %+v, want the run's own", live)
	}
	if strings.Contains(logs.String(), "capacity settings changed") {
		t.Fatalf("logged a change before any: %s", logs.String())
	}
	s := p.Options.Settings()
	s.Builders, s.MaxSandbox, s.MaxAgents, s.LoadCap, s.MemoryFloorMB, s.CPUIdleFloor = 3, 6, 9, 20.5, 4096, 15
	if _, err := f.b.SetProjectSettings(ctx, "afm", s, "ann", p.Version); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := tune(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if live.loadCap != 20.5 || live.memoryFloorMB != 4096 || live.cpuIdleFloor != 15 || live.sandboxes != 6 {
		t.Fatalf("live capacity = %+v, want the project's new settings", live)
	}
	wantLoggedOnce(t, logs.String(), "builders=3", "max_sandbox=6", "max_agents=9", "load_cap=20.5", "memory_floor_mb=4096", "cpu_idle_floor=15")
}

// wantLoggedOnce wants one capacity change in logs, saying each of want.
func wantLoggedOnce(t *testing.T, logs string, want ...string) {
	t.Helper()
	if n := strings.Count(logs, "capacity settings changed"); n != 1 {
		t.Fatalf("logged the change %d times, want once:\n%s", n, logs)
	}
	for _, w := range want {
		if !strings.Contains(logs, w) {
			t.Errorf("log %q lacks %q", logs, w)
		}
	}
}

// withSession records builder session s-1 on DEV-29: one turn, and a text,
// a tool call and the turn's end.
func withSession(t *testing.T, f *backendFixture) {
	t.Helper()
	ctx := context.Background()
	rid := f.run.ID
	if err := f.st.SaveSession(ctx, store.Session{ID: "s-1", RunID: rid, TicketKey: "DEV-29", Role: "builder", Runtime: "claude-cli"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.RecordTurnUsage(ctx, store.TurnUsage{RunID: rid, Role: "builder", Ticket: "DEV-29", Session: "s-1",
		Tokens: store.Tokens{Input: 4, Output: 2, CostUSD: 0.25}}); err != nil {
		t.Fatal(err)
	}
	for _, e := range []store.Event{
		{RunID: rid, Kind: "agent_session", Subject: "builder-DEV-29", Session: "s-1", Body: `{"agent":"builder-DEV-29","kind":"session","session":"s-1"}`},
		{RunID: rid, Kind: "agent_text", Subject: "builder-DEV-29", Session: "s-1", Body: `{"agent":"builder-DEV-29","kind":"text","text":"reading"}`},
		{RunID: rid, Kind: "agent_tool_use", Subject: "builder-DEV-29", Session: "s-1",
			Body: `{"agent":"builder-DEV-29","kind":"tool_use","tool":"Edit","input":{"file_path":"a.go"}}`},
		{RunID: rid, Kind: "agent_turn_end", Subject: "builder-DEV-29", Session: "s-1", Body: `{"agent":"builder-DEV-29","kind":"turn_end","text":"done"}`},
	} {
		if _, err := f.st.AppendEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBackendTicketAgents(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	withSession(t, f)
	as, err := f.b.TicketAgents(ctx, api.Latest, "DEV-29")
	if err != nil || len(as) != 1 {
		t.Fatalf("TicketAgents = %+v, %v", as, err)
	}
	if a := as[0]; a.Session != "s-1" || a.Role != "builder" || a.Turns != 1 || a.Usage.InputTokens != 4 || a.Usage.CostUSD != 0.25 || a.EndedAt.IsZero() {
		t.Fatalf("agent session = %+v", a)
	}
	if _, err := f.b.TicketAgents(ctx, api.Latest, "DEV-99"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("a ticket not in the run: %v, want not found", err)
	}
}

// Afm logs showed a builder session afm continued after a restart
// as still running long after its turn ended. A session is running only
// while the builder lock records its turn.
func TestBackendTicketAgentsSayWhetherTheSessionRuns(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	withSession(t, f)
	b, err := f.st.TakeBuilder(ctx, store.Builder{TicketKey: "DEV-29", RunID: f.run.ID, Session: "s-1", Dir: "/w/dev-29"})
	if err != nil {
		t.Fatal(err)
	}
	if as, err := f.b.TicketAgents(ctx, api.Latest, "DEV-29"); err != nil || len(as) != 1 || !as[0].Running {
		t.Fatalf("TicketAgents during the turn = %+v, %v; want s-1 running", as, err)
	}
	if err := f.st.ReleaseBuilder(ctx, "DEV-29", b.Holder); err != nil {
		t.Fatal(err)
	}
	if as, err := f.b.TicketAgents(ctx, api.Latest, "DEV-29"); err != nil || len(as) != 1 || as[0].Running {
		t.Fatalf("TicketAgents after the turn = %+v, %v; want s-1 ended", as, err)
	}
}

func TestBackendAgentOutputIsPaged(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	withSession(t, f)
	page, err := f.b.AgentOutput(ctx, "s-1", api.Page{Limit: 2})
	if err != nil || len(page.Items) != 2 || !page.More {
		t.Fatalf("first page = %+v, %v; want two items and more", page, err)
	}
	if page.Items[0].Kind != "text" || page.Items[0].Text != "reading" || page.Items[1].Tool != "Edit" ||
		string(page.Items[1].Input) != `{"file_path":"a.go"}` {
		t.Fatalf("items = %+v; want the text, then the Edit with its input", page.Items)
	}
	rest, err := f.b.AgentOutput(ctx, "s-1", api.Page{After: page.Next, Limit: 2})
	if err != nil || len(rest.Items) != 1 || rest.Items[0].Kind != "turn_end" || rest.More || rest.Next != rest.Items[0].ID {
		t.Fatalf("second page = %+v, %v", rest, err)
	}
	empty, err := f.b.AgentOutput(ctx, "s-1", api.Page{After: rest.Next, Limit: 2})
	if err != nil || len(empty.Items) != 0 || empty.Next != rest.Next {
		t.Fatalf("past the end = %+v, %v; want nothing, and the same next", empty, err)
	}
	if _, err := f.b.AgentOutput(ctx, "nope", api.Page{Limit: 2}); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("an unknown session: %v, want not found", err)
	}
}

func TestRunLogKeepsTheLinesOfEachRun(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	var text strings.Builder
	log := slog.New(newRunLog(f.st, slog.NewTextHandler(&text, nil)))
	log.Info("no run here")
	runLog := log.With("run", f.run.ID)
	runLog.Warn("slow", "ticket", "DEV-29")
	log.Error("failed", "run", f.run.ID, "err", errors.New("boom"))
	log.WithGroup("g").Info("grouped", "run", f.run.ID)
	runLog.Debug("too quiet to keep")
	if !strings.Contains(text.String(), "no run here") || !strings.Contains(text.String(), "slow") {
		t.Fatalf("the server's own log lost lines:\n%s", text.String())
	}
	page, err := f.b.RunLog(ctx, api.RunRef(f.run.ID), api.Page{Limit: 2}, api.LogFilter{})
	if err != nil || len(page.Lines) != 2 || !page.More {
		t.Fatalf("first page = %+v, %v", page, err)
	}
	if l := page.Lines[0]; l.Level != "WARN" || l.Message != "slow" || l.Attrs["ticket"] != "DEV-29" || l.Time.IsZero() || l.RunID != f.run.ID {
		t.Fatalf("first line = %+v", l)
	}
	if l := page.Lines[1]; l.Level != "ERROR" || l.Attrs["err"] != "boom" {
		t.Fatalf("second line = %+v", l)
	}
	rest, err := f.b.RunLog(ctx, api.Latest, api.Page{After: page.Next, Limit: 10}, api.LogFilter{})
	if err != nil || len(rest.Lines) != 1 || rest.Lines[0].Message != "grouped" || rest.More {
		t.Fatalf("rest = %+v, %v; want the grouped line only", rest, err)
	}
	if _, err := f.b.RunLog(ctx, 99, api.Page{Limit: 1}, api.LogFilter{}); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("a missing run: %v, want not found", err)
	}
}

// An empty filter keeps every line, so the log reads as it did before
// filters; a level keeps that level and louder.
func TestRunLogFiltersByLevelOrLouderAndTicket(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	log := slog.New(newRunLog(f.st, slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}))).With("run", f.run.ID)
	log.Debug("looked", "ticket", "DEV-1")
	log.Info("started", "ticket", "DEV-1")
	log.Warn("slow", "ticket", "DEV-1")
	log.Warn("other", "ticket", "DEV-2")
	log.Error("failed", "ticket", "DEV-1")
	tests := []struct {
		f     api.LogFilter
		limit int
		want  []string
		more  bool
	}{
		{api.LogFilter{}, 10, []string{"looked", "started", "slow", "other", "failed"}, false},
		{api.LogFilter{Level: "INFO"}, 10, []string{"started", "slow", "other", "failed"}, false},
		{api.LogFilter{Level: "WARN"}, 10, []string{"slow", "other", "failed"}, false},
		{api.LogFilter{Level: "ERROR"}, 10, []string{"failed"}, false},
		{api.LogFilter{Ticket: "DEV-2"}, 10, []string{"other"}, false},
		{api.LogFilter{Level: "WARN", Ticket: "DEV-1"}, 10, []string{"slow", "failed"}, false},
		{api.LogFilter{Level: "WARN", Ticket: "DEV-1"}, 1, []string{"slow"}, true},
	}
	for _, tt := range tests {
		page, err := f.b.RunLog(ctx, api.Latest, api.Page{Limit: tt.limit}, tt.f)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, l := range page.Lines {
			got = append(got, l.Message)
		}
		if !slices.Equal(got, tt.want) || page.More != tt.more {
			t.Errorf("%+v limit %d: lines %v more %v, want %v more %v", tt.f, tt.limit, got, page.More, tt.want, tt.more)
		}
	}
}
