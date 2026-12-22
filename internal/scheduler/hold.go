package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Events of an operator's afm hold. The server writes hold_asked
// on the running run, its body a HoldAsked; the run holds the ticket at
// its next poll and writes held_by_operator, its body the same with the
// asked event's ID, so no request is carried out twice.
//
// EventHoldCleared is written by a resume for each hold asked before it
// that no held_by_operator answers, its body the same with the asked
// event's ID: the resume is the later word, so a continued run, whose
// memory of the holds it carried out is gone, never takes it.
const (
	EventHoldAsked      = "hold_asked"
	EventHeldByOperator = "held_by_operator"
	EventHoldCleared    = "hold_cleared"
)

// holdDone reports whether e answers a hold ask, carried out or cleared.
func holdDone(kind string) bool {
	return kind == EventHeldByOperator || kind == EventHoldCleared
}

// HoldEvents is what clearHolds needs of the store. *store.Store is one.
type HoldEvents interface {
	ListSubjectEvents(ctx context.Context, runID int64, subject string, kinds ...string) ([]store.Event, error)
	AppendEvent(ctx context.Context, e store.Event) (store.Event, error)
}

// clearHolds clears each hold of key asked in run runID and not yet
// answered, so a resume ends it for good.
func clearHolds(ctx context.Context, st HoldEvents, runID int64, key string) error {
	evs, err := st.ListSubjectEvents(ctx, runID, key, EventHoldAsked, EventHeldByOperator, EventHoldCleared)
	if err != nil {
		return fmt.Errorf("read the holds of %s: %w", key, err)
	}
	open := map[int64]HoldAsked{}
	var order []int64
	for _, e := range evs {
		var h HoldAsked
		if json.Unmarshal([]byte(e.Body), &h) != nil {
			continue
		}
		if holdDone(e.Kind) {
			delete(open, h.Asked)
			continue
		}
		h.Asked = e.ID
		open[e.ID] = h
		order = append(order, e.ID)
	}
	for _, id := range order {
		h, ok := open[id]
		if !ok {
			continue
		}
		body, err := json.Marshal(h)
		if err != nil {
			return fmt.Errorf("encode the cleared hold of %s: %w", key, err)
		}
		if _, err := st.AppendEvent(ctx, store.Event{RunID: runID, Kind: EventHoldCleared, Subject: key, Body: string(body)}); err != nil {
			return fmt.Errorf("clear the hold of %s: %w", key, err)
		}
	}
	return nil
}

// HoldAsked is an operator's request to hold a ticket: who and why.
type HoldAsked struct {
	By     string `json:"by"`
	Reason string `json:"reason"`
	Asked  int64  `json:"asked,omitempty"`
}

// HoldReader reads what OperatorHold needs. *store.Store is one.
type HoldReader interface {
	ListSubjectEvents(ctx context.Context, runID int64, subject string, kinds ...string) ([]store.Event, error)
	GetTicket(ctx context.Context, runID int64, key string) (store.Ticket, error)
}

// OperatorHold is the operator's afm hold that holds key in run runID now,
// and whether one does: from the run taking it, while the builder or round
// it stopped may still be ending, until afm resume puts the ticket back.
// An ask the run has not taken holds nothing yet.
func OperatorHold(ctx context.Context, st HoldReader, runID int64, key string) (HoldAsked, bool, error) {
	evs, err := st.ListSubjectEvents(ctx, runID, key, EventHeldByOperator, EventHoldCleared, EventResumed)
	if err != nil {
		return HoldAsked{}, false, fmt.Errorf("read the holds of %s: %w", key, err)
	}
	if len(evs) == 0 || evs[len(evs)-1].Kind != EventHeldByOperator {
		return HoldAsked{}, false, nil
	}
	var h HoldAsked
	if err := json.Unmarshal([]byte(evs[len(evs)-1].Body), &h); err != nil {
		return HoldAsked{}, false, fmt.Errorf("read the hold of %s: %w", key, err)
	}
	// afm resume marks the ticket resumed before its build records that
	// it took the resume.
	t, err := st.GetTicket(ctx, runID, key)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return HoldAsked{}, false, fmt.Errorf("read %s: %w", key, err)
	}
	return h, t.State != StateResumed, nil
}

// operatorHeldPrefix starts the wait of a ticket an operator held.
const operatorHeldPrefix = "held by "

// OperatorHeldWaits is why a ticket an operator held waits, with how it
// comes back.
func OperatorHeldWaits(by, reason string) string {
	return fmt.Sprintf(operatorHeldPrefix+"%s: %s; afm resume brings it back", by, reason)
}

