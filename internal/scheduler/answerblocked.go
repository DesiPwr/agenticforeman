package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventAnswerGiven is written when a builder that reported blocked is
// given an answer to its own question that was waiting for it, rather than
// stalled. Its body names the decisions.
const EventAnswerGiven = "answer_given"

// messageLister reads a run's messages. *store.Store is one.
type messageLister interface {
	ListMessages(ctx context.Context, runID int64) ([]store.Message, error)
}

// answerBlocked gives a builder that reported blocked the answers to its
// own questions that wait for it, and lets it go on, rather than stalling
// it. A builder once reported blocked on an answer the person had given ten
// minutes before. Each answer is given once a
// job, so a builder that stays blocked is judged on its report.
func (j *job) answerBlocked(ctx context.Context, res runtime.Result) (runtime.Result, error) {
	for range answerRounds {
		if res.Report == nil || res.Report.Status != "blocked" {
			return res, nil
		}
		ds := j.waitingAnswers(ctx)
		if len(ds) == 0 {
			return res, nil
		}
		var b strings.Builder
		b.WriteString("You reported blocked, but a person already answered your question:\n")
		ids := make([]string, len(ds))
		for i, d := range ds {
			if j.told == nil {
				j.told = map[int64]bool{}
			}
			j.told[d.ID] = true
			ids[i] = fmt.Sprint(d.ID)
			b.WriteString(decisionAsk(d).Answer + "\n")
		}
		b.WriteString("Your work is in this worktree as you left it. Apply the answer, finish the ticket, commit, and end with your afm-report block.")
		j.s.log.Info("a blocked builder's answer was waiting; it goes on with it", "ticket", j.t.Key, "decisions", ids)
		j.s.appendEvent(ctx, store.Event{Kind: EventAnswerGiven, Subject: j.t.Key, Body: "decision " + strings.Join(ids, ", ")})
		var err error
		if res, err = j.resume(ctx, b.String()); err != nil {
			return res, err
		}
	}
	return res, nil
}

// waitingAnswers are the answered decisions holding this ticket in this
// run that its builder has not been given: not yet applied, or delivered
// to its inbox and not yet read. A store that cannot be read reports none,
// so the report is judged as before.
func (j *job) waitingAnswers(ctx context.Context) []store.PersonDecision {
	src, ok := j.s.d.Store.(Asks)
	if !ok {
		return nil
	}
	ds, err := src.TicketPersonDecisions(ctx, j.t.Key)
	if err != nil {
		j.s.log.Warn("read the ticket's decisions", "ticket", j.t.Key, "err", err)
		return nil
	}
	unread := j.unreadDeliveries(ctx)
	var out []store.PersonDecision
	for _, d := range slices.Backward(ds) {
		if d.RunID != j.s.cfg.RunID || d.State != store.PersonDecisionAnswered || !slices.Contains(d.Hold, j.t.Key) || j.told[d.ID] {
			continue
		}
		if d.AppliedAt.IsZero() || unread[d.ID] {
			out = append(out, d)
		}
	}
	return out
}

// unreadDeliveries are the decisions whose answers were delivered to this
// ticket's running builder in this run and are still unread.
func (j *job) unreadDeliveries(ctx context.Context) map[int64]bool {
	out := map[int64]bool{}
	ml, ok := j.s.d.Store.(messageLister)
	if !ok {
		return out
	}
	evs, err := j.s.d.Store.ListSubjectEvents(ctx, j.s.cfg.RunID, j.t.Key, EventDecisionApplied)
	if err != nil {
		j.s.log.Warn("read the ticket's applied decisions", "ticket", j.t.Key, "err", err)
		return out
	}
	ms, err := ml.ListMessages(ctx, j.s.cfg.RunID)
	if err != nil {
		j.s.log.Warn("read the run's messages", "ticket", j.t.Key, "err", err)
		return out
	}
	for _, e := range evs {
		var b appliedBody
		if json.Unmarshal([]byte(e.Body), &b) != nil || b.Step != StepDelivered {
			continue
		}
		if i := slices.IndexFunc(ms, func(m store.Message) bool { return m.ID == b.Message }); i >= 0 && ms[i].ReadAt.IsZero() {
			out[b.Decision] = true
		}
	}
	return out
}
