package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventAwaitsAnswer is written when a builder's turn ends with no report
// while it waits on the architect or a person; its body says on what.
const EventAwaitsAnswer = "awaits_answer"

// defaultPersonWait is how long a turn that ended on a decision put to a
// person waits for their answer before afm holds the ticket.
const defaultPersonWait = 30 * time.Minute

// answerRounds is how many times one turn's builder is resumed with
// answers, so a builder that keeps asking cannot hold its slot for ever.
const answerRounds = 5

// Asks are the records of what a ticket's builder asked for: its claims,
// its questions to the architect and the decisions put to a person for it.
// *store.Store is one.
type Asks interface {
	ListLeases(ctx context.Context, runID int64) ([]store.Lease, error)
	ListKindEvents(ctx context.Context, runID int64, kinds ...string) ([]store.Event, error)
	TicketPersonDecisions(ctx context.Context, key string) ([]store.PersonDecision, error)
}

// Ask is one request a builder put to the architect or, for a decision, a
// person: open until answered, and then how it was answered, as the
// builder is told.
type Ask struct {
	What     string // such as "request 80 (claim on app.commands)"
	Person   bool   // a person answers it, not the architect
	Asked    time.Time
	Open     bool
	Answer   string
	Answered time.Time

	claim   bool // a lease claim, not a question or a decision
	granted bool // a claim granted
}

// TicketAsks are the requests key's builder made in run runID, open or
// answered.
func TicketAsks(ctx context.Context, src Asks, runID int64, key string) ([]Ask, error) {
	leases, err := src.ListLeases(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("read %s's claims: %w", key, err)
	}
	var asks []Ask
	for _, l := range leases {
		if l.TicketKey == key {
			asks = append(asks, claimAsk(l))
		}
	}
	evs, err := src.ListKindEvents(ctx, runID, hub.QuestionEventKinds...)
	if err != nil {
		return nil, fmt.Errorf("read %s's questions: %w", key, err)
	}
	asks = append(asks, questionAsks(evs, key)...)
	ds, err := src.TicketPersonDecisions(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("read %s's decisions: %w", key, err)
	}
	for _, d := range slices.Backward(ds) {
		if d.RunID == runID && slices.Contains(d.Hold, key) {
			asks = append(asks, decisionAsk(d))
		}
	}
	return asks, nil
}

func claimAsk(l store.Lease) Ask {
	a := Ask{What: fmt.Sprintf("request %d (claim on %s)", l.ID, l.Surface), Asked: l.CreatedAt, claim: true}
	if l.State == store.LeaseRequested {
		a.Open = true
		return a
	}
	a.granted = l.State == store.LeaseGranted
	a.Answer = fmt.Sprintf("Your claim on %s (request %d) is %s: %s", l.Surface, l.ID, l.State, l.Reason)
	a.Answered = l.UpdatedAt
	return a
}

// questionAsks are key's questions to the architect, in the order asked; a
// question settles when the architect answers it, passes it to a person as
// a decision, or afm raises it to the person.
func questionAsks(evs []store.Event, key string) []Ask {
	var asks []Ask
	at := map[int64]int{}
	for _, e := range evs {
		var b hub.QuestionBody
		if json.Unmarshal([]byte(e.Body), &b) != nil || b.Ticket != key || b.Message == 0 {
			continue
		}
		if e.Kind == hub.EventBuilderQuestion {
			at[b.Message] = len(asks)
			asks = append(asks, Ask{What: fmt.Sprintf("question %d to the architect", b.Message), Asked: e.CreatedAt, Open: true})
			continue
		}
		i, ok := at[b.Message]
		if !ok {
			continue
		}
		asks[i].Open, asks[i].Answered = false, e.CreatedAt
		asks[i].Answer = settledAnswer(e.Kind, b)
	}
	return asks
}

func settledAnswer(kind string, b hub.QuestionBody) string {
	switch kind {
	case hub.EventQuestionAnswered:
		return fmt.Sprintf("The architect answered your question (message %d): %s", b.Message, b.Answer)
	case hub.EventQuestionPassed:
		return fmt.Sprintf("The architect put your question (message %d) to a person as decision %d: %s", b.Message, b.DecisionID, b.Answer)
	}
	return fmt.Sprintf("Your question (message %d) %s, so afm raised it to the person; their answer comes to you as a message. "+
		"Carry on with what does not depend on it.", b.Message, b.Answer)
}

func decisionAsk(d store.PersonDecision) Ask {
	a := Ask{What: fmt.Sprintf("decision %d", d.ID), Person: true, Asked: d.CreatedAt}
	if d.State == store.PersonDecisionOpen {
		a.Open = true
		return a
	}
	chose := fmt.Sprintf("option %d", d.Answer)
	if d.Answer >= 1 && d.Answer <= len(d.Options) {
		chose += ", " + d.Options[d.Answer-1]
	}
	a.Answer = fmt.Sprintf("%s answered decision %d (%s): %s.", d.AnsweredBy, d.ID, strings.TrimSpace(d.Question), chose)
	if d.Note != "" {
		a.Answer += " Their note: " + d.Note
	}
	a.Answered = d.AnsweredAt
	return a
}

