package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventResumeAsked is written to the held ticket's run when a person asks
// to resume it. Its body is a resumeAsked.
const EventResumeAsked = "resume_asked"

type resumeAsked struct {
	By     string `json:"by"`
	Note   string `json:"note,omitempty"`
	Reason string `json:"reason,omitempty"`
	Waits  string `json:"waits,omitempty"`
	// Waived is what the note waived of the ticket's review findings.
	Waived string `json:"waived,omitempty"`
}

// ticketQueue is what a resume needs of the tracker: the move back to the
// ready status, and the comment saying who asked. Every tracker is one.
type ticketQueue interface {
	MoveTo(ctx context.Context, key, target string) error
	Comment(ctx context.Context, key, body string) error
}

// resumeKinds are the events that say why a ticket is held and what it
// waits for.
var resumeKinds = slices.Concat(heldKinds, scheduler.MergeWaitEventKinds)

// Resume puts a held or stalled ticket back in the tracker's ready status
// and keeps the person's note for the run that next builds it. A ticket
// that still waits for another ticket or a person is refused unless the
// request confirms it, naming what it waits for. The tracker is moved
// first, so a failed move leaves the ticket held as it was.
//
// A ticket whose run ended is built again at once in a new run of the
// plan a person approved, with no new approval, unless the resume asks
// for a new plan or the ticket's criteria changed since. Either way its
// held entries in other runs leave the inbox, superseded.
func (b *backend) Resume(ctx context.Context, ref api.RunRef, key string, o api.ResumeOptions) (api.ResumeResult, error) {
	if o.On == "" {
		return b.resume(ctx, ref, key, o)
	}
	return b.resumeOn(ctx, ref, key, o)
}

// resume is Resume with no pin to change.
func (b *backend) resume(ctx context.Context, ref api.RunRef, key string, o api.ResumeOptions) (api.ResumeResult, error) {
	if o.Replan {
		if res, ok, err := b.replanHeld(ctx, ref, key, o); ok || err != nil {
			return res, err
		}
	}
	r, t, next, err := b.heldTicket(ctx, ref, key)
	if err != nil {
		return api.ResumeResult{}, err
	}
	rs, err := b.readResume(ctx, r, t, o)
	if err != nil {
		return api.ResumeResult{}, err
	}
	if next != "" {
		rs.held.Reason = fmt.Sprintf("its draft pull request %d had not moved for over %s", t.PR, draftStuckAfter)
	}
	q, err := b.cfg.Queue()
	if err != nil {
		return api.ResumeResult{}, fmt.Errorf("open the tracker to resume %s: %w", key, err)
	}
	// Kept before the resume, so the build it starts is given the waiver.
	if rs.waived, err = b.waiveByNote(ctx, r.ID, key, o); err != nil {
		return api.ResumeResult{}, err
	}
	// Answered before the tracker moves: the answer is one update, so a
	// failure here changes nothing, and a failed move after it leaves a
	// ticket a second resume takes with no decision in its way.
	answered, err := b.answerHolding(ctx, rs.holding, key, o)
	if err != nil {
		return api.ResumeResult{}, err
	}
	status := b.cfg.Pack.Statuses.Ready
	if err := b.recordResume(ctx, q, status, r, t, o, rs); err != nil {
		return api.ResumeResult{}, err
	}
	res := api.ResumeResult{Ticket: key, RunID: r.ID, By: o.By, Note: o.Note, Reason: rs.held.Reason, Waits: rs.waits,
		Session: rs.session, Status: status, Replan: rs.to.why, Next: next, Waived: rs.waived, Answered: answered}
	if newPlanIn(r, o) {
		res.Replan = fmt.Sprintf("%s asked for a new plan and run %d builds only on its own, so it stays held there; plan it with afm plan --ticket %s",
			o.By, r.ID, key)
	}
	if rs.to.ok {
		res.Rerun, err = b.rerun(ctx, r, key, rs.to, o.By)
		if err != nil {
			// The resume is kept, so the next run still builds it.
			b.cfg.Log.Error("rerun a resumed ticket", "ticket", key, "run", r.ID, "err", err)
			res.Replan = "afm could not start a run of it: " + err.Error()
		}
	}
	b.commentResume(ctx, q, res)
	return res, nil
}

