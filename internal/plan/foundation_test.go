package plan

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// sixKeys are the six tickets of 14 Dec 2026, each of
// which would design the same new pieces.
var sixKeys = []string{"DEV-403", "DEV-404", "DEV-405", "DEV-406", "DEV-407", "DEV-408"}

// sixTickets are the six, as planned.
func sixTickets() []Ticket {
	out := make([]Ticket, len(sixKeys))
	for i, k := range sixKeys {
		out[i] = Ticket{Key: k, Title: "Worker machine piece " + k, Project: "AgenticForeman 0.2",
			Description: "Adds part of the worker machines.\n\n## Acceptance criteria\n\n* It works on a worker"}
	}
	return out
}

// sixSurfaces is the architect's map: the new machine record and protocol,
// a design every ticket would change.
const sixSurfaces = `{"surfaces": [{"name": "workers.machine", "paths": ["internal/worker/**"], "symbols": ["type Machine"], "design": true}], ` +
	`"reason": "each ticket designs the machine record"}`

const sixClassify = `{"choices": {"surface:workers.machine": "produces", "size": "M"}, "files": {"surface:workers.machine": ["internal/worker/machine.go"]}, ` +
	`"builds_on": [], "reason": "it designs the machine record"}`

const sixFoundation = `{"title": "Worker machines: the machine record, protocol and e2e worker as fixed contracts", ` +
	`"criteria": ["type Machine and its stored record exist, with tests", "the protocol's messages are defined, with round-trip tests", ` +
	`"the e2e harness can start a worker, with a test using it"], ` +
	`"builds_on": "Builds on {foundation}, which lands the machine record and protocol, and only adds to them.", ` +
	`"reason": "all six design the same machine record, so they build one at a time"}`

func sixReplies() []string {
	replies := []string{sixSurfaces}
	for range sixKeys {
		replies = append(replies, sixClassify)
	}
	return append(replies, sixFoundation)
}

