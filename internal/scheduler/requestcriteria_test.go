package scheduler

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/commandtracker"
)

// fakeCmdTicket is a ticket in the fake command tracker's state file.
type fakeCmdTicket struct {
	Key         string   `json:"key"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Status      string   `json:"status"`
	Labels      []string `json:"labels"`
	Comments    []string `json:"comments"`
	Blocks      []string `json:"blocks"`
	Related     []string `json:"related"`
	Parent      string   `json:"parent,omitempty"`
}

type fakeCmdState struct {
	Done    []string        `json:"done"`
	Next    int             `json:"next"`
	Tickets []fakeCmdTicket `json:"tickets"`
}

// cmdTracker is a command tracker running the commandtracker package's
// fake program over tickets, as XY's pack runs its Jira script. It returns
// the tracker and a reader of the fake's tickets by key.
func cmdTracker(t *testing.T, tickets ...fakeCmdTicket) (*commandtracker.Tracker, func(key string) fakeCmdTicket) {
	t.Helper()
	open, read := cmdTrackerModes(t, tickets...)
	return open(""), read
}

// cmdTrackerModes is cmdTracker with a choice of program: open returns a
// tracker over the same tickets running the fake in FAKE_MODE mode.
func cmdTrackerModes(t *testing.T, tickets ...fakeCmdTicket) (func(mode string) *commandtracker.Tracker, func(key string) fakeCmdTicket) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "faketracker")
	out, err := exec.CommandContext(context.Background(), "go", "build", "-o", bin, "../tracker/commandtracker/testdata/faketracker").CombinedOutput()
	if err != nil {
		t.Fatalf("build the fake tracker: %v\n%s", err, out)
	}
	path := filepath.Join(dir, "state.json")
	data, err := json.Marshal(fakeCmdState{Done: []string{"Done"}, Next: 100, Tickets: tickets})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	open := func(mode string) *commandtracker.Tracker {
		t.Helper()
		ct, err := commandtracker.New(commandtracker.Config{Program: bin, Args: []string{"-state", path}, Env: []string{"FAKE_MODE=" + mode}, Timeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		return ct
	}
	read := func(key string) fakeCmdTicket {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var st fakeCmdState
		if err := json.Unmarshal(data, &st); err != nil {
			t.Fatal(err)
		}
		for _, tk := range st.Tickets {
			if tk.Key == key {
				return tk
			}
		}
		t.Fatalf("no ticket %s in the fake tracker", key)
		return fakeCmdTicket{}
	}
	return open, read
}

const (
	srcDesc = "Chargebacks.\n\n## Acceptance criteria\n\n* A chargeback is recorded\n* The “Search” route finds every chargeback\n"
	dstDesc = "Search route.\n\n## Acceptance criteria\n\n* Search finds statements\n"
	// moving is the source's second criterion as a builder quotes it:
	// straight quotes and stray spaces.
	moving = `The "Search" route  finds every chargeback`
)

// applyRequestOn files r as a ticket request, answers it "apply", and runs
// afm's apply of answered ticket requests over a command tracker.
func applyRequestOn(t *testing.T, ct *commandtracker.Tracker, r decision.Request) (*rig, store.PersonDecision) {
	t.Helper()
	ctx := context.Background()
	rg := newRig(t)
	s := rg.scheduler(t, 1)
	s.d.Tracker, s.d.Decisions = ct, rg.store
	d, err := decision.FileRequest(ctx, rg.store, rg.runID, r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Answer(ctx, rg.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	s.applyRequests(ctx, newLoop())
	got, err := rg.store.PersonDecisionByID(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	return rg, got
}

// A request moving a criterion edits both tickets' criteria in a
// command tracker, rather than commenting for a person to do it.
func TestARequestMovesACriterionInACommandTracker(t *testing.T) {
	t.Parallel()
	ct, read := cmdTracker(t,
		fakeCmdTicket{Key: "XY-4076", Title: "Chargebacks", Description: srcDesc, Status: "Todo"},
		fakeCmdTicket{Key: "XY-4077", Title: "Search", Description: dstDesc, Status: "Todo"})
	rg, d := applyRequestOn(t, ct, decision.Request{Ticket: "XY-4076", Summary: "Move search to its route",
		Criterion: moving, MoveTo: []string{"XY-4077"}, ProposedBy: "qa"})

	if got := tracker.CriteriaItems(read("XY-4076").Description); !slices.Equal(got, []string{"A chargeback is recorded"}) {
		t.Errorf("XY-4076 criteria = %q, want the search criterion moved off", got)
	}
	got := tracker.CriteriaItems(read("XY-4077").Description)
	if len(got) != 2 || !tracker.SameCriterion(got[1], moving) {
		t.Errorf("XY-4077 criteria = %q, want the search criterion added", got)
	}
	if d.AppliedAt.IsZero() {
		t.Errorf("decision = %+v, want it applied", d)
	}
	if s := rg.applySteps(t, "XY-4077")[StepCriteria]; !strings.Contains(s.Detail, "Added") {
		t.Errorf("XY-4077's criteria step = %+v, want the add recorded", s)
	}
	if s := rg.applySteps(t, "XY-4076")[StepMoved]; !strings.Contains(s.Detail, "Removed") {
		t.Errorf("XY-4076's criteria step = %+v, want the removal recorded", s)
	}
	for _, c := range read("XY-4076").Comments {
		if strings.Contains(c, "a person must") {
			t.Errorf("XY-4076 comment %q asks a person to edit the criteria", c)
		}
	}
}

// A request splitting a criterion off files the new ticket under
// the source's parent with the criterion, blocking the source as its order
// says, and takes the criterion off the source.
func TestARequestSplitsACriterionInACommandTracker(t *testing.T) {
	t.Parallel()
	ct, read := cmdTracker(t,
		fakeCmdTicket{Key: "XY-4000", Title: "Statements epic", Status: "Todo"},
		fakeCmdTicket{Key: "XY-4079", Title: "Chargebacks", Description: srcDesc, Status: "Todo", Parent: "XY-4000"})
	rg, d := applyRequestOn(t, ct, decision.Request{Ticket: "XY-4079", Summary: "Search finds chargebacks",
		Criterion: moving, Order: decision.OrderBefore, ProposedBy: "architect"})

	filed := rg.applySteps(t, "XY-4079")[StepFiled].Filed
	if filed == "" {
		t.Fatalf("no ticket filed; steps = %+v", rg.applySteps(t, "XY-4079"))
	}
	nt := read(filed)
	if nt.Parent != "XY-4000" {
		t.Errorf("%s parent = %q, want XY-4000, the source's parent", filed, nt.Parent)
	}
	if got := tracker.CriteriaItems(nt.Description); len(got) != 1 || !tracker.SameCriterion(got[0], moving) {
		t.Errorf("%s criteria = %q, want the split criterion", filed, got)
	}
	src := read("XY-4079")
	if !slices.Contains(nt.Blocks, "XY-4079") || len(src.Blocks) != 0 {
		t.Errorf("%s blocks %q and XY-4079 blocks %q, want %s blocking XY-4079 alone", filed, nt.Blocks, src.Blocks, filed)
	}
	if got := tracker.CriteriaItems(src.Description); !slices.Equal(got, []string{"A chargeback is recorded"}) {
		t.Errorf("XY-4079 criteria = %q, want the split criterion removed", got)
	}
	if d.AppliedAt.IsZero() {
		t.Errorf("decision = %+v, want it applied", d)
	}
	if s := rg.applySteps(t, "XY-4079")[StepLinked]; !strings.Contains(s.Detail, filed) || !strings.Contains(s.Detail, "blocking XY-4079") {
		t.Errorf("XY-4079's link step = %+v, want %s linked as blocking XY-4079 recorded", s, filed)
	}
	if s := rg.applySteps(t, "XY-4079")[StepMoved]; !strings.Contains(s.Detail, "Removed") {
		t.Errorf("XY-4079's criteria step = %+v, want the removal recorded", s)
	}
}

// A criterion that is not on the source fails the apply with the reason:
// nothing is filed or edited, and the decision goes back to its person.
func TestARequestWhoseCriterionMatchesNoneFailsWithTheReason(t *testing.T) {
	t.Parallel()
	ct, read := cmdTracker(t, fakeCmdTicket{Key: "XY-4079", Title: "Chargebacks", Description: srcDesc, Status: "Todo"})
	_, d := applyRequestOn(t, ct, decision.Request{Ticket: "XY-4079", Summary: "Split",
		Criterion: "Search finds refunds", ProposedBy: "qa"})

	if d.State != store.PersonDecisionOpen || !d.AppliedAt.IsZero() || !strings.Contains(d.ApplyError, "Search finds refunds") {
		t.Errorf("decision = state %q, applied %v, error %q; want it open again naming the criterion", d.State, d.AppliedAt, d.ApplyError)
	}
	if got := read("XY-4079").Description; got != srcDesc {
		t.Errorf("XY-4079 description = %q, want it untouched", got)
	}
	if cs := read("XY-4079").Comments; len(cs) != 0 {
		t.Errorf("XY-4079 comments = %q, want none: the reason is in the inbox", cs)
	}
	// J-101 would be the first ticket the fake files.
	if _, err := ct.Get(context.Background(), "J-101"); err == nil {
		t.Error("a ticket was filed for a criterion that matched none")
	}
}

// A move that lands on one target but not another is reported, on the
// source and in the decision, and the source keeps the criterion rather
// than losing it half-moved.
func TestAMoveThatPartlyFailsIsReported(t *testing.T) {
	t.Parallel()
	ct, read := cmdTracker(t,
		fakeCmdTicket{Key: "XY-4076", Title: "Chargebacks", Description: srcDesc, Status: "Todo"},
		fakeCmdTicket{Key: "XY-4077", Title: "Search", Description: dstDesc, Status: "Todo"})
	rg, d := applyRequestOn(t, ct, decision.Request{Ticket: "XY-4076", Summary: "Move search",
		Criterion: moving, MoveTo: []string{"XY-4077", "XY-4999"}, ProposedBy: "qa"})

	if got := tracker.CriteriaItems(read("XY-4076").Description); len(got) != 2 {
		t.Errorf("XY-4076 criteria = %q, want it to keep the criterion", got)
	}
	if d.State != store.PersonDecisionOpen || !strings.Contains(d.ApplyError, "XY-4999") {
		t.Errorf("decision = state %q, error %q; want it open again naming XY-4999", d.State, d.ApplyError)
	}
	if s := rg.applySteps(t, "XY-4076")[StepCriteriaFailed]; !strings.Contains(s.Detail, "XY-4077") || !strings.Contains(s.Detail, "XY-4999") {
		t.Errorf("XY-4076's failed step = %+v, want what landed (XY-4077) and what did not (XY-4999)", s)
	}
	if cs := read("XY-4076").Comments; len(cs) != 0 {
		t.Errorf("XY-4076 comments = %q, want none: the failure is on the timeline", cs)
	}
}
