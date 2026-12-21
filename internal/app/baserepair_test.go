package app

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/drafts"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/filetracker"
)

// askedRunner is the architect for a diagnosis: it answers reply and keeps
// each prompt it was given.
type askedRunner struct {
	mu      sync.Mutex
	reply   string
	prompts []string
}

func (a *askedRunner) Start(_ context.Context, req runtime.Request) (runtime.Result, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.prompts = append(a.prompts, req.Prompt)
	return runtime.Result{Text: a.reply}, nil
}

func (a *askedRunner) asked() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.prompts)
}

const fixReply = "Read the logs.\n```afm-repair\n" + `{"verdict":"fix","summary":"Invoice totals round to the cent again after DEV-28",` +
	`"context":"DEV-28 changed invoice totals to floats; TestInvoiceTotals fails on main.",` +
	`"criteria":["TestInvoiceTotals passes on main","Invoice totals are kept in cents, as DEV-28's criteria ask"],` +
	`"why":"DEV-28's own criteria keep totals in cents; the merge broke that"}` + "\n```\n"

const productReply = "```afm-repair\n" + `{"verdict":"product","requirement":"prd-billing 4.2: a card number is never kept",` +
	`"why":"the test asks ORBIT to hold no card number, and DEV-28's criteria ask it to keep one"}` + "\n```\n"

// repairFixture is baseFixture with DEV-28 merged by afm and main red on its
// merge commit, as a real merge can leave a main, with an
// architect answering reply and a tracker to create the fix ticket in.
type repairFixture struct {
	*backendFixture
	arch   *askedRunner
	tr     *filetracker.Tracker
	starts *starts
}

