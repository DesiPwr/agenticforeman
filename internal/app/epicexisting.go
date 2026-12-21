package app

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/drafts"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// takeInBaseline takes in the first version of an epic whose tickets exist
// already as their baseline: kept and marked reviewed, with no questions,
// so neither review nor drafting runs and nothing is created.
func (b *backend) takeInBaseline(ctx context.Context, r api.IntakeRequest) error {
	d, err := b.Intake(ctx, r)
	if err != nil {
		return fmt.Errorf("take in %s as the baseline: %w", r.Name, err)
	}
	if _, err := b.st.RecordIntakeReview(ctx, d.ID, nil); err != nil {
		return fmt.Errorf("take in %s v%s as the baseline: %w", d.Name, d.Version, err)
	}
	b.cfg.Log.Info("took in the baseline of an epic's existing tickets", "epic", r.Epic, "doc", d.Name, "version", d.Version)
	return nil
}

// pickUpTickets keeps each of the epic's tickets in the tracker that afm
// does not know yet as a created draft of its document's latest version,
// linked to the clauses its description names. Then every ticket not yet
// linked, new or left from an earlier read whose linking could not run or
// failed, is linked by the drafting agent in the background, which only
// reads.
func (b *backend) pickUpTickets(ctx context.Context, f store.IntakeFollow) error {
	latest, err := b.st.LatestIntake(ctx, f.Name)
	if errors.Is(err, store.ErrNotFound) {
		return nil // nothing taken in yet, so nothing to link to
	}
	if err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	tickets, err := b.epicTickets(ctx, f.Epic)
	if err != nil {
		return err
	}
	known, err := b.knownTickets(ctx, f)
	if err != nil {
		return err
	}
	cs, err := b.st.IntakeClauses(ctx, latest.ID)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	clauses := indexedClauses(cs, nil)
	for _, t := range tickets {
		if known[t.Key] {
			continue
		}
		d := existingDraft(t, intake.Referenced(f.Name, t.Description, clauses))
		if err := b.st.AddExistingTicket(ctx, latest.ID, d); err != nil {
			return err //nolint:wrapcheck // as above
		}
		b.cfg.Log.Info("picked up an existing ticket", "epic", f.Epic, "ticket", t.Key, "clauses", len(d.Clauses))
	}
	return b.linkUnlinked(ctx, f, tickets)
}

// linkUnlinked starts the drafting agent on each version of the epic's
// document holding existing tickets whose clauses are not settled, with
// those tickets as the tracker has them now.
func (b *backend) linkUnlinked(ctx context.Context, f store.IntakeFollow, tickets []tracker.Ticket) error {
	docs, err := b.epicDocs(ctx, f)
	if err != nil {
		return err
	}
	for _, d := range docs {
		unlinked, err := b.unlinked(ctx, d.ID, tickets)
		if err != nil {
			return err
		}
		if len(unlinked) == 0 || d.Clauses == 0 {
			continue
		}
		if err := b.mapTickets(ctx, d.ID, f.Repo, unlinked); err != nil {
			return err
		}
	}
	return nil
}

// unlinked are intake id's existing tickets whose clauses are not settled,
// as tickets has them; one no longer in the tracker is left out.
func (b *backend) unlinked(ctx context.Context, id int64, tickets []tracker.Ticket) ([]intake.TicketText, error) {
	rows, err := b.st.IntakeDrafts(ctx, id)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	var out []intake.TicketText
	for _, r := range rows {
		if r.CriteriaSource == "" || r.Linked {
			continue
		}
		if i := slices.IndexFunc(tickets, func(t tracker.Ticket) bool { return t.Key == r.Ticket }); i >= 0 {
			out = append(out, intake.TicketText{Key: r.Ticket, Title: tickets[i].Title, Description: tickets[i].Description})
		}
	}
	return out, nil
}

// existingDraft is a ticket that existed before afm as a draft created
// already, carrying clauses, with its criteria as best they are found.
func existingDraft(t tracker.Ticket, clauses []string) store.IntakeDraft {
	items := tracker.RecoverCriteria(t.Description)
	source := api.CriteriaMissing
	switch {
	case tracker.HasCriteria(t.Description):
		source = api.CriteriaFound
	case len(items) > 0:
		source = api.CriteriaRecovered
	}
	return store.IntakeDraft{ID: t.Key, Summary: t.Title, Criteria: items, CriteriaSource: source, Clauses: clauses,
		Linked: len(clauses) > 0, State: string(drafts.StateCreated), Ticket: t.Key, URL: t.URL, DecidedBy: "afm"}
}

