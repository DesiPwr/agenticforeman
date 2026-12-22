package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// reviewIntake runs review on an intake not reviewed yet and keeps its
// questions for people as decisions with no run, in the inbox beside the
// runs' own, then files them in the pack's tracker when it takes them. One
// review found already asked in a tracker ticket is linked to that ticket
// instead, and never filed: its answer is read there. A
// tracker that fails is logged: the questions stand in afm, and the sweep
// files them later.
func (b *backend) reviewIntake(ctx context.Context, rt intake.Runner, p pack.Pack, d store.IntakeDoc, j intake.Job) (intake.Questions, error) {
	q, err := intake.Review(ctx, rt, j)
	if errors.Is(err, intake.ErrMalformed) {
		return intake.Questions{}, fmt.Errorf("%w: intake %d: %w", api.ErrInvalid, d.ID, err)
	}
	if err != nil {
		return intake.Questions{}, fmt.Errorf("intake %d: %w", d.ID, err)
	}
	asks := make([]store.PersonDecision, len(q.Questions))
	for i, x := range q.Questions {
		asks[i] = store.PersonDecision{Asker: decision.AskerIntake, Question: x.Question, Tickets: []string{d.Epic},
			Owner: x.Owner, Clauses: x.Clauses, Options: x.Options, Recommended: x.Recommended, TrackerKey: x.TrackerKey,
			Reason: cmp.Or(x.Reason, fmt.Sprintf("the intake review recommends it; %s decides", x.Owner))}
	}
	filed, err := b.st.RecordIntakeReview(ctx, d.ID, asks)
	if err != nil {
		return intake.Questions{}, apiErr(err)
	}
	if err := b.fileQuestions(ctx, p, filed); err != nil {
		b.cfg.Log.Warn("file intake questions in the tracker; the sweep tries again", "intake", d.ID, "err", err)
	}
	return q, nil
}

// fileQuestions files intake questions with no question ticket in the
// pack's tracker, each blocking its epic, when the pack sends questions
// there. A new version's wait in afm until a person has decided on it.
func (b *backend) fileQuestions(ctx context.Context, p pack.Pack, qs []store.PersonDecision) error {
	if p.Intake.Questions != pack.QuestionsTracker {
		return nil
	}
	// One with no one-line question stays in afm, never filed with its
	// question cut short; a person can ask it with one.
	qs = slices.DeleteFunc(slices.Clone(qs), func(d store.PersonDecision) bool {
		_, err := d.OneLine()
		return d.TrackerKey != "" || err != nil
	})
	qs, err := b.decidedOnly(ctx, qs)
	if err != nil {
		return err
	}
	if len(qs) == 0 {
		return nil
	}
	f, err := b.questionFiler(p)
	if err != nil {
		return fmt.Errorf("open the tracker: %w", err)
	}
	q := tracker.Query{Team: p.Tracker.Team, Project: p.Tracker.Project}
	_, err = decision.FileQuestions(ctx, b.st, f, q, qs, decision.Filing{Now: b.now(), Because: decision.BecauseIntake})
	return err //nolint:wrapcheck // decision errors name the decision
}

// decidedOnly leaves out the questions of a new version nobody has decided
// on: nothing is created in the tracker before that.
func (b *backend) decidedOnly(ctx context.Context, qs []store.PersonDecision) ([]store.PersonDecision, error) {
	var out []store.PersonDecision
	for _, q := range qs {
		waiting, err := b.awaitingDecision(ctx, q.IntakeID)
		if err != nil {
			return nil, err
		}
		if !waiting {
			out = append(out, q)
		}
	}
	return out, nil
}

