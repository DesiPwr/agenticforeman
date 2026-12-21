package scheduler

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// laneRig is a run over two repos: DEV-1 in o/api, the run's own repo with
// the rig's pieces, and DEV-2 in o/web, a lane of its own. Neither pull
// request merges until the test merges it.
type laneRig struct {
	*rig
	web      Lane
	webSbx   *fakeSandboxes
	webShip  *fakeShipper
	webCI    *fakeCI
	webBases *fakeBases
	apiCI    *fakeCI
	apiBases *fakeBases
}

func newLaneRig(t *testing.T) (*laneRig, *Scheduler) {
	t.Helper()
	r := newRig(t, "DEV-1", "DEV-2")
	run, err := r.store.CreateRun(context.Background(), store.Run{Epic: "E", StartedBy: "test", State: "running", Repo: "o/api"})
	if err != nil {
		t.Fatal(err)
	}
	r.runID, r.repos = run.ID, map[string]string{"DEV-1": "o/api", "DEV-2": "o/web"}
	r.shipper.autoMerge = false
	lr := &laneRig{rig: r, webSbx: &fakeSandboxes{}, webShip: newShipper(),
		webCI: &fakeCI{statuses: []github.CIStatus{passedOn("w1")}}, webBases: newBases("wb1"),
		apiCI: &fakeCI{statuses: []github.CIStatus{passedOn("a1")}}, apiBases: newBases("ab1")}
	lr.webShip.published = map[string]int{}
	lr.web = Lane{Sandboxes: lr.webSbx, Bases: lr.webBases, Shipper: lr.webShip, CI: lr.webCI, Gate: r.gate,
		Base: "upstream/develop", CommitShape: webShape}
	s := r.scheduler(t, 2)
	s.d.CI, s.d.Bases = lr.apiCI, lr.apiBases
	s.d.Lanes = map[string]Lane{"O/Web": lr.web} // a repo's name in any case
	return lr, s
}

// A two-repo run ships each ticket to its own repo, waits on its own CI,
// and sees each merge in the right repo.
func TestTwoRepoRunShipsEachTicketThroughItsLane(t *testing.T) {
	t.Parallel()
	lr, s := newLaneRig(t)
	done := runAsync(context.Background(), s)

	waitFor(t, "both pull requests open", func() bool {
		_, api := lr.shipper.prOf("DEV-1")
		_, web := lr.webShip.prOf("DEV-2")
		return api && web
	})
	if _, ok := lr.shipper.prOf("DEV-2"); ok {
		t.Error("DEV-2 was shipped to o/api")
	}
	if _, ok := lr.webShip.prOf("DEV-1"); ok {
		t.Error("DEV-1 was shipped to o/web")
	}
	waitFor(t, "each repo's CI read", func() bool { return lr.apiCI.readCount() > 0 && lr.webCI.readCount() > 0 })

	lr.webShip.merge("DEV-2")
	waitForTicket(t, lr.rig, "DEV-2", StateDone, "")
	if tk := lr.ticket(t, "DEV-1"); tk.State != StateReview {
		t.Errorf("DEV-1 = %s once DEV-2 merged in o/web, want still in review", tk.State)
	}
	lr.shipper.merge("DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := lr.webSbx.mergedKeys(); !slices.Equal(got, []string{"DEV-2"}) {
		t.Errorf("o/web retired %v, want [DEV-2]", got)
	}
	if got := lr.sandboxes.mergedKeys(); !slices.Equal(got, []string{"DEV-1"}) {
		t.Errorf("o/api retired %v, want [DEV-1]", got)
	}
	if got := lr.webSbx.readied(); !slices.Equal(got, []string{"DEV-2"}) {
		t.Errorf("o/web readied %v, want [DEV-2]", got)
	}
	lr.assertBriefs(t)
	lr.assertBaseChecks(t)
}

