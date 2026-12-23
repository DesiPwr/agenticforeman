package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/docrepo"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/reference"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// EventEpicApplied is an intake event saying what afm applied on its own
// for an epic set to apply changes without asking. Its body is one line.
const EventEpicApplied = "epic_applied"

// qaPassed is a tracker status for work a tester passed, such as "QA Passed".
var qaPassed = regexp.MustCompile(`(?i)\bqa\b.*\bpass`)

// StartEpic follows an epic's requirements document and reads it at once,
// which takes its version in and starts review and drafting. The document's
// name comes from its path and its version from its text; the repo review
// reads is the first one the pack's recipes have a folder for, else the
// document's own working copy. An epic whose tickets exist already takes
// the document in as their baseline instead, and picks the tickets up.
func (b *backend) StartEpic(ctx context.Context, r api.EpicRequest) (api.Epic, error) {
	epic, path := strings.TrimSpace(r.Epic), filepath.Clean(r.Path)
	if _, err := b.st.FollowByEpic(ctx, epic); err == nil {
		return api.Epic{}, fmt.Errorf("%w: epic %s is started already", api.ErrConflict, epic)
	} else if !errors.Is(err, store.ErrNotFound) {
		return api.Epic{}, err //nolint:wrapcheck // the store says what it was doing
	}
	repo, err := b.epicRepo(ctx, path)
	if err != nil {
		return api.Epic{}, err
	}
	if _, err := b.Follow(ctx, api.FollowRequest{Path: path, Epic: epic, Repo: repo, By: r.By, Existing: r.Existing}); err != nil {
		return api.Epic{}, err
	}
	return b.Epic(ctx, epic)
}

// epicRepo is the folder an epic's review and drafting run in.
func (b *backend) epicRepo(ctx context.Context, path string) (string, error) {
	choices, err := b.repoChoices(ctx)
	if err != nil {
		return "", err
	}
	for _, c := range choices {
		if c.Dir != "" {
			return c.Dir, nil
		}
	}
	root, err := docrepo.Root(ctx, path)
	if err != nil {
		return "", fmt.Errorf("%w: %w", api.ErrInvalid, err)
	}
	return root, nil
}