// OperatorHeld reports whether t is held because an operator held it with
// afm hold.
func OperatorHeld(t store.Ticket) bool {
	return t.State == StateHeld && strings.HasPrefix(t.Waits, operatorHeldPrefix)
}

// HoldsQueuedOrBuilding reports whether an operator's afm hold can take t:
// one queued or building, the work the run may still start or is doing,
// or one stalled, whose stall a person may rather settle by holding it.
func HoldsQueuedOrBuilding(t store.Ticket) bool {
	return t.State == StateQueued || t.State == StateBuilding || t.State == StateStalled
}

// WithAskedHolds is tickets as a person reads them with the holds in evs,
// a run's hold_asked and held_by_operator events, that the run has not yet
// carried out: a queued ticket is shown held, by whom and why, and a
// building one keeps building, its wait saying its builder is about to
// stop. Until the run's next poll the store still has it queued, which
// read as if afm hold had done nothing.
func WithAskedHolds(tickets []store.Ticket, evs []store.Event) []store.Ticket {
	asked, taken := map[string]HoldAsked{}, map[int64]bool{}
	for _, e := range evs {
		var h HoldAsked
		if json.Unmarshal([]byte(e.Body), &h) != nil {
			continue
		}
		switch {
		case holdDone(e.Kind):
			taken[h.Asked] = true
		case e.Kind == EventHoldAsked:
			h.Asked = e.ID
			asked[e.Subject] = h
		}
	}
	out := make([]store.Ticket, len(tickets))
	for i, t := range tickets {
		out[i] = t
		h, ok := asked[t.Key]
		if !ok || taken[h.Asked] {
			continue
		}
		switch t.State {
		case StateQueued:
			out[i].State, out[i].Waits = StateHeld, OperatorHeldWaits(h.By, h.Reason)
		case StateBuilding:
			out[i].Waits = fmt.Sprintf("%s held it: %s; its builder stops at the run's next poll", h.By, h.Reason)
		}
	}
	return out
}

// heldByOperator is the cause a held ticket's build is stopped with.
type heldByOperator struct{ HoldAsked }

func (h heldByOperator) Error() string {
	return fmt.Sprintf("%s held it: %s", h.By, h.Reason)
}

// heldCause is the operator's hold that stopped the build of ctx, nil when
// none did.
func heldCause(ctx context.Context) *heldByOperator {
	var h heldByOperator
	if errors.As(context.Cause(ctx), &h) {
		return &h
	}
	return nil
}

// stoppable is ctx for key's build, which an operator's hold can stop.
func (l *loop) stoppable(ctx context.Context, key string) context.Context {
	bctx, cancel := context.WithCancelCause(ctx)
	l.cancels[key] = cancel
	return bctx
}

// stopped forgets key's build, or its round on an open pull request, once
// it ended.
func (l *loop) stopped(key string) {
	for _, m := range []map[string]context.CancelCauseFunc{l.cancels, l.rounds} {
		if cancel, ok := m[key]; ok {
			cancel(nil)
			delete(m, key)
		}
	}
}

// heldResult ends a build an operator's hold stopped: its work is kept and
// it is held, where a stop would send it back to the queue. Its leases are
// released as a stop's.
func (j *job) heldResult(ctx context.Context, h *heldByOperator) result {
	return result{key: j.t.Key, sb: j.sb, session: j.session, held: j.hold(ctx, h)}
}

// hold keeps the work of a build or round an operator's hold stopped and
// holds its ticket, with any pull request it has, saying why.
func (j *job) hold(ctx context.Context, h *heldByOperator) string {
	ctx = context.WithoutCancel(ctx)
	_, kept := j.keep(ctx)
	why := OperatorHeldWaits(h.By, h.Reason)
	j.s.save(ctx, store.Ticket{Key: j.t.Key, State: StateHeld, Waits: why, Branch: j.sb.Branch, PR: j.pr, Attempts: j.attempts()})
	j.s.stopLeases(ctx, j.t.Key)
	j.comment(ctx, fmt.Sprintf("%s held this ticket with afm hold: %s\n\nafm stopped its builder. Work is kept: %s. afm resume brings it back.",
		h.By, h.Reason, kept))
	j.s.log.Info("held by the operator; its builder stopped", "ticket", j.t.Key, "by", h.By)
	return why
}

