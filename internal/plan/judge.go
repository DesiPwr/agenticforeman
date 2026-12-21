package plan

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// ErrNoJudgement means the architect gave no usable judgement of a ticket
// request in two turns: the request stays with a person as it was filed.
var ErrNoJudgement = errors.New("the architect gave no usable judgement")

// RequestToJudge is a ticket request put to the architect, with the
// tickets it touches as the tracker has them: the asking ticket first.
type RequestToJudge struct {
	Request decision.Request
	Tickets []Ticket
}

const judgeFormat = `{"kind": "follow-up", "changes_requirement": false, "recommended": 1, "reason": "<one or two sentences>"}
kind is one of: follow-up (later work the asking ticket does not need), cleanup (a tidy-up of code already built),
move (a criterion moved, or split off, between tickets), other (you cannot place it).
changes_requirement is true when applying it would change what a requirement clause asks, rather than which ticket builds it.
recommended is the option you would recommend to a person: 1 apply it, 2 reject it, 3 ask the tickets' owner in the tracker.`

// JudgeRequest has the architect read a builder's ticket request on its
// content, in a fresh turn: what kind it is, whether it changes a
// requirement clause, and what it would recommend, with why. afm decides
// in code whether that lets it apply the request without a person
// (decision.AppliesItself). An unusable reply is asked once more; two are
// ErrNoJudgement. The judgement is kept as one of the run's decisions.
func (a *Architect) JudgeRequest(ctx context.Context, rq RequestToJudge) (decision.Judgement, error) {
	r := rq.Request
	question := fmt.Sprintf("How should afm treat %s's ticket request (decision %d)?", r.Ticket, r.Decision)
	q := ask{kind: store.DecisionOther, question: question, body: judgeBody(question, rq), format: judgeFormat, tickets: judgeTickets(rq)}
	var problem error
	for range 2 {
		prompt, err := a.prompt(ctx, q, problem)
		if err != nil {
			return decision.Judgement{}, err
		}
		res, err := a.rt.Start(ctx, runtime.Request{Dir: a.cfg.Dir, Brief: architectBrief, Prompt: prompt, Args: a.args(a.cfg.Dir), Agent: architectAgent})
		if stops(ctx, err) {
			return decision.Judgement{}, fmt.Errorf("architect turn: %w", err)
		}
		if err != nil {
			problem = fmt.Errorf("the turn failed: %w", err)
			continue
		}
		var j decision.Judgement
		if err := decodeStrict(res.Text, &j); err != nil {
			problem = err
			continue
		}
		if err := decision.CheckJudgement(j); err != nil {
			problem = err
			continue
		}
		answer := fmt.Sprintf("%s, changes a requirement clause: %v, recommends option %d", j.Kind, j.ChangesRequirement, j.Recommended)
		if _, err := a.rec.RecordDecision(ctx, store.Decision{RunID: a.cfg.RunID, Kind: q.kind, Question: question, Answer: answer,
			Reason: j.Reason, Tickets: q.tickets}); err != nil {
			return decision.Judgement{}, fmt.Errorf("record the architect's judgement: %w", err)
		}
		return j, nil
	}
	return decision.Judgement{}, fmt.Errorf("%w of %s's ticket request: %w", ErrNoJudgement, r.Ticket, problem)
}

func judgeTickets(rq RequestToJudge) []string {
	out := make([]string, 0, len(rq.Tickets))
	for _, t := range rq.Tickets {
		out = append(out, t.Key)
	}
	return out
}

// judgeBody is the question with the request and its tickets.
func judgeBody(question string, rq RequestToJudge) string {
	r := rq.Request
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\nIts builder asks to %s.\n", question, r.What())
	if r.Description != "" {
		fmt.Fprintf(&b, "Its description: %s\n", r.Description)
	}
	if items := r.AllCriteria(); len(items) > 0 {
		fmt.Fprintf(&b, "The criteria it carries:\n* %s\n", strings.Join(items, "\n* "))
	}
	if len(r.Clauses) > 0 {
		fmt.Fprintf(&b, "The requirement clauses moving with it: %s\n", strings.Join(r.Clauses, ", "))
	}
	for _, t := range rq.Tickets {
		fmt.Fprintf(&b, "\nTicket %s: %s\n%s\n", t.Key, t.Title, strings.TrimSpace(t.Description))
	}
	b.WriteString("\nafm applies a follow-up or cleanup ticket, or a criterion moved between tickets of one epic, without asking " +
		"a person when it changes no requirement clause. Anything else goes to a person with your recommendation and reason.\n")
	return b.String()
}
