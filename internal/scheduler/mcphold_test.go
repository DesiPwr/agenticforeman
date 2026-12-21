package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// unreachableOn records, as the hub does, that key's agent could not reach
// the staging server's query tool.
func (r *rig) unreachableOn(t *testing.T, key, agent string) {
	t.Helper()
	body, _ := json.Marshal(hub.UnreachableBody{Agent: agent, Ticket: key, Tool: "mcp__staging__query", Server: "staging",
		Error: "connect ETIMEDOUT 10.0.0.9:5432"})
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: hub.EventToolUnreachable,
		Subject: key, Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

// serverDownRig is a run of DEV-1 and DEV-2 whose builders each report
// blocked once after the staging server was unreachable, with an
// architect that would retry any stall put to it.
func serverDownRig(t *testing.T) (*rig, *Scheduler, *fakeArchitect) {
	t.Helper()
	r := newRig(t, "DEV-1", "DEV-2")
	for _, key := range []string{"DEV-1", "DEV-2"} {
		r.builder.scripts[key] = []turn{{text: blockedReport}}
		r.unreachableOn(t, key, hub.BuilderName(key))
	}
	a := &fakeArchitect{stallDecisions: []string{"retry", "retry"}}
	s := r.brokered(t, 2, a)
	s.d.Decisions = r.store
	planned(s, "DEV-1", "DEV-2")
	return r, s, a
}

// serverDecisions are the run's decisions about an unreachable server.
func serverDecisions(t *testing.T, r *rig) []store.PersonDecision {
	t.Helper()
	all, err := r.store.TicketPersonDecisions(context.Background(), "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(all, func(d store.PersonDecision) bool { return !strings.HasPrefix(d.Question, ServerDownQuestion) })
}

// waitForServerHold waits until both tickets are held on one decision.
func waitForServerHold(t *testing.T, r *rig) store.PersonDecision {
	t.Helper()
	var d store.PersonDecision
	waitFor(t, "both tickets held on the server's decision", func() bool {
		ds := serverDecisions(t, r)
		if len(ds) != 1 || len(ds[0].Hold) != 2 {
			return false
		}
		d = ds[0]
		return r.ticket(t, "DEV-1").State == StateHeld && r.ticket(t, "DEV-2").State == StateHeld
	})
	return d
}

// A builder that stalls because a pack-named MCP server was unreachable is
// held, not put to the architect, on one operator item for the run naming
// the server and asking for the VPN and the server, with a "Done, retry"
// answer; a second ticket meeting the same server joins that item.
// Answering it retries every held ticket.
func TestAnUnreachableServerHoldsTicketsOnOneItemAndItsAnswerRetriesThem(t *testing.T) {
	t.Parallel()
	r, s, a := serverDownRig(t)
	ctx := context.Background()
	done := runAsync(ctx, s)
	d := waitForServerHold(t, r)

	if d.Kind != store.PersonDecisionOperator || d.Asker != decision.AskerAfm || d.RunID != r.runID {
		t.Errorf("decision = %+v, want afm's operator item for the run", d)
	}
	for _, want := range []string{"staging", "VPN", "MCP server"} {
		if !strings.Contains(d.Question, want) {
			t.Errorf("question %q, want it to name %q", d.Question, want)
		}
	}
	if d.Options[d.Recommended-1] != ServerOptionRetry || ServerOptionRetry != "Done, retry" {
		t.Errorf("options %q recommending %d, want Done, retry recommended", d.Options, d.Recommended)
	}
	if got := slices.Sorted(slices.Values(d.Hold)); !slices.Equal(got, []string{"DEV-1", "DEV-2"}) {
		t.Errorf("hold = %q, want both tickets", got)
	}
	if len(a.stallsSeen()) != 0 {
		t.Errorf("the architect was asked about %d stalls, want none", len(a.stallsSeen()))
	}
	if c := strings.Join(r.tracker.commentsOn("DEV-1"), "\n"); !strings.Contains(c, "staging") {
		t.Errorf("DEV-1's comments = %q, want the hold naming the server", c)
	}
	evs, err := r.store.ListSubjectEvents(ctx, r.runID, "DEV-1", EventStallHeld)
	if err != nil || len(evs) != 1 || !strings.Contains(evs[0].Body, `"kind":"`+HoldMCP+`"`) {
		t.Errorf("DEV-1's held events = %+v (%v), want one of kind %s", evs, err, HoldMCP)
	}

	r.answerAndApply(t, d.ID)
	waitForTicket(t, r, "DEV-1", StateDone, "")
	waitForTicket(t, r, "DEV-2", StateDone, "")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertRetriedWithServerBack(t, r)
}

// assertRetriedWithServerBack checks each ticket's second builder was told
// the server is back.
func assertRetriedWithServerBack(t *testing.T, r *rig) {
	t.Helper()
	r.builder.mu.Lock()
	defer r.builder.mu.Unlock()
	told := map[string]int{}
	for _, req := range r.builder.starts {
		if strings.Contains(req.Brief, "The MCP server staging, which could not be reached, is back") {
			told[keyOf(req.Dir)]++
		}
	}
	if told["DEV-1"] != 1 || told["DEV-2"] != 1 {
		t.Errorf("builders told the server is back = %v, want one for each held ticket", told)
	}
}

// fakeProbe answers a probe of each server as up says, counting probes.
type fakeProbe struct {
	mu     sync.Mutex
	up     bool
	probes []string
}

func (f *fakeProbe) ProbeMCP(_ context.Context, server string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.probes = append(f.probes, server)
	if !f.up {
		return errors.New("connect ETIMEDOUT")
	}
	return nil
}

func (f *fakeProbe) set(up bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.up = up
}

func (f *fakeProbe) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.probes)
}

