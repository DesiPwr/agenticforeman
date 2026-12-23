package scheduler

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// EventDecisionApplied is written on a ticket for each step of applying a
// person's answer to it. Its body is an appliedBody.
const EventDecisionApplied = decision.EventApplied

// What applying a decision did to one ticket, as appliedBody.Step says it.
const (
	StepCriteria  = "criteria"  // its criteria were rewritten in the tracker
	StepSentBack  = "sent_back" // it went back to building with the decision
	StepKept      = "kept"      // its criteria only dropped something, so it was not sent back
	StepContract  = "contract"  // a contract it produces gets its next version
	StepLease     = "lease"     // it may extend a merged producer's contract itself
	StepResumed   = "resumed"   // held for the decision, its next builder starts with it
	StepDelivered = "delivered" // held for the decision while its builder runs, the answer went to that builder's inbox
	StepParked    = "parked"    // held for the decision, it is parked out of the run
	StepOrdered   = "ordered"   // it waits for another ticket to merge, as the tracker blocks link Link says
	// A ticket request's steps, on the ticket that asked.
	StepRequest        = "request"          // the answer was carried out
	StepFiled          = decision.StepFiled // the ticket it asked for was filed, as Filed
	StepQuestionClosed = "question_closed"  // its question ticket moved to done
	StepCriteriaFailed = "criteria_failed"  // moving its criterion stopped part way, as Detail says
	StepLinked         = "linked"           // the ticket split off it was linked to it, as Link says
	StepPersonStep     = "person_step"      // the ticket it filed is a person's step with no code, so it stays out of the run
	StepRequirements   = "requirements"     // its Requirements and afm's ledger gained or lost the moved clauses
	StepOtherRepo      = "other_repo"       // the ticket it filed is for a repo the run does not hold, so it stays out of the run
)

type appliedBody struct {
	Decision int64  `json:"decision_id"`
	Ticket   string `json:"ticket"`
	By       string `json:"by"`
	Step     string `json:"step"`
	Detail   string `json:"detail"`
	Filed    string `json:"filed,omitempty"`
	// Link is the tracker link the step wrote, as "B blocks A".
	Link string `json:"link,omitempty"`
	// Action is the decision's tracker action the step carried out,
	// numbered from 1; 0 for a step no action made.
	Action int `json:"action,omitempty"`
	// Message is the inbox message a delivered step sent the running
	// builder.
	Message int64 `json:"message,omitempty"`
}

// applying is one answered decision being carried out: what the architect
// was shown, and per ticket what to tell its builder and what changed.
type applying struct {
	d       store.PersonDecision
	in      plan.Apply
	tell    map[string][]string // instructions for each ticket's builder
	changed map[string][]string // what changed for each ticket, for its Applied: comment
	moved   []string            // tickets whose criteria the chosen option's tracker actions edited
}

// nextApply is the oldest answered decision this run applies not yet
// applied nor put to the architect this run.
func (s *Scheduler) nextApply(ctx context.Context, l *loop) (request, bool, error) {
	if s.d.Decisions == nil {
		return request{}, false, nil
	}
	ds, err := s.unappliedDecisions(ctx)
	if err != nil {
		return request{}, false, err
	}
	for _, d := range ds {
		key := fmt.Sprintf("apply %d", d.ID)
		// afm applies its own decisions, ticket requests and answers asking
		// to rerun CI in code: no builder can rerun a GitHub job.
		if l.tried[key] || d.Asker == decision.AskerAfm || d.Asker == decision.AskerTicketRequest || rerunsCI(d) {
			continue
		}
		// A planning question is applied by placing its ticket again
		// (applyPlanAnswers), not by resuming a build it never had.
		if _, ok := plan.HeldQuestionTicket(d); ok {
			continue
		}
		// The tracker changes the chosen option carries come first, so the
		// architect reads the tickets as they now are; one that fails
		// reopens the decision, and its tickets stay held.
		a := &applying{d: d, tell: map[string][]string{}, changed: map[string][]string{}}
		if err := s.applyActions(ctx, l, a); err != nil {
			s.reportFailedActions(ctx, d, err)
			s.reopenUnapplied(ctx, d, err)
			continue
		}
		in, err := s.applyInput(ctx, l, d)
		if err != nil {
			return request{}, false, err
		}
		a.in = in
		var out plan.Applied
		return request{key: key, what: fmt.Sprintf("apply decision %d", d.ID),
			decide: func(ctx context.Context) (plan.Ruling, error) {
				got, err := s.d.Architect.DecideApply(ctx, in)
				out = got
				return plan.Ruling{Decision: plan.RulingApplied, Reason: got.Reason, ByConductor: got.ByConductor}, err
			},
			after: func(ctx context.Context, l *loop, r ruled) {
				switch {
				case r.err == nil:
					s.applyDecision(ctx, l, a, out)
				case errors.Is(r.err, runtime.ErrAuth), errors.Is(r.err, runtime.ErrUsageCap):
					// The run stops; its next start puts the answer to the
					// architect again.
				default:
					s.applyUnaccounted(ctx, l, a, r.err)
				}
			}}, true, nil
	}
	return request{}, false, nil
}