// mapTickets has the drafting agent link tickets to intake id's clauses,
// in the background, under the drafting stage so the epic's page shows it
// at work. Each link it finds is recorded as the ticket carrying the clause.
// A version at work already (a delta's review, an earlier link) is left
// for the next read: its tickets stay unlinked until then, and the read
// does not fail.
func (b *backend) mapTickets(ctx context.Context, id int64, repo string, tickets []intake.TicketText) error {
	job, err := b.prepareIntake(ctx, id, api.IntakeDraftRequest{Repo: repo})
	if err != nil {
		return err
	}
	jobCtx, err := b.startIntake(ctx, id, api.IntakeDrafting)
	if errors.Is(err, api.ErrConflict) {
		b.cfg.Log.Info("link existing tickets at the next read: the version is at work", "intake", id, "tickets", len(tickets))
		return nil
	}
	if err != nil {
		return err
	}
	job.job.OnEvent = b.intakeRecorder(jobCtx, id)
	go func() {
		stage, failure := "", ""
		if err := b.linkTickets(jobCtx, id, job, tickets); err != nil {
			stage, failure = api.IntakeFailed, "link existing tickets: "+err.Error()
			b.cfg.Log.Error("link existing tickets to clauses", "intake", id, "err", err)
		}
		if err := b.finishIntake(context.WithoutCancel(jobCtx), id, stage, failure); err != nil {
			b.cfg.Log.Error("record the end of linking existing tickets", "intake", id, "err", err)
		}
	}()
	return nil
}

func (b *backend) linkTickets(ctx context.Context, id int64, job intakeJob, tickets []intake.TicketText) error {
	m, err := intake.MapTickets(ctx, job.rt, job.job, tickets)
	if err != nil {
		return err //nolint:wrapcheck // it says what failed
	}
	// Every ticket the agent answered for is settled, one it linked to no
	// clause too, so it is not asked about again.
	for _, t := range tickets {
		if err := b.st.CarryClauses(ctx, id, t.Key, m[t.Key]); err != nil {
			return err //nolint:wrapcheck // the store says what it was doing
		}
	}
	return nil
}

// knownTickets are the tickets any version of an epic's document has a
// draft for: picked up already, or created by afm.
func (b *backend) knownTickets(ctx context.Context, f store.IntakeFollow) (map[string]bool, error) {
	docs, err := b.epicDocs(ctx, f)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, d := range docs {
		rows, err := b.st.IntakeDrafts(ctx, d.ID)
		if err != nil {
			return nil, err //nolint:wrapcheck // the store says what it was doing
		}
		for _, r := range rows {
			if r.Ticket != "" {
				out[r.Ticket] = true
			}
		}
	}
	return out, nil
}

// epicTickets are every ticket in the epic's tracker project, whatever its
// status, each once, status by status in the tracker's order.
func (b *backend) epicTickets(ctx context.Context, epic string) ([]tracker.Ticket, error) {
	if b.cfg.Ready == nil {
		return nil, errors.New("no tracker to read the epic's tickets from")
	}
	p := b.cfg.Pack
	rl, err := b.cfg.Ready(p)
	if err != nil {
		return nil, fmt.Errorf("open the tracker: %w", err)
	}
	var out []tracker.Ticket
	seen := map[string]bool{}
	for _, s := range trackerStatuses(ctx, rl, p) {
		set, err := rl.ListReady(ctx, tracker.Query{Team: p.Tracker.Team, Project: epic, State: s})
		if err != nil {
			return nil, fmt.Errorf("list the tickets of %s: %w", epic, err)
		}
		for _, t := range setTickets(set) {
			if !seen[t.Key] {
				seen[t.Key] = true
				out = append(out, t)
			}
		}
	}
	return out, nil
}

// trackerStatuses are every status the tracker has, or, when it cannot
// list them, those the pack names.
func trackerStatuses(ctx context.Context, rl readyLister, p pack.Pack) []string {
	if sl, ok := rl.(tracker.StatusLister); ok {
		if ss, err := sl.Statuses(ctx, p.Tracker.Team); err == nil && len(ss) > 0 {
			return ss
		}
	}
	var out []string
	for _, s := range []string{p.Statuses.Ready, p.Statuses.Building, p.Statuses.Review, p.Statuses.Done} {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// setTickets are every ticket a ready set lists.
func setTickets(set tracker.ReadySet) []tracker.Ticket {
	out := slices.Clone(set.Ready)
	for _, t := range set.Blocked {
		out = append(out, t.Ticket)
	}
	for _, t := range set.Held {
		out = append(out, t.Ticket)
	}
	return out
}
