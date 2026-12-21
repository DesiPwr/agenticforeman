package plan

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// answerReplies classifies XY-4541 in o/web only once its brief carries a
// person's answer, "only reads pages", setting *answered; before that its
// replies cannot be used.
func answerReplies(pr *placeRun, answered *bool) func(req runtime.Request) string {
	moved := moveReplies(pr)
	return func(req runtime.Request) string {
		q := questionOf(req.Prompt)
		switch {
		case strings.Contains(q, "Which of the run's repos is XY-4541"):
			return `{"choices": {"repo": "o/web", "confidence": "sure"}, "reason": "a page"}`
		case strings.Contains(q, "How does XY-4541") && strings.Contains(req.Prompt, "only reads pages"):
			*answered = true
			return `{"choices": {"surface:pages": "consumes", "size": "S"}, "builds_on": [], "reason": "r"}`
		case strings.Contains(q, "How does XY-4541"):
			return `{"choices": {"surface:pages": "owns", "size": "M"}, "reason": "r"}`
		}
		return moved(req)
	}
}

// A ticket the architect cannot classify as it joins is held with a
// decision for a person; answering plan it again places it with the answer
// in the architect's brief, and its held entry goes.
func TestAHeldJoinersQuestionIsADecisionAndItsAnswerPlansIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pr := newPlaceRun(t, "")
	answered := false
	pr.rt.reply = answerReplies(pr, &answered)
	p := pr.plan(t, moveTickets...)
	held, err := pr.planner(t).Join(ctx, p, Ticket{Key: "XY-4541", Title: "Fleet filter"})
	if err != nil {
		t.Fatalf("Join: %v", err)
	}
	ds, err := pr.st.TicketPersonDecisions(ctx, "XY-4541")
	if err != nil || len(ds) != 1 {
		t.Fatalf("decisions on XY-4541 = %+v, %v; want the architect's question", ds, err)
	}
	if key, ok := HeldQuestionTicket(ds[0]); !ok || key != "XY-4541" || !strings.Contains(ds[0].Question, "How does XY-4541") {
		t.Fatalf("decision = %+v, want a planning question holding XY-4541", ds[0])
	}
	d, err := decision.Answer(ctx, pr.st, ds[0].ID, "1", "it only reads pages", "naresh", decision.ViaAfm)
	if err != nil {
		t.Fatal(err)
	}
	if !PlansAgain(d) {
		t.Fatalf("answer %+v does not plan it again", d)
	}

	out, err := pr.planner(t).Replan(ctx, held, Ticket{Key: "XY-4541", Title: "Fleet filter"}, AnswerBrief(d))
	if err != nil {
		t.Fatalf("Replan: %v", err)
	}
	if !answered || !out.Planned("XY-4541") {
		t.Fatalf("XY-4541 planned %v, answer seen by the architect %v; want both", out.Planned("XY-4541"), answered)
	}
	if _, still := out.Held("XY-4541"); still {
		t.Error("XY-4541 is still on the held list once planned")
	}
	if _, ok := out.WithoutHeld("XY-4541"); ok {
		t.Error("WithoutHeld found a held entry the plan no longer has")
	}
	if back, ok := held.WithoutHeld("XY-4541"); !ok || len(back.HeldTickets) != len(held.HeldTickets)-1 {
		t.Errorf("WithoutHeld = %+v, %v; want the held entry gone", back.HeldTickets, ok)
	}
}