// applyInput is what the architect is shown: each affected ticket as the
// tracker has it now, and the frozen contracts of the surfaces they produce
// or consume.
func (s *Scheduler) applyInput(ctx context.Context, l *loop, d store.PersonDecision) (plan.Apply, error) {
	in := plan.Apply{Decision: d}
	g, canGet := s.d.Tracker.(ticketGetter)
	for _, key := range d.Tickets {
		t := planTicket(l, key)
		if canGet {
			got, err := g.Get(ctx, key)
			if err != nil {
				return plan.Apply{}, fmt.Errorf("read %s for decision %d: %w", key, d.ID, err)
			}
			t = plan.Ticket{Key: got.Key, Title: got.Title, Description: got.Description}
		}
		in.Tickets = append(in.Tickets, t)
	}
	var err error
	in.Contracts, err = s.sharedContracts(ctx, d.Tickets)
	return in, err
}

// sharedContracts are the frozen contracts of the surfaces keys produce or
// consume.
func (s *Scheduler) sharedContracts(ctx context.Context, keys []string) ([]store.ContractVersion, error) {
	if s.d.Surfaces == nil {
		return nil, nil
	}
	surfaces, err := s.d.Surfaces.ListSurfaces(ctx, s.cfg.RunID)
	if err != nil {
		return nil, fmt.Errorf("list surfaces: %w", err)
	}
	var out []store.ContractVersion
	for _, sf := range surfaces {
		ref := store.SurfaceRef(sf.Repo, sf.Name)
		ok, err := s.touches(ctx, ref, keys)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		cv, err := s.d.Decisions.FrozenContract(ctx, s.cfg.RunID, ref)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read the %s contract: %w", sf.Name, err)
		}
		out = append(out, cv)
	}
	return out, nil
}

// touches reports whether one of keys produces or consumes the surface.
func (s *Scheduler) touches(ctx context.Context, surface string, keys []string) (bool, error) {
	producers, err := s.d.Surfaces.ProducersOf(ctx, s.cfg.RunID, surface)
	if err != nil {
		return false, fmt.Errorf("producers of %s: %w", surface, err)
	}
	consumers, err := s.d.Surfaces.ConsumersOf(ctx, s.cfg.RunID, surface)
	if err != nil {
		return false, fmt.Errorf("consumers of %s: %w", surface, err)
	}
	return slices.ContainsFunc(slices.Concat(producers, consumers), func(k string) bool { return slices.Contains(keys, k) }), nil
}

// ticketGetter reads one ticket. Every tracker is one; the scheduler's
// Tracker need not be.
type ticketGetter interface {
	Get(ctx context.Context, key string) (tracker.Ticket, error)
}

