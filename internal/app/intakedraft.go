package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/drafts"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Intake's turns read a whole document and repo, so they get the
// architect's time cap and usage threshold.
const (
	intakeTimeCap  = 20 * time.Minute
	intakeUsageMax = 0.8
)

// IntakeDraft starts reviewing a kept document, or drafting it once every
// question review left for people is answered, and returns once the work
// has started, naming the stage. The work runs on in the background until
// it ends or the server stops, so a caller hanging up does not stop it;
// the intake's status and events say how it goes. A reviewed document
// with a question open starts nothing and returns Waiting.
func (b *backend) IntakeDraft(ctx context.Context, id int64, r api.IntakeDraftRequest) (api.IntakeDraft, error) {
	jobCtx, job, out, err := b.beginIntake(ctx, id, r)
	if err != nil || out.Waiting {
		return out, err
	}
	go func() {
		if _, err := b.workIntake(jobCtx, job); err != nil {
			b.cfg.Log.Error("intake work failed", "intake", id, "err", err)
		}
	}()
	return out, nil
}

// intakeJob is a checked request to review and draft one intake.
type intakeJob struct {
	doc     store.IntakeDoc
	clauses []store.IntakeClause
	pack    pack.Pack
	packDir string
	rt      intake.Runner
	job     intake.Job
}

// beginIntake checks a request and, unless the intake waits on open
// questions, registers its work as this server's and records its first
// stage. The context it returns outlives the caller's, ending when the
// server closes or workIntake ends. An intake already at work wraps
// ErrConflict.
func (b *backend) beginIntake(ctx context.Context, id int64, r api.IntakeDraftRequest) (context.Context, intakeJob, api.IntakeDraft, error) {
	job, err := b.prepareIntake(ctx, id, r)
	if err != nil {
		return nil, intakeJob{}, api.IntakeDraft{}, err
	}
	out := api.IntakeDraft{ID: id, Dir: job.job.Dir}
	stage := api.IntakeReviewing
	if !job.doc.ReviewedAt.IsZero() {
		if out, err = b.openQuestions(ctx, job, out); err != nil || out.Waiting {
			return nil, intakeJob{}, out, err
		}
		stage = api.IntakeDrafting
	}
	jobCtx, err := b.startIntake(ctx, id, stage)
	if err != nil {
		return nil, intakeJob{}, api.IntakeDraft{}, err
	}
	job.job.OnEvent = b.intakeRecorder(jobCtx, id)
	out.Started = stage
	return jobCtx, job, out, nil
}

// prepareIntake reads the intake, its clauses and the pack, and readies
// the job its stages run, in an intake directory beside the store.
func (b *backend) prepareIntake(ctx context.Context, id int64, r api.IntakeDraftRequest) (intakeJob, error) {
	d, err := b.st.GetIntake(ctx, id)
	if err != nil {
		return intakeJob{}, apiErr(err)
	}
	cs, err := b.st.IntakeClauses(ctx, id)
	if err != nil {
		return intakeJob{}, apiErr(err)
	}
	p, err := b.packOf(ctx, r.Pack)
	if err != nil {
		return intakeJob{}, err
	}
	rt, err := b.intakeRuntime(p)
	if err != nil {
		return intakeJob{}, err
	}
	repo, err := b.intakeRepo(ctx, d, r.Repo)
	if err != nil {
		return intakeJob{}, err
	}
	d.Repo = repo
	dir := filepath.Join(filepath.Dir(b.cfg.StorePath), "intake", strconv.FormatInt(id, 10))
	j := intake.Job{Dir: dir, Repo: repo, Name: d.Name, Version: d.Version, Epic: d.Epic, Text: d.Text,
		Clauses: indexedClauses(cs, nil), Skills: intake.Skills{Review: p.Intake.Review, Draft: p.Intake.Draft}}
	return intakeJob{doc: d, clauses: cs, pack: p, packDir: r.Pack, rt: rt, job: j}, nil
}

// intakeRepo is the repo an intake's stages run in: the one given, which
// is recorded for the intake in place of any before, or else the one it
// recorded. An intake with neither is refused.
func (b *backend) intakeRepo(ctx context.Context, d store.IntakeDoc, given string) (string, error) {
	if strings.TrimSpace(given) == "" {
		if d.Repo == "" {
			return "", fmt.Errorf("%w: intake %d has no repo recorded; give the folder its tickets are for with --repo", api.ErrInvalid, d.ID)
		}
		return d.Repo, nil
	}
	repo, err := filepath.Abs(given)
	if err != nil {
		return "", fmt.Errorf("find the repo: %w", err)
	}
	if repo != d.Repo {
		if err := b.st.SetIntakeRepo(ctx, d.ID, repo); err != nil {
			return "", apiErr(err)
		}
	}
	return repo, nil
}