// resumeState is what a resume reads before it changes anything: why the
// ticket is held, what it still waits for, its builder session, and how
// it is built again.
type resumeState struct {
	held    api.HeldTicket
	waits   string
	session string
	to      rerunTo
	// waived is afm's sentence on what the note waived, if anything.
	waived string
	// holding is the open decision that holds the ticket, zero when none.
	holding store.PersonDecision
}

// waiveByNote keeps a waiver for each open review finding of key in run
// runID the person's note names, and says what it waived, or that it
// waived nothing, as scheduler.WaiveNamed does for a decision's answer. A
// resume with no note waives nothing and says nothing.
func (b *backend) waiveByNote(ctx context.Context, runID int64, key string, o api.ResumeOptions) (string, error) {
	if strings.TrimSpace(o.Note) == "" {
		return "", nil
	}
	w, err := scheduler.WaiveNamed(ctx, b.st, runID, key, o.Note, o.Note, o.By, "resume")
	if err != nil {
		return "", err //nolint:wrapcheck // WaiveNamed says what failed
	}
	return w.Say(), nil
}

// readResume reads the resume of t, held in run r, refusing one that
// still waits unconfirmed or changes builder patterns unconfirmed.
func (b *backend) readResume(ctx context.Context, r store.Run, t store.Ticket, o api.ResumeOptions) (resumeState, error) {
	evs, err := b.st.ListSubjectEvents(ctx, r.ID, t.Key, resumeKinds...)
	if err != nil {
		return resumeState{}, err //nolint:wrapcheck // store errors say what failed
	}
	p, err := b.approvedPlan(ctx, r.ID)
	if err != nil {
		return resumeState{}, err
	}
	var rs resumeState
	if rs.holding, err = b.holdingDecision(ctx, r.ID, t.Key); err != nil {
		return resumeState{}, err
	}
	if rs.waits, err = b.waitsFor(ctx, r.ID, t.Key, evs, p); err != nil {
		return resumeState{}, err
	}
	if rs.waits == "" && rs.holding.ID != 0 {
		rs.waits = decision.Waits(rs.holding)
	}
	if rs.waits != "" && !o.Confirm {
		return resumeState{}, fmt.Errorf("%s is %s; confirm to resume it anyway: %w", t.Key, rs.waits, api.ErrConflict)
	}
	rs.held = stalled(t, evs)
	if t.State == scheduler.StateHeld {
		rs.held = held(t, evs, p)
	}
	if rs.session, err = b.builderSession(ctx, r.ID, t.Key); err != nil {
		return resumeState{}, err
	}
	if rs.to, err = b.rerunOf(ctx, r, t.Key, p, o); err != nil {
		return resumeState{}, err
	}
	return rs, nil
}