// applyDecision carries out the architect's account of a person's answer,
// in conductor code: criteria rewritten in the tracker, tickets sent back
// or kept, contracts given their next version by their producer or, once
// it merged, by the waiting consumer under a lease, and the held tickets
// resumed with the decision. Each step is an event on its ticket, and each
// affected ticket gets an Applied: comment. A step that fails is logged and
// the rest still run: the decision is applied once.
func (s *Scheduler) applyDecision(ctx context.Context, l *loop, a *applying, out plan.Applied) {
	// Before anything resumes, so the next review is given the waiver and
	// the builder is told to keep the change.
	s.waiveByDecision(ctx, a)
	for _, rw := range out.Criteria {
		s.rewrite(ctx, l, a, rw)
	}
	for _, nv := range out.Contracts {
		s.nextVersion(ctx, l, a, nv)
	}
	out.Order = withAnswerOrders(out.Order, a.d)
	for _, o := range out.Order {
		s.order(ctx, a, o)
	}
	for _, key := range slices.Sorted(maps.Keys(a.tell)) {
		if !slices.Contains(a.d.Hold, key) {
			s.sendBack(ctx, l, a, key)
		}
	}
	for _, key := range a.d.Hold {
		s.applyHold(ctx, l, a, out, key)
	}
	keys := slices.Clone(a.d.Tickets)
	for _, key := range slices.Sorted(maps.Keys(a.changed)) {
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	for _, key := range keys {
		s.appliedComment(ctx, a, key)
	}
	if err := s.d.Decisions.MarkPersonDecisionApplied(ctx, a.d.ID); err != nil {
		s.log.Warn("mark the decision applied", "decision", a.d.ID, "err", err)
	}
	s.log.Info("decision applied", "decision", a.d.ID, "by", a.d.AnsweredBy, "reason", out.Reason)
}

// applyUnaccounted applies a person's answer the architect could not
// account for, in conductor code alone: no criteria are rewritten, but the
// tickets it holds resume with the answer as their builder's next
// instruction, as afm resume --confirm with it as the note would. Otherwise
// such tickets stayed held after their answers until a person resumed each
// by hand.
func (s *Scheduler) applyUnaccounted(ctx context.Context, l *loop, a *applying, err error) {
	s.log.Warn("the architect could not account for an answer; its held tickets resume with it", "decision", a.d.ID, "err", err)
	for _, key := range a.d.Hold {
		a.changed[key] = append(a.changed[key], "The architect could not account for the answer ("+err.Error()+"), so no criteria were rewritten.")
	}
	s.applyDecision(ctx, l, a, plan.Applied{})
}

// chosen is the decision's answer in words.
func chosen(d store.PersonDecision) string {
	return fmt.Sprintf("decision %d (%s): %s chose option %d, %s", d.ID, strings.TrimRight(d.Question, "?. "),
		d.AnsweredBy, d.Answer, d.Options[d.Answer-1])
}

// rewrite writes a ticket's new criteria in the tracker, keeping the rest
// of its description, and decides whether its work goes back to building.
func (s *Scheduler) rewrite(ctx context.Context, l *loop, a *applying, rw plan.Rewrite) {
	i := slices.IndexFunc(a.in.Tickets, func(t plan.Ticket) bool { return t.Key == rw.Ticket })
	if i < 0 {
		return
	}
	old := a.in.Tickets[i].Description
	desc := tracker.ReplaceCriteria(old, rw.Criteria)
	w, ok := s.d.Tracker.(tracker.DescriptionWriter)
	switch {
	case !ok:
		s.log.Warn("the tracker cannot rewrite criteria; the new ones are in the Applied: comment", "ticket", rw.Ticket)
		a.changed[rw.Ticket] = append(a.changed[rw.Ticket], "Its criteria should now read:\n\n"+rw.Criteria)
	default:
		if err := w.SetDescription(ctx, rw.Ticket, desc); err != nil {
			s.log.Warn("rewrite criteria", "ticket", rw.Ticket, "err", err)
			a.changed[rw.Ticket] = append(a.changed[rw.Ticket], "Rewriting its criteria failed; they should now read:\n\n"+rw.Criteria)
			break
		}
		a.changed[rw.Ticket] = append(a.changed[rw.Ticket], "Its criteria were rewritten to:\n\n"+rw.Criteria)
		s.applyStep(ctx, a, rw.Ticket, StepCriteria, "Its criteria now read: "+oneLine(rw.Criteria))
	}
	if t, ok := l.known[rw.Ticket]; ok {
		t.Description = desc
		l.known[rw.Ticket] = t
	}
	if slices.Contains(a.d.Hold, rw.Ticket) || !s.atWork(l, rw.Ticket) {
		return
	}
	if tracker.AddsNothing(tracker.Criteria(old), rw.Criteria) {
		s.applyStep(ctx, a, rw.Ticket, StepKept, "Its new criteria only drop what it was asked, and its work meets the rest, so it was not sent back.")
		a.changed[rw.Ticket] = append(a.changed[rw.Ticket], "Its new criteria only drop something, so its work was not sent back.")
		return
	}
	a.tell[rw.Ticket] = append(a.tell[rw.Ticket], "Your ticket's Acceptance criteria were rewritten for this decision. They now read:\n\n"+rw.Criteria)
}

// atWork reports whether the ticket is building or its pull request is open
// in this run: work the decision can still change.
func (s *Scheduler) atWork(l *loop, key string) bool {
	_, open := l.waiting[key]
	return open || l.inflight[key]
}

// nextVersion has a changed contract's next version proposed: by each
// producer still at work (or held for the decision), sent back with it, and
// when no producer is, as when they merged, by the held consumers, each
// granted a lease on the surface to extend it.
func (s *Scheduler) nextVersion(ctx context.Context, l *loop, a *applying, nv plan.NextVersion) {
	i := slices.IndexFunc(a.in.Contracts, func(cv store.ContractVersion) bool { return cv.Surface == nv.Surface })
	if i < 0 {
		return
	}
	next := a.in.Contracts[i].Version + 1
	producers, err := s.d.Surfaces.ProducersOf(ctx, s.cfg.RunID, nv.Surface)
	if err != nil {
		s.log.Warn("read the producers of a changed contract", "surface", nv.Surface, "err", err)
		return
	}
	ask := fmt.Sprintf("Propose %s v%d with contract_propose: the whole contract, with this change: %s.", nv.Surface, next, nv.Change)
	var building []string
	for _, p := range producers {
		if slices.Contains(a.d.Hold, p) || s.atWork(l, p) {
			building = append(building, p)
			a.tell[p] = append(a.tell[p], "You produce "+nv.Surface+". "+ask+" Then build to it.")
			s.applyStep(ctx, a, p, StepContract, fmt.Sprintf("It proposes %s v%d: %s.", nv.Surface, next, nv.Change))
			a.changed[p] = append(a.changed[p], fmt.Sprintf("It proposes %s v%d: %s.", nv.Surface, next, nv.Change))
		}
	}
	for _, h := range a.d.Hold {
		if slices.Contains(building, h) {
			continue
		}
		if len(building) > 0 {
			a.tell[h] = append(a.tell[h], fmt.Sprintf("%s proposes %s v%d (%s); read it with contract_get once it is frozen, and build to it.",
				strings.Join(building, ", "), nv.Surface, next, nv.Change))
			continue
		}
		s.grantExtend(ctx, a, h, nv, next, ask)
	}
}

// grantExtend lets a held consumer extend a contract none of whose
// producers is building or has an open pull request, such as one already
// merged, which is not reopened: the architect's ruling grants it a lease
// on the surface.
func (s *Scheduler) grantExtend(ctx context.Context, a *applying, key string, nv plan.NextVersion, next int, ask string) {
	why := fmt.Sprintf("granted by the architect for %s: no producer of %s is building or has an open pull request, so %s extends it to v%d",
		chosen(a.d), nv.Surface, key, next)
	le, err := s.d.Decisions.RequestLease(ctx, store.Lease{RunID: s.cfg.RunID, Surface: nv.Surface, TicketKey: key, Reason: why})
	if err == nil {
		err = s.d.Surfaces.SetLeaseState(ctx, s.cfg.RunID, le.ID, store.LeaseGranted, why)
	}
	if err != nil {
		s.log.Warn("grant the lease to extend a contract", "ticket", key, "surface", nv.Surface, "err", err)
		return
	}
	a.tell[key] = append(a.tell[key], fmt.Sprintf("No producer of it is building or has an open pull request (one merged is not reopened), so you extend it yourself: you hold a lease on %s. %s "+
		"Once it is frozen, build to it.", nv.Surface, ask))
	s.applyStep(ctx, a, key, StepLease, fmt.Sprintf("Lease on %s granted by the architect to extend it to v%d: %s.", nv.Surface, next, nv.Change))
	a.changed[key] = append(a.changed[key], fmt.Sprintf("It holds a lease on %s to extend it to v%d: %s.", nv.Surface, next, nv.Change))
}

// sendBack gives a ticket at work the decision as its next instruction:
// once its pull request is open, and a builder is free, it goes back to
// building with it. One still building finishes its build first; its
// builder may be past reading a message, so it is not sent one.
func (s *Scheduler) sendBack(ctx context.Context, l *loop, a *applying, key string) {
	if !s.atWork(l, key) {
		return
	}
	l.sendBacks[key] = decisionPrompt(a.d, a.tell[key])
	s.applyStep(ctx, a, key, StepSentBack, "Back to building with the decision as its instruction.")
	a.changed[key] = append(a.changed[key], "Its work went back to building with the decision as its instruction.")
}

// checkSendBacks sends each open pull request a decision sent back to its
// builder once a builder is free, as checkPaused does for a new contract
// version. One conflicting with the base waits for its base update.
func (s *Scheduler) checkSendBacks(ctx context.Context, l *loop) {
	if l.stopErr != nil {
		return
	}
	for _, key := range slices.Sorted(maps.Keys(l.sendBacks)) {
		w, open := l.waiting[key]
		if !open {
			// Still building, or its build ended with no pull request.
			if !l.inflight[key] {
				delete(l.sendBacks, key)
			}
			continue
		}
		if len(w.conflicts) > 0 || !s.mayUpdate(ctx, l, key) {
			continue
		}
		prompt := l.sendBacks[key]
		delete(l.sendBacks, key)
		delete(l.waiting, key)
		delete(l.awaiting, key)
		l.inflight[key] = true
		s.log.Info("a person's decision sends an open pull request back to building", "ticket", key, "pr", w.pr)
		rctx := l.stoppableRound(ctx, key)
		go func() { l.results <- s.rework(rctx, w, prompt) }()
	}
}

// rework resumes the builder with the decision, reviews the result and
// pushes it again. Anything that goes wrong stalls the ticket with its
// worktree kept; stopping afm interrupts it.
func (s *Scheduler) rework(ctx context.Context, w waitingPR, prompt string) result {
	if r, ok := s.onPinnedWorker(ctx, w, func() string { return prompt }, w.ci.rounds); ok {
		return r
	}
	j := &job{s: s, t: w.t, sb: w.sb, session: w.session, pr: w.pr}
	pr, _, err := j.redo(ctx, "a person's decision sent back pull request", "applying the decision", prompt, nil)
	if err == nil {
		j.comment(ctx, fmt.Sprintf("A person's decision sent this ticket back to building while pull request %s was open. "+
			"The builder applied it, the review gate passed again, and CI runs on the new commit.", pr.URL))
		return result{key: w.t.Key, t: w.t, sb: j.sb, pr: &pr, session: j.session, ciRounds: w.ci.rounds}
	}
	if ctx.Err() != nil {
		j.interrupt(ctx, err)
	} else {
		j.stall(ctx, err)
	}
	return result{key: w.t.Key, sb: j.sb, err: err}
}

// resumeHeld resumes a ticket held for the decision as afm resume does,
// with the decision and the person's note as its builder's next
// instruction, in its own builder session when it has one. A builder still
// running, such as one that asked the question and carries on meanwhile,
// gets the answer in its inbox too: a resume only reaches the next builder,
// and a builder could read an empty inbox repeatedly and report
// blocked on an answer already given. The resume is still kept,
// so a builder that ends without reading it leaves the answer for the next.
func (s *Scheduler) resumeHeld(ctx context.Context, l *loop, a *applying, key, reason string) {
	note := decisionPrompt(a.d, a.tell[key])
	if reason != "" {
		note += "\nThe architect: " + reason
	}
	err := s.resumeByDecision(ctx, key, store.Resume{TicketKey: key, By: a.d.AnsweredBy, Note: note,
		Reason: fmt.Sprintf(reasonHeldForDecision+"%d: %s", a.d.ID, a.d.Question), Session: s.builderSession(ctx, key, a.d.RunID)})
	if err != nil {
		s.log.Warn("resume a ticket held for a decision", "ticket", key, "err", err)
		return
	}
	if l.inflight[key] && s.deliverAnswer(ctx, a, key, note) {
		return
	}
	s.applyStep(ctx, a, key, StepResumed, "Given to the next builder: it starts with the decision and the note as its first instruction.")
	a.changed[key] = append(a.changed[key], "It was held for the decision and resumes with it as its next instruction.")
}

// deliverAnswer sends the answer to key's running builder's inbox and
// reports whether it did.
func (s *Scheduler) deliverAnswer(ctx context.Context, a *applying, key, note string) bool {
	if s.d.Questions == nil {
		return false
	}
	m, err := s.d.Questions.SendMessage(ctx, store.Message{RunID: s.cfg.RunID, From: conductor, To: hub.BuilderName(key),
		Kind: store.KindInfo, Body: note})
	if err != nil {
		s.log.Warn("send the answer to the running builder", "ticket", key, "err", err)
		return false
	}
	s.recordStep(ctx, appliedBody{Decision: a.d.ID, Ticket: key, By: a.d.AnsweredBy, Step: StepDelivered, Message: m.ID,
		Detail: fmt.Sprintf("Delivered to the running builder's inbox as message %d.", m.ID)})
	a.changed[key] = append(a.changed[key], "Its builder was still running, so the decision and the note went to its inbox.")
	return true
}

// builderSession is the ticket's latest builder session in this run, else
// in the run that filed the decision; "" when it has none.
func (s *Scheduler) builderSession(ctx context.Context, key string, filedIn int64) string {
	for _, run := range []int64{s.cfg.RunID, filedIn} {
		ss, err := s.d.Decisions.TicketSessions(ctx, run, key)
		if err != nil {
			s.log.Warn("read the ticket's sessions", "ticket", key, "err", err)
			continue
		}
		id := ""
		for _, x := range ss {
			if x.Role == RoleBuilder {
				id = cmp.Or(x.ID, id)
			}
		}
		if id != "" {
			return id
		}
	}
	return ""
}

// decisionPrompt is the decision as a builder's next instruction.
func decisionPrompt(d store.PersonDecision, tell []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "A person answered a decision about your ticket. In %s.\n", chosen(d))
	if d.Note != "" {
		fmt.Fprintf(&b, "Their note: %s\n", d.Note)
	}
	for _, t := range tell {
		b.WriteString("\n" + t + "\n")
	}
	b.WriteString("\nApply it test-first, make sure the repo's checks pass, and commit. If you cannot, report blocked and say why. " +
		"Never push, rebase or force push: afm pushes once the review gate passes. End with your afm-report block.")
	return b.String()
}