// unansweredError holds a ticket whose builder waited on a request nobody
// answered in time.
type unansweredError struct {
	ask  Ask
	wait time.Duration
}

func (e *unansweredError) Error() string {
	who := "the architect"
	if e.ask.Person {
		who = "a person"
	}
	return fmt.Sprintf("waiting on %s: %s did not answer it in %s", e.ask.What, who, e.wait)
}

// unanswered reports whether err holds the ticket for a request with no
// answer, which callers return as it is, so the hold says what it waits on.
func unanswered(err error) bool {
	var u *unansweredError
	return errors.As(err, &u)
}

// resumeAnswered resumes the builder with prompt and, if its turn ends
// with no report while it waits on an answer, waits for it as awaitAnswers
// does.
func (j *job) resumeAnswered(ctx context.Context, prompt string) (runtime.Result, error) {
	res, err := j.resume(ctx, prompt)
	if err != nil {
		return res, err
	}
	return j.awaitAnswers(ctx, res, false)
}

// awaitAnswers resumes a builder whose turn ended with no report while a
// request of its own was open, once each is answered, with the answers. A
// request with no answer in its time holds the ticket with an
// unansweredError. With pause, a claim kept waiting for another ticket
// ends the turns with a waitingError, which frees the builder. A turn with
// a report, or no open request, is returned as it is.
func (j *job) awaitAnswers(ctx context.Context, res runtime.Result, pause bool) (runtime.Result, error) {
	for range answerRounds {
		if res.Report != nil {
			return res, nil
		}
		open := j.openAsks(ctx)
		if len(open) == 0 {
			return res, nil
		}
		answers, err := j.waitAnswers(ctx, open, pause)
		if err != nil {
			return res, err
		}
		if res, err = j.resume(ctx, answersPrompt(answers)); err != nil {
			return res, err
		}
	}
	return res, nil
}

// openAsks are the builder's requests still open. A store that cannot be
// read reports none, so the turn is judged by its report as before.
func (j *job) openAsks(ctx context.Context) []Ask {
	src, ok := j.s.d.Store.(Asks)
	if !ok || j.session == "" {
		return nil
	}
	asks, err := TicketAsks(ctx, src, j.s.cfg.RunID, j.t.Key)
	if err != nil {
		j.s.log.Warn("read the builder's requests", "ticket", j.t.Key, "err", err)
		return nil
	}
	return slices.DeleteFunc(asks, func(a Ask) bool { return !a.Open })
}

// waitAnswers polls until every one of open is answered, and returns them
// answered, or until one waited past its time.
func (j *job) waitAnswers(ctx context.Context, open []Ask, pause bool) ([]Ask, error) {
	s := j.s
	what := make([]string, len(open))
	for i, a := range open {
		what[i] = a.What
	}
	s.log.Info("builder waits on an answer", "ticket", j.t.Key, "on", what)
	s.appendEvent(ctx, store.Event{Kind: EventAwaitsAnswer, Subject: j.t.Key, Body: strings.Join(what, ", ")})
	for {
		if pause {
			if waits := j.claimWaits(ctx); len(waits) > 0 {
				return nil, &waitingError{waits: waits}
			}
		}
		answered, err := j.answered(ctx, open)
		if err != nil || len(answered) == len(open) {
			return answered, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting on %s: %w", strings.Join(what, ", "), ctx.Err())
		case <-time.After(s.cfg.PollInterval):
		}
	}
}

// answered is open as it stands now, once every one is answered; nil while
// one is not; an unansweredError once one waited past its time. A store
// that cannot be read is read again at the next poll.
func (j *job) answered(ctx context.Context, open []Ask) ([]Ask, error) {
	src, _ := j.s.d.Store.(Asks)
	asks, err := TicketAsks(ctx, src, j.s.cfg.RunID, j.t.Key)
	if err != nil {
		j.s.log.Warn("read the builder's requests", "ticket", j.t.Key, "err", err)
		return nil, nil
	}
	var out []Ask
	for _, a := range open {
		i := slices.IndexFunc(asks, func(b Ask) bool { return b.What == a.What })
		if i >= 0 && !asks[i].Open {
			out = append(out, asks[i])
			continue
		}
		if wait := j.s.answerWait(a); j.s.cfg.Clock().Sub(a.Asked) >= wait {
			return nil, &unansweredError{ask: a, wait: wait}
		}
	}
	if len(out) < len(open) {
		return nil, nil
	}
	return out, nil
}

// answerWait is how long a request waits for its answer: the architect's
// answer time, or a person's for a decision.
func (s *Scheduler) answerWait(a Ask) time.Duration {
	if !a.Person {
		return s.questionWait()
	}
	if s.cfg.PersonWait > 0 {
		return s.cfg.PersonWait
	}
	return defaultPersonWait
}

func answersPrompt(answers []Ask) string {
	var b strings.Builder
	b.WriteString("Your turn ended while you waited on an answer. It came:\n")
	for _, a := range answers {
		b.WriteString(a.Answer + "\n")
	}
	b.WriteString("Your work is in this worktree as you left it. Carry on with what you were doing, commit, and end with your afm-report block.")
	return b.String()
}