// awaitingDecision says whether intake id is a new version a person has yet
// to decide on: a change it proposed is open, or it proposed none and its
// report has not been answered.
func (b *backend) awaitingDecision(ctx context.Context, id int64) (bool, error) {
	d, err := b.st.GetIntake(ctx, id)
	if err != nil || d.DeltaFrom == "" {
		return false, err //nolint:wrapcheck // the store says what it was doing
	}
	ps, err := b.st.IntakeProposals(ctx, id)
	if err != nil {
		return false, err //nolint:wrapcheck // the store says what it was doing
	}
	if len(ps) > 0 {
		open := func(p store.IntakeProposal) bool { return p.State == store.ProposalProposed }
		return slices.ContainsFunc(ps, open), nil
	}
	_, decided, err := b.versionRecord(ctx, id)
	return !decided, err
}

// questionFiler opens p's tracker to file question tickets.
func (b *backend) questionFiler(p pack.Pack) (decision.Filer, error) {
	if b.cfg.Questions != nil {
		return b.cfg.Questions(p)
	}
	return openServerTracker(p, os.Getenv, b.cfg.Linear, b.st)
}

// fileIntakeQuestions files, in the server's pack's tracker, the open
// intake questions an earlier try could not, so a tracker that was down
// still gets every question.
func (b *backend) fileIntakeQuestions(ctx context.Context) error {
	if b.cfg.Pack.Intake.Questions != pack.QuestionsTracker {
		return nil
	}
	open, err := b.st.OpenPersonDecisions(ctx)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	open = slices.DeleteFunc(open, func(d store.PersonDecision) bool { return d.IntakeID == 0 })
	return b.fileQuestions(ctx, b.cfg.Pack, open)
}

// IntakeStatus says where an intake stands: not reviewed, waiting on open
// questions, or ready to draft; and lists review's questions with their
// owners.
func (b *backend) IntakeStatus(ctx context.Context, id int64) (api.IntakeStatus, error) {
	d, err := b.st.GetIntake(ctx, id)
	if err != nil {
		return api.IntakeStatus{}, apiErr(err)
	}
	qs, err := b.st.IntakePersonDecisions(ctx, id)
	if err != nil {
		return api.IntakeStatus{}, apiErr(err)
	}
	st := api.IntakeStatus{ID: d.ID, Name: d.Name, Version: d.Version, Epic: d.Epic, Open: openCount(qs),
		Questions: withCanAsk(toPersonDecisions(qs), b.canAsk()), Repo: d.Repo}
	if d.Repo == "" {
		if st.Repos, err = b.repoChoices(ctx); err != nil {
			return api.IntakeStatus{}, err
		}
	}
	if st.Stage, st.StartedAt, st.Error, err = b.workStage(ctx, d); err != nil {
		return api.IntakeStatus{}, err
	}
	old, err := b.superseded(ctx, d, st.Stage)
	switch {
	case err != nil:
		return api.IntakeStatus{}, err
	case old:
		st.Stage, st.StartedAt, st.Error = api.IntakeSuperseded, nil, ""
	case st.Stage != "":
	case d.ReviewedAt.IsZero():
		st.Stage = api.IntakeIndexed
	case st.Open > 0:
		st.Stage = api.IntakeWaiting
	default:
		if st.Stage, st.Uncarried, err = b.draftedStage(ctx, id); err != nil {
			return api.IntakeStatus{}, err
		}
	}
	return st, nil
}

// superseded says whether d is a version taken in whole that was never
// drafted while a newer version of its document was taken in, given the
// stage its work is at. Such a version is history: it never counts toward
// its epic's stage and nothing drafts it. Work running on it still shows.
func (b *backend) superseded(ctx context.Context, d store.IntakeDoc, work string) (bool, error) {
	if d.DeltaFrom != "" || work == api.IntakeReviewing || work == api.IntakeDrafting {
		return false, nil
	}
	latest, err := b.st.LatestIntake(ctx, d.Name)
	if err != nil {
		return false, apiErr(err)
	}
	if latest.ID == d.ID {
		return false, nil
	}
	ds, err := b.st.IntakeDrafts(ctx, d.ID)
	if err != nil {
		return false, apiErr(err)
	}
	return len(ds) == 0, nil
}