func newRepairFixture(t *testing.T, reply string) *repairFixture {
	t.Helper()
	f := baseFixture(t)
	ctx := context.Background()
	if _, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-28", api.EpicMergeRequest{Confirm: true}); err != nil {
		t.Fatal(err)
	}
	f.ticketDone(t, "DEV-28")
	f.prs.set(func(p *fakePRs) {
		p.checks = map[string]github.Checks{"mh8": {Total: 3, Failing: []string{"test"}}}
		p.logs = map[string][]github.FailedCheck{"mh8": {{Name: "test", JobID: 7, Log: "--- FAIL: TestInvoiceTotals\n    want 1050, got 1049.99"}}}
	})
	ft, err := filetracker.New(t.TempDir(), filetracker.Config{Prefix: "BILL", Statuses: []string{"Todo", "Done"}, Done: []string{"Done"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetRunStart(ctx, f.run.ID, `{"Project":"AgenticForeman 0.1","GitHubRepo":"o/r","Builders":3}`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.CreateIntake(ctx, store.IntakeDoc{Name: "prd-billing", Version: "v1.2", Epic: fixtureEpic, Format: "markdown",
		Text: "4.2 Invoice totals are kept in cents.", By: "n"}, nil); err != nil {
		t.Fatal(err)
	}
	rf := &repairFixture{backendFixture: f, arch: &askedRunner{reply: reply}, tr: ft, starts: newStarts(f.st)}
	p := pack.Default()
	p.Tracker.Team = "BILL"
	p.Statuses.Ready = "Todo"
	f.b.cfg.Pack = p
	f.b.cfg.Architect = func() (plan.Runner, error) { return rf.arch, nil }
	f.b.cfg.Creator = func(pack.Pack) (drafts.Tracker, error) { return &teamTracker{Tracker: ft}, nil }
	f.b.cfg.Tracker = func() (ticketGetter, error) {
		return keyedTracker{"DEV-28": {Key: "DEV-28", Title: "Invoices API",
			Description: "## Acceptance criteria\n\n* Invoice totals are kept in cents\n"}}, nil
	}
	f.b.start = rf.starts.start
	return rf
}

// repairDecision is the one open decision afm filed for the red main.
func (f *repairFixture) repairDecision(t *testing.T) api.InboxItem {
	t.Helper()
	items, err := f.b.Inbox(context.Background(), api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	var got []api.InboxItem
	for _, it := range items {
		if it.Kind == "decision" {
			got = append(got, it)
		}
	}
	if len(got) != 1 {
		t.Fatalf("inbox decisions = %+v, want the one for the red main", got)
	}
	return got[0]
}

// checkDecisionKind fails t unless decision id is of kind want: a red
// base is the operator's to repair unless it needs a product call.
func checkDecisionKind(t *testing.T, b *backend, id int64, want string) {
	t.Helper()
	d, err := b.st.PersonDecisionByID(context.Background(), id)
	if err != nil || d.Kind != want {
		t.Errorf("decision %d is of kind %q (%v), want %q", id, d.Kind, err, want)
	}
}

// A red main after an afm merge is diagnosed by the architect from the
// failing jobs' logs, the merged ticket's criteria and the epic's
// requirements, and put to a person as a decision with a drafted fix
// ticket, once.
func TestARedMainAfterAnAfmMergeDraftsAFixTicketForAPersonToApprove(t *testing.T) {
	t.Parallel()
	f := newRepairFixture(t, fixReply)
	ctx := context.Background()

	f.b.repairBases(ctx)

	prompts := f.arch.asked()
	if len(prompts) != 1 {
		t.Fatalf("architect asked %d times, want once", len(prompts))
	}
	for _, want := range []string{"o/r", "main", "DEV-28 #8 as mh8", "test", "--- FAIL: TestInvoiceTotals", "Invoice totals are kept in cents",
		"prd-billing v1.2", "4.2 Invoice totals are kept in cents.", "afm-repair"} {
		if !strings.Contains(prompts[0], want) {
			t.Errorf("architect's prompt lacks %q:\n%s", want, prompts[0])
		}
	}
	d := f.repairDecision(t)
	checkDecisionKind(t, f.b, d.Decision, store.PersonDecisionOperator)
	for _, want := range []string{"main of o/r is red", "after afm merged DEV-28 #8 as mh8", "test", "TestInvoiceTotals",
		"Invoice totals round to the cent again after DEV-28", "DEV-28 changed invoice totals to floats",
		"TestInvoiceTotals passes on main", "Invoice totals are kept in cents, as DEV-28's criteria ask"} {
		if !strings.Contains(d.Text, want) {
			t.Errorf("decision lacks %q:\n%s", want, d.Text)
		}
	}
	if len(d.Options) != 3 || !strings.HasPrefix(d.Options[0], "Create the fix ticket") || !strings.HasPrefix(d.Options[1], "Revert") ||
		!strings.HasPrefix(d.Options[2], "Leave it to a person") {
		t.Errorf("options = %q, want create and build it, revert the merge, or leave it to a person", d.Options)
	}
	pd, err := f.b.Decision(ctx, d.Decision)
	if err != nil || pd.Recommended != 1 {
		t.Errorf("decision = %+v, %v; want creating the fix ticket recommended", pd, err)
	}
	if got := f.repairLines(t); !slices.Equal(got, []string{"o/r: main is red since DEV-28 #8 as mh8, fix: drafted, waiting for decision " +
		itoa(d.Decision)}) {
		t.Errorf("epic page repairs = %q, want the drafted fix waiting for the decision", got)
	}

	// Asked once: the next sweep finds the repair already under way.
	f.b.repairBases(ctx)
	if n := len(f.arch.asked()); n != 1 {
		t.Errorf("architect asked %d times after a second sweep, want still once", n)
	}
	f.repairDecision(t)
}

// A person's yes creates the fix ticket in the epic's tracker, with its
// context and criteria, and starts it building at once in its own run;
// tickets of every other run in that repo wait for it, and merges into the
// repo stay stopped until main is green again.
func TestApprovingTheFixCreatesItAndItBuildsFirstUntilMainIsGreen(t *testing.T) {
	t.Parallel()
	f := newRepairFixture(t, fixReply)
	ctx := context.Background()
	f.b.repairBases(ctx)
	d := f.repairDecision(t)

	if _, err := f.b.AnswerDecision(ctx, d.Decision, api.AnswerOptions{Option: "1", By: "naresh"}); err != nil {
		t.Fatal(err)
	}
	f.assertFixTicket(t)
	fixRun := <-f.starts.runs
	all := f.starts.all()
	if len(all) != 1 || !slices.Equal(all[0].Tickets, []string{"BILL-1"}) || !all[0].AutoApprovePlan || all[0].GitHubRepo != "o/r" || all[0].Builders != 3 {
		t.Fatalf("starts = %+v, want one run of BILL-1 alone, approved by the person's yes, on the merged run's options", all)
	}
	pd, err := f.b.Decision(ctx, d.Decision)
	if err != nil || pd.AppliedAt.IsZero() || len(pd.Applied) == 0 || !strings.Contains(pd.Applied[0].Detail, "BILL-1") {
		t.Errorf("decision = %+v, %v; want it applied, naming the fix ticket", pd, err)
	}
	if got := f.repairLines(t); !slices.Equal(got, []string{"o/r: main is red since DEV-28 #8 as mh8, fix: BILL-1"}) {
		t.Errorf("epic page repairs = %q, want the fix ticket named", got)
	}

	// The fix builds first: every other run's ticket in o/r waits for it.
	gate := repairGate{st: f.st, runID: f.run.ID}
	if why, err := gate.FixFirst(ctx, "DEV-29"); err != nil || !strings.Contains(why, "BILL-1") || !strings.Contains(why, "main of o/r is red") {
		t.Errorf("DEV-29's wait = %q, %v; want it behind the fix BILL-1", why, err)
	}
	if why, err := (repairGate{st: f.st, runID: fixRun}).FixFirst(ctx, "BILL-1"); err != nil || why != "" {
		t.Errorf("the fix's own wait = %q, %v; want none", why, err)
	}
	if _, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true}); err == nil {
		t.Fatal("DEV-31 merged into a red main")
	}
	f.assertGreenEndsIt(t, gate)
}

// assertFixTicket checks the fix ticket afm created: the drafted summary,
// its context with the merge and failing checks, and criteria the planner
// finds.
func (f *repairFixture) assertFixTicket(t *testing.T) {
	t.Helper()
	fix, err := f.tr.Get(context.Background(), "BILL-1")
	if err != nil {
		t.Fatalf("fix ticket not created: %v", err)
	}
	if fix.Title != "Invoice totals round to the cent again after DEV-28" || !tracker.HasCriteria(fix.Description) {
		t.Errorf("fix ticket = %+v, want the drafted summary with criteria the planner finds", fix)
	}
	for _, want := range []string{"Repo: o/r", "DEV-28 changed invoice totals to floats", "DEV-28 #8 as mh8", "test",
		"* TestInvoiceTotals passes on main"} {
		if !strings.Contains(fix.Description, want) {
			t.Errorf("fix ticket's description lacks %q:\n%s", want, fix.Description)
		}
	}
}

// assertGreenEndsIt turns main green and checks the repair ends: nothing
// waits for the fix, the epic page line goes and merges resume.
func (f *repairFixture) assertGreenEndsIt(t *testing.T, gate repairGate) {
	t.Helper()
	ctx := context.Background()
	f.prs.set(func(p *fakePRs) { p.checks = nil })
	f.b.repairBases(ctx)
	if why, err := gate.FixFirst(ctx, "DEV-29"); err != nil || why != "" {
		t.Errorf("DEV-29's wait once main is green = %q, %v; want none", why, err)
	}
	if got := f.repairLines(t); len(got) != 0 {
		t.Errorf("epic page repairs once main is green = %q, want none", got)
	}
	f.prs.set(func(p *fakePRs) { p.contains["h10"] = []string{"t1", "mh8"} })
	if _, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true}); err != nil {
		t.Errorf("DEV-31 once main is green: %v", err)
	}
}