// recordResume moves t to the ready status, keeps the resume for the run
// that builds t next and marks t resumed, as a person's decision does (one
// code path, scheduler.ResumeTicket), then says so on its timeline and
// supersedes its held entries in other runs.
func (b *backend) recordResume(ctx context.Context, q ticketQueue, status string, r store.Run, t store.Ticket, o api.ResumeOptions, rs resumeState) error {
	key := t.Key
	kept := store.Resume{RunID: r.ID, TicketKey: key, By: o.By, Note: o.Note, Reason: rs.held.Reason, Waits: rs.waits, Session: rs.session, Ref: rs.held.Ref}
	resume := func() error {
		_, err := scheduler.ResumeTicket(ctx, q, b.st, status, r.State == store.RunRunning, t, kept)
		return err //nolint:wrapcheck // ResumeTicket says what failed
	}
	if newPlanIn(r, o) {
		resume = func() error {
			_, err := scheduler.ResumeForNewPlan(ctx, q, b.st, status, t, kept)
			return err //nolint:wrapcheck // ResumeForNewPlan says what failed
		}
	}
	if err := resume(); err != nil {
		return err
	}
	body, err := json.Marshal(resumeAsked{By: o.By, Note: o.Note, Reason: rs.held.Reason, Waits: rs.waits, Waived: rs.waived})
	if err != nil {
		return fmt.Errorf("encode the resume of %s: %w", key, err)
	}
	if err := b.event(ctx, r.ID, EventResumeAsked, key, string(body)); err != nil {
		return err
	}
	return supersedeHeld(ctx, b.st, key, r.ID, o.By, fmt.Sprintf("resumed by %s from run %d", o.By, r.ID))
}

// newPlanIn reports whether a resume asks for a new plan of a ticket its
// run, still running, holds: that run must not build it again on its own
// plan. A ticket the run places again itself (replanHeld) never
// reaches here.
func newPlanIn(r store.Run, o api.ResumeOptions) bool {
	return o.Replan && r.State == store.RunRunning
}

// commentResume says on the ticket who resumed it, and what builds it
// next. A comment that fails is not worth undoing the resume for.
func (b *backend) commentResume(ctx context.Context, q ticketQueue, res api.ResumeResult) {
	text := fmt.Sprintf("%s resumed this ticket; the next afm run picks it up.", res.By)
	switch {
	case res.Rerun != 0:
		text = fmt.Sprintf("%s resumed this ticket; afm started run %d to build it again on run %d's approved plan.", res.By, res.Rerun, res.RunID)
	case res.Replan != "":
		text = fmt.Sprintf("%s resumed this ticket; it waits for the next afm plan, since %s.", res.By, res.Replan)
	}
	if res.Next != "" {
		text += "\n\nWhat afm does: " + res.Next + "."
	}
	if res.Note != "" {
		text += "\n\nNote for its builder: " + res.Note
	}
	if res.Waived != "" {
		text += "\n\n" + res.Waived
	}
	if res.Answered != "" {
		text += "\n\n" + res.Answered
	}
	if err := q.Comment(ctx, res.Ticket, text); err != nil {
		b.cfg.Log.Warn("comment on the resumed ticket", "ticket", res.Ticket, "err", err)
	}
}

// heldTicket finds the ticket a resume names, which must be held or
// stalled, or in review with a draft pull request afm left unmoved (see
// stuckDraft); next then says what afm does with it. The latest run means
// the newest run that has the ticket.
func (b *backend) heldTicket(ctx context.Context, ref api.RunRef, key string) (store.Run, store.Ticket, string, error) {
	var r store.Run
	var t store.Ticket
	var err error
	if ref == api.Latest {
		r, t, err = b.newestWith(ctx, key)
	} else {
		r, t, err = b.ticket(ctx, ref, key)
	}
	if err != nil {
		return store.Run{}, store.Ticket{}, "", apiErr(err)
	}
	if t.State == scheduler.StateHeld || t.State == scheduler.StateStalled {
		return r, t, "", nil
	}
	if next, ok := b.stuckDraft(ctx, r, t); ok {
		return r, t, next, nil
	}
	return store.Run{}, store.Ticket{}, "", fmt.Errorf("%s is %s in run %d, not held or stalled: %w", key, t.State, r.ID, api.ErrConflict)
}

// newestWith is the newest run that has the ticket, with the ticket.
func (b *backend) newestWith(ctx context.Context, key string) (store.Run, store.Ticket, error) {
	latest, err := b.st.LatestRun(ctx)
	if err != nil {
		return store.Run{}, store.Ticket{}, err //nolint:wrapcheck // store errors say what failed
	}
	for id := latest.ID; id > 0; id-- {
		t, err := b.st.GetTicket(ctx, id, key)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return store.Run{}, store.Ticket{}, err //nolint:wrapcheck // as above
		}
		r, err := b.st.GetRun(ctx, id)
		return r, t, err //nolint:wrapcheck // as above
	}
	return store.Run{}, store.Ticket{}, fmt.Errorf("no run has %s: %w", key, store.ErrNotFound)
}

