package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Reworks are people sending a ticket's open pull request back to its
// builder with a note (afm rework), kept until the run takes them.
// *store.Store is one.
type Reworks interface {
	PendingReworks(ctx context.Context, runID int64) ([]store.Rework, error)
	TakeRework(ctx context.Context, id int64, outcome string) error
}

// EventReworkRefused is written on a ticket when the run cannot send its
// pull request back, as when it merged after the person asked.
const EventReworkRefused = "rework_refused"

// checkReworks reads the run's reworks once a poll. Each is one more round
// of the requested-changes flow, sharing its rounds and its hold: GitHub
// does not let a person request changes on their own pull request, and afm
// opens them as the operator. One whose pull request is no longer open is
// refused; one whose ticket is building, or whose pull request conflicts
// with the base, waits as a review's changes would.
func (s *Scheduler) checkReworks(ctx context.Context, l *loop) {
	if s.d.Reworks == nil || !l.reworksDue || l.stopErr != nil {
		return
	}
	l.reworksDue = false
	pending, err := s.d.Reworks.PendingReworks(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read the reworks people asked for", "err", err)
		return
	}
	byKey := map[string][]store.Rework{}
	for _, rw := range pending {
		byKey[rw.TicketKey] = append(byKey[rw.TicketKey], rw)
	}
	for _, key := range slices.Sorted(maps.Keys(byKey)) {
		s.checkRework(ctx, l, key, byKey[key])
	}
}

func (s *Scheduler) checkRework(ctx context.Context, l *loop, key string, rws []store.Rework) {
	deciding := l.stalls[key] != nil || l.retries[key] != nil
	w, open := l.waiting[key]
	if !open && !l.inflight[key] && !deciding {
		w, open = s.heldPR(ctx, l, key)
	}
	switch {
	case open:
	case l.inflight[key], deciding:
		return
	case l.merged[key]:
		s.refuseRework(ctx, key, rws, "its pull request is merged")
		return
	case l.closed[key]:
		s.refuseRework(ctx, key, rws, "its pull request is closed")
		return
	default:
		s.refuseRework(ctx, key, rws, "it has no open pull request in this run")
		return
	}
	if len(w.conflicts) > 0 {
		return
	}
	cs := l.changeState(key)
	hold := cs.rounds >= s.changeRounds()
	if !hold && !s.mayUpdate(ctx, l, key) {
		return
	}
	delete(l.waiting, key)
	delete(l.awaiting, key)
	l.inflight[key] = true
	by, note := reworkBy(rws), reworkNote(rws)
	b := changesBody{PR: w.pr, Round: cs.rounds, Reviewers: by, Note: note}
	if hold {
		s.takeReworks(ctx, rws, fmt.Sprintf("held: %d rounds of changes were made already", cs.rounds))
		s.changesEvent(ctx, key, EventChangesHeld, b)
		go func() { l.results <- s.holdRework(ctx, w, by, note, cs.rounds) }()
		return
	}
	cs.rounds++
	b.Round = cs.rounds
	s.takeReworks(ctx, rws, fmt.Sprintf("round %d of %d", cs.rounds, s.changeRounds()))
	s.changesEvent(ctx, key, EventChangesRound, b)
	rctx := l.stoppableRound(ctx, key)
	go func() { l.results <- s.makeRework(rctx, w, by, note, b.Round) }()
}

func (s *Scheduler) takeReworks(ctx context.Context, rws []store.Rework, outcome string) {
	for _, rw := range rws {
		if err := s.d.Reworks.TakeRework(context.WithoutCancel(ctx), rw.ID, outcome); err != nil {
			s.log.Warn("mark the rework taken", "ticket", rw.TicketKey, "rework", rw.ID, "err", err)
		}
	}
}

// refuseRework takes the reworks as refused, saying why on the ticket's
// stream; nothing is sent to its builder.
func (s *Scheduler) refuseRework(ctx context.Context, key string, rws []store.Rework, why string) {
	s.takeReworks(ctx, rws, "refused: "+why)
	body, err := json.Marshal(map[string]any{"by": strings.Join(reworkBy(rws), ", "), "note": reworkNote(rws), "reason": why})
	if err == nil {
		_, err = s.d.Store.AppendEvent(context.WithoutCancel(ctx), store.Event{RunID: s.cfg.RunID, Kind: EventReworkRefused, Subject: key, Body: string(body)})
	}
	if err != nil {
		s.log.Warn("record the refused rework", "ticket", key, "err", err)
	}
	s.log.Warn("rework refused", "ticket", key, "reason", why)
}

