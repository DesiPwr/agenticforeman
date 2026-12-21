package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/drafts"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Intake reads a requirements document with its format's reader and keeps
// its clauses under ids built from its name and version.
func (b *backend) Intake(ctx context.Context, r api.IntakeRequest) (api.IntakeDoc, error) {
	reader, err := intake.ReaderFor(r.Format)
	if err != nil {
		return api.IntakeDoc{}, fmt.Errorf("%w: %w", api.ErrInvalid, err)
	}
	doc, err := reader.Read([]byte(r.Text))
	if err != nil {
		return api.IntakeDoc{}, fmt.Errorf("%w: read %s: %w", api.ErrInvalid, r.Name, err)
	}
	version, err := intakeVersion(doc.Version, r.Version)
	if err != nil {
		return api.IntakeDoc{}, fmt.Errorf("%w: %s: %w", api.ErrInvalid, r.Name, err)
	}
	clauses := make([]store.IntakeClause, len(doc.Clauses))
	for i, c := range doc.Clauses {
		clauses[i] = store.IntakeClause{ID: intake.ClauseID(r.Name, version, c), Requirement: c.Requirement,
			Sentence: c.Sentence, Label: c.Label, Text: c.Text}
	}
	sd := store.IntakeDoc{Name: r.Name, Version: version, Epic: r.Epic,
		Format: strings.ToLower(strings.TrimSpace(r.Format)), Text: r.Text, By: r.By}
	if strings.TrimSpace(r.Repo) != "" {
		if sd.Repo, err = filepath.Abs(r.Repo); err != nil {
			return api.IntakeDoc{}, fmt.Errorf("find the repo: %w", err)
		}
	}
	if strings.TrimSpace(r.DeltaFrom) != "" {
		return b.intakeNewVersion(ctx, r, sd, doc.Clauses, clauses)
	}
	d, err := b.st.CreateIntake(ctx, sd, clauses)
	if err != nil {
		return api.IntakeDoc{}, intakeErr(err)
	}
	return toIntakeDoc(d), nil
}

// intakeNewVersion keeps a version given a version to compare with: as a
// delta of it, or whole in its place when no ticket carries its clauses,
// inheriting its repo and dropping its drafts not yet in the tracker.
func (b *backend) intakeNewVersion(ctx context.Context, r api.IntakeRequest, sd store.IntakeDoc, upd []intake.Clause,
	clauses []store.IntakeClause) (api.IntakeDoc, error) {
	from, whole, err := b.takeWhole(ctx, r.Name, intake.Version(r.DeltaFrom))
	if err != nil {
		return api.IntakeDoc{}, err
	}
	if !whole {
		return b.intakeDelta(ctx, r, sd, upd, clauses)
	}
	sd.Repo = cmp.Or(sd.Repo, from.Repo)
	d, err := b.st.CreateIntake(ctx, sd, clauses)
	if err != nil {
		return api.IntakeDoc{}, intakeErr(err)
	}
	if err := b.dropReplacedDrafts(ctx, from, d); err != nil {
		return api.IntakeDoc{}, err
	}
	return toIntakeDoc(d), nil
}

// takeWhole is the kept version a delta would compare with, and whether
// the new version is taken in whole instead, as a first version is: when
// no ticket carries any of its clauses and none is in the tracker. A delta
// then would propose a new ticket for every clause changed or added, while
// drafting the version carries the same clauses. A version whose tickets
// exist, as an epic started from existing tickets has, is never drafted
// whole again: that would duplicate them. A version older than the latest
// is left to the delta, which refuses it.
func (b *backend) takeWhole(ctx context.Context, name, version string) (store.IntakeDoc, bool, error) {
	from, err := b.st.IntakeByVersion(ctx, name, version)
	if err != nil {
		return store.IntakeDoc{}, false, apiErr(err)
	}
	latest, err := b.st.LatestIntake(ctx, name)
	if err != nil {
		return store.IntakeDoc{}, false, apiErr(err)
	}
	carriers, err := b.carriers(ctx, from.ID)
	if err != nil {
		return store.IntakeDoc{}, false, err
	}
	rows, err := b.st.IntakeDrafts(ctx, from.ID)
	if err != nil {
		return store.IntakeDoc{}, false, apiErr(err)
	}
	ticketed := slices.ContainsFunc(rows, func(r store.IntakeDraft) bool { return r.Ticket != "" })
	return from, latest.ID == from.ID && len(carriers) == 0 && !ticketed, nil
}

