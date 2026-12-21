package plan

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Move builds t, a ticket of plan pl, in t.Repo instead, as a person set it
// before approving: the architect classifies it again against that repo's
// surfaces and the other repos' contracts, its old edges are dropped, and
// the plan is derived again and recorded. A ticket held for its repo is
// planned, and the question asking its repo is answered with t.Repo, as by
// picked it, and marked applied, so no run holds the ticket for it. pl's
// surfaces, maps, naming and bases are kept; a repo with no surfaces in the
// plan offers only the other repos' contracts.
func (p *Planner) Move(ctx context.Context, pl Plan, t Ticket, by string) (Plan, error) {
	if !slices.ContainsFunc(p.repos(), func(r Repo) bool { return r.GitHubRepo == t.Repo }) {
		return Plan{}, fmt.Errorf("move %s: the run does not hold %s (it holds %s)", t.Key, t.Repo, strings.Join(p.repoNames(), ", "))
	}
	_, planned := pl.Ticket(t.Key)
	_, held := pl.Held(t.Key)
	if !planned && !held {
		return Plan{}, fmt.Errorf("move %s: the plan has no such ticket", t.Key)
	}
	others := make([]Ticket, 0, len(pl.Tickets))
	for _, e := range pl.Tickets {
		if e.Key != t.Key {
			others = append(others, e.Ticket)
		}
	}
	c, err := p.classify(ctx, pl.Surfaces, append(slices.Clone(others), t), t)
	if err != nil {
		return Plan{}, fmt.Errorf("move %s: %w", t.Key, err)
	}
	if err := p.graph.UnlinkTicketSurfaces(ctx, p.cfg.RunID, t.Key); err != nil {
		return Plan{}, fmt.Errorf("move %s: %w", t.Key, err)
	}
	tickets := append(others, c)
	frozen, err := p.frozen(ctx, pl.Surfaces, tickets)
	if err != nil {
		return Plan{}, err
	}
	out := Derive(pl.Surfaces, tickets, frozen)
	keepApproved(&out, pl)
	out.HeldTickets = slices.DeleteFunc(slices.Clone(pl.HeldTickets), func(h HeldTicket) bool { return h.Key == t.Key })
	if err := p.nameMoved(ctx, &out, t.Repo); err != nil {
		return Plan{}, err
	}
	if err := p.record(ctx, out); err != nil {
		return Plan{}, err
	}
	if err := p.settleRepoQuestions(ctx, t.Key, t.Repo, by); err != nil {
		return Plan{}, err
	}
	return out, nil
}

// settleRepoQuestions closes this run's questions asking which repo key is
// built in: an open one is answered with repo as by picked it, and each is
// marked applied, since the plan now builds the ticket there. Other
// questions holding the ticket are left for a person.
func (p *Planner) settleRepoQuestions(ctx context.Context, key, repo, by string) error {
	ds, err := p.graph.TicketPersonDecisions(ctx, key)
	if err != nil {
		return fmt.Errorf("move %s: %w", key, err)
	}
	for _, d := range ds {
		if d.RunID != p.cfg.RunID || !d.AppliedAt.IsZero() {
			continue
		}
		if q, ok := RepoQuestionTicket(d); !ok || q != key {
			continue
		}
		if d.State == store.PersonDecisionOpen {
			choice, note := repoChoice(d, repo)
			if _, err := decision.Answer(ctx, p.graph, d.ID, choice, note, by, decision.ViaAfm); err != nil {
				return fmt.Errorf("move %s: answer decision %d: %w", key, d.ID, err)
			}
		}
		if err := p.graph.MarkPersonDecisionApplied(ctx, d.ID); err != nil {
			return fmt.Errorf("move %s: %w", key, err)
		}
	}
	return nil
}

// repoChoice is the option of repo question d that names repo, and a note
// when none does, as when the run holds more repos than a question offers.
func repoChoice(d store.PersonDecision, repo string) (string, string) {
	if i := slices.Index(d.Options, repo); i >= 0 {
		return strconv.Itoa(i + 1), ""
	}
	return strconv.Itoa(max(d.Recommended, 1)), "built in " + repo + " instead, set on the plan page"
}

// nameMoved reads the naming of repo, a ticket's new repo, when the plan
// has none for it yet, then names every ticket again.
func (p *Planner) nameMoved(ctx context.Context, pl *Plan, repo string) error {
	r := p.repoOf(Ticket{Repo: repo})
	_, kept := pl.RepoNaming[repo]
	if r.GitHubRepo != p.cfg.GitHubRepo && !kept {
		n, err := p.naming(ctx, r.Dir)
		if err != nil {
			return err
		}
		if pl.RepoNaming == nil {
			pl.RepoNaming = map[string]Naming{}
		}
		pl.RepoNaming[repo] = n
	}
	nameTickets(pl)
	return nil
}