func sixPlanner(t *testing.T, st *store.Store, runID int64, rt Runner, declined [][]string) *Planner {
	t.Helper()
	repo := t.TempDir()
	gitRepo(t, repo)
	p, err := NewPlanner(newArchitect(t, st, runID, rt), st, PlannerConfig{RunID: runID, Repo: repo, Builders: 6, DeclinedFoundations: declined})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// The six-ticket case of 14 Dec: a chain of 6 and a peak of 1 from one
// shared new design gets a foundation proposal, whose shape with the split
// has a peak above 1.
func TestTheSixTicketPlanGetsAFoundationProposal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	rt := &fakeRunner{replies: sixReplies()}
	pl, err := sixPlanner(t, st, r.ID, rt, nil).Plan(ctx, sixTickets())
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	f := pl.Foundation
	if f == nil {
		t.Fatalf("no foundation proposed; chain stands: %q", pl.ChainStands)
	}
	if !strings.Contains(f.Title, "machine record") || len(f.Criteria) != 3 || !strings.Contains(f.BuildsOn, "{foundation}") {
		t.Errorf("proposal = %+v", f)
	}
	if !slices.Equal(f.Tickets, sixKeys) || !slices.Equal(f.Surfaces, []string{"workers.machine"}) {
		t.Errorf("proposal covers %v on %v, want the six on workers.machine", f.Tickets, f.Surfaces)
	}
	if len(f.Planned.Chain) != 6 || f.Planned.Peak != 1 {
		t.Errorf("as planned = %+v, want 6 in a row, 1 at a time", f.Planned)
	}
	if f.WithSplit.Peak <= 1 {
		t.Errorf("with the split = %+v, want a peak above 1", f.WithSplit)
	}
	last := rt.reqs[len(rt.reqs)-1].Prompt
	for _, want := range []string{"types, stored records, messages, empty routes and commands, test helpers", "DEV-403", "workers.machine"} {
		if !strings.Contains(last, want) {
			t.Errorf("the foundation question lacks %q:\n%s", want, last)
		}
	}
	saved, err := st.GetPlan(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if back, _ := Load(saved.Body); back.Foundation == nil || back.Foundation.Title != f.Title {
		t.Errorf("the saved plan lacks the proposal: %s", saved.Body)
	}
}

func TestShapeTextSaysBothShapesInPlainWords(t *testing.T) {
	t.Parallel()
	f := FoundationProposal{Planned: Parallelism{Tickets: 6, Chain: sixKeys, Peak: 1},
		WithSplit: Parallelism{Tickets: 7, Chain: []string{FoundationPlaceholder, "DEV-403"}, Peak: 6}}
	if got := f.PlannedText(); got != "6 in a row, 1 builder at a time" {
		t.Errorf("planned = %q", got)
	}
	if got := f.WithSplitText(); got != "foundation first, then 6 at once" {
		t.Errorf("with split = %q", got)
	}
}

// Approved with the split, the foundation is planned first, and each other
// ticket consumes its surfaces instead of producing them.
func TestWithFoundationPlansTheFoundationFirst(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	pl, err := sixPlanner(t, st, r.ID, &fakeRunner{replies: sixReplies()}, nil).Plan(ctx, sixTickets())
	if err != nil || pl.Foundation == nil {
		t.Fatalf("Plan: %v, foundation %v", err, pl.Foundation)
	}
	got := WithFoundation(pl, *pl.Foundation, "DEV-409")
	if got.Order[0] != "DEV-409" {
		t.Errorf("order = %v, want the foundation first", got.Order)
	}
	e, ok := got.Ticket("DEV-409")
	if !ok || e.Role != RoleFoundation || !slices.Equal(e.Produces, []string{"workers.machine"}) || e.Title != pl.Foundation.Title {
		t.Errorf("foundation entry = %+v", e)
	}
	for _, k := range sixKeys {
		c, _ := got.Ticket(k)
		if len(c.Produces) != 0 || !slices.Equal(c.Consumes, []string{"workers.machine"}) || !slices.Equal(c.WaitsForContracts, []string{"workers.machine"}) {
			t.Errorf("%s = %+v, want a consumer waiting on the foundation's contract", k, c)
		}
	}
	if par := got.Parallelism(6); par.Peak != 6 {
		t.Errorf("peak with the foundation = %d, want 6", par.Peak)
	}
	if got.Foundation == nil || got.Foundation.Key != "DEV-409" || got.Foundation.Decision != FoundationAccepted {
		t.Errorf("foundation = %+v, want it accepted as DEV-409", got.Foundation)
	}
}

// A batch chained only by a stated blocker gets no proposal, and the plan
// says why its chain stands.
func TestAChainOfStatedBlockersGetsNoProposal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	tickets := []Ticket{{Key: "B-1", Title: "one"}, {Key: "B-2", Title: "two", DependsOn: []string{"B-1"}}, {Key: "B-3", Title: "three", DependsOn: []string{"B-2"}}}
	small := `{"choices": {"size": "S"}, "builds_on": [], "reason": "small"}`
	rt := &fakeRunner{replies: []string{`{"surfaces": [], "reason": "none"}`, small, small, small}}
	pl, err := sixPlanner(t, st, r.ID, rt, nil).Plan(ctx, tickets)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if pl.Foundation != nil {
		t.Errorf("proposed %+v for a chain of stated blockers", pl.Foundation)
	}
	if !strings.Contains(pl.ChainStands, "B-1 blocks B-2") || !strings.Contains(pl.ChainStands, "not from shared new design") {
		t.Errorf("chain stands = %q, want why", pl.ChainStands)
	}
	if len(rt.reqs) != 4 {
		t.Errorf("asked the architect %d times, want no foundation question", len(rt.reqs))
	}
}

// A proposal the operator declined is not offered again for the same
// tickets.
func TestADeclinedProposalIsNotOfferedAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	rt := &fakeRunner{replies: sixReplies()}
	declined := [][]string{{"DEV-408", "DEV-407", "DEV-406", "DEV-405", "DEV-404", "DEV-403"}}
	pl, err := sixPlanner(t, st, r.ID, rt, declined).Plan(ctx, sixTickets())
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if pl.Foundation != nil {
		t.Errorf("proposed again: %+v", pl.Foundation)
	}
	if !strings.Contains(pl.ChainStands, "declined") {
		t.Errorf("chain stands = %q, want it to say the split was declined", pl.ChainStands)
	}
	if len(rt.reqs) != 1+len(sixKeys) {
		t.Errorf("asked the architect %d times, want no foundation question", len(rt.reqs))
	}
}