// dropReplacedDrafts drops the drafts of from not yet in the tracker, now
// that version d, taken in whole in its place, is drafted instead: creating
// both would make two tickets for each clause they share.
func (b *backend) dropReplacedDrafts(ctx context.Context, from, d store.IntakeDoc) error {
	b.draftMu.Lock()
	defer b.draftMu.Unlock()
	rows, err := b.st.IntakeDrafts(ctx, from.ID)
	if err != nil {
		return apiErr(err)
	}
	var dropped []store.IntakeDraft
	for _, r := range rows {
		if pendingDraft(r) {
			r.State, r.DecidedBy = string(drafts.StateDropped), "afm"
			dropped = append(dropped, r)
		}
	}
	if len(dropped) == 0 {
		return nil
	}
	b.cfg.Log.Info("dropped drafts of a version replaced before any became a ticket", "doc", from.Name,
		"from", from.Version, "to", d.Version, "drafts", len(dropped))
	return draftErr(b.st.UpdateIntakeDrafts(ctx, from.ID, dropped))
}

// intakeErr is a store error as the API says it: a version kept already,
// a delta from one not the latest and a proposal decided already are
// conflicts, an entry missing what it needs invalid.
func intakeErr(err error) error {
	switch {
	case errors.Is(err, store.ErrExists), errors.Is(err, store.ErrNotLatest), errors.Is(err, store.ErrDecided):
		return fmt.Errorf("%w: %w", api.ErrConflict, err)
	case errors.Is(err, store.ErrInvalid):
		return fmt.Errorf("%w: %w", api.ErrInvalid, err)
	}
	return apiErr(err)
}

// intakeVersion is the document's version or the one given, which must
// agree when both are there: a flag that disagrees with the document is a
// mistake in one of them, and keeping either would file clauses wrongly.
func intakeVersion(stated, given string) (string, error) {
	stated, given = intake.Version(stated), intake.Version(given)
	switch {
	case stated == "" && given == "":
		return "", errors.New("the document states no version; give one with --version")
	case stated != "" && given != "" && stated != given:
		return "", fmt.Errorf("the document says version %s but %s was given", stated, given)
	case stated != "":
		return stated, nil
	}
	return given, nil
}

// IntakeDocs lists every document taken in, newest first.
func (b *backend) IntakeDocs(ctx context.Context) ([]api.IntakeDoc, error) {
	ds, err := b.st.ListIntakes(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	out := make([]api.IntakeDoc, len(ds))
	for i, d := range ds {
		out[i] = toIntakeDoc(d)
		if out[i].Stage, out[i].StartedAt, _, err = b.workStage(ctx, d); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// IntakeClauses lists one document's clauses in document order, each with
// what carries it.
func (b *backend) IntakeClauses(ctx context.Context, id int64) ([]api.Clause, error) {
	cs, err := b.st.IntakeClauses(ctx, id)
	if err != nil {
		return nil, apiErr(err)
	}
	ledger, err := b.st.IntakeLedger(ctx, id)
	if err != nil {
		return nil, apiErr(err)
	}
	qs, err := b.st.IntakePersonDecisions(ctx, id)
	if err != nil {
		return nil, apiErr(err)
	}
	answers := clauseAnswers(qs)
	by := map[string][]api.LedgerEntry{}
	for _, e := range ledger {
		by[e.Clause] = append(by[e.Clause], api.LedgerEntry{Clause: e.Clause, Ticket: e.Ticket, State: e.State, Reason: e.Reason})
	}
	out := make([]api.Clause, len(cs))
	for i, c := range cs {
		out[i] = toClause(c)
		out[i].Ledger = by[c.ID]
		out[i].Answers = answers[c.ID]
	}
	return out, nil
}

func toClause(c store.IntakeClause) api.Clause {
	return api.Clause{ID: c.ID, Requirement: c.Requirement, Sentence: c.Sentence, Label: c.Label, Text: c.Text}
}

func toIntakeDoc(d store.IntakeDoc) api.IntakeDoc {
	return api.IntakeDoc{ID: d.ID, Name: d.Name, Epic: d.Epic, Format: d.Format, Version: d.Version,
		Clauses: d.Clauses, By: d.By, Created: d.CreatedAt, DeltaFrom: d.DeltaFrom, Repo: d.Repo}
}