// While the server is down afm probes it, and once a probe succeeds it
// retries the held tickets by itself, answering the item as afm.
func TestAProbeThatSucceedsRetriesTheHeldTickets(t *testing.T) {
	t.Parallel()
	r, s, _ := serverDownRig(t)
	probe := &fakeProbe{}
	s.d.MCPProbe = probe
	s.cfg.MCPProbeEvery = time.Millisecond
	ctx := context.Background()
	done := runAsync(ctx, s)
	d := waitForServerHold(t, r)
	waitFor(t, "a failed probe", func() bool { return probe.count() > 0 })
	if got, err := r.store.PersonDecisionByID(ctx, d.ID); err != nil || got.State != store.PersonDecisionOpen {
		t.Fatalf("decision after a failed probe = %+v, %v; want it open", got, err)
	}

	probe.set(true)
	waitForTicket(t, r, "DEV-1", StateDone, "")
	waitForTicket(t, r, "DEV-2", StateDone, "")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got, err := r.store.PersonDecisionByID(ctx, d.ID)
	if err != nil || got.Answer != 1 || got.AnsweredBy != "afm" || got.AppliedAt.IsZero() {
		t.Errorf("decision = %+v, %v; want afm's Done, retry applied", got, err)
	}
	assertRetriedWithServerBack(t, r)
}

// A server the pack names that the operator has not added is put to the
// operator at run start, naming it and the setting, once per run.
func TestAMissingServerIsAnOperatorItemAtRunStart(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	ctx := context.Background()
	for range 2 {
		s := r.scheduler(t, 1)
		s.d.Decisions = r.store
		s.cfg.MissingServers = []MissingServer{{Server: "staging", Setting: "gate_tools"}}
		planned(s, "DEV-1")
		if err := finish(t, runAsync(ctx, s)); err != nil {
			t.Fatalf("Run: %v", err)
		}
	}
	all, err := r.store.TicketPersonDecisions(ctx, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	var missing []store.PersonDecision
	for _, d := range all {
		if strings.HasPrefix(d.Question, MissingServerQuestion) {
			missing = append(missing, d)
		}
	}
	if len(missing) != 1 {
		t.Fatalf("missing-server items = %+v, want one", missing)
	}
	d := missing[0]
	if d.Kind != store.PersonDecisionOperator || !strings.Contains(d.Question, "staging") || !strings.Contains(d.Question, "gate_tools") ||
		len(d.Hold) != 0 {
		t.Errorf("item = %+v, want an operator item naming staging and gate_tools that holds nothing", d)
	}
}

// The gate reviewer that could not reach the staging server holds the
// ticket on the server's item even when the gate passed without it, as a
// pack may let its skill skip what needed the server; answering it
// retries the ticket, which the gate then passes.
func TestAGateThatCouldNotReachItsServerHoldsTheTicket(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.gate.onRun = func(key string, run int) {
		if run == 1 {
			r.unreachableOn(t, key, "reviewer-"+key)
		}
	}
	s := r.brokered(t, 1, &fakeArchitect{})
	s.d.Decisions = r.store
	planned(s, "DEV-1")
	ctx := context.Background()
	done := runAsync(ctx, s)
	var d store.PersonDecision
	waitFor(t, "DEV-1 held on the server's item", func() bool {
		ds := serverDecisions(t, r)
		if len(ds) != 1 {
			return false
		}
		d = ds[0]
		return r.ticket(t, "DEV-1").State == StateHeld
	})
	if !slices.Equal(d.Hold, []string{"DEV-1"}) {
		t.Errorf("hold = %q, want DEV-1", d.Hold)
	}
	if got := r.publishes("DEV-1"); got != 0 {
		t.Errorf("DEV-1 was published %d times while held, want none", got)
	}
	r.answerAndApply(t, d.ID)
	waitForTicket(t, r, "DEV-1", StateDone, "")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