// A failure that contradicts a requirement is put to a person naming the
// requirement, with no fix proposed.
func TestARedMainNeedingAProductCallNamesTheRequirementAndProposesNoFix(t *testing.T) {
	t.Parallel()
	f := newRepairFixture(t, productReply)
	ctx := context.Background()
	f.b.repairBases(ctx)

	d := f.repairDecision(t)
	checkDecisionKind(t, f.b, d.Decision, store.PersonDecisionProduct)
	for _, want := range []string{"needs a product call", "prd-billing 4.2: a card number is never kept", "DEV-28 #8 as mh8"} {
		if !strings.Contains(d.Text, want) {
			t.Errorf("decision lacks %q:\n%s", want, d.Text)
		}
	}
	if slices.ContainsFunc(d.Options, func(o string) bool { return strings.HasPrefix(o, "Create") }) {
		t.Errorf("options = %q, want no fix ticket offered", d.Options)
	}
	if _, err := f.b.AnswerDecision(ctx, d.Decision, api.AnswerOptions{Option: "1", By: "naresh"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tr.Get(ctx, "BILL-1"); err == nil {
		t.Error("a ticket was created for a product call")
	}
	if len(f.starts.all()) != 0 {
		t.Error("a run started for a product call")
	}
	if got := f.repairLines(t); len(got) != 1 || !strings.Contains(got[0], "fix: none, left to naresh") {
		t.Errorf("epic page repairs = %q, want no fix, left to the person", got)
	}
}

// Choosing to revert creates nothing and says how: afm never merges, so the
// person reverts the merge on GitHub.
func TestChoosingToRevertTellsThePersonHow(t *testing.T) {
	t.Parallel()
	f := newRepairFixture(t, fixReply)
	ctx := context.Background()
	f.b.repairBases(ctx)
	d := f.repairDecision(t)
	if _, err := f.b.AnswerDecision(ctx, d.Decision, api.AnswerOptions{Option: "2", By: "naresh"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tr.Get(ctx, "BILL-1"); err == nil {
		t.Error("a fix ticket was created for a revert")
	}
	pd, err := f.b.Decision(ctx, d.Decision)
	if err != nil || len(pd.Applied) == 0 || !strings.Contains(pd.Applied[0].Detail, "revert #8") {
		t.Errorf("decision = %+v, %v; want it to say to revert #8 on GitHub", pd, err)
	}
	if got := f.repairLines(t); len(got) != 1 || !strings.Contains(got[0], "fix: none, naresh chose to revert #8") {
		t.Errorf("epic page repairs = %q", got)
	}
}

// An architect that cannot be asked, or answers nothing afm can read, still
// leaves the person a decision, naming the failure, with no drafted fix.
func TestARedMainWithNoDiagnosisStillAsksAPerson(t *testing.T) {
	t.Parallel()
	f := newRepairFixture(t, "I could not tell.")
	ctx := context.Background()
	f.b.repairBases(ctx)
	d := f.repairDecision(t)
	if !strings.Contains(d.Text, "afm could not diagnose it") || !strings.Contains(d.Text, "TestInvoiceTotals") {
		t.Errorf("decision = %s, want it to say afm could not diagnose it, with the failing log", d.Text)
	}
	if slices.ContainsFunc(d.Options, func(o string) bool { return strings.HasPrefix(o, "Create") }) {
		t.Errorf("options = %q, want no fix ticket offered without a draft", d.Options)
	}
}

// A red main afm did not turn red (its tip is no afm merge) is left alone.
func TestARedMainNotAfterAnAfmMergeIsNotDiagnosed(t *testing.T) {
	t.Parallel()
	f := newRepairFixture(t, fixReply)
	f.prs.set(func(p *fakePRs) {
		p.tips["main"] = "x9"
		p.checks = map[string]github.Checks{"x9": {Total: 1, Failing: []string{"test"}}}
	})
	f.b.repairBases(context.Background())
	if n := len(f.arch.asked()); n != 0 {
		t.Errorf("architect asked %d times about a red main afm did not merge into last", n)
	}
}

// A main whose CI run on afm's merge was cancelled, every other check
// passing, is not red: afm drafts no repair, blames no merge, says the run
// was cancelled in the inbox and keeps merging into it, as a cancelled
// scanner job can leave it.
func TestACancelledMainAfterAnAfmMergeIsNotRedAndDraftsNoFix(t *testing.T) {
	t.Parallel()
	f := newRepairFixture(t, fixReply)
	ctx := context.Background()
	f.prs.set(func(p *fakePRs) {
		p.checks = map[string]github.Checks{"mh8": {Total: 3, Failing: []string{"sonar"}, Cancelled: []string{"sonar"}}}
		p.logs = nil
	})
	f.b.repairBases(ctx)
	if n := len(f.arch.asked()); n != 0 {
		t.Errorf("architect asked %d times about a cancelled main", n)
	}
	if got := f.baseNotices(t); len(got) != 0 {
		t.Errorf("red base notices = %q, want none for a cancelled run", got)
	}
	items, err := f.b.Inbox(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(items, func(it api.InboxItem) bool { return it.Kind == "decision" }) {
		t.Errorf("inbox = %+v, want no repair decision", items)
	}
	want := "main's CI was cancelled on mh8 (sonar), so afm does not call it red and merges into it as on a green base"
	i := slices.IndexFunc(items, func(it api.InboxItem) bool { return it.Kind == api.InboxBaseCancelled })
	if i < 0 || items[i].Subject != "o/r" || items[i].Text != want {
		t.Errorf("inbox = %+v, want the cancelled base notice for o/r", items)
	}
	got, err := f.b.EpicMerges(ctx, fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Stopped) != 0 || !slices.Equal(got.Cancelled, []string{"o/r: " + want}) {
		t.Errorf("Ready to merge = %+v, want nothing stopped and the cancelled notice", got)
	}
	if p := dev31(t, f.backendFixture); slices.ContainsFunc(p.Waits, func(w string) bool { return strings.Contains(w, "is red") }) {
		t.Errorf("DEV-31 = %+v, want it not waiting on a red base", p)
	}
}

// An answer given in the tracker is applied by the next sweep.
func TestARepairAnsweredOutsideAfmIsAppliedByTheSweep(t *testing.T) {
	t.Parallel()
	f := newRepairFixture(t, fixReply)
	ctx := context.Background()
	f.b.repairBases(ctx)
	d := f.repairDecision(t)
	if _, err := f.st.AnswerPersonDecision(ctx, d.Decision, 1, "", "pat"); err != nil {
		t.Fatal(err)
	}
	f.b.repairBases(ctx)
	if _, err := f.tr.Get(ctx, "BILL-1"); err != nil {
		t.Fatalf("fix ticket not created from the tracker's answer: %v", err)
	}
	f.b.repairBases(ctx)
	if _, err := f.tr.Get(ctx, "BILL-2"); err == nil {
		t.Error("a second fix ticket was created")
	}
}

// A red base's fix is posted for approval ahead of the other pull requests
// of its repo, which follow once it is.
func TestTheFixIsPostedForApprovalAheadOfOthers(t *testing.T) {
	t.Parallel()
	f := reviewFixture(t)
	moreReviews(t, f, 1) // DEV-40, the fix
	h := &webhookFake{}
	withWebhook(f, h)
	ctx := context.Background()
	if err := f.b.record(ctx, baseRepair{DecisionID: 1, Repo: "o/r", Base: "main", Tip: "mh8", Merge: "DEV-30 #9 as mh8",
		Ticket: "DEV-30", PR: 9, RunID: f.run.ID, Fix: "DEV-40", FixRun: f.run.ID}); err != nil {
		t.Fatal(err)
	}

	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	f.b.hooks.Wait()
	if len(h.texts) != 1 || !strings.Contains(h.texts[0], "DEV-40") || notified(t, f, "DEV-28") {
		t.Fatalf("posted %q, want the fix DEV-40 alone first", h.texts)
	}
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	f.b.hooks.Wait()
	if len(h.texts) != 2 || !strings.Contains(h.texts[1], "DEV-28") {
		t.Errorf("posted %q, want DEV-28 once the fix was posted", h.texts)
	}
}

// repairLines are the epic page's repair lines.
func (f *repairFixture) repairLines(t *testing.T) []string {
	t.Helper()
	got, err := f.b.EpicMerges(context.Background(), fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	return got.Repairs
}