// approvedPlan is the run's plan, nil when it has none.
func (b *backend) approvedPlan(ctx context.Context, runID int64) (*plan.Plan, error) {
	p, planned, err := b.runPlan(ctx, runID)
	if err != nil || !planned {
		return nil, err
	}
	return &p, nil
}

// waitsFor is what a ticket still waits for, another ticket or a person,
// empty when nothing: a producer's merge, the plan holding it for a
// person, or a question its builder asked the operator that nobody read.
func (b *backend) waitsFor(ctx context.Context, runID int64, key string, evs []store.Event, p *plan.Plan) (string, error) {
	if wait := scheduler.MergeWaitState(evs); wait != "" {
		return wait, nil
	}
	if p != nil {
		if why, ok := p.Held(key); ok {
			return "waiting for a person: " + why, nil
		}
	}
	msgs, err := b.st.Inbox(ctx, runID, operator)
	if err != nil {
		return "", err //nolint:wrapcheck // store errors say what failed
	}
	for _, m := range msgs {
		if m.Kind == store.KindQuestion && m.From == hub.RoleBuilder+"-"+key {
			return "waiting for a person to answer: " + m.Body, nil
		}
	}
	return "", nil
}

// holdingDecision is the open decision that holds key in the run's repo,
// zero when none does. The run holds a resumed ticket again while it is
// open, so a confirmed resume answers it (see answerHolding): tickets
// resumed past one otherwise sat queued for hours.
func (b *backend) holdingDecision(ctx context.Context, runID int64, key string) (store.PersonDecision, error) {
	open, err := b.st.RepoOpenPersonDecisions(ctx, runID)
	if err != nil {
		return store.PersonDecision{}, err //nolint:wrapcheck // store errors say what failed
	}
	d, _ := decision.Holding(open, key)
	return d, nil
}

// answerHolding answers the open decision holding a confirmed resume's
// ticket as applied, with a note naming the resume and the person's note,
// and says which decision it answered: the person who confirms has chosen
// to go past it. Marked applied, no run applies it again, so it
// changes nothing beyond releasing its tickets. Empty when no decision
// holds the ticket.
func (b *backend) answerHolding(ctx context.Context, d store.PersonDecision, key string, o api.ResumeOptions) (string, error) {
	if d.ID == 0 {
		return "", nil
	}
	note := fmt.Sprintf("%s resumed %s past this decision", o.By, key)
	if n := strings.TrimSpace(o.Note); n != "" {
		note += ": " + n
	}
	got, err := decision.AnswerAsApplied(ctx, b.st, d.ID, note, o.By)
	if errors.Is(err, store.ErrClosed) {
		return "", fmt.Errorf("decision %d holding %s was answered meanwhile; resume again: %w", d.ID, key, api.ErrConflict)
	}
	if err != nil {
		return "", apiErr(err)
	}
	return fmt.Sprintf("Answered decision %d (%s) as applied with option %d, %s.",
		got.ID, strings.TrimRight(got.Question, "?. "), got.Answer, got.Options[got.Answer-1]), nil
}

// builderSession is the ticket's newest builder session in the run, empty
// when it had none.
func (b *backend) builderSession(ctx context.Context, runID int64, key string) (string, error) {
	sessions, err := b.st.TicketSessions(ctx, runID, key)
	if err != nil {
		return "", err //nolint:wrapcheck // store errors say what failed
	}
	id := ""
	for _, s := range sessions {
		if s.Role == hub.RoleBuilder {
			id = cmp.Or(s.ID, id)
		}
	}
	return id, nil
}