// appliedComment says on the ticket that the decision was applied, who
// made it, and what changed for the ticket.
func (s *Scheduler) appliedComment(ctx context.Context, a *applying, key string) {
	text := "Applied: " + chosen(a.d) + "."
	if a.d.Note != "" {
		text += "\n\nTheir note: " + a.d.Note
	}
	for _, c := range a.changed[key] {
		text += "\n\n" + c
	}
	if len(a.changed[key]) == 0 {
		text += "\n\nNothing changed for this ticket."
	}
	if err := s.d.Tracker.Comment(ctx, key, text); err != nil {
		s.log.Warn("comment the applied decision", "ticket", key, "err", err)
	}
}

func (s *Scheduler) applyStep(ctx context.Context, a *applying, key, step, detail string) {
	s.recordStep(ctx, appliedBody{Decision: a.d.ID, Ticket: key, By: a.d.AnsweredBy, Step: step, Detail: detail})
}

// recordStep writes one step of applying a decision as an event on its
// ticket.
func (s *Scheduler) recordStep(ctx context.Context, b appliedBody) {
	body, err := json.Marshal(b)
	if err == nil {
		_, err = s.d.Store.AppendEvent(ctx, store.Event{RunID: s.cfg.RunID, Kind: EventDecisionApplied, Subject: b.Ticket, Body: string(body)})
	}
	if err != nil {
		s.log.Warn("record a step of applying a decision", "ticket", b.Ticket, "step", b.Step, "err", err)
	}
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
