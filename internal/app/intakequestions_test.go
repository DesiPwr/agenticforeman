package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const totalsClause = "prd-billing@v1.3#4.2.1.s1"

// twoQuestions is a review that leaves two questions for people: one about
// the totals clause, owned by product, and one about the whole document,
// owned by engineering.
func twoQuestions() map[string]map[string]string {
	w := draftWrites(totalsClause)
	w[intake.RoleReview] = map[string]string{intake.QuestionsFile: `{"answered": [{"question": "Is there an invoices table?", "answer": "yes", "source": "db/schema.sql:4"}],
		"questions": [
			{"id": "Q1", "question": "Are totals net or gross?", "owner": "product", "options": ["Net", "Gross"], "recommended": 2,
			 "reason": "Invoices show gross", "clauses": ["` + totalsClause + `"]},
			{"id": "Q2", "question": "Which currency?", "owner": "engineering", "options": ["EUR", "USD"], "recommended": 1}]}`}
	return w
}

func roles(agents *intakeAgents) []string {
	var out []string
	for _, r := range agents.reqs {
		out = append(out, r.Agent.Role)
	}
	return out
}

// An intake with two questions waits; answering one leaves it waiting;
// answering both lets drafting start, and drafting reads the answered
// clause.
func TestIntakeDraftingWaitsForEveryAnswer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	agents := &intakeAgents{writes: twoQuestions()}
	b, id := draftBackend(t, agents, pack.Pack{})
	req := api.IntakeDraftRequest{Repo: t.TempDir()}

	d, err := draftNow(ctx, b, id, req)
	if err != nil {
		t.Fatalf("IntakeDraft: %v", err)
	}
	if !d.Waiting || len(d.Decisions) != 2 || len(d.Drafts.Tickets) != 0 || len(d.Questions.Answered) != 1 {
		t.Fatalf("first draft = %+v, want it waiting on two questions with nothing drafted", d)
	}
	if !slices.Equal(roles(agents), []string{intake.RoleReview}) {
		t.Fatalf("turns = %v, want review only", roles(agents))
	}
	q1, q2 := d.Decisions[0], d.Decisions[1]
	if q1.IntakeID != id || q1.Owner != "product" || !slices.Equal(q1.Clauses, []string{totalsClause}) || q1.Recommended != 2 ||
		q1.Reason != "Invoices show gross" || q1.Asker != decision.AskerIntake || !slices.Equal(q1.Tickets, []string{"DEV-10"}) || q2.Reason == "" {
		t.Errorf("questions = %+v, %+v", q1, q2)
	}
	checkInbox(t, b, q1.ID, q2.ID)
	checkStatus(t, b, id, api.IntakeWaiting, 2)

	if _, err := b.AnswerDecision(ctx, q1.ID, api.AnswerOptions{Option: "1", Note: "tax shown apart", By: "ann"}); err != nil {
		t.Fatalf("answer Q1: %v", err)
	}
	if d, err = draftNow(ctx, b, id, req); err != nil || !d.Waiting || len(d.Drafts.Tickets) != 0 {
		t.Fatalf("after one answer = %+v, %v; want still waiting", d, err)
	}
	checkStatus(t, b, id, api.IntakeWaiting, 1)

	got, err := b.AnswerDecision(ctx, q2.ID, api.AnswerOptions{Option: "EUR", By: "bo"})
	if err != nil || !strings.Contains(got.Applies, "afm intake draft") {
		t.Fatalf("answer Q2 = %+v, %v; want it to say drafting can start", got, err)
	}
	checkStatus(t, b, id, api.IntakeReady, 0)
	if d, err = draftNow(ctx, b, id, req); err != nil || d.Waiting || len(d.Drafts.Tickets) != 1 {
		t.Fatalf("after both answers = %+v, %v; want drafted", d, err)
	}
	if !slices.Equal(roles(agents), []string{intake.RoleReview, intake.RoleDraft}) {
		t.Errorf("turns = %v, want review once, then draft", roles(agents))
	}
	checkAnsweredClause(t, b, id, d.Dir)
}

// checkInbox checks both questions are open in the decisions inbox, with
// their clause, options and recommendation.
func checkInbox(t *testing.T, b *backend, ids ...int64) {
	t.Helper()
	open, err := b.OpenDecisions(context.Background())
	if err != nil || len(open) != 2 || open[0].ID != ids[0] || open[1].ID != ids[1] {
		t.Fatalf("OpenDecisions = %+v, %v", open, err)
	}
	// No run has started yet: intake comes first, and the inbox still
	// lists its questions.
	in, err := b.Inbox(context.Background(), api.Latest)
	if err != nil {
		t.Fatalf("Inbox with no runs: %v", err)
	}
	text := ""
	for _, item := range in {
		text += item.Text + "\n"
	}
	for _, want := range []string{"Are totals net or gross?", totalsClause, "product", "2. Gross (recommended: Invoices show gross)", "afm decide"} {
		if !strings.Contains(text, want) {
			t.Errorf("inbox lacks %q:\n%s", want, text)
		}
	}
}