// workIntake runs an intake's work begun by beginIntake to its end,
// records how it ended, finished or failed with its error, which a later
// start clears, and releases it. The end is recorded even when the server
// is stopping.
func (b *backend) workIntake(ctx context.Context, job intakeJob) (api.IntakeDraft, error) {
	out, err := b.runIntake(ctx, job)
	end := context.WithoutCancel(ctx)
	if err != nil {
		if serr := b.finishIntake(end, job.doc.ID, api.IntakeFailed, err.Error()); serr != nil {
			b.cfg.Log.Error("record intake failure", "intake", job.doc.ID, "err", serr)
		}
		return api.IntakeDraft{}, err
	}
	return out, b.finishIntake(end, job.doc.ID, "", "")
}

// runIntake reviews a kept document once, then drafts it once every
// question review left for people is answered, each stage on afm's
// built-in prompt or the pack's skill. While a question is open it returns
// Waiting and drafts nothing; drafting reads each clause with the answers
// recorded against it. The drafts and drafting's marks are kept, replacing
// any earlier drafts, and the clauses left uncarried are listed.
func (b *backend) runIntake(ctx context.Context, job intakeJob) (api.IntakeDraft, error) {
	id, j := job.doc.ID, job.job
	out := api.IntakeDraft{ID: id, Dir: j.Dir}
	var err error
	reviewing := job.doc.ReviewedAt.IsZero()
	if reviewing {
		if out.Questions, err = b.reviewIntake(ctx, job.rt, job.pack, job.doc, j); err != nil {
			return api.IntakeDraft{}, err
		}
	}
	if out, err = b.openQuestions(ctx, job, out); err != nil || out.Waiting {
		return out, err
	}
	if reviewing {
		if err := b.setIntakeStage(ctx, id, api.IntakeDrafting, ""); err != nil {
			return api.IntakeDraft{}, err
		}
	}
	qs, err := b.st.IntakePersonDecisions(ctx, id)
	if err != nil {
		return api.IntakeDraft{}, apiErr(err)
	}
	j.Clauses = indexedClauses(job.clauses, qs)
	out.Drafts, out.Ledger, err = intake.DraftTickets(ctx, job.rt, j)
	if errors.Is(err, intake.ErrMalformed) {
		return api.IntakeDraft{}, fmt.Errorf("%w: intake %d: %w", api.ErrInvalid, id, err)
	}
	if err != nil {
		return api.IntakeDraft{}, fmt.Errorf("intake %d: %w", id, err)
	}
	return b.keepDrafts(ctx, out, job.pack, job.packDir)
}

// openQuestions adds review's questions as decisions to out, and sets
// Waiting while one is open. Questions it has not got from review this
// time are read back from review's file, which is only shown: the
// questions themselves are kept in afm.
func (b *backend) openQuestions(ctx context.Context, job intakeJob, out api.IntakeDraft) (api.IntakeDraft, error) {
	if out.Questions.Questions == nil && out.Questions.Answered == nil {
		q, err := intake.ReadQuestions(job.job.Dir, job.job.Clauses)
		if err == nil {
			out.Questions = q
		}
	}
	qs, err := b.st.IntakePersonDecisions(ctx, job.doc.ID)
	if err != nil {
		return api.IntakeDraft{}, apiErr(err)
	}
	out.Decisions = toPersonDecisions(qs)
	out.Waiting = openCount(qs) > 0
	return out, nil
}

// keepDrafts keeps what drafting wrote in the state the pack's approval
// setting starts drafts in. Under auto approval they are created at once,
// with the pack in dir.
func (b *backend) keepDrafts(ctx context.Context, out api.IntakeDraft, p pack.Pack, dir string) (api.IntakeDraft, error) {
	approval, err := drafts.ParseApproval(p.Approval.Drafts)
	if err != nil {
		return api.IntakeDraft{}, err //nolint:wrapcheck // it names the setting
	}
	if out.Uncarried, err = b.saveDrafts(ctx, out.ID, out.Drafts, out.Ledger, approval); err != nil {
		return api.IntakeDraft{}, fmt.Errorf("intake %d: %w", out.ID, err)
	}
	if approval != drafts.ApprovalAuto {
		return out, nil
	}
	res, err := b.CreateIntakeTickets(ctx, out.ID, api.CreateOptions{By: "afm", Pack: dir})
	out.Creation = &res
	return out, err
}

// indexedClauses are the clauses as the stages read them, each with the
// answers recorded against it.
func indexedClauses(cs []store.IntakeClause, qs []store.PersonDecision) []intake.IndexedClause {
	answers := clauseAnswers(qs)
	out := make([]intake.IndexedClause, len(cs))
	for i, c := range cs {
		out[i] = intake.IndexedClause{ID: c.ID, Requirement: c.Requirement, Sentence: c.Sentence, Label: c.Label, Text: c.Text,
			Answers: answers[c.ID]}
	}
	return out
}

// intakeRuntime is the configured runtime, or the operator's Claude Code
// CLI with the pack's rules and plugins, so a pack's skill is found.
func (b *backend) intakeRuntime(p pack.Pack) (intake.Runner, error) {
	if b.cfg.IntakeRuntime != nil {
		return b.cfg.IntakeRuntime(p)
	}
	return claudecli.New(runnerConfig("", intakeTimeCap, intakeUsageMax, p)) //nolint:wrapcheck // configuration errors read on their own
}
