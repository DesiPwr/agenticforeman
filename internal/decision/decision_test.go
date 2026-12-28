package decision

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

func openStore(t *testing.T) (*store.Store, store.Run) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.CreateRun(ctx, store.Run{Epic: "P", StartedBy: "naresh", State: "running", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	return st, run
}

// run44 is a decision where DEV-138 wants a field DEV-137's
// frozen timeline contract rules out.
func run44(runID int64) store.PersonDecision {
	return store.PersonDecision{
		RunID: runID, Asker: "architect", Question: "Add who did each step to DEV-137's frozen timeline contract?",
		Tickets: []string{"DEV-137", "DEV-138"}, Hold: []string{"DEV-138"},
		Options:     []string{"Add actor fields as contract v3", "Keep v2; DEV-138 drops who did each step"},
		Recommended: 1, Reason: "DEV-138's criteria need it, and v3 breaks no consumer",
	}
}

func openOf(t *testing.T, st *store.Store) []store.PersonDecision {
	t.Helper()
	open, err := st.OpenPersonDecisions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return open
}

func kinds(t *testing.T, st *store.Store, runID int64) []store.Event {
	t.Helper()
	evs, err := st.ListEvents(context.Background(), runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func TestFileRecordsTheDecisionAndAnEvent(t *testing.T) {
	st, run := openStore(t)
	d, err := File(context.Background(), st, run44(run.ID))
	if err != nil {
		t.Fatalf("File: %v", err)
	}
	evs := kinds(t, st, run.ID)
	if len(evs) != 1 || evs[0].Kind != EventFiled || evs[0].Subject != Subject(d.ID) || !strings.Contains(evs[0].Body, "contract v3") {
		t.Fatalf("events = %+v, want one decision_filed", evs)
	}
}

func TestAnswerInAfm(t *testing.T) {
	ctx := context.Background()
	st, run := openStore(t)
	d, err := File(ctx, st, run44(run.ID))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Answer(ctx, st, d.ID, "2", "not worth a new version", "naresh", ViaAfm)
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if got.State != store.PersonDecisionAnswered || got.Answer != 2 || got.AnsweredBy != "naresh" || got.Note != "not worth a new version" {
		t.Fatalf("answered = %+v", got)
	}
	evs := kinds(t, st, run.ID)
	last := evs[len(evs)-1]
	if last.Kind != EventAnswered || last.Subject != Subject(d.ID) || !strings.Contains(last.Body, `"by":"naresh"`) || !strings.Contains(last.Body, "drops who did each step") {
		t.Fatalf("last event = %+v, want decision_answered", last)
	}
	// The asker learns the answer, and it is kept as the architect's own
	// decisions are, for later agents to read.
	msgs, err := st.Inbox(ctx, run.ID, "architect")
	if err != nil || len(msgs) != 1 || !strings.Contains(msgs[0].Body, "option 2") {
		t.Fatalf("architect's inbox = %+v, %v", msgs, err)
	}
	ds, _ := st.ListDecisions(ctx, run.ID)
	if len(ds) != 1 || ds[0].Kind != store.DecisionPerson || !strings.Contains(ds[0].Answer, "Keep v2") || !slices.Equal(ds[0].Tickets, d.Tickets) {
		t.Fatalf("decisions = %+v", ds)
	}
}

func TestAnswerByOptionText(t *testing.T) {
	ctx := context.Background()
	st, run := openStore(t)
	d, _ := File(ctx, st, run44(run.ID))
	got, err := Answer(ctx, st, d.ID, "add actor fields as contract v3", "", "naresh", ViaAfm)
	if err != nil || got.Answer != 1 {
		t.Fatalf("Answer by text = %+v, %v", got, err)
	}
}

func TestAnswerNamingNoOptionIsInvalid(t *testing.T) {
	ctx := context.Background()
	st, run := openStore(t)
	d, _ := File(ctx, st, run44(run.ID))
	for _, choice := range []string{"3", "maybe", ""} {
		if _, err := Answer(ctx, st, d.ID, choice, "", "naresh", ViaAfm); !errors.Is(err, ErrNoSuchOption) {
			t.Errorf("Answer(%q) err = %v, want ErrNoSuchOption", choice, err)
		}
	}
}

func TestSecondAnswerIsRefused(t *testing.T) {
	ctx := context.Background()
	st, run := openStore(t)
	d, _ := File(ctx, st, run44(run.ID))
	if _, err := Answer(ctx, st, d.ID, "1", "", "naresh", ViaAfm); err != nil {
		t.Fatal(err)
	}
	if _, err := Answer(ctx, st, d.ID, "2", "", "pat", ViaAfm); !errors.Is(err, store.ErrClosed) {
		t.Fatalf("second answer err = %v, want store.ErrClosed", err)
	}
	answered := 0
	for _, e := range kinds(t, st, run.ID) {
		if e.Kind == EventAnswered {
			answered++
		}
	}
	if answered != 1 {
		t.Errorf("%d decision_answered events, want 1", answered)
	}
}

// fakeTracker files questions and holds comments in memory.
type fakeTracker struct {
	filed    []tracker.Question
	links    []string
	comments map[string][]tracker.Comment
	fileErr  error
}

func (f *fakeTracker) FileQuestion(_ context.Context, q tracker.Question) (tracker.Ticket, error) {
	if f.fileErr != nil {
		return tracker.Ticket{}, f.fileErr
	}
	if _, err := q.Ticket(); err != nil {
		return tracker.Ticket{}, err
	}
	f.filed = append(f.filed, q)
	key := "DEV-20" + string(rune('0'+len(f.filed)))
	return tracker.Ticket{Key: key, URL: "https://linear.app/x/" + key}, nil
}

func (f *fakeTracker) Link(_ context.Context, from, to string, kind tracker.LinkKind) error {
	f.links = append(f.links, from+" "+string(kind)+" "+to)
	return nil
}

func (f *fakeTracker) Comments(_ context.Context, key string) ([]tracker.Comment, error) {
	return f.comments[key], nil
}

func TestFileInTrackerFilesEachOnceAndLinksTheTickets(t *testing.T) {
	ctx := context.Background()
	st, run := openStore(t)
	d, _ := File(ctx, st, run44(run.ID))
	tr := &fakeTracker{}
	q := tracker.Query{Team: "DEV", Project: "P", State: "Todo"}
	for range 2 {
		if err := FileInTracker(ctx, st, tr, q, openOf(t, st), BecauseAsked); err != nil {
			t.Fatalf("FileInTracker: %v", err)
		}
	}
	if len(tr.filed) != 1 {
		t.Fatalf("filed %d questions, want 1", len(tr.filed))
	}
	got := tr.filed[0]
	if !strings.HasPrefix(got.Summary, "Q: Add who did each step") || !strings.HasSuffix(got.Summary, "?") ||
		got.Team != "DEV" || got.Project != "P" || got.Status != "" || got.Blocks != "DEV-138" || got.Recommended != 0 ||
		!strings.Contains(got.HowToAnswer, "Answer:") || !strings.Contains(got.HowToAnswer, "afm decide") {
		t.Fatalf("question = %+v", got)
	}
	if !slices.Equal(tr.links, []string{"DEV-201 related DEV-137"}) {
		t.Errorf("links = %v, want the question related to the other affected ticket", tr.links)
	}
	again, _ := st.PersonDecisionByID(ctx, d.ID)
	if again.TrackerKey != "DEV-201" || again.TrackerURL == "" {
		t.Errorf("decision = %+v, want its question ticket kept", again)
	}
}

func TestFileInTrackerKeepsGoingPastAFailure(t *testing.T) {
	ctx := context.Background()
	st, run := openStore(t)
	d, _ := File(ctx, st, run44(run.ID))
	tr := &fakeTracker{fileErr: errors.New("linear is down")}
	if err := FileInTracker(ctx, st, tr, tracker.Query{Team: "DEV"}, openOf(t, st), BecauseAsked); err == nil {
		t.Fatal("FileInTracker succeeded, want the tracker's error")
	}
	again, _ := st.PersonDecisionByID(ctx, d.ID)
	if again.TrackerKey != "" {
		t.Errorf("decision = %+v, want no ticket yet, so the next try files it", again)
	}
}

func TestAnswerInTheTracker(t *testing.T) {
	ctx := context.Background()
	st, run := openStore(t)
	d, _ := File(ctx, st, run44(run.ID))
	tr := &fakeTracker{comments: map[string][]tracker.Comment{}}
	if err := FileInTracker(ctx, st, tr, tracker.Query{Team: "DEV"}, openOf(t, st), BecauseAsked); err != nil {
		t.Fatal(err)
	}
	tr.comments["DEV-201"] = []tracker.Comment{
		{Author: "Pat", Body: "Thinking about it"},
		{Author: "Naresh", Body: "Answer: 1. Ship it as v3."},
		{Author: "Pat", Body: "Answer: 2"},
	}
	if err := ReadAnswers(ctx, st, tr, openOf(t, st)); err != nil {
		t.Fatalf("ReadAnswers: %v", err)
	}
	got, _ := st.PersonDecisionByID(ctx, d.ID)
	if got.State != store.PersonDecisionAnswered || got.Answer != 1 || got.AnsweredBy != "Naresh" || got.Note != "Ship it as v3." {
		t.Fatalf("decision = %+v, want the first answer in the tracker", got)
	}
	evs := kinds(t, st, run.ID)
	if last := evs[len(evs)-1]; last.Kind != EventAnswered || !strings.Contains(last.Body, `"via":"tracker DEV-201"`) {
		t.Fatalf("last event = %+v", last)
	}
	// Read again, the answered decision is not answered twice.
	if err := ReadAnswers(ctx, st, tr, openOf(t, st)); err != nil {
		t.Fatalf("second ReadAnswers: %v", err)
	}
}

func TestATrackerAnswerAfterAnAfmAnswerIsIgnored(t *testing.T) {
	ctx := context.Background()
	st, run := openStore(t)
	d, _ := File(ctx, st, run44(run.ID))
	tr := &fakeTracker{comments: map[string][]tracker.Comment{}}
	if err := FileInTracker(ctx, st, tr, tracker.Query{Team: "DEV"}, openOf(t, st), BecauseAsked); err != nil {
		t.Fatal(err)
	}
	if _, err := Answer(ctx, st, d.ID, "2", "", "naresh", ViaAfm); err != nil {
		t.Fatal(err)
	}
	tr.comments["DEV-201"] = []tracker.Comment{{Author: "Pat", Body: "Answer: 1"}}
	if err := ReadAnswers(ctx, st, tr, openOf(t, st)); err != nil {
		t.Fatalf("ReadAnswers: %v", err)
	}
	got, _ := st.PersonDecisionByID(ctx, d.ID)
	if got.Answer != 2 || got.AnsweredBy != "naresh" {
		t.Fatalf("decision = %+v, want afm's answer kept", got)
	}
}

func TestTrackerAnswerWithNoAuthor(t *testing.T) {
	ctx := context.Background()
	st, run := openStore(t)
	d, _ := File(ctx, st, run44(run.ID))
	tr := &fakeTracker{comments: map[string][]tracker.Comment{}}
	if err := FileInTracker(ctx, st, tr, tracker.Query{Team: "DEV"}, openOf(t, st), BecauseAsked); err != nil {
		t.Fatal(err)
	}
	tr.comments["DEV-201"] = []tracker.Comment{{Body: "Answer: option 2"}}
	if err := ReadAnswers(ctx, st, tr, openOf(t, st)); err != nil {
		t.Fatal(err)
	}
	got, _ := st.PersonDecisionByID(ctx, d.ID)
	if got.Answer != 2 || got.AnsweredBy != "DEV-201 in the tracker" {
		t.Fatalf("decision = %+v", got)
	}
}

func TestHolding(t *testing.T) {
	ctx := context.Background()
	st, run := openStore(t)
	d, _ := File(ctx, st, run44(run.ID))
	open, _ := st.RepoOpenPersonDecisions(ctx, run.ID)
	if got, ok := Holding(open, "DEV-138"); !ok || got.ID != d.ID {
		t.Errorf("Holding(DEV-138) = %+v, %v; want the decision", got, ok)
	}
	if _, ok := Holding(open, "DEV-137"); ok {
		t.Error("DEV-137 is affected but not held, yet Holding says it waits")
	}
	if want := "waiting for your decision 1: Add who did each step to DEV-137's frozen timeline contract (afm decide 1 <option>)"; Waits(d) != want {
		t.Errorf("Waits = %q, want %q", Waits(d), want)
	}
	// Answered, it still holds the ticket until it is applied.
	answered, err := Answer(ctx, st, d.ID, "1", "", "Naresh", ViaAfm)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := Holding([]store.PersonDecision{answered}, "DEV-138"); !ok || got.ID != d.ID {
		t.Errorf("Holding(answered) = %+v, %v; want the decision", got, ok)
	}
	if want := "waits for decision 1, answered by Naresh, to be applied"; Waits(answered) != want {
		t.Errorf("Waits(answered) = %q, want %q", Waits(answered), want)
	}
}

// A report under a question's first paragraph stays on the item: the line
// that waits for it shows only what is asked.
func TestWaitsShowsOnlyAQuestionsFirstParagraph(t *testing.T) {
	t.Parallel()
	d := store.PersonDecision{ID: 3, Question: "Build DEV-1 again?\n\n## What the builder reported\n\nnothing to do"}
	if got, want := Waits(d), "waiting for your decision 3: Build DEV-1 again (afm decide 3 <option>)"; got != want {
		t.Errorf("Waits = %q, want %q", got, want)
	}
}

// ownerOnly is that decision as the rule files it in the tracker: it
// names the requirement it would change, says only the product owner can
// decide it, and gives its one-line question, its question in full being
// too long for a ticket's title.
func ownerOnly(runID int64) store.PersonDecision {
	d := run44(runID)
	d.Question = "DEV-138's criteria want who did each step on the timeline, but DEV-137 froze the timeline contract at v2 " +
		"without actor fields; should the contract gain them as v3, or should DEV-138 drop who did each step from its page?"
	d.Title = "Add who did each step to the frozen timeline contract?"
	d.Requirement = store.Requirement{Document: "Timeline PRD", Version: "1.4", Clause: "3.2"}
	d.OnlyProductOwner = true
	return d
}

// A run files a decision in the tracker only when it names a requirement
// and that only the product owner can decide it, or when the pack lists
// its kind; one with no one-line question waits for its asker to write one.
func TestForTracker(t *testing.T) {
	operator := run44(0)
	operator.Kind, operator.Question = store.PersonDecisionOperator, "Prune Docker's damaged image store?"
	named := ownerOnly(0)
	named.OnlyProductOwner = false
	untitled := ownerOnly(0)
	untitled.Kind, untitled.Title, untitled.Requirement, untitled.OnlyProductOwner = store.PersonDecisionOperator, "", store.Requirement{}, false
	request := run44(0)
	request.Kind, request.Asker = store.PersonDecisionTicketRequest, AskerTicketRequest
	for name, tt := range map[string]struct {
		d      store.PersonDecision
		kinds  []string
		owner  bool
		byKind bool
	}{
		"operator":                       {d: operator},
		"ticket request":                 {d: request},
		"product, no requirement":        {d: run44(0)},
		"requirement, not only the PO":   {d: named},
		"requirement and only the PO":    {d: ownerOnly(0), owner: true},
		"kind the pack lists":            {d: operator, kinds: []string{store.PersonDecisionOperator}, byKind: true},
		"kind listed, no one-line form":  {d: untitled, kinds: []string{store.PersonDecisionOperator}},
		"owner only, also a listed kind": {d: ownerOnly(0), kinds: []string{store.PersonDecisionProduct}, owner: true},
	} {
		t.Run(name, func(t *testing.T) {
			owner, byKind := ForTracker([]store.PersonDecision{tt.d}, tt.kinds)
			if (len(owner) == 1) != tt.owner || (len(byKind) == 1) != tt.byKind {
				t.Errorf("ForTracker = %d for the product owner, %d by kind; want %v, %v", len(owner), len(byKind), tt.owner, tt.byKind)
			}
		})
	}
}

// A filed question's title is "Q: " and the asker's one-line question; the
// question in full, the requirement and the options go in the description.
func TestFiledTitleIsTheOneLineQuestion(t *testing.T) {
	ctx := context.Background()
	st, run := openStore(t)
	d, err := File(ctx, st, ownerOnly(run.ID))
	if err != nil {
		t.Fatal(err)
	}
	tr := &fakeTracker{}
	if err := FileInTracker(ctx, st, tr, tracker.Query{Team: "DEV"}, openOf(t, st), BecauseProductOwner); err != nil {
		t.Fatalf("FileInTracker: %v", err)
	}
	if len(tr.filed) != 1 {
		t.Fatalf("filed %d, want 1", len(tr.filed))
	}
	got := tr.filed[0]
	if got.Summary != "Q: Add who did each step to the frozen timeline contract?" || len(got.Summary) > 83 || !strings.HasSuffix(got.Summary, "?") {
		t.Errorf("summary = %q (%d), want the one-line question, at most 83 and ending ?", got.Summary, len(got.Summary))
	}
	if !strings.Contains(got.Context, d.Question) || !strings.Contains(got.Context, "Timeline PRD 1.4, clause 3.2") {
		t.Errorf("context = %q, want the question in full and the requirement", got.Context)
	}
	again, _ := st.PersonDecisionByID(ctx, d.ID)
	if again.TrackerBecause != BecauseProductOwner {
		t.Errorf("because = %q, want %q", again.TrackerBecause, BecauseProductOwner)
	}
}

// A decision whose question is too long for a title and that has no
// one-line form is never filed with its question cut short.
func TestUntitledDecisionIsNotFiled(t *testing.T) {
	ctx := context.Background()
	st, run := openStore(t)
	d := ownerOnly(run.ID)
	d.Title, d.OnlyProductOwner, d.Requirement = "", false, store.Requirement{}
	if _, err := File(ctx, st, d); err != nil {
		t.Fatal(err)
	}
	tr := &fakeTracker{}
	err := FileInTracker(ctx, st, tr, tracker.Query{Team: "DEV"}, openOf(t, st), BecauseAsked)
	if !errors.Is(err, store.ErrNoTitle) || len(tr.filed) != 0 {
		t.Fatalf("FileInTracker = %v after filing %d; want ErrNoTitle and none filed", err, len(tr.filed))
	}
}