func checkStatus(t *testing.T, b *backend, id int64, stage string, open int) {
	t.Helper()
	s, err := b.IntakeStatus(context.Background(), id)
	if err != nil {
		t.Fatalf("IntakeStatus: %v", err)
	}
	n := 0
	for _, q := range s.Questions {
		if q.State == "open" {
			n++
		}
	}
	if s.Stage != stage || n != open || s.Open != open || s.Epic != "DEV-10" {
		t.Errorf("status = %+v, want stage %s with %d open", s, stage, open)
	}
}

// checkAnsweredClause checks the answer is recorded against its clause, in
// the API and in the clauses drafting read.
func checkAnsweredClause(t *testing.T, b *backend, id int64, dir string) {
	t.Helper()
	cs, err := b.IntakeClauses(context.Background(), id)
	if err != nil || len(cs) != 2 || len(cs[0].Answers) != 1 || len(cs[1].Answers) != 0 {
		t.Fatalf("IntakeClauses = %+v, %v; want the totals clause answered", cs, err)
	}
	for _, want := range []string{"Net", "ann", "tax shown apart"} {
		if !strings.Contains(cs[0].Answers[0], want) {
			t.Errorf("answer %q lacks %q", cs[0].Answers[0], want)
		}
	}
	var read []intake.IndexedClause
	data, _ := os.ReadFile(filepath.Join(dir, intake.ClausesFile))
	if err := json.Unmarshal(data, &read); err != nil || len(read) != 2 || !slices.Equal(read[0].Answers, cs[0].Answers) {
		t.Errorf("drafting read %s, %v; want the answered clause", data, err)
	}
}

func TestIntakeStatusOfAnUnreviewedIntake(t *testing.T) {
	t.Parallel()
	b, id := draftBackend(t, &intakeAgents{}, pack.Pack{})
	checkStatus(t, b, id, api.IntakeIndexed, 0)
	if _, err := b.IntakeStatus(context.Background(), id+5); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("unknown intake: %v, want ErrNotFound", err)
	}
}

// A review with no questions drafts at once.
func TestIntakeDraftWithNoQuestionsDraftsAtOnce(t *testing.T) {
	t.Parallel()
	agents := &intakeAgents{writes: draftWrites(totalsClause)}
	b, id := draftBackend(t, agents, pack.Pack{})
	d, err := draftNow(context.Background(), b, id, api.IntakeDraftRequest{Repo: t.TempDir()})
	if err != nil || d.Waiting || len(d.Drafts.Tickets) != 1 || len(agents.reqs) != 2 {
		t.Fatalf("draft = %+v, %v after %d turns", d, err, len(agents.reqs))
	}
	checkStatus(t, b, id, api.IntakeDrafted, 0)
}

// questionTracker files question tickets and reads their comments in
// memory, failing to file while failing is set.
type questionTracker struct {
	filed    []tracker.Question
	comments map[string][]tracker.Comment
	failing  bool
	// assignee and unassigned are how each question reads back, and after
	// is returned with a question that was made.
	assignee   string
	unassigned bool
	after      error
}

func (f *questionTracker) FileQuestion(_ context.Context, q tracker.Question) (tracker.Ticket, error) {
	if f.failing {
		return tracker.Ticket{}, errors.New("tracker is down")
	}
	f.filed = append(f.filed, q)
	key := "J-" + string(rune('0'+len(f.filed)))
	return tracker.Ticket{Key: key, URL: "https://jira.example/" + key, Assignee: f.assignee, Unassigned: f.unassigned}, f.after
}

func (f *questionTracker) Link(context.Context, string, string, tracker.LinkKind) error { return nil }

func (f *questionTracker) Comments(_ context.Context, key string) ([]tracker.Comment, error) {
	return f.comments[key], nil
}

func trackerBackend(t *testing.T, tr *questionTracker) (*backend, int64) {
	t.Helper()
	p := pack.Pack{Dir: "/packs/team", Tracker: pack.Tracker{Kind: pack.KindCommand, Team: "J", Project: "Billing"},
		Intake: pack.Intake{Questions: pack.QuestionsTracker}}
	b, id := draftBackend(t, &intakeAgents{writes: twoQuestions()}, p)
	b.cfg.Questions = func(pack.Pack) (decision.Filer, error) { return tr, nil }
	b.cfg.Answers = func() (tracker.CommentLister, error) { return tr, nil }
	return b, id
}

