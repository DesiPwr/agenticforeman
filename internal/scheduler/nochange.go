package scheduler

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// holdUncommitted turns a *ship.NoChange from Publish into an error that
// stalls the ticket, its worktree kept, when the worktree holds work nobody
// committed: the branch changes no file, but the builder did, and finishing
// the ticket would destroy it. Any other err is returned as it is.
func (j *job) holdUncommitted(ctx context.Context, err error) error {
	var none *ship.NoChange
	if !errors.As(err, &none) {
		return err
	}
	left, readErr := j.uncommitted(ctx)
	if readErr != nil {
		return fmt.Errorf("branch %s changes no file, but its worktree could not be read for uncommitted work: %w", none.Branch, readErr)
	}
	if len(left) == 0 {
		return err
	}
	return fmt.Errorf("branch %s changes no file, but the worktree holds uncommitted work, so the ticket is not finished: "+
		"commit it or remove it: %s", none.Branch, strings.Join(left, ", "))
}

// uncommitted are the paths the job's worktree holds uncommitted, sorted,
// leaving out what afm's own checks wrote and nobody has written since.
func (j *job) uncommitted(ctx context.Context) ([]string, error) {
	tree, err := checkoutput.ReadTree(ctx, j.sb.Dir)
	if err != nil {
		return nil, err
	}
	if st, ok := j.s.d.Store.(checkoutput.Lister); ok && len(tree.Files) > 0 {
		written, err := checkoutput.Written(ctx, st, j.s.cfg.RunID, j.t.Key)
		if err != nil {
			return nil, err
		}
		output, err := checkoutput.Present(ctx, j.sb.Dir, written)
		if err != nil {
			return nil, fmt.Errorf("read the worktree for check output: %w", err)
		}
		for _, f := range output {
			delete(tree.Files, f.Path)
		}
	}
	return slices.Sorted(maps.Keys(tree.Files)), nil
}

// noChangeQuestion ends the first line of afm's item on a build that changed
// no file; the ticket's key starts it.
const noChangeQuestion = "'s build changed no file, so afm delivered nothing. Build it again?"

// The options of that item, the first recommended.
const (
	noChangeOptionBuild = "Build it again, with my note as its instruction"
	noChangeOptionHold  = "Keep it held: I will see to the ticket"
)

// holdUnchanged holds a ticket whose branch changed no file: no change was
// delivered, so it is neither moved on nor said anything on. One item in the
// operator's inbox carries the builder's report.
func (s *Scheduler) holdUnchanged(ctx context.Context, l *loop, r result) {
	ctx = context.WithoutCancel(ctx)
	l.left[r.key] = true
	s.endLeases(ctx, r.key)
	st := &stalled{t: r.t, sb: r.sb, attempt: max(r.attempt, 1), session: r.session, kept: r.kept,
		cause: asHold(HoldPerson, r.noChange)}
	why, waits := r.noChange.Error(), r.noChange.Error()
	if s.d.Decisions != nil {
		d, err := decision.File(ctx, s.d.Decisions, store.PersonDecision{RunID: s.cfg.RunID, Asker: decision.AskerAfm,
			Kind: store.PersonDecisionOperator, Question: r.key + noChangeQuestion + "\n\n" + r.noChange.Report(),
			Tickets: []string{r.key}, Hold: []string{r.key},
			Options: []string{noChangeOptionBuild, noChangeOptionHold}, Recommended: 1,
			Reason: "Nothing changed, so whatever the ticket asks for is still to be shown: a note can say what the builder missed"})
		if err != nil {
			s.log.Warn("ask what to do about a build that changed no file; it is held", "ticket", r.key, "err", err)
		} else {
			why = fmt.Sprintf("%s; decision %d asks whether to build it again", why, d.ID)
			waits = decision.Waits(d)
		}
	}
	b := st.body()
	b.Decision = why
	s.stallEvent(ctx, r.key, EventStallHeld, b)
	s.save(ctx, store.Ticket{Key: r.key, State: StateHeld, Waits: waits, Branch: r.sb.Branch, Attempts: st.attempt})
	s.log.Warn("held: no code changed, so no pull request", "ticket", r.key, "kept", r.kept)
}

// noChangeDecision reports whether d is afm's item on a build that changed
// no file.
func noChangeDecision(d store.PersonDecision) bool {
	first, _, _ := strings.Cut(d.Question, "\n")
	return d.Asker == decision.AskerAfm && strings.HasSuffix(first, noChangeQuestion) && len(d.Tickets) == 1
}

// applyNoChange carries out an answered item on a build that changed no
// file. A resume that fails is tried again next poll.
func (s *Scheduler) applyNoChange(ctx context.Context, d store.PersonDecision) {
	a := &applying{d: d, tell: map[string][]string{}, changed: map[string][]string{}}
	for _, key := range d.Hold {
		if d.Options[d.Answer-1] != noChangeOptionBuild {
			s.applyStep(ctx, a, key, StepKept, "It stays held until a person resumes it, its build having changed no file.")
			continue
		}
		err := s.resumeByDecision(ctx, key, store.Resume{TicketKey: key, By: d.AnsweredBy,
			Note:    decisionPrompt(d, []string{"Your last build changed no file, so nothing was delivered."}),
			Reason:  fmt.Sprintf(reasonHeldForDecision+"%d: %s%s", d.ID, key, noChangeQuestion),
			Session: s.builderSession(ctx, key, d.RunID)})
		if err != nil {
			s.log.Warn("resume a ticket whose build changed no file; the next poll tries again", "ticket", key, "decision", d.ID, "err", err)
			return
		}
		s.applyStep(ctx, a, key, StepResumed, "Builds again, with the note as its instruction.")
	}
	s.markApplied(ctx, d)
}
