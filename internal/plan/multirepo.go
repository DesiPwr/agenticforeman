package plan

import (
	"context"
	"strings"
)

// Repo is one of a run's repos besides its own: owner/name and the
// operator's clone of it.
type Repo struct {
	GitHubRepo string `json:"repo"`
	Dir        string `json:"dir"`
	Base       string `json:"base,omitempty"` // its base branch, recorded with the plan
	// Project is the kept project its options come from, where known.
	Project string `json:"project,omitempty"`
	// Name, Description and Stack say what the repo is called, what it
	// holds and what it is built with, as its project gives them: the
	// architect routes each ticket by them.
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Stack       string `json:"stack,omitempty"`
}

// foundSurfaces are a plan's surfaces and where they came from: the one
// map's origin and file in a plan of one repo, and each repo's besides in a
// plan of several.
type foundSurfaces struct {
	surfaces   []Surface
	from, path string
	repoMaps   []RepoMap
}

// multi reports whether the plan holds several repos, each with its own
// surface map and naming.
func (p *Planner) multi() bool { return len(p.cfg.OtherRepos) > 0 }

// repos are the plan's repos, the run's own first.
func (p *Planner) repos() []Repo {
	own := Repo{GitHubRepo: p.cfg.GitHubRepo, Dir: p.cfg.Repo, Project: p.cfg.Project,
		Name: p.cfg.Name, Description: p.cfg.Description, Stack: p.cfg.Stack}
	return append([]Repo{own}, p.cfg.OtherRepos...)
}

// repoOf is the plan's repo ticket t is built in: the one it names, else
// the run's own.
func (p *Planner) repoOf(t Ticket) Repo {
	repos := p.repos()
	for _, r := range repos {
		if strings.EqualFold(r.GitHubRepo, t.Repo) {
			return r
		}
	}
	return repos[0]
}

// surfaces are the plan's surfaces. A plan of one repo has the one map, as
// before. A plan of several keeps a map in each repo with tickets, for that
// repo's tickets alone, proposed by the architect reading that repo, and
// every surface is that repo's.
func (p *Planner) surfaces(ctx context.Context, tickets []Ticket) (foundSurfaces, error) {
	if !p.multi() {
		surfaces, from, path, err := p.surfaceMap(ctx, p.cfg.Repo, "", tickets)
		if err != nil {
			return foundSurfaces{}, err
		}
		return foundSurfaces{surfaces: p.placeSurfaces(surfaces, tickets), from: from, path: path}, nil
	}
	var out foundSurfaces
	for _, r := range p.repos() {
		own := p.ticketsIn(r, tickets)
		if len(own) == 0 {
			continue
		}
		surfaces, m, err := p.repoSurfaces(ctx, r, own)
		if err != nil {
			return foundSurfaces{}, err
		}
		out.surfaces = append(out.surfaces, surfaces...)
		out.repoMaps = append(out.repoMaps, m)
	}
	if len(out.repoMaps) > 0 {
		out.from, out.path = out.repoMaps[0].From, out.repoMaps[0].Path
	}
	return out, nil
}

// ticketsIn are those of tickets built in r.
func (p *Planner) ticketsIn(r Repo, tickets []Ticket) []Ticket {
	var out []Ticket
	for _, t := range tickets {
		if p.repoOf(t).GitHubRepo == r.GitHubRepo {
			out = append(out, t)
		}
	}
	return out
}

// repoSurfaces are r's surfaces for its own tickets, each placed in r
// unless its map names a repo, and where its map came from.
func (p *Planner) repoSurfaces(ctx context.Context, r Repo, own []Ticket) ([]Surface, RepoMap, error) {
	surfaces, from, path, err := p.surfaceMap(ctx, r.Dir, r.Dir, own)
	if err != nil {
		return nil, RepoMap{}, err
	}
	for i := range surfaces {
		if surfaces[i].Repo == "" {
			surfaces[i].Repo = r.GitHubRepo
		}
	}
	return surfaces, RepoMap{Repo: r.GitHubRepo, From: from, Path: path}, nil
}

// offers are the surfaces t is classified against: in a plan of one repo,
// every one; in a plan of several, its own repo's, and apart from them the
// other repos' surfaces with a contract, which it may only consume.
func (p *Planner) offers(surfaces []Surface, t Ticket) (own, contracts []Surface) {
	if !p.multi() {
		return surfaces, nil
	}
	repo := p.repoOf(t).GitHubRepo
	for _, s := range surfaces {
		switch {
		case strings.EqualFold(s.Repo, repo):
			own = append(own, s)
		case s.Contract != "":
			contracts = append(contracts, s)
		}
	}
	return own, contracts
}

// nameAll records the plan's naming and names each ticket by it. A plan of
// several repos reads each repo's CLAUDE.md files for its own shapes: the
// run's own repo's are the plan's Naming, every other repo with tickets
// has its own in RepoNaming.
func (p *Planner) nameAll(ctx context.Context, pl *Plan) error {
	names, err := p.naming(ctx, p.cfg.Repo)
	if err != nil {
		return err
	}
	pl.Naming = &names
	if p.multi() {
		for _, r := range p.cfg.OtherRepos {
			if !p.hasTickets(pl, r) {
				continue
			}
			n, err := p.naming(ctx, r.Dir)
			if err != nil {
				return err
			}
			if pl.RepoNaming == nil {
				pl.RepoNaming = map[string]Naming{}
			}
			pl.RepoNaming[r.GitHubRepo] = n
		}
	}
	nameTickets(pl)
	return nil
}

func (p *Planner) hasTickets(pl *Plan, r Repo) bool {
	for _, e := range pl.Tickets {
		if p.repoOf(e.Ticket).GitHubRepo == r.GitHubRepo {
			return true
		}
	}
	return false
}
