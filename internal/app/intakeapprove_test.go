package app

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/drafts"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// fakeEditor is a tracker that keeps descriptions and comments. lose drops
// every description written, as a tracker that silently did nothing would.
type fakeEditor struct {
	mu       sync.Mutex
	tickets  map[string]tracker.Ticket
	writes   []string
	comments []string
	lose     bool
}

func (f *fakeEditor) Get(_ context.Context, key string) (tracker.Ticket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tickets[key], nil
}

func (f *fakeEditor) Comment(_ context.Context, key, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.comments = append(f.comments, key+": "+body)
	return nil
}

func (f *fakeEditor) SetDescription(_ context.Context, key, desc string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, key)
	if !f.lose {
		t := f.tickets[key]
		t.Description = desc
		f.tickets[key] = t
	}
	return nil
}

const bill20 = "Repo: billing\n\n## Acceptance criteria\n\n* The total is the sum of lines.\n* Totals show in the footer.\n\n" +
	"## Requirements\n\n* prd-billing@v1.3#4.2.1.s1\n"

// unstartedFixture keeps prd-billing v1.3 with BILL-20, which afm never
// built, carrying 4.2.1 and sitting in Todo, then takes in v1.4, which
// rewords 4.2.1. It returns the delta's one proposal.
func unstartedFixture(t *testing.T) (*backend, *fakeEditor, api.Proposal) {
	t.Helper()
	b := intakeBackend(t)
	ctx := context.Background()
	if _, err := b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: billing13}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetLedger(ctx, api.LedgerEntry{Clause: "prd-billing@v1.3#4.2.1.s1", Ticket: "BILL-20", State: store.LedgerCarried}); err != nil {
		t.Fatal(err)
	}
	ed := &fakeEditor{tickets: map[string]tracker.Ticket{"BILL-20": {Key: "BILL-20", Status: "Todo", Description: bill20}}}
	b.cfg.Editor = func() (ticketEditor, error) { return ed, nil }
	d, err := b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: billing14, DeltaFrom: "1.3", By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Delta.Proposals) != 1 || d.Delta.Proposals[0].Kind != "edit" {
		t.Fatalf("proposals = %+v, want one edit", d.Delta.Proposals)
	}
	return b, ed, d.Delta.Proposals[0]
}

