package scheduler

import (
	"context"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// StepWaived is the step of applying a decision whose answer waived one of
// the ticket's open review findings.
const StepWaived = "waived"

// WaiverStore reads a ticket's review rounds and keeps a person's waivers.
// *store.Store is one.
type WaiverStore interface {
	ListSubjectEvents(ctx context.Context, runID int64, subject string, kinds ...string) ([]store.Event, error)
	AddReviewWaiver(ctx context.Context, w store.ReviewWaiver) (store.ReviewWaiver, error)
}

// waiverReader is a store that reads a ticket's waivers back.
type waiverReader interface {
	ReviewWaivers(ctx context.Context, key string) ([]store.ReviewWaiver, error)
}

// Waived is what a person's note did to a ticket's open review findings:
// whether it asked to waive one, which it waived, and what was open.
type Waived struct {
	Asked    bool
	Findings []review.Finding
	Open     []review.Finding
}

// Say is what afm tells the person about it, empty when the note neither
// asked to waive nor could have: nothing was open.
func (w Waived) Say() string {
	switch {
	case len(w.Findings) > 0:
		parts := make([]string, len(w.Findings))
		for i, f := range w.Findings {
			parts[i] = fmt.Sprintf("%s (%s)", f.Where(), f.Summary)
		}
		return "Waived by a person, so later reviews do not raise it as must-fix again and the pull request lists it as waived: " +
			strings.Join(parts, "; ") + "."
	case w.Asked && len(w.Open) == 0:
		return "The note asks to waive a review finding, but none is open on this ticket, so nothing was waived."
	case w.Asked:
		return "The note asks to waive a review finding but names none of the open ones, so nothing was waived. " +
			"Name one by its file to waive it: " + wheres(w.Open) + "."
	case len(w.Open) > 0:
		return "The note waives no review finding. To waive one, say waive and name its file: " + wheres(w.Open) + "."
	}
	return ""
}

func wheres(fs []review.Finding) string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.Where()
	}
	return strings.Join(out, ", ")
}

// WaiveNamed keeps a waiver for each open review finding on key that a
// person's text names, as the last QA or review round of run runID
// recorded them, with note as the person's note. One code path for a
// decision's answer and afm resume's note, so they cannot drift.
func WaiveNamed(ctx context.Context, st WaiverStore, runID int64, key, text, note, by, via string) (Waived, error) {
	evs, err := st.ListSubjectEvents(ctx, runID, key, review.EventQAFindings, review.EventReviewFindings)
	if err != nil {
		return Waived{}, fmt.Errorf("read %s's review findings: %w", key, err)
	}
	bodies := make([]string, len(evs))
	for i, e := range evs {
		bodies[i] = e.Body
	}
	w := Waived{Asked: review.AsksToWaive(text), Open: review.LastOpen(bodies)}
	for _, f := range review.NamedIn(text, w.Open) {
		if _, err := st.AddReviewWaiver(ctx, store.ReviewWaiver{RunID: runID, TicketKey: key, File: f.File, Rule: f.Rule,
			Summary: f.Summary, Note: note, By: by, Via: via}); err != nil {
			return w, fmt.Errorf("waive %s on %s: %w", f.Where(), key, err)
		}
		w.Findings = append(w.Findings, f)
	}
	return w, nil
}

// reviewWaivers are key's waivers as the gate takes them; none when the
// store keeps none.
func (s *Scheduler) reviewWaivers(ctx context.Context, key string) []review.Waiver {
	r, ok := s.d.Store.(waiverReader)
	if !ok {
		return nil
	}
	ws, err := r.ReviewWaivers(ctx, key)
	if err != nil {
		s.log.Warn("read the ticket's review waivers", "ticket", key, "err", err)
		return nil
	}
	return GateWaivers(ws)
}

// GateWaivers are stored waivers as the review gate takes them.
func GateWaivers(ws []store.ReviewWaiver) []review.Waiver {
	out := make([]review.Waiver, len(ws))
	for i, w := range ws {
		out[i] = review.Waiver{File: w.File, Rule: w.Rule, Summary: w.Summary, Note: w.Note, By: w.By, Via: w.Via}
	}
	return out
}

// waiveByDecision keeps the waivers a decision's answer names for each of
// its tickets, before the tickets resume, and says so on the ticket and to
// its builder, which must keep the change rather than undo it.
func (s *Scheduler) waiveByDecision(ctx context.Context, a *applying) {
	st, ok := s.d.Store.(WaiverStore)
	if !ok {
		return
	}
	runID := a.d.RunID
	if runID == 0 {
		runID = s.cfg.RunID
	}
	text := a.d.Options[a.d.Answer-1] + "\n" + a.d.Note
	for _, key := range a.d.Tickets {
		w, err := WaiveNamed(ctx, st, runID, key, text, a.d.Note, a.d.AnsweredBy, fmt.Sprintf("decision %d", a.d.ID))
		if err != nil {
			s.log.Warn("waive the review findings a decision names", "ticket", key, "decision", a.d.ID, "err", err)
			continue
		}
		if len(w.Findings) == 0 && !w.Asked {
			continue
		}
		say := w.Say()
		a.changed[key] = append(a.changed[key], say)
		if len(w.Findings) == 0 {
			continue
		}
		s.applyStep(ctx, a, key, StepWaived, say)
		a.tell[key] = append(a.tell[key], "A person waived these review findings: keep the change each asked you to undo. "+
			"The review gate no longer raises them as must-fix.\n\n* "+strings.Join(findingLines(w.Findings), "\n* "))
	}
}

func findingLines(fs []review.Finding) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.Where() + ": " + f.Summary
	}
	return out
}