// A single ticket never gets a proposal, however its plan looks.
func TestASingleTicketGetsNoProposal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	rt := &fakeRunner{replies: []string{sixSurfaces, sixClassify, sixFoundation}}
	pl, err := sixPlanner(t, st, r.ID, rt, nil).Plan(ctx, sixTickets()[:1])
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if pl.Foundation != nil || len(rt.reqs) != 2 {
		t.Errorf("foundation = %+v after %d turns, want none", pl.Foundation, len(rt.reqs))
	}
}

// An unusable proposal leaves the plan as it is, saying so, and asks no
// person: the plan is still good without it.
func TestAnUnusableProposalLeavesThePlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	replies := append(sixReplies()[:1+len(sixKeys)], `{"title": ""}`, `not json`)
	rt := &fakeRunner{replies: replies}
	pl, err := sixPlanner(t, st, r.ID, rt, nil).Plan(ctx, sixTickets())
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if pl.Foundation != nil || !strings.Contains(pl.ChainStands, "could not propose") {
		t.Errorf("foundation = %+v, chain stands %q", pl.Foundation, pl.ChainStands)
	}
	evs, err := st.ListKindEvents(ctx, r.ID, "ask_human")
	if err != nil || len(evs) != 0 {
		t.Errorf("asked a person: %v %v", evs, err)
	}
}

// designChain is a plan of n tickets that each produce the same design
// surface, so they chain n in a row, beside free tickets that touch
// nothing.
func designChain(n, free int) Plan {
	var tickets []Ticket
	for i := range n {
		tickets = append(tickets, Ticket{Key: fmt.Sprintf("D-%d", i+1), Produces: []string{"machine"}})
	}
	for i := range free {
		tickets = append(tickets, Ticket{Key: fmt.Sprintf("F-%d", i+1)})
	}
	return Derive([]Surface{{Name: "machine", Paths: []string{"machine/**"}, Design: true}}, tickets, nil)
}

// Either trigger alone proposes a foundation, and neither alone fails to:
// a long chain (DefaultFoundationChain, 3), or an expected peak under half
// the builder cap.
func TestEachTriggerOnItsOwn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		p               Plan
		builders, limit int
		want            bool
	}{
		// Chain 2 under the default 3, peak 3 of 4 builders: neither.
		{"short chain, peak at least half the cap", designChain(2, 2), 4, DefaultFoundationChain, false},
		// Chain 2 under 3, but peak 1 of 6 builders: the peak alone.
		{"short chain, peak under half the cap", designChain(2, 0), 6, DefaultFoundationChain, true},
		// No cap, so only the chain counts: 3 reaches the default, 2 does not.
		{"chain of 3 at the default, no cap", designChain(3, 0), 0, DefaultFoundationChain, true},
		{"chain of 2 under the default, no cap", designChain(2, 0), 0, DefaultFoundationChain, false},
		// A limit above the chain suppresses it when the peak does not trigger.
		{"chain of 3 under a limit of 4, no cap", designChain(3, 0), 0, 4, false},
	} {
		f, _ := tc.p.foundationCandidate(tc.builders, tc.limit)
		if (f != nil) != tc.want {
			t.Errorf("%s: proposal %+v, want proposed = %v", tc.name, f, tc.want)
		}
	}
	if DefaultFoundationChain != 3 {
		t.Errorf("DefaultFoundationChain = %d, want 3 as the ticket says", DefaultFoundationChain)
	}
}

