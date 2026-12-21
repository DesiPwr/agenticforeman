package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// foundationTracker is what splitting out a foundation needs of the
// tracker: reading the tickets that build on it, filing it, and adding the
// builds-on line to each of them.
type foundationTracker interface {
	Get(ctx context.Context, key string) (tracker.Ticket, error)
	Create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error)
	SetDescription(ctx context.Context, key, desc string) error
}

// foundationEvent is the body of the events recording what became of a
// proposed foundation, on each ticket it covered: what happened in words,
// for the ticket's timeline, and the proposal.
type foundationEvent struct {
	Detail   string                  `json:"detail"`
	Proposal plan.FoundationProposal `json:"proposal"`
}

// decideFoundation applies the operator's choice on run r's proposed
// foundation, just before its plan is approved, and says what it
// did. split is api.SplitWith, api.SplitWithout or empty. With the split,
// the foundation is filed through the tracker open gives, each other
// ticket gains the builds-on line, and the plan is made again with the
// foundation first. Without it, the proposal is recorded declined, so no
// later plan of the same tickets offers it again. A plan with a proposal
// waiting is refused unless split says which; one with none takes no
// --with-split.
func decideFoundation(ctx context.Context, st *store.Store, open func() (foundationTracker, error), r store.Run, split string) (string, error) {
	saved, err := st.GetPlan(ctx, r.ID)
	if err != nil {
		return "", err //nolint:wrapcheck // store errors say what failed
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return "", err //nolint:wrapcheck // plan errors say what failed
	}
	waiting := p.Foundation != nil && p.Foundation.Decision == ""
	switch {
	case split != "" && split != api.SplitWith && split != api.SplitWithout:
		return "", fmt.Errorf("split %q: give %s or %s: %w", split, api.SplitWith, api.SplitWithout, ErrRefused)
	case waiting && split == "":
		return "", fmt.Errorf("the plan for run %d proposes a foundation ticket (%s); approve it with the split or without it "+
			"(afm plan --approve --with-split or --without-split): %w", r.ID, p.Foundation.Title, ErrRefused)
	case !waiting && split == api.SplitWith:
		return "", fmt.Errorf("the plan for run %d proposes no foundation to split out; approve it without --with-split: %w", r.ID, ErrRefused)
	case !waiting:
		return "", nil
	case split == api.SplitWithout:
		return declineFoundation(ctx, st, r, p)
	}
	tr, err := open()
	if err != nil {
		return "", fmt.Errorf("open the tracker to file the foundation: %w", err)
	}
	return splitFoundation(ctx, st, tr, r, p)
}

// declineFoundation records r's plan's proposal declined, in the plan and
// on each ticket it covered.
func declineFoundation(ctx context.Context, st *store.Store, r store.Run, p plan.Plan) (string, error) {
	f := *p.Foundation
	f.Decision = plan.FoundationDeclined
	p.Foundation = &f
	detail := fmt.Sprintf("The plan was approved without the proposed foundation (%s), so %s build as planned: %s.",
		f.Title, strings.Join(f.Tickets, ", "), f.PlannedText())
	if err := saveFoundation(ctx, st, r.ID, p, plan.EventFoundationDeclined, f.Tickets, foundationEvent{Detail: detail, Proposal: f}); err != nil {
		return "", err
	}
	return fmt.Sprintf("Approved without the proposed foundation; %s build as planned.\n", strings.Join(f.Tickets, ", ")), nil
}

// splitFoundation files r's plan's foundation, adds the builds-on line to
// each ticket it covers, and saves the plan made again with it first. A
// failure part way says what was filed, so a person can finish or undo it.
func splitFoundation(ctx context.Context, st *store.Store, tr foundationTracker, r store.Run, p plan.Plan) (string, error) {
	f := *p.Foundation
	got := make(map[string]tracker.Ticket, len(f.Tickets))
	for _, k := range f.Tickets {
		t, err := tr.Get(ctx, k)
		if err != nil {
			return "", fmt.Errorf("read %s to split out its foundation: %w", k, err)
		}
		got[k] = t
	}
	desc := f.Description()
	filed, err := tr.Create(ctx, tracker.NewTicket{Team: f.Team, Project: got[f.Tickets[0]].Project, Status: f.Status, Title: f.Title,
		Description: desc, Parent: sharedParent(f.Tickets, got)})
	// A ticket made but reading back otherwise exists all the same.
	if err != nil && (filed.Key == "" || !errors.Is(err, tracker.ErrReadBack)) {
		return "", fmt.Errorf("file the foundation %q: %w", f.Title, err)
	}
	q := plan.WithFoundation(p, f, filed.Key)
	line := f.BuildsOnLine(filed.Key)
	for i, k := range f.Tickets {
		with := plan.AddCriterion(got[k].Description, line)
		if err := tr.SetDescription(ctx, k, with); err != nil {
			return "", fmt.Errorf("filed the foundation %s and added its builds-on line to %s, but not to %s: %w",
				filed.Key, keysOrNone(f.Tickets[:i]), k, err)
		}
		setCriteria(&q, k, with)
	}
	setCriteria(&q, filed.Key, desc)
	keys := append(slices.Clone(f.Tickets), filed.Key)
	if err := plan.RelinkTickets(ctx, st, r.ID, q, keys); err != nil {
		return "", err //nolint:wrapcheck // plan errors say what failed
	}
	detail := fmt.Sprintf("The plan was approved with the foundation %s (%s) split out: it is built first, then %s build on it and only add. "+
		"As planned: %s; with the foundation: %s.", filed.Key, f.Title, strings.Join(f.Tickets, ", "), f.PlannedText(), f.WithSplitText())
	if err := saveFoundation(ctx, st, r.ID, q, plan.EventFoundationSplit, keys, foundationEvent{Detail: detail, Proposal: *q.Foundation}); err != nil {
		return "", err
	}
	return fmt.Sprintf("Split out the foundation %s (%s); %s build on it.\n", filed.Key, f.Title, strings.Join(f.Tickets, ", ")), nil
}

