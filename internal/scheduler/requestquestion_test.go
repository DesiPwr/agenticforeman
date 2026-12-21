package scheduler

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/filetracker"
)

const exportSummary = "File the statement export"

// requestRig is a run on a real file tracker holding the requesting
// ticket, DEV-1, in status. Each call of the returned func is one start of
// the run's scheduler, as a server restart or a continue makes.
func requestRig(t *testing.T, status string) (*rig, *filetracker.Tracker, string, func() *Scheduler) {
	t.Helper()
	r := newRig(t)
	dir := t.TempDir()
	ft, err := filetracker.New(dir, filetracker.Config{Prefix: "DEV", Statuses: []string{"Todo", "In Progress", "In Review", "Done"}, Done: []string{"Done"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ft.Create(context.Background(), tracker.NewTicket{Team: "DEV", Project: "AgenticForeman 0.1", Status: status,
		Title: "Statements", Description: "Statements.\n\n## Acceptance criteria\n\n* A statement lists its charges\n"}); err != nil {
		t.Fatal(err)
	}
	start := func() *Scheduler {
		s := r.scheduler(t, 1)
		s.d.Tracker, s.d.Decisions = ft, r.store
		s.cfg.DoneState = "Done"
		// These tests follow a ticket request's question ticket, which
		// only a pack sending every kind to the tracker files.
		s.cfg.DecisionsInTracker = []string{store.PersonDecisionProduct, store.PersonDecisionTicketRequest, store.PersonDecisionOperator}
		return s
	}
	return r, ft, dir, start
}

// fileExportRequest files DEV-1's builder's request for a follow-up ticket.
func fileExportRequest(t *testing.T, r *rig) store.PersonDecision {
	t.Helper()
	d, err := decision.FileRequest(context.Background(), r.store, r.runID, decision.Request{Ticket: "DEV-1", Summary: exportSummary,
		Description: "Statements need an export.", Criteria: []string{"A statement exports as CSV"}, ProposedBy: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func ticketFile(t *testing.T, dir, key string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, key+".md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func commentBodies(t *testing.T, ft *filetracker.Tracker, key string) []string {
	t.Helper()
	cs, err := ft.Comments(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Body
	}
	return out
}

// fileTitledRequest files req with a one-line question: a moved criterion
// makes too long a question for a title, so one is written before it can
// be filed.
func fileTitledRequest(t *testing.T, r *rig, req decision.Request) {
	t.Helper()
	ctx := context.Background()
	d, err := decision.FileRequest(ctx, r.store, r.runID, req)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SetPersonDecisionTitle(ctx, d.ID, "Apply DEV-1's ticket request?"); err != nil {
		t.Fatal(err)
	}
}

// A ticket request's question ticket is related to the requester, never
// blocking it, whether it asks for a new ticket or moves a criterion: the
// requester stays ready while the question is open, rather than waiting
// for it for good.
func TestATicketRequestsQuestionDoesNotBlockTheRequester(t *testing.T) {
	t.Parallel()
	for name, req := range map[string]decision.Request{
		"new ticket":    {Ticket: "DEV-1", Summary: exportSummary, Criteria: []string{"It exports"}},
		"move criteria": {Ticket: "DEV-1", Summary: "Split off the charges", Criterion: "A statement lists its charges"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r, ft, dir, start := requestRig(t, "Todo")
			fileTitledRequest(t, r, req)
			start().syncDecisions(ctx)
			set, err := ft.ListReady(ctx, tracker.Query{Team: "DEV", Project: "AgenticForeman 0.1", State: "Todo"})
			if err != nil {
				t.Fatal(err)
			}
			if len(set.Blocked) != 0 || !slices.ContainsFunc(set.Ready, func(tk tracker.Ticket) bool { return tk.Key == "DEV-1" }) {
				t.Errorf("ready %v, blocked %v: want DEV-1 ready and nothing blocked", set.Ready, set.Blocked)
			}
			if f := ticketFile(t, dir, "DEV-2"); !strings.Contains(f, "related: DEV-1") {
				t.Errorf("the question DEV-2 =\n%s\nwant it related to DEV-1", f)
			}
		})
	}
}

// A request answered "apply" while no run builds is applied by the run's
// next start: the ticket is filed as DEV-1's follow-up, and its question
// ticket gets the answer and the applied key and moves to Done.
func TestAnAnsweredTicketRequestSurvivesARestartAndIsApplied(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, ft, dir, start := requestRig(t, "In Review")
	d := fileExportRequest(t, r)
	start().syncDecisions(ctx)
	if _, err := decision.Answer(ctx, r.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}

	if err := finish(t, runAsync(ctx, start())); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertExportFiled(t, r, ft, dir, d.ID, "DEV-3")
	if got, _ := r.store.PersonDecisionByID(ctx, d.ID); got.AppliedAt.IsZero() {
		t.Error("the request's decision is not marked applied")
	}
	if evs, _ := r.store.DecisionEvents(ctx, EventDecisionApplied, d.ID); len(evs) == 0 {
		t.Error("no decision_applied events for the request")
	}
	if tk, _ := ft.Get(ctx, "DEV-1"); tk.Status != "In Review" {
		t.Errorf("DEV-1 = %q, want it left In Review: a follow-up does not resume its requester", tk.Status)
	}
}

// A request's ticket is filed once, however often applying it is tried,
// as when marking it applied failed after the filing.
func TestARequestedTicketIsFiledOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, ft, _, start := requestRig(t, "In Review")
	d := fileExportRequest(t, r)
	d, err := decision.Answer(ctx, r.store, d.ID, "1", "", "Naresh", decision.ViaAfm)
	if err != nil {
		t.Fatal(err)
	}
	req, err := decision.RequestOf(ctx, r.store, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	s := start()
	for range 2 {
		if key, err := s.fileRequested(ctx, d, req); err != nil || key != "DEV-2" {
			t.Fatalf("fileRequested = %q, %v, want DEV-2 each time", key, err)
		}
	}
	if _, err := ft.Get(ctx, "DEV-3"); err == nil {
		t.Error("DEV-3 exists: the request was filed twice")
	}
}

// failingCreate is a file tracker whose next Create fails, as a tracker
// down in an outage does.
type failingCreate struct {
	*filetracker.Tracker
	fail bool
}

func (f *failingCreate) Create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error) {
	if f.fail {
		f.fail = false
		return tracker.Ticket{}, fmt.Errorf("tracker is down")
	}
	return f.Tracker.Create(ctx, nt) //nolint:wrapcheck // the fake passes it on
}

// A filing that fails leaves the answer unapplied, and the next poll
// files it: nothing answered is lost.
func TestAFailedFilingIsTriedAgainAtTheNextPoll(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, ft, dir, start := requestRig(t, "In Review")
	d := fileExportRequest(t, r)
	s := start()
	s.syncDecisions(ctx)
	if _, err := decision.Answer(ctx, r.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	s.d.Tracker = &failingCreate{Tracker: ft, fail: true}
	l := newLoop()
	s.applyRequests(ctx, l)
	if got, _ := r.store.PersonDecisionByID(ctx, d.ID); !got.AppliedAt.IsZero() {
		t.Fatal("the request is marked applied though its ticket was not filed")
	}
	s.applyRequests(ctx, l)
	assertExportFiled(t, r, ft, dir, d.ID, "DEV-3")
}

// assertExportFiled checks the export ticket was filed once, as key,
// related to DEV-1, and the question DEV-2 closed with the answer naming it.
func assertExportFiled(t *testing.T, r *rig, ft *filetracker.Tracker, dir string, id int64, key string) {
	t.Helper()
	ctx := context.Background()
	got, err := ft.Get(ctx, key)
	if err != nil || got.Title != exportSummary {
		t.Fatalf("%s = %+v (%v), want the export filed", key, got, err)
	}
	if f := ticketFile(t, dir, key); !strings.Contains(f, "related: DEV-1") || strings.Contains(f, "blocked_by") {
		t.Errorf("%s =\n%s\nwant it related to DEV-1 as a follow-up", key, f)
	}
	if _, err := ft.Get(ctx, fmt.Sprintf("DEV-%d", 4)); err == nil {
		t.Error("DEV-4 exists: the request was filed twice")
	}
	q, _ := ft.Get(ctx, "DEV-2")
	if q.Status != "Done" {
		t.Errorf("question DEV-2 = %q, want Done", q.Status)
	}
	cs := commentBodies(t, ft, "DEV-2")
	if !slices.ContainsFunc(cs, func(c string) bool {
		return strings.HasPrefix(c, tracker.AnswerPrefix) && strings.Contains(c, "Applied: "+key)
	}) {
		t.Errorf("comments on DEV-2 = %q, want \"Answer: ... Applied: %s\"", cs, key)
	}
	if _, err := r.store.PersonDecisionByID(ctx, id); err != nil {
		t.Fatal(err)
	}
}

// oldAfmRequest is a request as afm filed it before repair: DEV-1's request answered
// "apply", marked applied with nothing filed, and its question ticket
// blocking DEV-1.
func oldAfmRequest(t *testing.T, r *rig, ft *filetracker.Tracker) store.PersonDecision {
	t.Helper()
	ctx := context.Background()
	d := fileExportRequest(t, r)
	q, err := ft.FileQuestion(ctx, tracker.Question{Team: "DEV", Project: "AgenticForeman 0.1", Summary: "Q: apply it?",
		Context: "asked", Options: d.Options, Source: "afm run", Blocks: "DEV-1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SetPersonDecisionTicket(ctx, d.ID, q.Key, q.URL, decision.BecauseAsked); err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Answer(ctx, r.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	if err := r.store.MarkPersonDecisionApplied(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	return d
}

// The repair on start applies a request an older afm marked applied but
// never filed, and closes and unlinks its blocking question, so the
// requester is no longer blocked. It runs once.
func TestTheRepairOnStartAppliesALostRequestAndUnblocksTheRequester(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, ft, dir, start := requestRig(t, "In Review")
	d := oldAfmRequest(t, r, ft)
	if f := ticketFile(t, dir, "DEV-1"); !strings.Contains(f, "blocked_by: DEV-2") {
		t.Fatalf("DEV-1 =\n%s\nwant it blocked by its question, as an earlier afm left it", f)
	}

	if err := finish(t, runAsync(ctx, start())); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertExportFiled(t, r, ft, dir, d.ID, "DEV-3")
	if f := ticketFile(t, dir, "DEV-1"); strings.Contains(f, "blocked_by") {
		t.Errorf("DEV-1 =\n%s\nwant its question unlinked", f)
	}
	if err := finish(t, runAsync(ctx, start())); err != nil {
		t.Fatalf("Run again: %v", err)
	}
	if _, err := ft.Get(ctx, "DEV-4"); err == nil {
		t.Error("DEV-4 exists: the repair ran twice")
	}
}

// A request an older afm did apply, as its comment on the requester says,
// is not filed again; its question is still closed and unlinked.
func TestTheRepairOnStartDoesNotFileAnAppliedRequestAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, ft, dir, start := requestRig(t, "In Review")
	d := oldAfmRequest(t, r, ft)
	if err := ft.Comment(ctx, "DEV-1", fmt.Sprintf("afm filed DEV-9, %q, for this ticket's ticket request (decision %d, Naresh chose: apply).", exportSummary, d.ID)); err != nil {
		t.Fatal(err)
	}

	if err := finish(t, runAsync(ctx, start())); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := ft.Get(ctx, "DEV-3"); err == nil {
		t.Error("DEV-3 exists: an applied request was filed again")
	}
	if q, _ := ft.Get(ctx, "DEV-2"); q.Status != "Done" {
		t.Errorf("question DEV-2 = %q, want Done", q.Status)
	}
	if f := ticketFile(t, dir, "DEV-1"); strings.Contains(f, "blocked_by") {
		t.Errorf("DEV-1 =\n%s\nwant its question unlinked", f)
	}
	if cs := commentBodies(t, ft, "DEV-2"); !slices.ContainsFunc(cs, func(c string) bool { return strings.Contains(c, "Applied: DEV-9") }) {
		t.Errorf("comments on DEV-2 = %q, want the applied key DEV-9", cs)
	}
}