// With the pack's questions in the tracker, each question is filed there
// blocking the epic, and an answer given on its ticket is read back.
func TestIntakeQuestionsGoToTheTracker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tr := &questionTracker{comments: map[string][]tracker.Comment{}}
	b, id := trackerBackend(t, tr)
	d, err := draftNow(ctx, b, id, api.IntakeDraftRequest{Repo: t.TempDir()})
	if err != nil || !d.Waiting {
		t.Fatalf("IntakeDraft = %+v, %v", d, err)
	}
	if len(tr.filed) == 2 && (tr.filed[0].Parent != "DEV-10" || tr.filed[1].Parent != "DEV-10") {
		t.Errorf("filed under %q and %q, want the intake's epic DEV-10", tr.filed[0].Parent, tr.filed[1].Parent)
	}
	if len(tr.filed) != 2 || tr.filed[0].Blocks != "DEV-10" || tr.filed[0].Team != "J" || tr.filed[0].Project != "Billing" ||
		tr.filed[0].Summary != "Q: Are totals net or gross?" {
		t.Fatalf("filed = %+v, want both questions blocking the epic", tr.filed)
	}
	if d, _ = draftNow(ctx, b, id, api.IntakeDraftRequest{Repo: t.TempDir()}); d.Decisions[0].TrackerKey != "J-1" || len(tr.filed) != 2 {
		t.Errorf("decisions = %+v after %d filed; want each filed once, with its ticket", d.Decisions, len(tr.filed))
	}
	tr.comments["J-1"] = []tracker.Comment{{Author: "Pat", Body: "Answer: 2"}}
	tr.comments["J-2"] = []tracker.Comment{{Author: "Sam", Body: "Answer: 1, euros only"}}
	if err := b.readAnswers(ctx); err != nil {
		t.Fatalf("readAnswers: %v", err)
	}
	checkStatus(t, b, id, api.IntakeReady, 0)
	s, _ := b.IntakeStatus(ctx, id)
	if s.Questions[0].AnsweredBy != "Pat" || s.Questions[0].Answer != 2 {
		t.Errorf("question = %+v, want the tracker's answer recorded", s.Questions[0])
	}
}

// A question the tracker could not take is filed by a later sweep, once
// its backoff has passed.
func TestIntakeQuestionsFiledLaterWhenTheTrackerFailed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tr := &questionTracker{failing: true}
	b, id := trackerBackend(t, tr)
	if d, err := draftNow(ctx, b, id, api.IntakeDraftRequest{Repo: t.TempDir()}); err != nil || !d.Waiting {
		t.Fatalf("IntakeDraft = %+v, %v; want the questions kept in afm though the tracker failed", d, err)
	}
	tr.failing = false
	if err := b.fileIntakeQuestions(ctx); err != nil {
		t.Fatalf("fileIntakeQuestions: %v", err)
	}
	if len(tr.filed) != 0 {
		t.Fatalf("filed %d at once, want none until the backoff has passed", len(tr.filed))
	}
	b.cfg.Now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	if err := b.fileIntakeQuestions(ctx); err != nil {
		t.Fatalf("fileIntakeQuestions: %v", err)
	}
	if len(tr.filed) != 2 {
		t.Errorf("filed %d, want both once the tracker is back", len(tr.filed))
	}
}

// linkedQuestion is a review whose one question is already open in the
// tracker as XY-4037.
func linkedQuestion() map[string]map[string]string {
	w := draftWrites(totalsClause)
	w[intake.RoleReview] = map[string]string{intake.QuestionsFile: `{"answered": [], "questions": [
		{"id": "Q1", "question": "Are totals net or gross?", "owner": "product", "options": ["Net", "Gross"], "recommended": 2,
		 "clauses": ["` + totalsClause + `"], "tracker_key": "XY-4037"}]}`}
	return w
}

// getQuestionTracker is a questionTracker that also fetches tickets, as
// every real tracker does, so afm can link to the one a question names.
type getQuestionTracker struct{ *questionTracker }

func (g getQuestionTracker) Get(_ context.Context, key string) (tracker.Ticket, error) {
	return tracker.Ticket{Key: key, URL: "https://jira.example/browse/" + key, Status: "To Do"}, nil
}