// sharedParent is the parent every ticket of keys sits under, "" when
// they differ.
func sharedParent(keys []string, got map[string]tracker.Ticket) string {
	parent := got[keys[0]].Parent
	for _, k := range keys[1:] {
		if got[k].Parent != parent {
			return ""
		}
	}
	return parent
}

// setCriteria records key's criteria in p as desc now has them, so a
// resume does not read the builds-on line as a change since planning.
func setCriteria(p *plan.Plan, key, desc string) {
	for i := range p.Tickets {
		if p.Tickets[i].Key == key {
			p.Tickets[i].Criteria = plan.CriteriaSum(desc)
		}
	}
}

func keysOrNone(keys []string) string {
	if len(keys) == 0 {
		return "none"
	}
	return strings.Join(keys, ", ")
}

// saveFoundation saves run runID's plan p, keeping when it was made, and
// records kind on each of keys.
func saveFoundation(ctx context.Context, st *store.Store, runID int64, p plan.Plan, kind string, keys []string, ev foundationEvent) error {
	body, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("save run %d's plan: %w", runID, err)
	}
	if err := st.JoinedPlan(ctx, runID, string(body)); err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	evBody, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("record %s: %w", kind, err)
	}
	for _, k := range keys {
		if _, err := st.AppendEvent(ctx, store.Event{RunID: runID, Kind: kind, Subject: k, Body: string(evBody)}); err != nil {
			return err //nolint:wrapcheck // store errors say what failed
		}
	}
	return nil
}

// declinedFoundations are the ticket sets whose proposed foundation the
// operator declined, in any run, among those of tickets.
func declinedFoundations(ctx context.Context, st *store.Store, tickets []plan.Ticket) ([][]string, error) {
	var out [][]string
	for _, t := range tickets {
		evs, err := st.SubjectEventsAnyRun(ctx, t.Key, plan.EventFoundationDeclined)
		if err != nil {
			return nil, err //nolint:wrapcheck // the store says what it was reading
		}
		for _, e := range evs {
			var ev foundationEvent
			if err := json.Unmarshal([]byte(e.Body), &ev); err != nil {
				return nil, fmt.Errorf("read the declined foundation of %s: %w", t.Key, err)
			}
			if !slices.ContainsFunc(out, func(s []string) bool { return slices.Equal(s, ev.Proposal.Tickets) }) {
				out = append(out, ev.Proposal.Tickets)
			}
		}
	}
	return out, nil
}

// planFoundation is p's foundation as the API shows it; nil when none.
func planFoundation(p plan.Plan) *api.PlanFoundation {
	f := p.Foundation
	if f == nil {
		return nil
	}
	return &api.PlanFoundation{Title: f.Title, Criteria: orEmpty(f.Criteria), Reason: f.Reason, Tickets: orEmpty(f.Tickets),
		Surfaces: orEmpty(f.Surfaces), BuildsOn: f.BuildsOn, Planned: apiParallelism(f.Planned), WithSplit: apiParallelism(f.WithSplit),
		PlannedText: f.PlannedText(), WithSplitText: f.WithSplitText(), Decision: f.Decision, Key: f.Key}
}

func apiParallelism(par plan.Parallelism) api.Parallelism {
	return api.Parallelism{Tickets: par.Tickets, Chain: orEmpty(par.Chain), Peak: par.Peak, Builders: par.Builders}
}

// foundationOpener opens the server's tracker to file a foundation.
func (b *backend) foundationOpener() func() (foundationTracker, error) {
	return func() (foundationTracker, error) {
		if b.cfg.Tracker == nil {
			return nil, errors.New("this server has no tracker")
		}
		tr, err := b.cfg.Tracker()
		if err != nil {
			return nil, err
		}
		ft, ok := tr.(foundationTracker)
		if !ok {
			return nil, errors.New("the tracker cannot file tickets and rewrite their criteria")
		}
		return ft, nil
	}
}