// makeRework says on the pull request what the person asked, resumes the
// builder with their note, puts the result through the review gate,
// pushes it to the same pull request and says there what changed.
// Anything that goes wrong stalls the ticket with its worktree kept;
// stopping afm interrupts it.
func (s *Scheduler) makeRework(ctx context.Context, w waitingPR, by []string, note string, round int) result {
	rounds := s.changeRounds()
	who := strings.Join(by, ", ")
	s.replyOnReview(ctx, w.t.Key, w.pr, fmt.Sprintf("%s sent this pull request back to its builder (round %d of %d) with this note:\n\n%s",
		who, round, rounds, quote(note)), nil)
	prompt := func() string { return reworkPrompt(w.pr, who, note, round, rounds) }
	if r, ok := s.onPinnedWorker(ctx, w, prompt, w.ci.rounds); ok {
		if r.pr != nil {
			s.replyOnReview(ctx, w.t.Key, r.pr.Number, reworkReply(who, "", round, rounds), nil)
		}
		return r
	}
	j := &job{s: s, t: w.t, sb: w.sb, session: w.session, pr: w.pr, attempt: w.attempt}
	pr, summary, err := j.redo(ctx, "a person sent back pull request",
		fmt.Sprintf("making the changes %s asked for (round %d)", who, round), reworkPrompt(w.pr, who, note, round, rounds), nil)
	switch {
	case err == nil:
		s.replyOnReview(ctx, w.t.Key, pr.Number, reworkReply(who, summary, round, rounds), nil)
		j.comment(ctx, fmt.Sprintf("%s sent pull request %s back to its builder. The builder made the changes (round %d of %d) "+
			"and the review gate passed again.", who, pr.URL, round, rounds))
		return result{key: w.t.Key, t: w.t, sb: j.sb, pr: &pr, session: j.session, ciRounds: w.ci.rounds, attempt: w.attempt}
	case ctx.Err() != nil:
		j.interrupt(ctx, err)
		return result{key: w.t.Key, sb: j.sb, err: err}
	}
	s.replyOnReview(ctx, w.t.Key, w.pr, fmt.Sprintf("Round %d of %d did not finish, so afm stopped and a person looks at it: %v", round, rounds, err), nil)
	return j.stalledResult(ctx, err)
}

// holdRework holds a ticket sent back after its rounds of changes are
// spent, with the note it was not given.
func (s *Scheduler) holdRework(ctx context.Context, w waitingPR, by []string, note string, rounds int) result {
	who := strings.Join(by, ", ")
	cause := fmt.Errorf("%s sent pull request %d back after %d rounds of changes", who, w.pr, rounds)
	detail := "\n\nTheir note: " + note
	return s.holdAfterRounds(ctx, w, cause, detail, fmt.Sprintf("afm made %d rounds of changes on this pull request, the most it makes, "+
		"so a person takes it on from here. The note it did not act on:\n\n%s", rounds, quote(note)))
}

func reworkBy(rws []store.Rework) []string {
	var out []string
	for _, rw := range rws {
		if !slices.Contains(out, rw.By) {
			out = append(out, rw.By)
		}
	}
	return out
}

// reworkNote is the reworks' notes, oldest first, each with who wrote it
// when more than one person asked.
func reworkNote(rws []store.Rework) string {
	several := len(reworkBy(rws)) > 1
	parts := make([]string, 0, len(rws))
	for _, rw := range rws {
		n := strings.TrimSpace(rw.Note)
		if several {
			n = rw.By + ": " + n
		}
		parts = append(parts, n)
	}
	return strings.Join(parts, "\n\n")
}

func quote(s string) string {
	return "> " + strings.ReplaceAll(s, "\n", "\n> ")
}

// reworkPrompt tells the builder what the person asked for.
func reworkPrompt(pr int, who, note string, round, rounds int) string {
	return fmt.Sprintf("%s sent your pull request %d back to you with changes to make (round %d of %d). Their note is your instruction:\n\n%s\n\n"+
		"Make each change, test-first where a test is missing, make sure the repo's checks pass here, and commit. "+
		"If you disagree with part of it, leave that code as it is and say why in your summary. "+
		"Never push, rebase or force push: afm pushes once the review gate passes. "+
		"End with your afm-report block; afm posts its summary on the pull request as what changed.", who, pr, round, rounds, note)
}

// reworkReply is afm's comment on the pull request once the changes are
// pushed: what changed.
func reworkReply(who, summary string, round, rounds int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "afm made the changes %s asked for, round %d of %d. The checks, QA and review passed again before the push.", who, round, rounds)
	if summary = strings.TrimSpace(summary); summary != "" {
		fmt.Fprintf(&b, "\n\nWhat changed: %s", summary)
	}
	return b.String()
}