// repoChoices are the repos the server's pack has stack recipes for, each
// with the folder a kept project builds it from, when one does: a recipe
// names a GitHub repo, and only a project ties that to a folder here.
func (b *backend) repoChoices(ctx context.Context) ([]api.RepoChoice, error) {
	if len(b.cfg.Pack.Stacks) == 0 {
		return nil, nil
	}
	ps, err := b.Projects(ctx)
	if err != nil {
		return nil, err
	}
	dirs := map[string]string{}
	for _, p := range ps {
		gh := strings.ToLower(p.Options.GitHubRepo)
		if gh != "" && p.Options.Repo != "" && dirs[gh] == "" {
			dirs[gh] = p.Options.Repo
		}
	}
	out := make([]api.RepoChoice, len(b.cfg.Pack.Stacks))
	for i, r := range b.cfg.Pack.Stacks {
		out[i] = api.RepoChoice{Recipe: r.Name, GitHub: r.Repo, Dir: dirs[strings.ToLower(r.Repo)]}
	}
	return out, nil
}

// draftedStage is where a reviewed intake with every question answered
// stands: ready to draft, drafted, or held back by its uncarried clauses,
// which it lists. Intake moves on from drafting only when none is left.
func (b *backend) draftedStage(ctx context.Context, id int64) (string, []string, error) {
	ds, err := b.st.IntakeDrafts(ctx, id)
	if err != nil {
		return "", nil, apiErr(err)
	}
	if len(ds) == 0 {
		return api.IntakeReady, nil, nil
	}
	l, err := b.IntakeLedger(ctx, id)
	if err != nil {
		return "", nil, err
	}
	if len(l.Uncarried) > 0 {
		return api.IntakeUncarried, l.Uncarried, nil
	}
	return api.IntakeDrafted, nil, nil
}

// intakeApplies says, on an intake question's answer, whether drafting may
// start now.
func (b *backend) intakeApplies(ctx context.Context, id int64) (string, error) {
	qs, err := b.st.IntakePersonDecisions(ctx, id)
	if err != nil {
		return "", err //nolint:wrapcheck // store errors say what failed
	}
	if n := openCount(qs); n > 0 {
		return fmt.Sprintf("Intake %d still waits for %d more answers before drafting.", id, n), nil
	}
	d, err := b.st.GetIntake(ctx, id)
	if err != nil {
		return "", err //nolint:wrapcheck // store errors say what failed
	}
	if d.Repo != "" {
		return fmt.Sprintf("Every question of intake %d is answered; draft it with afm intake draft %d (in %s).", id, id, d.Repo), nil
	}
	return fmt.Sprintf("Every question of intake %d is answered; draft it with afm intake draft %d --repo <dir>.", id, id), nil
}

func openCount(qs []store.PersonDecision) int {
	n := 0
	for _, q := range qs {
		if q.State == store.PersonDecisionOpen {
			n++
		}
	}
	return n
}

func toPersonDecisions(ds []store.PersonDecision) []api.PersonDecision {
	out := make([]api.PersonDecision, len(ds))
	for i, d := range ds {
		out[i] = toPersonDecision(d)
	}
	return out
}

// clauseAnswers are the answered questions' answers by the clauses they
// are about, in the order review asked them.
func clauseAnswers(qs []store.PersonDecision) map[string][]string {
	by := map[string][]string{}
	for _, q := range qs {
		if q.State != store.PersonDecisionAnswered {
			continue
		}
		for _, c := range q.Clauses {
			by[c] = append(by[c], answerText(q))
		}
	}
	return by
}

// answerText is an answer as drafting reads it beside the clause: the
// question, who answered, the option chosen and any note.
func answerText(q store.PersonDecision) string {
	s := fmt.Sprintf("%s Answered by %s (decision %d): %s.", q.Question, q.AnsweredBy, q.ID, q.Options[q.Answer-1])
	if q.Note != "" {
		s += " Note: " + q.Note
	}
	return s
}
