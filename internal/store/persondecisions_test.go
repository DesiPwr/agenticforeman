package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func fileTestDecision(t *testing.T, s *Store, runID int64, hold ...string) PersonDecision {
	t.Helper()
	d, err := s.FilePersonDecision(context.Background(), PersonDecision{
		RunID: runID, Asker: "architect", Question: "Add actor fields to the timeline contract?",
		Tickets: []string{"DEV-137", "DEV-138"}, Hold: hold,
		Options: []string{"Add them as contract v3", "Keep v2 and drop the request"}, Recommended: 1,
		Reason: "DEV-138 needs who did each step",
	})
	if err != nil {
		t.Fatalf("FilePersonDecision: %v", err)
	}
	return d
}

func TestFilePersonDecisionIsOpenUntilAnswered(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	d := fileTestDecision(t, s, run.ID, "DEV-138")
	if d.ID == 0 || d.State != PersonDecisionOpen || d.CreatedAt.IsZero() {
		t.Fatalf("filed = %+v, want an open decision with an id and a time", d)
	}
	open, err := s.OpenPersonDecisions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].ID != d.ID || !slices.Equal(open[0].Options, d.Options) || !slices.Equal(open[0].Hold, []string{"DEV-138"}) {
		t.Fatalf("open = %+v, want the one filed", open)
	}
	got, err := s.AnswerPersonDecision(ctx, d.ID, 2, "keep it small", "naresh")
	if err != nil {
		t.Fatalf("AnswerPersonDecision: %v", err)
	}
	if got.State != PersonDecisionAnswered || got.Answer != 2 || got.Note != "keep it small" || got.AnsweredBy != "naresh" || got.AnsweredAt.IsZero() {
		t.Fatalf("answered = %+v", got)
	}
	if open, _ = s.OpenPersonDecisions(ctx); len(open) != 0 {
		t.Fatalf("open after the answer = %+v, want none", open)
	}
	again, err := s.PersonDecisionByID(ctx, d.ID)
	if err != nil || again.Answer != 2 || again.AnsweredBy != "naresh" {
		t.Fatalf("PersonDecisionByID = %+v, %v", again, err)
	}
}

func TestSecondAnswerIsRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	d := fileTestDecision(t, s, run.ID)
	if _, err := s.AnswerPersonDecision(ctx, d.ID, 1, "", "naresh"); err != nil {
		t.Fatal(err)
	}
	_, err := s.AnswerPersonDecision(ctx, d.ID, 2, "", "someone else")
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("second answer err = %v, want ErrClosed", err)
	}
	got, _ := s.PersonDecisionByID(ctx, d.ID)
	if got.Answer != 1 || got.AnsweredBy != "naresh" {
		t.Fatalf("after a refused answer = %+v, want the first kept", got)
	}
}

func TestAnswerPersonDecisionChecksTheOption(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	d := fileTestDecision(t, s, run.ID)
	for _, opt := range []int{0, 3} {
		if _, err := s.AnswerPersonDecision(ctx, d.ID, opt, "", "naresh"); err == nil {
			t.Errorf("option %d accepted, want refused", opt)
		}
	}
	if _, err := s.AnswerPersonDecision(ctx, 999, 1, "", "naresh"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown decision err = %v, want ErrNotFound", err)
	}
}

func TestFilePersonDecisionChecksItsShape(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	ok := PersonDecision{RunID: run.ID, Asker: "architect", Question: "Which?", Tickets: []string{"A-1"},
		Options: []string{"x", "y"}, Recommended: 1, Reason: "why"}
	tests := map[string]func(d *PersonDecision){
		"no question":                  func(d *PersonDecision) { d.Question = " " },
		"no tickets":                   func(d *PersonDecision) { d.Tickets = nil },
		"one option":                   func(d *PersonDecision) { d.Options = []string{"x"} },
		"five options":                 func(d *PersonDecision) { d.Options = []string{"a", "b", "c", "d", "e"} },
		"empty option":                 func(d *PersonDecision) { d.Options = []string{"x", " "} },
		"recommended out of range":     func(d *PersonDecision) { d.Recommended = 3 },
		"no reason":                    func(d *PersonDecision) { d.Reason = "" },
		"holds one it does not affect": func(d *PersonDecision) { d.Hold = []string{"B-2"} },
	}
	for name, change := range tests {
		d := ok
		change(&d)
		if _, err := s.FilePersonDecision(ctx, d); err == nil {
			t.Errorf("%s: filed, want refused", name)
		}
	}
	if _, err := s.FilePersonDecision(ctx, ok); err != nil {
		t.Fatalf("a good decision: %v", err)
	}
}