func linkedBackend(t *testing.T, questions string) (*backend, int64, *questionTracker) {
	t.Helper()
	tr := &questionTracker{comments: map[string][]tracker.Comment{}}
	p := pack.Pack{Dir: "/packs/team", Tracker: pack.Tracker{Kind: pack.KindCommand, Team: "XY", Project: "ORBIT"},
		Intake: pack.Intake{Questions: questions}}
	b, id := draftBackend(t, &intakeAgents{writes: linkedQuestion()}, p)
	b.cfg.Questions = func(pack.Pack) (decision.Filer, error) { return tr, nil }
	b.cfg.Answers = func() (tracker.CommentLister, error) { return getQuestionTracker{tr}, nil }
	return b, id, tr
}

// A question already open in the tracker is linked to it, not filed again,
// and an answer given there settles it so drafting goes on.
func TestLinkedQuestionAnsweredOnTheTracker(t *testing.T) {
	t.Parallel()
	for _, questions := range []string{"", pack.QuestionsTracker} {
		t.Run("questions="+questions, func(t *testing.T) { checkLinkedAnswer(t, questions) })
	}
}

func checkLinkedAnswer(t *testing.T, questions string) {
	t.Helper()
	ctx := context.Background()
	b, id, tr := linkedBackend(t, questions)
	d, err := draftNow(ctx, b, id, api.IntakeDraftRequest{Repo: t.TempDir()})
	if err != nil || !d.Waiting || len(d.Decisions) != 1 {
		t.Fatalf("IntakeDraft = %+v, %v", d, err)
	}
	if d.Decisions[0].TrackerKey != "XY-4037" || len(tr.filed) != 0 {
		t.Fatalf("decision = %+v after filing %d; want it linked to XY-4037 and nothing filed", d.Decisions[0], len(tr.filed))
	}
	tr.comments["XY-4037"] = []tracker.Comment{{Author: "Dev", Body: "Looking into it"}, {Author: "Pat", Body: "Answer: Gross, as invoices show"}}
	if err := b.readAnswers(ctx); err != nil {
		t.Fatalf("readAnswers: %v", err)
	}
	checkStatus(t, b, id, api.IntakeReady, 0)
	s, _ := b.IntakeStatus(ctx, id)
	q := s.Questions[0]
	if q.Answer != 2 || q.AnsweredBy != "Pat" || q.Note != "as invoices show" || q.TrackerURL != "https://jira.example/browse/XY-4037" {
		t.Errorf("question = %+v, want Pat's answer from XY-4037 with its link", q)
	}
	if d, err = draftNow(ctx, b, id, api.IntakeDraftRequest{Repo: t.TempDir()}); err != nil || d.Waiting || len(d.Drafts.Tickets) != 1 {
		t.Errorf("draft after the tracker's answer = %+v, %v; want drafted", d, err)
	}
}

// An answer on the linked ticket that names none of the options is shown
// to a person to pick, not guessed; answering in afm then settles it and
// leaves the tracker ticket alone.
func TestLinkedQuestionWithAnUnmappableAnswerWaits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b, id, tr := linkedBackend(t, "")
	if _, err := draftNow(ctx, b, id, api.IntakeDraftRequest{Repo: t.TempDir()}); err != nil {
		t.Fatalf("IntakeDraft: %v", err)
	}
	tr.comments["XY-4037"] = []tracker.Comment{{Author: "Pat", Body: "Answer: it depends on the market"}}
	if err := b.readAnswers(ctx); err != nil {
		t.Fatalf("readAnswers: %v", err)
	}
	checkStatus(t, b, id, api.IntakeWaiting, 1)
	s, _ := b.IntakeStatus(ctx, id)
	q := s.Questions[0]
	if q.TrackerAnswer != "it depends on the market" || q.TrackerAnswerBy != "Pat" {
		t.Errorf("question = %+v, want the tracker's answer kept for a person", q)
	}
	in, err := b.Inbox(ctx, api.Latest)
	if err != nil || len(in) != 1 {
		t.Fatalf("Inbox = %+v, %v", in, err)
	}
	for _, want := range []string{"XY-4037", "https://jira.example/browse/XY-4037", "Pat", "it depends on the market", "pick"} {
		if !strings.Contains(in[0].Text, want) {
			t.Errorf("inbox lacks %q:\n%s", want, in[0].Text)
		}
	}
	if _, err := b.AnswerDecision(ctx, q.ID, api.AnswerOptions{Option: "2", By: "ann"}); err != nil {
		t.Fatalf("AnswerDecision: %v", err)
	}
	checkStatus(t, b, id, api.IntakeReady, 0)
	if len(tr.filed) != 0 {
		t.Errorf("filed %d tickets; answering in afm must leave the tracker alone", len(tr.filed))
	}
}