// Each ticket's builder runs with its own repo's lane's flags, such as the
// commands that repo's pack recipe refuses, and never another repo's;
// a lane that gives none takes the run's.
func TestEachRepoBuildsWithItsLanesBuilderArgs(t *testing.T) {
	t.Parallel()
	lr, s := newLaneRig(t)
	s.cfg.BuilderArgs = []string{"--disallowedTools", "Bash(make plan*)"}
	lr.web.BuilderArgs = []string{"--disallowedTools", "Bash(aws *)"}
	s.d.Lanes = map[string]Lane{"o/web": lr.web}
	done := runAsync(context.Background(), s)
	waitFor(t, "both pull requests open", func() bool {
		_, api := lr.shipper.prOf("DEV-1")
		_, web := lr.webShip.prOf("DEV-2")
		return api && web
	})
	lr.webShip.merge("DEV-2")
	lr.shipper.merge("DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := map[string]string{"DEV-1": "Bash(make plan*)", "DEV-2": "Bash(aws *)"}
	for _, req := range lr.builder.starts {
		key := keyOf(req.Dir)
		if got := strings.Join(req.Args, " "); got != "--disallowedTools "+want[key] {
			t.Errorf("%s's builder ran with %q, want its own repo's %s refused", key, got, want[key])
		}
	}
	if len(lr.builder.starts) != 2 {
		t.Errorf("%d builders started, want one a ticket", len(lr.builder.starts))
	}
	s.d.Lanes = map[string]Lane{"o/web": {Sandboxes: lr.webSbx, Gate: lr.gate, Shipper: lr.webShip, Base: "upstream/develop"}}
	if got := s.lane("DEV-2").BuilderArgs; !slices.Equal(got, s.cfg.BuilderArgs) {
		t.Errorf("a lane with no builder args gives %q, want the run's", got)
	}
}

// A lane missing a piece every ticket needs is refused before the run
// starts, rather than failing a ticket in it later.
func TestNewRefusesAnIncompleteLane(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	whole := Lane{Sandboxes: &fakeSandboxes{}, Gate: r.gate, Shipper: newShipper(), Base: "origin/main"}
	for name, tc := range map[string]struct {
		repo string
		edit func(*Lane)
	}{
		"whole":        {repo: "o/web", edit: func(*Lane) {}},
		"no name":      {repo: " ", edit: func(*Lane) {}},
		"no sandboxes": {repo: "o/web", edit: func(l *Lane) { l.Sandboxes = nil }},
		"no gate":      {repo: "o/web", edit: func(l *Lane) { l.Gate = nil }},
		"no shipper":   {repo: "o/web", edit: func(l *Lane) { l.Shipper = nil }},
		"no base":      {repo: "o/web", edit: func(l *Lane) { l.Base = "" }},
	} {
		t.Run(name, func(t *testing.T) {
			l := whole
			tc.edit(&l)
			_, err := New(Deps{Tracker: r.tracker, Sandboxes: r.sandboxes, Builder: r.builder, Gate: r.gate, Shipper: r.shipper,
				Store: r.store, Lanes: map[string]Lane{tc.repo: l}}, Config{RunID: r.runID, Query: tracker.Query{State: "Todo"},
				Pools:        Pools{Builder: Pool{Min: 1, Max: 1}, QA: Pool{Min: 1, Max: 1}, Reviewer: Pool{Min: 1, Max: 1}, MaxAgents: 4},
				PollInterval: r.poll, InProgressState: "In Progress", Base: "origin/main"})
			if name == "whole" {
				if err != nil {
					t.Fatalf("New refused a whole lane: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "lane") {
				t.Fatalf("New = %v, want the lane refused", err)
			}
		})
	}
}

// assertBriefs checks each builder was told its own repo's commit shape,
// and each review gate compared the work with its own repo's base.
func (lr *laneRig) assertBriefs(t *testing.T) {
	t.Helper()
	for _, req := range lr.builder.starts {
		web := strings.Contains(req.Brief, webShape)
		if want := keyOf(req.Dir) == "DEV-2"; web != want {
			t.Errorf("%s's brief names the o/web commit shape: %v, want %v:\n%s", keyOf(req.Dir), web, want, req.Brief)
		}
	}
	for _, in := range lr.gate.inputs {
		want := map[string]string{"DEV-1": "origin/main", "DEV-2": "upstream/develop"}[in.Key]
		if in.Base != want {
			t.Errorf("%s was reviewed against %s, want %s", in.Key, in.Base, want)
		}
	}
	if len(lr.gate.inputs) != 2 {
		t.Errorf("%d reviews, want one a ticket", len(lr.gate.inputs))
	}
}

const webShape = "web(scope): summary (KEY)"

// assertBaseChecks checks each open pull request was checked against its
// own repo's base, fetched there.
func (lr *laneRig) assertBaseChecks(t *testing.T) {
	t.Helper()
	for b, want := range map[*fakeBases]string{lr.apiBases: "DEV-1@ab1", lr.webBases: "DEV-2@wb1"} {
		b.mu.Lock()
		checks := slices.Clone(b.checks)
		b.mu.Unlock()
		for _, c := range checks {
			if c != want {
				t.Errorf("base check %s, want only %s in its repo", c, want)
			}
		}
		if len(checks) == 0 {
			t.Errorf("no base check %s", want)
		}
	}
}