// Epics lists every epic, first started first.
func (b *backend) Epics(ctx context.Context) ([]api.EpicRow, error) {
	fs, err := b.st.ListFollows(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	out := make([]api.EpicRow, 0, len(fs))
	// One deadline for the list: each epic's read starts as its row is
	// built, so later rows' reads run while earlier ones are waited on.
	deadline := time.Now().Add(b.statuses.wait)
	for _, f := range fs {
		e, err := b.epicView(ctx, f, false, deadline)
		if err != nil {
			return nil, err
		}
		out = append(out, e.EpicRow)
	}
	return out, nil
}

// Epic is one epic's page, its tickets' statuses as last read while that
// read is under two minutes old.
func (b *backend) Epic(ctx context.Context, epic string) (api.Epic, error) {
	return b.epicPage(ctx, epic, false)
}

// RefreshEpic is one epic's page with its tickets' statuses read afresh.
func (b *backend) RefreshEpic(ctx context.Context, epic string) (api.Epic, error) {
	return b.epicPage(ctx, epic, true)
}

func (b *backend) epicPage(ctx context.Context, epic string, fresh bool) (api.Epic, error) {
	f, err := b.st.FollowByEpic(ctx, epic)
	if err != nil {
		return api.Epic{}, apiErr(err)
	}
	e, err := b.epicView(ctx, f, fresh, time.Now().Add(b.statuses.wait))
	if err != nil {
		return api.Epic{}, err
	}
	runs, err := b.st.EpicRuns(ctx, epic)
	if err != nil {
		return api.Epic{}, err //nolint:wrapcheck // the store says what it was doing
	}
	if e.NeedsMe, err = b.needsMe(ctx, e, runs); err != nil {
		return api.Epic{}, err
	}
	e.GitHubLimit = b.cfg.GitHub.Meter().LowNotice(time.Local)
	e.Activity, err = b.epicActivity(ctx, e.Stage, "", e, e.NeedsMe, f, runs)
	return e, err
}

// SetEpicSettings sets whether an epic's changes apply without asking.
func (b *backend) SetEpicSettings(ctx context.Context, epic string, s api.EpicSettings) (api.Epic, error) {
	f, err := b.st.FollowByEpic(ctx, epic)
	if err != nil {
		return api.Epic{}, apiErr(err)
	}
	if err := b.st.SetFollowAutoApply(ctx, f.ID, s.AutoApply); err != nil {
		return api.Epic{}, apiErr(err)
	}
	b.cfg.Log.Info("epic setting changed", "epic", epic, "auto_apply", s.AutoApply, "by", s.By)
	return b.Epic(ctx, epic)
}

// RestartEpic follows a stopped epic's document again and reads it at
// once, so a version published while it was stopped is taken in now.
func (b *backend) RestartEpic(ctx context.Context, epic, by string) (api.Epic, error) {
	f, err := b.st.FollowByEpic(ctx, epic)
	if err != nil {
		return api.Epic{}, apiErr(err)
	}
	if err := b.st.RestartFollow(ctx, f.ID); err != nil {
		return api.Epic{}, apiErr(err)
	}
	b.cfg.Log.Info("epic followed again", "epic", epic, "by", by)
	b.followMu.Lock()
	b.checkFollow(ctx, f)
	b.followMu.Unlock()
	return b.Epic(ctx, epic)
}

// ApproveEpic approves every change and draft of an epic waiting for a
// person, version by version, and creates the tickets. A change or version
// that fails is reported and the rest go on.
func (b *backend) ApproveEpic(ctx context.Context, epic, by string) (api.EpicApproval, error) {
	f, err := b.st.FollowByEpic(ctx, epic)
	if err != nil {
		return api.EpicApproval{}, apiErr(err)
	}
	docs, err := b.epicDocs(ctx, f)
	if err != nil {
		return api.EpicApproval{}, err
	}
	out := api.EpicApproval{Epic: epic}
	for _, d := range docs {
		a, err := b.approveDoc(ctx, d, by)
		if err != nil {
			return api.EpicApproval{}, err
		}
		out.Approved += a.approved
		out.Created = append(out.Created, a.created...)
		out.Problems = append(append(out.Problems, a.problems...), a.notes...)
		out.Skipped = append(out.Skipped, a.skipped...)
	}
	return out, nil
}

// docApproval is what approving one version's changes and drafts did, with
// a line for each thing done.
type docApproval struct {
	approved int
	created  []string
	problems []string
	skipped  []string
	lines    []string
	// notes are what was done but a person should still see, such as a
	// ticket left unassigned.
	notes []string
}

// approveDoc approves one version's waiting changes, which may add drafts
// (a follow-up, a ticket for a new clause), then its waiting drafts, and
// creates them. What waited counts as approved (drafts waiting for a
// person or for creation, and changes), not the drafts its changes add.
func (b *backend) approveDoc(ctx context.Context, d store.IntakeDoc, by string) (docApproval, error) {
	waiting, err := b.st.IntakeDrafts(ctx, d.ID)
	if err != nil {
		return docApproval{}, apiErr(err)
	}
	out, err := b.applyChanges(ctx, d, by)
	if err != nil {
		return docApproval{}, err
	}
	for _, r := range waiting {
		if pendingDraft(r) {
			out.approved++
		}
	}
	rows, err := b.st.IntakeDrafts(ctx, d.ID)
	if err != nil {
		return docApproval{}, apiErr(err)
	}
	before, pending := map[string]bool{}, 0
	for _, r := range rows {
		switch {
		case r.Ticket != "":
			before[r.Ticket] = true
		case r.State == store.DraftWaiting, r.State == api.DraftApproved:
			pending++
		}
	}
	if err := b.markDecided(ctx, d, by, fmt.Sprintf("approved %s v%s", d.Name, d.Version)); err != nil {
		return docApproval{}, err
	}
	if pending == 0 {
		return out, nil
	}
	res, err := b.ApproveIntake(ctx, d.ID, api.CreateOptions{By: by})
	out.notes = append(out.notes, res.Unassigned...)
	for _, k := range res.Created {
		if !before[k] {
			out.created = append(out.created, k)
			out.lines = append(out.lines, fmt.Sprintf("Created %s for %s v%s.", k, d.Name, d.Version))
		}
	}
	if err != nil {
		out.problems = append(out.problems, fmt.Sprintf("%s v%s: %v", d.Name, d.Version, err))
	}
	return out, nil
}

// applyChanges approves each change of a version still waiting.
func (b *backend) applyChanges(ctx context.Context, d store.IntakeDoc, by string) (docApproval, error) {
	ps, err := b.st.IntakeProposals(ctx, d.ID)
	if err != nil {
		return docApproval{}, apiErr(err)
	}
	var out docApproval
	for _, p := range ps {
		if p.State != store.ProposalProposed {
			continue
		}
		b.applyChange(ctx, d, p, by, &out)
	}
	return out, nil
}

// applyChange approves one waiting change of version d, adding to out what
// it did or why it did not.
func (b *backend) applyChange(ctx context.Context, d store.IntakeDoc, p store.IntakeProposal, by string, out *docApproval) {
	settled, err := b.skipSettled(ctx, p, out)
	if err != nil {
		out.problems = append(out.problems, fmt.Sprintf("change %d: %v", p.ID, err))
	}
	if err != nil || settled {
		return
	}
	got, err := b.ApproveProposal(ctx, p.ID, api.ApproveRequest{By: by})
	if err != nil {
		out.problems = append(out.problems, fmt.Sprintf("change %d: %v", p.ID, err))
		return
	}
	out.approved++
	out.lines = append(out.lines, appliedLine(d, got))
	t := got.Tracker
	if t == nil {
		return
	}
	if t.Created != "" {
		out.created = append(out.created, t.Created)
	}
	if t.Unassigned != "" {
		out.notes = append(out.notes, t.Unassigned)
	}
	if t.Problem != "" {
		out.problems = append(out.problems, t.Problem)
	}
}

// ApproveEpicChange approves one change a new version of an epic's
// document proposes, as approve all would. A change of another epic's
// document wraps ErrNotFound, one decided already ErrConflict.
func (b *backend) ApproveEpicChange(ctx context.Context, epic string, id int64, by string) (api.EpicApproval, error) {
	f, err := b.st.FollowByEpic(ctx, epic)
	if err != nil {
		return api.EpicApproval{}, apiErr(err)
	}
	p, err := b.st.GetProposal(ctx, id)
	if err != nil {
		return api.EpicApproval{}, apiErr(err)
	}
	d, err := b.st.GetIntake(ctx, p.DocID)
	if err != nil {
		return api.EpicApproval{}, apiErr(err)
	}
	if d.Name != f.Name {
		return api.EpicApproval{}, fmt.Errorf("%w: change %d is not of epic %s", api.ErrNotFound, id, epic)
	}
	if p.State != store.ProposalProposed {
		return api.EpicApproval{}, fmt.Errorf("%w: change %d is %s already", api.ErrConflict, id, p.State)
	}
	var a docApproval
	b.applyChange(ctx, d, p, by, &a)
	return api.EpicApproval{Epic: epic, Approved: a.approved, Created: a.created, Problems: append(a.problems, a.notes...),
		Skipped: a.skipped}, nil
}

// skipSettled closes, as superseded, a new-ticket change whose clause a
// ticket already carries or the ledger marks nothing to build or deferred,
// adding why to out, and says whether it did: applying it would create a
// duplicate ticket, or one drafting decided against.
func (b *backend) skipSettled(ctx context.Context, p store.IntakeProposal, out *docApproval) (bool, error) {
	t, err := b.settledNewClause(ctx, p)
	if err != nil || !t.Settled() {
		return false, err
	}
	if err := b.st.SupersedeProposal(ctx, p.ID, t.Superseded()); err != nil {
		return false, apiErr(err)
	}
	why := fmt.Sprintf("%s is carried by %s already", p.NewClause, strings.Join(t.Carriers, ", "))
	if len(t.Carriers) == 0 {
		why = fmt.Sprintf("the ledger marks %s %s (%s)", p.NewClause, store.MarkName(t.State), t.Reason)
	}
	out.skipped = append(out.skipped, fmt.Sprintf("Skipped change %d: %s, so no ticket was created; it is closed as superseded.", p.ID, why))
	return true, nil
}

// settledNewClause is what settles the clause a new-ticket change asks a
// ticket for; nothing for any other change.
func (b *backend) settledNewClause(ctx context.Context, p store.IntakeProposal) (store.Settlement, error) {
	if p.Kind != intake.ProposeTicket || p.Ticket != "" {
		return store.Settlement{}, nil
	}
	t, err := b.st.Settlement(ctx, p.NewClause)
	if err != nil {
		return store.Settlement{}, err //nolint:wrapcheck // the store says what it was doing
	}
	return t, nil
}

// appliedLine says what approving a change did, in a sentence.
func appliedLine(d store.IntakeDoc, p api.Proposal) string {
	doc := fmt.Sprintf("%s v%s", d.Name, d.Version)
	action := api.TrackerNone
	if p.Tracker != nil {
		action = p.Tracker.Action
	}
	switch {
	case action == api.TrackerUpdated:
		return fmt.Sprintf("Rewrote %s's criteria for %s (%s).", p.Ticket, p.NewClause, doc)
	case action == api.TrackerFollowUp && p.Tracker.Created != "":
		return fmt.Sprintf("Created %s, a follow-up to %s, for %s (%s).", p.Tracker.Created, p.Ticket, cmp.Or(p.NewClause, p.OldClause), doc)
	case action == api.TrackerCommented:
		return fmt.Sprintf("Commented on %s that %s was removed (%s).", p.Ticket, p.OldClause, doc)
	case action == api.TrackerCreated:
		return fmt.Sprintf("Created %s for the new clause %s (%s).", p.Ticket, p.NewClause, doc)
	}
	return fmt.Sprintf("Approved change %d for %s (%s).", p.ID, p.Ticket, doc)
}

// autoApply applies a new version's changes and drafts at once, for an
// epic set to apply them without asking, and records each thing done on
// the version, where the epic's page lists it.
func (b *backend) autoApply(ctx context.Context, id int64) {
	d, err := b.st.GetIntake(ctx, id)
	if err != nil {
		b.cfg.Log.Error("apply a new version without asking", "intake", id, "err", err)
		return
	}
	a, err := b.approveDoc(ctx, d, "afm")
	if err != nil {
		b.cfg.Log.Error("apply a new version without asking", "intake", id, "err", err)
		return
	}
	a.lines = append(append(a.lines, a.skipped...), a.notes...)
	for _, p := range a.problems {
		a.lines = append(a.lines, "Not applied: "+p)
	}
	for _, line := range a.lines {
		if _, err := b.st.AppendIntakeEvent(ctx, store.IntakeEvent{IntakeID: id, Kind: EventEpicApplied, Subject: "afm", Body: line}); err != nil {
			b.cfg.Log.Error("record what afm applied", "intake", id, "err", err)
		}
	}
}

// epicDocs are the versions of an epic's document taken in, oldest first.
func (b *backend) epicDocs(ctx context.Context, f store.IntakeFollow) ([]store.IntakeDoc, error) {
	all, err := b.st.ListIntakes(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	var out []store.IntakeDoc
	for _, d := range all {
		if d.Name == f.Name {
			out = append(out, d)
		}
	}
	slices.SortFunc(out, func(x, y store.IntakeDoc) int { return int(x.ID - y.ID) })
	return out, nil
}

// epicTally is what an epic's versions hold, gathered for its page.
// existing says its first version is the baseline of tickets that existed
// before afm, which is neither read nor drafted.
type epicTally struct {
	existing      bool
	work, workErr string
	failed        bool
	reading       bool
	answered      bool // reviewed, every question answered, not drafted, no job running
	keys          []string
	pendingDrafts int // drafts waiting for a person or for creation
}

// epicView is an epic's page as its versions, drafts and tickets stand.
// Its tickets' statuses come as epicStatuses gives them for fresh and
// deadline; everything else is afm's own records.
func (b *backend) epicView(ctx context.Context, f store.IntakeFollow, fresh bool, deadline time.Time) (api.Epic, error) {
	e := api.Epic{EpicRow: api.EpicRow{Epic: f.Epic, Path: f.Path, Name: f.Name, Error: f.Error}, AutoApply: f.AutoApply,
		StopReason: f.StopReason, Existing: f.Existing}
	if !f.StoppedAt.IsZero() {
		e.StoppedAt = &f.StoppedAt
	}
	if !f.ReadAt.IsZero() {
		e.ReadAt = &f.ReadAt
	}
	docs, err := b.epicDocs(ctx, f)
	if err != nil {
		return api.Epic{}, err
	}
	t := epicTally{existing: f.Existing}
	for i, d := range docs {
		if err := b.tallyDoc(ctx, d, i == len(docs)-1, &e, &t); err != nil {
			return api.Epic{}, err
		}
	}
	read := b.epicStatuses(ctx, f.Epic, statusKeys(t.keys, e.Changes), fresh, deadline)
	done, err := b.doneKeys(ctx, t.keys, read.byKey)
	if err != nil {
		return api.Epic{}, err
	}
	e.Built = len(done)
	if e.EpicBuildState, err = b.buildState(ctx, f.Epic, t.keys, t.pendingDrafts, done); err != nil {
		return api.Epic{}, err
	}
	for i := range e.Changes {
		e.Changes[i].Action = b.changeAction(ctx, e.Changes[i].Proposal, read.byKey)
	}
	if !read.at.IsZero() {
		e.CountsAt = &read.at
	}
	e.CountsRefreshing, e.CountsError = read.refreshing, read.err
	e.Created = len(t.keys)
	e.Stage = epicStage(e, t, len(docs))
	if t.workErr != "" {
		e.Error = t.workErr
	}
	return e, nil
}

// tallyDoc adds one version's questions, drafts, changes and what afm
// applied to e, and where its work stands to t.
func (b *backend) tallyDoc(ctx context.Context, d store.IntakeDoc, latest bool, e *api.Epic, t *epicTally) error {
	st, err := b.IntakeStatus(ctx, d.ID)
	if err != nil {
		return err
	}
	v := toIntakeDoc(d)
	v.Stage, v.StartedAt = st.Stage, st.StartedAt
	e.Versions = append(e.Versions, v)
	if latest {
		e.Latest, e.Intake, e.Uncarried = d.Version, d.ID, st.Uncarried
		e.Prototype = reference.Prototype(d.Text)
	}
	if st.Stage == api.IntakeSuperseded {
		// History only: its questions wait on nobody.
		return nil
	}
	for _, q := range st.Questions {
		if q.State == store.PersonDecisionOpen {
			e.Questions = append(e.Questions, q)
		}
	}
	e.Open += st.Open
	t.note(d, st, latest, e)
	if err := b.tallyDrafts(ctx, d, e, t); err != nil {
		return err
	}
	if err := b.tallyChanges(ctx, d, e); err != nil {
		return err
	}
	return b.tallyApplied(ctx, d, e)
}

// note records where one version's work stands. Only the latest version's
// failure counts, and only a version taken in whole waits to be read or
// drafted: a delta's changes are drafted as it is taken in. A superseded
// version never reaches note.
func (t *epicTally) note(d store.IntakeDoc, st api.IntakeStatus, latest bool, e *api.Epic) {
	switch {
	case st.Stage == api.IntakeReviewing || st.Stage == api.IntakeDrafting:
		t.work, e.StartedAt = st.Stage, st.StartedAt
	case st.Stage == api.IntakeFailed && latest:
		t.failed, t.workErr, e.StartedAt = true, st.Error, st.StartedAt
	case d.DeltaFrom == "" && t.existing:
		// A baseline waits on no reading or drafting.
	case d.DeltaFrom == "" && st.Stage == api.IntakeIndexed:
		t.reading = true
	case d.DeltaFrom == "" && st.Stage == api.IntakeReady:
		t.answered = true
	}
}

// tallyApplied adds what afm applied on its own for a version.
func (b *backend) tallyApplied(ctx context.Context, d store.IntakeDoc, e *api.Epic) error {
	evs, err := b.st.ListIntakeEvents(ctx, d.ID, 0)
	if err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	for _, ev := range evs {
		if ev.Kind == EventEpicApplied {
			e.Applied = append(e.Applied, ev.Body)
		}
	}
	return nil
}

func (b *backend) tallyDrafts(ctx context.Context, d store.IntakeDoc, e *api.Epic, t *epicTally) error {
	rows, err := b.st.IntakeDrafts(ctx, d.ID)
	if err != nil {
		return apiErr(err)
	}
	for _, r := range rows {
		e.Drafts = append(e.Drafts, api.EpicDraft{Draft: apiDraft(r), Intake: d.ID, Version: d.Version})
		if pendingDraft(r) {
			e.Waiting++
			t.pendingDrafts++
		}
		if r.Ticket != "" {
			t.keys = append(t.keys, r.Ticket)
		}
		if r.Repo != "" && !slices.Contains(e.Repos, r.Repo) {
			e.Repos = append(e.Repos, r.Repo)
		}
	}
	return nil
}

// pendingDraft says whether a draft still waits: for a person, or, approved
// but not in the tracker yet, for creation. Approving one alone creates
// nothing while another of its version waits, and a creation that failed
// leaves it approved; approve all creates it.
func pendingDraft(r store.IntakeDraft) bool {
	return r.State == store.DraftWaiting || r.State == api.DraftApproved && r.Ticket == ""
}

// tallyChanges adds a version's changes still waiting, each with what
// approving it would do to its ticket as the tracker has it now. A new
// ticket for a clause a ticket already carries, or the ledger marks nothing
// to build or deferred, is skipped by approving, so it is neither listed
// nor counted.
func (b *backend) tallyChanges(ctx context.Context, d store.IntakeDoc, e *api.Epic) error {
	ps, err := b.st.IntakeProposals(ctx, d.ID)
	if err != nil {
		return apiErr(err)
	}
	for _, p := range ps {
		if p.State != store.ProposalProposed {
			continue
		}
		t, err := b.settledNewClause(ctx, p)
		if err != nil {
			return err
		}
		if t.Settled() {
			continue
		}
		// Its action needs the ticket's status, read with the others'.
		e.Changes = append(e.Changes, api.EpicChange{Proposal: toProposal(p), Version: d.Version})
		e.Waiting++
	}
	return nil
}

// statusKeys are the tickets whose statuses an epic's page needs: those it
// created and those its waiting changes edit, each once.
func statusKeys(created []string, changes []api.EpicChange) []string {
	keys := slices.Clone(created)
	for _, c := range changes {
		if c.Ticket != "" && !slices.Contains(keys, c.Ticket) {
			keys = append(keys, c.Ticket)
		}
	}
	return keys
}

// changeAction is what approving p would do: a change to a ticket closed to
// edits (see closedToEdits) becomes a new ticket, as does a new clause; any
// other is edited. A ticket whose status is not known is judged by afm's own
// records alone.
func (b *backend) changeAction(ctx context.Context, p api.Proposal, statuses map[string]string) string {
	switch p.Kind {
	case intake.ProposeTicket:
		return api.ChangeNewTicket
	}
	tk := tracker.Ticket{Key: p.Ticket, Status: statuses[p.Ticket]}
	if st, _, err := b.stageOf(ctx, tk); err == nil && st.closedToEdits() {
		return api.ChangeNewTicket
	}
	if p.Kind == intake.ProposeRemove {
		return api.ChangeRemove
	}
	return api.ChangeEdit
}

// doneKeys are those of keys done: merged by afm, or in the tracker's done
// status or one a tester passed.
func (b *backend) doneKeys(ctx context.Context, keys []string, statuses map[string]string) (map[string]bool, error) {
	done := map[string]bool{}
	if len(keys) == 0 {
		return done, nil
	}
	newest, err := b.newestTickets(ctx)
	if err != nil {
		return nil, err
	}
	merged := map[string]bool{}
	for _, nt := range newest {
		if nt.ticket.State == scheduler.StateDone {
			merged[nt.ticket.Key] = true
		}
	}
	for _, k := range keys {
		if merged[k] || b.trackerDone(statuses[k]) {
			done[k] = true
		}
	}
	return done, nil
}

func (b *backend) trackerDone(status string) bool {
	done := b.cfg.Pack.Statuses.Done
	return done != "" && status == done || qaPassed.MatchString(status)
}

// epicStage is the one stage an epic's page shows: its agents' work first,
// then a failure, questions, drafts waiting, and only then building.
// Following the document is no stage: the page shows it beside them.
func epicStage(e api.Epic, t epicTally, docs int) string {
	switch {
	case docs == 0 && e.Error != "":
		return api.EpicFailed
	case docs == 0:
		return api.EpicReading
	case t.work != "":
		return t.work
	case t.failed:
		return api.EpicFailed
	case e.Open > 0:
		return api.EpicWaiting
	case e.Waiting > 0:
		return api.EpicDraftsReady
	case t.reading:
		return api.EpicReading
	case t.answered:
		// Drafting shows only while its job runs; until one starts, the
		// version waits for a person to start it.
		return api.EpicWaiting
	case e.Created > 0 && e.Built >= e.Created:
		return api.EpicBuilt
	}
	return buildStage(e)
}

// buildStage is where building an epic stands once its tickets are
// created: planning until its plan is recorded, then waiting for a
// person, then building; a failed plan says so until planned again.
func buildStage(e api.Epic) string {
	switch {
	case e.Planning || e.PlanState == api.PlanPlanning:
		return api.EpicPlanning
	case e.BuildRunState == store.RunPlanned && e.PlanState == api.PlanWaiting:
		return api.EpicPlanWaiting
	case buildLive(e):
		return api.EpicBuilding
	case e.PlanState == api.PlanFailed || e.BuildError != "" && e.CanBuild:
		return api.EpicPlanFailed
	case len(e.ToBuild) > 0:
		return api.EpicReadyToBuild
	case e.BuildRun != 0:
		// Every ticket is in a run that ended: they wait to merge or pass QA.
		return api.EpicBuilding
	}
	return api.EpicTicketsCreated
}

// stopIfBuilt stops following an epic's document once every ticket it
// created is done and nothing waits for a person or an agent. It reads the
// statuses afresh and waits for them: nobody waits on it.
func (b *backend) stopIfBuilt(ctx context.Context, f store.IntakeFollow) {
	e, err := b.epicView(ctx, f, true, time.Now().Add(statusTimeout))
	if err != nil {
		b.cfg.Log.Warn("check whether an epic is built", "epic", f.Epic, "err", err)
		return
	}
	if e.Stage != api.EpicBuilt || e.StoppedAt != nil {
		return
	}
	reason := fmt.Sprintf("every ticket of %s is done (%d of %d)", f.Epic, e.Built, e.Created)
	if err := b.st.StopFollow(ctx, f.ID, reason); err != nil {
		b.cfg.Log.Error("stop following a built epic", "epic", f.Epic, "err", err)
		return
	}
	b.cfg.Log.Info("stopped following a built epic", "epic", f.Epic, "doc", f.Name)
}

// resumeDrafting starts drafting an epic's version once its last question
// is answered, so nobody need click to go on. It says whether it did.
func (b *backend) resumeDrafting(ctx context.Context, id int64) bool {
	d, err := b.st.GetIntake(ctx, id)
	if err != nil || d.DeltaFrom != "" || d.ReviewedAt.IsZero() {
		return false
	}
	f, err := b.st.FollowByEpic(ctx, d.Epic)
	if err != nil || f.Name != d.Name || !f.StoppedAt.IsZero() {
		return false
	}
	if ds, err := b.st.IntakeDrafts(ctx, id); err != nil || len(ds) > 0 {
		return false
	}
	if old, err := b.superseded(ctx, d, ""); err != nil || old {
		return false
	}
	out, err := b.IntakeDraft(ctx, id, api.IntakeDraftRequest{})
	if err != nil {
		b.cfg.Log.Warn("resume drafting after the last answer", "intake", id, "err", err)
		return false
	}
	return out.Started != ""
}