func TestOpenPersonDecisionsInRepoSpanRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	first, err := s.CreateRun(ctx, Run{Epic: "e", StartedBy: "n", State: "running", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateRun(ctx, Run{Epic: "e", StartedBy: "n", State: "running", Repo: "o/other"})
	if err != nil {
		t.Fatal(err)
	}
	later, err := s.CreateRun(ctx, Run{Epic: "e", StartedBy: "n", State: "running", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	d := fileTestDecision(t, s, first.ID, "DEV-138")
	fileTestDecision(t, s, other.ID, "DEV-138")
	got, err := s.RepoOpenPersonDecisions(ctx, later.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != d.ID {
		t.Fatalf("RepoOpenPersonDecisions = %+v, want only the same repo's", got)
	}
}

func TestSetPersonDecisionTicket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	d := fileTestDecision(t, s, run.ID)
	if err := s.SetPersonDecisionTicket(ctx, d.ID, "DEV-200", "https://linear.app/x/DEV-200", ""); err != nil {
		t.Fatal(err)
	}
	got, _ := s.PersonDecisionByID(ctx, d.ID)
	if got.TrackerKey != "DEV-200" || got.TrackerURL != "https://linear.app/x/DEV-200" {
		t.Fatalf("got %+v", got)
	}
}

func TestAnsweredDecisionsWaitToBeApplied(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	first, err := s.CreateRun(ctx, Run{Epic: "e", StartedBy: "n", State: "running", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	later, err := s.CreateRun(ctx, Run{Epic: "e", StartedBy: "n", State: "running", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	fileTestDecision(t, s, first.ID, "DEV-138")
	d := fileTestDecision(t, s, first.ID, "DEV-138")
	if err := s.MarkPersonDecisionApplied(ctx, d.ID); !errors.Is(err, ErrClosed) {
		t.Fatalf("applying an open decision: err = %v, want ErrClosed", err)
	}
	if _, err := s.AnswerPersonDecision(ctx, d.ID, 1, "", "naresh"); err != nil {
		t.Fatal(err)
	}
	got, err := s.RepoUnappliedPersonDecisions(ctx, later.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != d.ID || !got[0].AppliedAt.IsZero() {
		t.Fatalf("unapplied = %+v, want only the answered one", got)
	}
	if err := s.MarkPersonDecisionApplied(ctx, d.ID); err != nil {
		t.Fatalf("MarkPersonDecisionApplied: %v", err)
	}
	if err := s.MarkPersonDecisionApplied(ctx, d.ID); !errors.Is(err, ErrClosed) {
		t.Fatalf("applying twice: err = %v, want ErrClosed", err)
	}
	if got, _ = s.RepoUnappliedPersonDecisions(ctx, later.ID); len(got) != 0 {
		t.Fatalf("unapplied after applying = %+v, want none", got)
	}
	if again, _ := s.PersonDecisionByID(ctx, d.ID); again.AppliedAt.IsZero() {
		t.Errorf("applied decision = %+v, want its applied time", again)
	}
}

func TestTicketPersonDecisionsNewestFirst(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	first := fileTestDecision(t, s, run.ID, "DEV-138")
	second := fileTestDecision(t, s, run.ID)
	if _, err := s.AnswerPersonDecision(ctx, first.ID, 1, "", "naresh"); err != nil {
		t.Fatal(err)
	}
	got, err := s.TicketPersonDecisions(ctx, "DEV-138")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != second.ID || got[1].ID != first.ID || got[1].State != PersonDecisionAnswered {
		t.Fatalf("DEV-138's decisions = %+v, want both, newest first", got)
	}
	if got, _ := s.TicketPersonDecisions(ctx, "DEV-13"); len(got) != 0 {
		t.Fatalf("DEV-13's decisions = %+v, want none: a key is matched whole", got)
	}
}

func TestDecisionEventsSpanRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	later := mustCreateRun(t, s)
	for _, e := range []Event{
		{RunID: run.ID, Kind: "decision_applied", Subject: "DEV-138", Body: `{"decision_id":1,"step":"criteria"}`},
		{RunID: run.ID, Kind: "decision_applied", Subject: "DEV-138", Body: `{"decision_id":2,"step":"criteria"}`},
		{RunID: run.ID, Kind: "report", Subject: "DEV-138", Body: `{"decision_id":1}`},
		{RunID: run.ID, Kind: "decision_applied", Subject: "DEV-138", Body: "not json"},
		{RunID: later.ID, Kind: "decision_applied", Subject: "DEV-137", Body: `{"decision_id":1,"step":"contract"}`},
	} {
		if _, err := s.AppendEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.DecisionEvents(ctx, "decision_applied", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Subject != "DEV-138" || got[1].Subject != "DEV-137" || got[1].RunID != later.ID {
		t.Fatalf("decision 1's events = %+v, want both runs' applied steps, oldest first", got)
	}
}

// A decision keeps its kind; one filed without a kind is a product
// decision, so nothing a person must decide is hidden, and a kind afm does
// not know is refused.
func TestPersonDecisionKeepsItsKind(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	for kind, want := range map[string]string{
		"":                          PersonDecisionProduct,
		PersonDecisionProduct:       PersonDecisionProduct,
		PersonDecisionTicketRequest: PersonDecisionTicketRequest,
		PersonDecisionOperator:      PersonDecisionOperator,
	} {
		d, err := s.FilePersonDecision(ctx, PersonDecision{RunID: run.ID, Asker: "architect", Kind: kind, Question: "Which?",
			Tickets: []string{"DEV-1"}, Options: []string{"A", "B"}, Recommended: 1, Reason: "A is smaller"})
		if err != nil {
			t.Fatalf("file kind %q: %v", kind, err)
		}
		got, err := s.PersonDecisionByID(ctx, d.ID)
		if err != nil || got.Kind != want || d.Kind != want {
			t.Errorf("kind %q filed as %q, read back %q (%v); want %q", kind, d.Kind, got.Kind, err, want)
		}
	}
	if _, err := s.FilePersonDecision(ctx, PersonDecision{RunID: run.ID, Asker: "architect", Kind: "legal", Question: "Which?",
		Tickets: []string{"DEV-1"}, Options: []string{"A", "B"}, Recommended: 1, Reason: "A"}); err == nil {
		t.Error("filed a decision of kind legal, want it refused")
	}
}

// A decision keeps its one-line question, the requirement it would change
// and whether only the product owner can decide it; why it was filed in
// the tracker is kept with its ticket.
func TestPersonDecisionKeepsItsTitleAndRequirement(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	req := Requirement{Document: "Timeline PRD", Version: "1.4", Clause: "3.2"}
	d, err := s.FilePersonDecision(ctx, PersonDecision{RunID: run.ID, Asker: "architect", Question: "Which contract?",
		Title: "Add actors to the timeline contract?", Requirement: req, OnlyProductOwner: true,
		Tickets: []string{"DEV-1"}, Options: []string{"A", "B"}, Recommended: 1, Reason: "A is smaller"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetPersonDecisionTicket(ctx, d.ID, "DEV-200", "https://l/DEV-200", "product-owner"); err != nil {
		t.Fatal(err)
	}
	got, err := s.PersonDecisionByID(ctx, d.ID)
	if err != nil || got.Title != "Add actors to the timeline contract?" || got.Requirement != req || !got.OnlyProductOwner ||
		got.TrackerBecause != "product-owner" {
		t.Fatalf("read back %+v, %v", got, err)
	}
	if err := s.SetPersonDecisionTitle(ctx, d.ID, "Keep timeline contract v2?"); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.PersonDecisionByID(ctx, d.ID); got.Title != "Keep timeline contract v2?" {
		t.Errorf("title = %q after setting it", got.Title)
	}
	if err := s.SetPersonDecisionTitle(ctx, d.ID, "no question mark"); !errors.Is(err, ErrNoTitle) {
		t.Errorf("SetPersonDecisionTitle(bad) = %v, want ErrNoTitle", err)
	}
}

// A title is one line of at most 80 characters ending "?". A decision only
// the product owner can decide names its requirement in full and has a
// one-line question, its own question when that is short enough.
func TestPersonDecisionTitleAndRequirementChecks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	req := Requirement{Document: "PRD", Version: "1.4", Clause: "3.2"}
	long := strings.Repeat("a", 80) + "?"
	for name, tt := range map[string]struct {
		question, title string
		req             Requirement
		owner, ok       bool
	}{
		"plain":                      {question: "Which?", ok: true},
		"title":                      {question: "Which?", title: "Which one?", ok: true},
		"title with no ?":            {question: "Which?", title: "Which one"},
		"title too long":             {question: "Which?", title: long},
		"title on two lines":         {question: "Which?", title: "Which\none?"},
		"owner, short question":      {question: "Which?", req: req, owner: true, ok: true},
		"owner, long question":       {question: long, req: req, owner: true},
		"owner, long question+title": {question: long, title: "Which one?", req: req, owner: true, ok: true},
		"owner, no clause":           {question: "Which?", req: Requirement{Document: "PRD", Version: "1.4"}, owner: true},
		"owner, no requirement":      {question: "Which?", owner: true},
	} {
		_, err := s.FilePersonDecision(ctx, PersonDecision{RunID: run.ID, Asker: "architect", Question: tt.question, Title: tt.title,
			Requirement: tt.req, OnlyProductOwner: tt.owner, Tickets: []string{"DEV-1"}, Options: []string{"A", "B"}, Recommended: 1, Reason: "A"})
		if (err == nil) != tt.ok {
			t.Errorf("%s: err = %v, want ok %v", name, err, tt.ok)
		}
	}
	exactly80 := strings.Repeat("a", 79) + "?"
	for title, want := range map[string]bool{"Which?": true, exactly80: true, "Q: Which?": false, long: false, "": false, "Which": false} {
		if err := CheckTitle(title); (err == nil) != want {
			t.Errorf("CheckTitle(%q) = %v, want ok %v", title, err, want)
		}
	}
}
