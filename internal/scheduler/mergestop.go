package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Events of afm merge --stop-running. The server writes
// merge_stop_asked on the ticket's running run, its body a MergeStop; the
// run stops the round or turn running on the ticket at its next poll and,
// once it has ended, writes stopped_for_merge, its body the same with the
// asked event's ID. afm merge merges only after that.
const (
	EventMergeStopAsked  = "merge_stop_asked"
	EventStoppedForMerge = "stopped_for_merge"
)

// MergeStop is a person's request to stop what runs on a ticket so its
// pull request can merge: who asked and what afm said was running. In the
// run's answer, Asked is the request's event ID and Stopped says a round
// or turn was running and was stopped; false says none was by then.
type MergeStop struct {
	By      string `json:"by"`
	Running string `json:"running"`
	Asked   int64  `json:"asked,omitempty"`
	Stopped bool   `json:"stopped,omitempty"`
}

// RunningOn says what afm is running on ticket t of run r, which has a
// pull request: a CI fix round, or a builder turn or the review gate (a
// round on review changes, a base update), empty when nothing. ciEvents
// are its CI events, oldest first. A run that is not running runs nothing.
func RunningOn(r store.Run, t store.Ticket, ciEvents []store.Event) string {
	if r.State != store.RunRunning || t.State != StateBuilding || t.PR == 0 {
		return ""
	}
	if state, rounds := CIState(ciEvents); state == CIFixing {
		return fmt.Sprintf("CI fix round %d", rounds)
	}
	return "a builder turn or the review gate"
}

// stoppedForMerge is the cause a round is stopped with for a merge.
type stoppedForMerge struct{ MergeStop }

func (m stoppedForMerge) Error() string {
	return fmt.Sprintf("%s stopped it with afm merge --stop-running to merge its pull request", m.By)
}

// mergeStopCause is the merge stop that ended ctx, nil when none did.
func mergeStopCause(ctx context.Context) *stoppedForMerge {
	var m stoppedForMerge
	if errors.As(context.Cause(ctx), &m) {
		return &m
	}
	return nil
}

// stoppableRound is ctx for a round or turn on key's open pull request,
// which afm merge --stop-running can stop.
func (l *loop) stoppableRound(ctx context.Context, key string) context.Context {
	rctx, cancel := context.WithCancelCause(ctx)
	l.rounds[key] = cancel
	return rctx
}

// takeMergeStops carries out each merge stop not yet carried out.
func (s *Scheduler) takeMergeStops(ctx context.Context, l *loop) {
	evs, err := s.d.Store.ListKindEvents(ctx, s.cfg.RunID, EventMergeStopAsked, EventStoppedForMerge)
	if err != nil {
		s.log.Warn("read the merge stops asked for", "err", err)
		return
	}
	for _, e := range evs {
		var m MergeStop
		if json.Unmarshal([]byte(e.Body), &m) != nil {
			continue
		}
		if e.Kind == EventStoppedForMerge {
			l.mergeStopsTaken[m.Asked] = true
			continue
		}
		if l.mergeStopsTaken[e.ID] {
			continue
		}
		l.mergeStopsTaken[e.ID] = true
		m.Asked = e.ID
		s.takeMergeStop(ctx, l, e.Subject, m)
	}
}

// takeMergeStop stops what runs on key; it answers once that has ended
// (endForMerge), or now when nothing runs.
func (s *Scheduler) takeMergeStop(ctx context.Context, l *loop, key string, m MergeStop) {
	cancel, ok := l.rounds[key]
	if !ok {
		cancel, ok = l.cancels[key]
	}
	if !ok {
		s.log.Info("a merge stop found nothing running", "ticket", key, "by", m.By)
		s.stoppedEvent(ctx, key, m)
		return
	}
	s.log.Info("stopping what runs on the ticket so its pull request can merge", "ticket", key, "by", m.By, "running", m.Running)
	l.mergeStops[key] = m
	cancel(stoppedForMerge{m})
}

// mergeStopGrace is how long a ticket whose round afm merge stopped starts
// no other, while the merge is under way. A merge that failed meanwhile
// leaves the ticket to carry on after it.
const mergeStopGrace = 5 * time.Minute

// mergeUnderWay says why key's pull request starts no round now: afm merge
// stopped its last one to merge it, a moment ago.
func (s *Scheduler) mergeUnderWay(l *loop, key string) (string, bool) {
	w, ok := l.waiting[key]
	if !ok || w.stoppedAt.IsZero() || s.cfg.Clock().Sub(w.stoppedAt) >= mergeStopGrace {
		return "", false
	}
	return "afm merge stopped its round to merge its pull request, and the merge is under way", true
}

// ciRoundsOf is how many CI fix rounds key has had in this run.
func (s *Scheduler) ciRoundsOf(ctx context.Context, key string) int {
	evs, err := s.d.Store.ListSubjectEvents(ctx, s.cfg.RunID, key, CIEventKinds...)
	if err != nil {
		s.log.Warn("read the CI rounds of a ticket stopped for its merge", "ticket", key, "err", err)
		return 0
	}
	_, rounds := CIState(evs)
	return rounds
}

func (s *Scheduler) stoppedEvent(ctx context.Context, key string, m MergeStop) {
	body, err := json.Marshal(m)
	if err == nil {
		_, err = s.d.Store.AppendEvent(context.WithoutCancel(ctx), store.Event{RunID: s.cfg.RunID, Kind: EventStoppedForMerge, Subject: key, Body: string(body)})
	}
	if err != nil {
		s.log.Warn("record a merge stop", "ticket", key, "err", err)
	}
}

// endForMerge collects a round a merge stop ended: the ticket waits on its
// pull request again, which the run's poll finds merged and moves to done,
// and afm merge is told it may merge. It reports whether r was one.
func (s *Scheduler) endForMerge(ctx context.Context, l *loop, r result) bool {
	m, ok := l.mergeStops[r.key]
	if !ok {
		return false
	}
	delete(l.mergeStops, r.key)
	l.left[r.key] = true
	s.endLeases(ctx, r.key)
	tk, err := s.d.Store.GetTicket(ctx, s.cfg.RunID, r.key)
	if err != nil || tk.PR == 0 {
		s.log.Warn("read the pull request of a ticket stopped for its merge", "ticket", r.key, "err", err)
	} else {
		t := r.t
		if t.Key == "" {
			t = s.trackerTicket(ctx, r.key)
		}
		l.waiting[r.key] = waitingPR{pr: tk.PR, sb: r.sb, t: t, session: r.session, attempt: max(r.attempt, tk.Attempts, 1),
			ci: ciState{rounds: s.ciRoundsOf(ctx, r.key)}, stoppedAt: s.cfg.Clock()}
		s.save(ctx, store.Ticket{Key: r.key, State: StateReview, Branch: r.sb.Branch, PR: tk.PR, Attempts: max(r.attempt, tk.Attempts, 1)})
	}
	if r.sb.Dir != "" {
		if err := s.lane(r.key).Sandboxes.Ready(ctx, r.sb); err != nil {
			s.log.Warn("tear down sandbox", "ticket", r.key, "err", err)
		}
	}
	m.Stopped = true
	s.stoppedEvent(ctx, r.key, m)
	return true
}