// The planner reads its chain limit from PlannerConfig.FoundationChain,
// as the pack's [plan] foundation_chain sets it: a limit above the six's
// chain, with no cap to trigger on the peak, proposes nothing; the
// default proposes.
func TestThePlannersFoundationChainSetting(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for limit, want := range map[int]bool{7: false, 0: true} {
		st, r := openStore(t)
		repo := t.TempDir()
		gitRepo(t, repo)
		rt := &fakeRunner{replies: sixReplies()}
		p, err := NewPlanner(newArchitect(t, st, r.ID, rt), st, PlannerConfig{RunID: r.ID, Repo: repo, FoundationChain: limit})
		if err != nil {
			t.Fatal(err)
		}
		pl, err := p.Plan(ctx, sixTickets())
		if err != nil {
			t.Fatalf("Plan: %v", err)
		}
		if (pl.Foundation != nil) != want {
			t.Errorf("foundation_chain %d: proposal %+v, want proposed = %v", limit, pl.Foundation, want)
		}
	}
}

func TestCheckFoundation(t *testing.T) {
	t.Parallel()
	good := foundationReply{Title: "t", Criteria: []string{"c"}, BuildsOn: "Builds on {foundation}.", Reason: "r"}
	for name, tc := range map[string]struct {
		edit func(*foundationReply)
		want string
	}{
		"good":           {func(*foundationReply) {}, ""},
		"no title":       {func(r *foundationReply) { r.Title = " " }, "title"},
		"two-line title": {func(r *foundationReply) { r.Title = "a\nb" }, "title"},
		"no criteria":    {func(r *foundationReply) { r.Criteria = nil }, "criteria"},
		"blank one":      {func(r *foundationReply) { r.Criteria = []string{"c", " "} }, "criteria"},
		"no line":        {func(r *foundationReply) { r.BuildsOn = "" }, "builds_on"},
		"no reason":      {func(r *foundationReply) { r.Reason = "" }, "reason"},
	} {
		r := good
		r.Criteria = slices.Clone(good.Criteria)
		tc.edit(&r)
		err := checkFoundation(r)
		if (tc.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

func TestBuildsOnLineNamesTheFoundation(t *testing.T) {
	t.Parallel()
	f := FoundationProposal{BuildsOn: "Builds on {foundation} and only adds."}
	if got := f.BuildsOnLine("DEV-409"); got != "Builds on DEV-409 and only adds." {
		t.Errorf("line = %q", got)
	}
	f.BuildsOn = "Builds on the foundation and only adds."
	if got := f.BuildsOnLine("DEV-409"); got != "Builds on the foundation and only adds. (foundation: DEV-409)" {
		t.Errorf("line = %q", got)
	}
}

func TestAddCriterion(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ desc, want string }{
		"under the heading": {"Intro.\n\n## Acceptance criteria\n\n* one\n* two\n\n## Tests\n\n* a test\n",
			"Intro.\n\n## Acceptance criteria\n\n* one\n* two\n* new\n\n## Tests\n\n* a test\n"},
		"at the end":  {"## Acceptance criteria\n\n* one", "## Acceptance criteria\n\n* one\n* new\n"},
		"no criteria": {"Just words.", "Just words.\n\n## Acceptance criteria\n\n* new\n"},
	} {
		if got := AddCriterion(tc.desc, "new"); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", name, got, tc.want)
		}
	}
}

func TestFoundationTextShowsTheProposal(t *testing.T) {
	t.Parallel()
	f := &FoundationProposal{Title: "Lay the base", Criteria: []string{"type Machine exists"}, BuildsOn: "Builds on {foundation}.",
		Reason: "all six design it", Tickets: sixKeys,
		Planned: Parallelism{Chain: sixKeys, Peak: 1}, WithSplit: Parallelism{Chain: []string{FoundationPlaceholder, "DEV-403"}, Peak: 5}}
	out := FoundationText(Plan{Foundation: f})
	for _, want := range []string{"Lay the base", "6 in a row, 1 builder at a time", "foundation first, then 5 at once",
		"* type Machine exists", "--with-split", "--without-split", "DEV-403"} {
		if !strings.Contains(out, want) {
			t.Errorf("text lacks %q:\n%s", want, out)
		}
	}
	if out := FoundationText(Plan{ChainStands: "its chain comes from blockers"}); !strings.Contains(out, "its chain comes from blockers") {
		t.Errorf("chain stands not shown: %q", out)
	}
	body, _ := json.Marshal(Plan{Foundation: f})
	if !strings.Contains(string(body), `"foundation"`) {
		t.Errorf("plan JSON lacks the proposal: %s", body)
	}
}