// Approving an edit on a ticket not yet started rewrites its criteria and
// clause id in the tracker, reads them back, and comments what changed.
// Nothing reaches the tracker before the approval.
func TestApproveEditRewritesAnUnstartedTicket(t *testing.T) {
	t.Parallel()
	b, ed, p := unstartedFixture(t)
	if len(ed.writes)+len(ed.comments) != 0 {
		t.Fatalf("before approval: writes %q, comments %q; want nothing", ed.writes, ed.comments)
	}
	got, err := b.ApproveProposal(context.Background(), p.ID, api.ApproveRequest{By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Tracker == nil || got.Tracker.Action != api.TrackerUpdated || got.Tracker.Problem != "" {
		t.Fatalf("tracker = %+v, want updated with no problem", got.Tracker)
	}
	desc := ed.tickets["BILL-20"].Description
	if want := []string{"The total is the sum of lines, less discounts.", "Totals show in the footer."}; !slices.Equal(tracker.CriteriaItems(desc), want) {
		t.Errorf("criteria = %q, want %q", tracker.CriteriaItems(desc), want)
	}
	if !strings.Contains(desc, "prd-billing@v1.4#4.2.1.s1") || strings.Contains(desc, "@v1.3#") || !strings.HasPrefix(desc, "Repo: billing") {
		t.Errorf("description:\n%s\nwant the new clause id and the rest kept", desc)
	}
	if len(ed.comments) != 1 {
		t.Fatalf("comments = %q, want one", ed.comments)
	}
	for _, want := range []string{"BILL-20: ", "prd-billing v1.4", "acceptance criteria were updated"} {
		if !strings.Contains(ed.comments[0], want) {
			t.Errorf("comment lacks %q:\n%s", want, ed.comments[0])
		}
	}
}

// A write the read-back does not show is reported and left for a person.
func TestApproveEditReportsAFailedReadBack(t *testing.T) {
	t.Parallel()
	b, ed, p := unstartedFixture(t)
	ed.lose = true
	got, err := b.ApproveProposal(context.Background(), p.ID, api.ApproveRequest{By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if got.State != "approved" || got.Tracker == nil || !strings.Contains(got.Tracker.Problem, "BILL-20") {
		t.Errorf("answer = %+v %+v, want approved with the read-back's problem", got, got.Tracker)
	}
	if left := criteriaItemsOf(t, b); len(left) != 1 || left[0].Ticket != "BILL-20" || len(ed.comments) != 0 {
		t.Errorf("pending = %+v, comments %q; want BILL-20's edit in the inbox and no comment", left, ed.comments)
	}
}

// A ticket merged once and since sent back to To Do, as when QA fails it, is
// open again: it is edited where it is and gets no follow-up.
func TestApproveEditOnAReopenedTicketEditsIt(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"Todo", "In Progress", "QA Failed"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			checkReopened(t, status)
		})
	}
}

// checkReopened approves the v1.4 edit on BILL-12, merged and in status,
// and checks it was edited and nothing was drafted.
func checkReopened(t *testing.T, status string) {
	t.Helper()
	b, _ := deltaFixture(t)
	b.cfg.Pack.Statuses.QAFailed = "QA Failed"
	ctx := context.Background()
	old := "## Acceptance criteria\n\n* The total is the sum of lines.\n"
	ed := &fakeEditor{tickets: map[string]tracker.Ticket{"BILL-12": {Key: "BILL-12", Status: status, Description: old}}}
	b.cfg.Editor = func() (ticketEditor, error) { return ed, nil }
	d, err := b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: billing14, DeltaFrom: "1.3", By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	// The epic's page says the same before anyone approves.
	if a := b.changeAction(ctx, d.Delta.Proposals[0], map[string]string{"BILL-12": status}); a != api.ChangeEdit {
		t.Errorf("change action = %q, want %q", a, api.ChangeEdit)
	}
	got, err := b.ApproveProposal(ctx, d.Delta.Proposals[0].ID, api.ApproveRequest{By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Tracker == nil || got.Tracker.Action != api.TrackerUpdated || got.Tracker.Created != "" {
		t.Fatalf("tracker = %+v, want BILL-12 updated", got.Tracker)
	}
	want := []string{"The total is the sum of lines, less discounts."}
	if c := tracker.CriteriaItems(ed.tickets["BILL-12"].Description); !slices.Equal(c, want) {
		t.Errorf("criteria = %q, want %q", c, want)
	}
	if ds, err := b.st.IntakeDrafts(ctx, d.ID); err != nil || len(ds) != 0 {
		t.Errorf("drafts = %+v, %v; want none", ds, err)
	}
}

// Approving an edit on a ticket the tracker says is done edits nothing on
// it: afm creates a ticket carrying only the changed clause.
func TestApproveEditOnAFinishedTicketProposesAFollowUp(t *testing.T) {
	t.Parallel()
	// The last three are later than done in a team's workflow, so only afm's
	// record of the merge says they are finished.
	for _, status := range []string{"Done", "Ready for QA", "Deployed", "Completed", "UAT"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			checkFollowUp(t, status)
		})
	}
}

// checkFollowUp approves the v1.4 edit on BILL-12, merged and in status,
// and checks it got a follow-up instead of an edit.
func checkFollowUp(t *testing.T, status string) {
	t.Helper()
	b, _ := deltaFixture(t)
	ctx := context.Background()
	old := "## Acceptance criteria\n\n* The total is the sum of lines.\n"
	ed := &fakeEditor{tickets: map[string]tracker.Ticket{"BILL-12": {Key: "BILL-12", Status: status, Description: old}}}
	b.cfg.Editor = func() (ticketEditor, error) { return ed, nil }
	d, err := b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: billing14, DeltaFrom: "1.3", By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.ApproveProposal(ctx, d.Delta.Proposals[0].ID, api.ApproveRequest{By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ed.writes) != 0 || ed.tickets["BILL-12"].Description != old {
		t.Errorf("writes = %q, description %q; want BILL-12 not edited", ed.writes, ed.tickets["BILL-12"].Description)
	}
	if got.Tracker == nil || got.Tracker.Action != api.TrackerFollowUp || got.Tracker.FollowUp == "" {
		t.Fatalf("tracker = %+v, want a follow-up", got.Tracker)
	}
	ds, err := b.st.IntakeDrafts(ctx, d.ID)
	if err != nil || len(ds) != 1 {
		t.Fatalf("drafts = %+v, %v; want the follow-up", ds, err)
	}
	f := ds[0]
	if f.ID != got.Tracker.FollowUp || f.Ticket == "" || f.Ticket != got.Tracker.Created || len(f.DependsOn) != 0 ||
		!slices.Equal(f.Clauses, []string{"prd-billing@v1.4#4.2.1.s1"}) ||
		!slices.Equal(f.Criteria, []string{"The total is the sum of lines, less discounts."}) || !strings.Contains(f.Summary, "BILL-12") {
		t.Errorf("follow-up = %+v, tracker %+v", f, got.Tracker)
	}
	if len(ed.comments) != 0 {
		t.Errorf("comments = %q, want none on finished work", ed.comments)
	}
}

// A ticket in a QA status is finished work too.
func TestApproveEditOnATicketInQAProposesAFollowUp(t *testing.T) {
	t.Parallel()
	b, ed, p := unstartedFixture(t)
	tk := ed.tickets["BILL-20"]
	tk.Status = "In QA"
	ed.tickets["BILL-20"] = tk
	got, err := b.ApproveProposal(context.Background(), p.ID, api.ApproveRequest{By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ed.writes) != 0 || got.Tracker == nil || got.Tracker.Action != api.TrackerFollowUp {
		t.Errorf("writes = %q, tracker %+v; want a follow-up and no edit", ed.writes, got.Tracker)
	}
}

// A ticket in progress is open, so it is edited where it is, and its
// builder is told what changed.
func TestApproveEditOnATicketInProgressTellsItsBuilder(t *testing.T) {
	t.Parallel()
	b, ed, p := unstartedFixture(t)
	run := runWith(t, b.st, store.RunRunning, store.Ticket{Key: "BILL-20", State: scheduler.StateBuilding, Branch: "afm/bill-20"})
	tk := ed.tickets["BILL-20"]
	tk.Status = "In Progress"
	ed.tickets["BILL-20"] = tk
	got, err := b.ApproveProposal(context.Background(), p.ID, api.ApproveRequest{By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Tracker == nil || got.Tracker.Action != api.TrackerUpdated || !got.Tracker.Told || len(ed.writes) != 1 {
		t.Fatalf("tracker = %+v, writes %q; want the ticket edited and the builder told", got.Tracker, ed.writes)
	}
	ms, err := b.st.Inbox(context.Background(), run.ID, "builder-BILL-20")
	if err != nil || len(ms) != 1 || !strings.Contains(ms[0].Body, "less discounts") {
		t.Errorf("builder's messages = %+v, %v; want what changed", ms, err)
	}
}

// linkAny is a new-ticket tracker that also holds the ticket a follow-up
// waits for, so linking to it succeeds, as in a team's own tracker.
type linkAny struct{ drafts.Tracker }

func (linkAny) Link(context.Context, string, string, tracker.LinkKind) error { return nil }

// Work under way that no builder can be told of would ship without a change
// written into its ticket, so the change gets a follow-up that waits for it.
func TestApproveEditOnWorkOutOfReachProposesAFollowUp(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, status, run, state string
	}{
		{"pull request in review", "In Review", store.RunRunning, scheduler.StateReview},
		{"pull request of an ended run", "In Review", store.RunStopped, scheduler.StateReview},
		{"run ended while building", "In Progress", store.RunStopped, scheduler.StateBuilding},
		{"held", "In Progress", store.RunRunning, scheduler.StateHeld},
		{"in review again after a merge", "In Review", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			checkOutOfReach(t, tt.status, tt.run, tt.state)
		})
	}
}

// checkOutOfReach approves the v1.4 edit on BILL-12 in status, its newest
// record in state in a run in runState (only the earlier merge when empty),
// and checks it got a follow-up instead of an edit.
func checkOutOfReach(t *testing.T, status, runState, state string) {
	t.Helper()
	b, _ := deltaFixture(t)
	ctx := context.Background()
	creator := b.cfg.Creator
	b.cfg.Creator = func(p pack.Pack) (drafts.Tracker, error) {
		tr, err := creator(p)
		return linkAny{tr}, err
	}
	if runState != "" {
		runWith(t, b.st, runState, store.Ticket{Key: "BILL-12", State: state, Branch: "afm/bill-12"})
	}
	ed := &fakeEditor{tickets: map[string]tracker.Ticket{"BILL-12": {Key: "BILL-12", Status: status}}}
	b.cfg.Editor = func() (ticketEditor, error) { return ed, nil }
	d, err := b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: billing14, DeltaFrom: "1.3", By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	p := d.Delta.Proposals[0]
	if a := b.changeAction(ctx, p, map[string]string{"BILL-12": status}); a != api.ChangeNewTicket {
		t.Errorf("change action = %q, want %q", a, api.ChangeNewTicket)
	}
	got, err := b.ApproveProposal(ctx, p.ID, api.ApproveRequest{By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Tracker == nil || got.Tracker.Action != api.TrackerFollowUp || len(ed.writes) != 0 {
		t.Fatalf("tracker = %+v, writes %q; want a follow-up and no edit", got.Tracker, ed.writes)
	}
	ds, err := b.st.IntakeDrafts(ctx, d.ID)
	if err != nil || len(ds) != 1 || ds[0].Ticket == "" || !slices.Equal(ds[0].DependsOn, []string{"BILL-12"}) {
		t.Errorf("drafts = %+v, %v; want one follow-up waiting for BILL-12", ds, err)
	}
	if len(ed.comments) != 1 || !strings.Contains(ed.comments[0], "under way") {
		t.Errorf("comments = %q, tracker %+v, want BILL-12 told of the follow-up", ed.comments, got.Tracker)
	}
}

// Approving a removal comments on the ticket and, as it is not started,
// proposes dropping the criterion; nothing is deleted.
func TestApproveRemovalCommentsAndProposesADrop(t *testing.T) {
	t.Parallel()
	b := intakeBackend(t)
	ctx := context.Background()
	if _, err := b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: billing13}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetLedger(ctx, api.LedgerEntry{Clause: "prd-billing@v1.3#4.2.2.s1", Ticket: "BILL-21", State: store.LedgerCarried}); err != nil {
		t.Fatal(err)
	}
	desc := "## Acceptance criteria\n\n* Tax is shown.\n"
	ed := &fakeEditor{tickets: map[string]tracker.Ticket{"BILL-21": {Key: "BILL-21", Status: "Todo", Description: desc}}}
	b.cfg.Editor = func() (ticketEditor, error) { return ed, nil }
	noTax := "Version: 1.4\n\n### 4.2.1 Totals\n\nThe total is the sum of lines.\n"
	d, err := b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: noTax, DeltaFrom: "1.3", By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.ApproveProposal(ctx, d.Delta.Proposals[0].ID, api.ApproveRequest{By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Tracker == nil || got.Tracker.Action != api.TrackerCommented || got.Tracker.Drop != "Tax is shown." {
		t.Errorf("tracker = %+v, want a comment proposing to drop the criterion", got.Tracker)
	}
	if len(ed.writes) != 0 || ed.tickets["BILL-21"].Description != desc {
		t.Errorf("writes = %q; want nothing deleted", ed.writes)
	}
	if len(ed.comments) != 1 || !strings.Contains(ed.comments[0], "removed") || !strings.Contains(ed.comments[0], "Tax is shown.") {
		t.Errorf("comments = %q", ed.comments)
	}
}

// commentOnly is a tracker that comments but cannot rewrite a description.
type commentOnly struct{ f *fakeEditor }

func (c commentOnly) Get(ctx context.Context, key string) (tracker.Ticket, error) {
	return c.f.Get(ctx, key)
}
func (c commentOnly) Comment(ctx context.Context, key, body string) error {
	return c.f.Comment(ctx, key, body)
}

// A description a person edited in the tracker is kept when a later
// version rewrites the ticket's criteria, unless the change itself
// rewrites it (here, a clause id it names); the answer says which, and the
// comment names the new id only when the description changed.
func TestApproveEditKeepsAnEditedDescription(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, story, want, says string
	}{
		{"kept", "As a clerk, I want totals (edited by Ann).", api.DescriptionKept, "Its acceptance criteria were updated to match."},
		{"rewritten by the change", "As a clerk, I want totals; see prd-billing@v1.3#4.2.1.s1.", api.DescriptionRewritten,
			"Its description now names prd-billing@v1.4#4.2.1.s1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			checkEditedDescription(t, tt.story, tt.want, tt.says)
		})
	}
}

// checkEditedDescription approves the v1.4 edit on BILL-20 whose
// description a person gave a story, and checks what became of it.
func checkEditedDescription(t *testing.T, story, want, says string) {
	t.Helper()
	b, ed, p := unstartedFixture(t)
	tk := ed.tickets["BILL-20"]
	tk.Description = strings.Replace(bill20, "\n\n", "\n\n## Story\n\n"+story+"\n\n", 1)
	ed.tickets["BILL-20"] = tk
	got, err := b.ApproveProposal(context.Background(), p.ID, api.ApproveRequest{By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Tracker == nil || got.Tracker.Action != api.TrackerUpdated || got.Tracker.Description != want {
		t.Fatalf("tracker = %+v, want updated with description %s", got.Tracker, want)
	}
	desc := ed.tickets["BILL-20"].Description
	story = strings.ReplaceAll(story, "@v1.3#", "@v1.4#")
	if !strings.Contains(desc, "## Story\n\n"+story) || !slices.Contains(tracker.CriteriaItems(desc), "The total is the sum of lines, less discounts.") {
		t.Errorf("description:\n%s\nwant the story %q kept and the criteria rewritten", desc, story)
	}
	if len(ed.comments) != 1 || !strings.Contains(ed.comments[0], says) {
		t.Errorf("comments = %q, want them to say %q", ed.comments, says)
	}
}

// A tracker that cannot rewrite criteria gets no comment: the change waits
// for the operator, and the answer says so.
func TestApproveEditOnATrackerThatCannotRewrite(t *testing.T) {
	t.Parallel()
	b, ed, p := unstartedFixture(t)
	b.cfg.Editor = func() (ticketEditor, error) { return commentOnly{ed}, nil }
	got, err := b.ApproveProposal(context.Background(), p.ID, api.ApproveRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Tracker == nil || !strings.Contains(got.Tracker.Problem, "cannot rewrite") {
		t.Errorf("tracker = %+v, want the problem", got.Tracker)
	}
	left := criteriaItemsOf(t, b)
	if len(left) != 1 || !strings.Contains(left[0].Text, "Add: The total is the sum of lines, less discounts.") ||
		!strings.Contains(left[0].Text, "Remove: The total is the sum of lines.") || len(ed.comments) != 0 {
		t.Errorf("pending = %+v, comments %q; want the change in the inbox and no comment", left, ed.comments)
	}
}

func TestReword(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		items []string
		want  []string
	}{
		{"whole", []string{"Old words.", "Other."}, []string{"New words.", "Other."}},
		{"within", []string{"Shows it: Old words."}, []string{"Shows it: New words."}},
		{"absent", []string{"Other."}, []string{"Other.", "New words."}},
	}
	for _, tt := range tests {
		if got := reword(tt.items, "Old words.", "New words."); !slices.Equal(got, tt.want) {
			t.Errorf("%s: reword = %q, want %q", tt.name, got, tt.want)
		}
	}
	for _, c := range []struct{ a, b, want string }{{"", "", ""}, {"x", "", "x"}, {"", "y", "y"}, {"x", "y", "x; y"}} {
		if got := joinProblems(c.a, c.b); got != c.want {
			t.Errorf("joinProblems(%q, %q) = %q, want %q", c.a, c.b, got, c.want)
		}
	}
}