// takeHolds carries out each operator's hold not yet carried out: a
// building ticket's builder is stopped, and held as its build ends; a
// queued one, or one not yet started, is held now; a round on an open pull
// request is stopped as a build is. A ticket past building is left as it
// is.
func (s *Scheduler) takeHolds(ctx context.Context, l *loop) {
	asks, err := s.d.Store.ListKindEvents(ctx, s.cfg.RunID, EventHoldAsked, EventHeldByOperator, EventHoldCleared)
	if err != nil {
		s.log.Warn("read the operator's holds", "err", err)
		return
	}
	// Answers are read before any ask is taken: an ask comes before its
	// answer in the stream, so a continued run, whose memory is empty,
	// would take it again on the way to reading that it was carried out or
	// resumed.
	for _, e := range asks {
		var h HoldAsked
		if holdDone(e.Kind) && json.Unmarshal([]byte(e.Body), &h) == nil {
			l.holdsTaken[h.Asked] = true
		}
	}
	for _, e := range asks {
		var h HoldAsked
		if e.Kind != EventHoldAsked || json.Unmarshal([]byte(e.Body), &h) != nil {
			continue
		}
		if l.holdsTaken[e.ID] {
			continue
		}
		l.holdsTaken[e.ID] = true
		h.Asked = e.ID
		s.takeHold(ctx, l, e.Subject, h)
	}
}

func (s *Scheduler) takeHold(ctx context.Context, l *loop, key string, h HoldAsked) {
	if cancel, building := l.cancels[key]; building {
		s.heldEvent(ctx, key, h)
		cancel(heldByOperator{h})
		return
	}
	// The round's job holds the ticket as it ends (interrupt); the run
	// collects it as held (heldRound).
	if cancel, inRound := l.rounds[key]; inRound {
		s.heldEvent(ctx, key, h)
		l.roundHolds[key] = h
		cancel(heldByOperator{h})
		return
	}
	if s.holdStalled(ctx, l, key, h) {
		return
	}
	if l.seen[key] || l.inflight[key] {
		s.log.Info("an operator's hold found the ticket past building; left as it is", "ticket", key)
		return
	}
	s.heldEvent(ctx, key, h)
	l.keepHeld(key)
	delete(l.waits, key)
	delete(l.continuing, key)
	s.save(ctx, store.Ticket{Key: key, State: StateHeld, Waits: OperatorHeldWaits(h.By, h.Reason)})
	if err := s.d.Tracker.Comment(ctx, key, fmt.Sprintf("%s held this ticket with afm hold: %s\n\nafm will not start it in this run until afm resume brings it back.", h.By, h.Reason)); err != nil {
		s.log.Warn("comment the operator's hold", "ticket", key, "err", err)
	}
	s.log.Info("held by the operator before it started", "ticket", key, "by", h.By)
}

// holdStalled holds key for the operator when it is stalled, keeping its
// branch, pull request and attempts, and reports whether it was. Its stall
// is no longer the run's to decide: afm resume brings it back.
func (s *Scheduler) holdStalled(ctx context.Context, l *loop, key string, h HoldAsked) bool {
	if l.inflight[key] {
		return false
	}
	t, err := s.d.Store.GetTicket(ctx, s.cfg.RunID, key)
	if err != nil || t.State != StateStalled {
		return false
	}
	s.heldEvent(ctx, key, h)
	l.keepHeld(key)
	delete(l.stalls, key)
	s.save(ctx, store.Ticket{Key: key, State: StateHeld, Waits: OperatorHeldWaits(h.By, h.Reason), Branch: t.Branch, PR: t.PR, Attempts: t.Attempts})
	note := fmt.Sprintf("%s held this stalled ticket with afm hold: %s\n\nIts work is kept. afm resume brings it back.", h.By, h.Reason)
	if err := s.d.Tracker.Comment(ctx, key, note); err != nil {
		s.log.Warn("comment the operator's hold", "ticket", key, "err", err)
	}
	s.log.Info("held by the operator while stalled", "ticket", key, "by", h.By)
	return true
}

// heldRound marks r held when an operator's hold stopped its round, so the
// run collects it as a held build.
func (l *loop) heldRound(r *result) {
	h, ok := l.roundHolds[r.key]
	if !ok {
		return
	}
	delete(l.roundHolds, r.key)
	r.held = OperatorHeldWaits(h.By, h.Reason)
}

func (s *Scheduler) heldEvent(ctx context.Context, key string, h HoldAsked) {
	body, err := json.Marshal(h)
	if err != nil {
		s.log.Warn("encode the operator's hold", "ticket", key, "err", err)
		return
	}
	s.appendEvent(ctx, store.Event{Kind: EventHeldByOperator, Subject: key, Body: string(body)})
}
