package plan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/reference"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// How a ticket may relate to a surface, as the architect is asked it.
const relNeither = "neither"

var relations = []string{store.RelProduces, store.RelConsumes, relNeither}

// Graph is where the plan graph is kept, and where a question for a person
// is filed. *store.Store is one.
type Graph interface {
	SaveSurface(ctx context.Context, sf store.Surface) error
	LinkTicketSurface(ctx context.Context, ts store.TicketSurface) error
	FrozenContract(ctx context.Context, runID int64, surface string) (store.ContractVersion, error)
	SavePlan(ctx context.Context, runID int64, body string) error
	UnlinkTicketSurfaces(ctx context.Context, runID int64, ticket string) error
	// For closing the question asking a moved ticket's repo.
	TicketPersonDecisions(ctx context.Context, key string) ([]store.PersonDecision, error)
	MarkPersonDecisionApplied(ctx context.Context, id int64) error
	decision.Store
}

// PlannerConfig names the run being planned, its epic (empty for a plan of
// picked tickets) and the repo it builds. Home
// is the operator's home, whose .claude/CLAUDE.md the architect reads for
// naming shapes too; empty reads none. Pack is the pack's shapes, which
// apply where CLAUDE.md states none. Picked and LeftOut are kept with a
// plan of picked tickets: the keys picked, and those not planned and why.
type PlannerConfig struct {
	RunID int64
	Epic  string
	Repo  string
	// GitHubRepo is the run's own repo, owner/name, where a surface the map
	// gives no repo is kept; empty leaves such surfaces without one.
	GitHubRepo string
	// OtherRepos are the run's repos besides GitHubRepo, each with its
	// clone; none for a plan of one repo. With them, each repo keeps its
	// own surface map and naming.
	OtherRepos []Repo
	// Project is the kept project the run's own repo's options come from,
	// recorded with a plan of several repos; empty records none.
	Project string
	// NoPack says the run is planned without a pack, so a check no
	// workflow runs on pull requests is named on Project.
	NoPack bool
	// Name, Description and Stack say what the run's own repo is called,
	// what it holds and what it is built with, as OtherRepos' do.
	Name        string
	Description string
	Stack       string
	// Filer, when set, files the tickets a split makes, under Team in
	// ReadyState; without one the architect is not offered a split.
	Filer      TicketFiler
	Team       string
	ReadyState string
	// Splits are splits an earlier plan made and recorded. Each one with a
	// part among the tickets planned is kept in this plan as if made now:
	// its contract surface, its parts' sides of it, and shown for approval.
	Splits []Split
	// Base is the run's own repo's base branch, recorded with the plan.
	Base    string
	Home    string
	Pack    naming.Shapes
	Picked  []string
	LeftOut []HeldTicket
	// TakesEpic is recorded with the plan: its run takes tickets filed under
	// the epic after planning.
	TakesEpic bool
	// References are the pack's reference repos, copied read-only under
	// ReferenceRoot for the architect to read; with no root none are made.
	References    []reference.Repo
	ReferenceRoot string
	// Now is the time a reference check's hold says it checked at; nil
	// is the clock.
	Now func() time.Time
	// SharedAppend are the pack's files every ticket appends to, as globs:
	// a surface of only such files never holds tickets apart.
	SharedAppend []string
	// Record is what earlier runs of the repo showed about the holds their
	// plans made, which this plan learns from.
	Record []PairOutcome
	// SurfaceRecord is what earlier merges of the repo showed about the
	// surfaces their tickets claimed, which this plan learns from.
	SurfaceRecord []SurfaceOutcome
	// Builders is the cap of builders the run will start with, 0 for none,
	// and FoundationChain how long a chain may grow, 0 for
	// DefaultFoundationChain, before the architect looks for shared new
	// design to split out. DeclinedFoundations are the ticket
	// sets whose proposed foundation the operator declined, never proposed
	// again.
	Builders            int
	FoundationChain     int
	DeclinedFoundations [][]string
}

// Planner places a run's tickets in the plan graph.
type Planner struct {
	arch  *Architect
	graph Graph
	cfg   PlannerConfig
	refs  map[string][]reference.Checked // each ticket's reference copies
	// edges are each split part's side of its split's contract, which
	// classify sets rather than asks.
	edges map[string]splitEdge
}

// NewPlanner returns a planner for one run.
func NewPlanner(arch *Architect, graph Graph, cfg PlannerConfig) (*Planner, error) {
	switch {
	case cfg.RunID <= 0:
		return nil, errors.New("planner: a run is required")
	case cfg.Repo == "":
		return nil, errors.New("planner: a repo is required")
	case len(cfg.OtherRepos) > 0 && cfg.GitHubRepo == "":
		return nil, errors.New("planner: a plan of several repos needs the run's own GitHub repo")
	}
	return &Planner{arch: arch, graph: graph, cfg: cfg}, nil
}

// Plan places each ticket in one of the run's repos, reads or asks for the
// surface map, has the architect classify each ticket, derives the plan
// graph, and records it: the surfaces and each ticket's edges in the store,
// so the scheduler holds consumers until their contract is frozen, and the
// whole plan for a person to approve. A ticket the architect cannot place
// or classify is held for a person; the rest are planned.
// Each step is recorded as it starts and each ticket once placed, so the
// plan can be shown while it is made (see ReadProgress).
func (p *Planner) Plan(ctx context.Context, tickets []Ticket) (Plan, error) {
	tickets, held, splits, err := p.placeAll(ctx, tickets)
	if err != nil {
		return Plan{}, err
	}
	splits = append(earlierSplits(p.cfg.Splits, tickets), splits...)
	p.edges = splitEdges(splits)
	total := len(tickets) + len(held)
	tickets, unread, err := p.checkReferences(ctx, tickets)
	if err != nil {
		return Plan{}, err
	}
	for _, h := range unread {
		if err := p.planned(ctx, Planned{Key: h.Key, Held: h.Reason}); err != nil {
			return Plan{}, err
		}
	}
	held = append(held, unread...)
	if err := p.asking(ctx, total, fmt.Sprintf("Which shared surfaces do the %d tickets touch?", len(tickets))); err != nil {
		return Plan{}, err
	}
	found, err := p.surfaces(ctx, tickets)
	if err != nil {
		return Plan{}, err
	}
	surfaces := append(found.surfaces, splitSurfaces(found.surfaces, splits)...)
	surfaces = LearnSurfaces(Learn(MarkSharedAppend(surfaces, p.cfg.SharedAppend), p.cfg.Record), p.cfg.SurfaceRecord)
	for _, s := range surfaces {
		sf := storedSurface(p.cfg.RunID, s)
		if err := p.graph.SaveSurface(ctx, sf); err != nil {
			return Plan{}, fmt.Errorf("plan: %w", err)
		}
	}
	planned, unclassified, err := p.classifyAll(ctx, total, surfaces, tickets)
	if err != nil {
		return Plan{}, err
	}
	held = append(held, unclassified...)
	frozen, err := p.frozen(ctx, surfaces, planned)
	if err != nil {
		return Plan{}, err
	}
	pl := Derive(surfaces, planned, frozen)
	pl.SurfacesFrom, pl.SurfaceMap, pl.SurfaceMaps = found.from, found.path, found.repoMaps
	pl.HeldTickets, pl.Splits, pl.SharedAppend = held, splits, p.cfg.SharedAppend
	pl.Picked, pl.LeftOut, pl.TakesEpic = pickedWithParts(p.cfg.Picked, splits), p.cfg.LeftOut, p.cfg.TakesEpic
	if p.cfg.NoPack {
		pl.LocalOnlyProject = p.cfg.Project
	}
	if err := p.nameAll(ctx, &pl); err != nil {
		return Plan{}, err
	}
	p.bases(&pl)
	if err := p.proposeAndRecord(ctx, &pl, tickets); err != nil {
		return Plan{}, err
	}
	return pl, nil
}

// proposeAndRecord has the architect propose a foundation for pl when its
// chain comes from shared new design, then records it.
func (p *Planner) proposeAndRecord(ctx context.Context, pl *Plan, tickets []Ticket) error {
	if err := p.foundation(ctx, pl, tickets); err != nil {
		return err
	}
	return p.record(ctx, *pl)
}

// placeAll places each ticket in one of the run's repos, as place does,
// recording the question while it is asked and each ticket held.
func (p *Planner) placeAll(ctx context.Context, tickets []Ticket) ([]Ticket, []HeldTicket, []Split, error) {
	if p.multi() {
		if err := p.asking(ctx, len(tickets), "Which of the run's repos is each ticket built in?"); err != nil {
			return nil, nil, nil, err
		}
	}
	placed, held, splits, err := p.place(ctx, tickets, true)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, h := range held {
		if err := p.planned(ctx, Planned{Key: h.Key, Held: h.Reason}); err != nil {
			return nil, nil, nil, err
		}
	}
	return placed, held, splits, nil
}

// pickedWithParts is a plan of picked tickets' keys with each split's parts
// added, so its run lists them; a project's plan picks none.
func pickedWithParts(picked []string, splits []Split) []string {
	if len(picked) == 0 {
		return picked
	}
	out := slices.Clone(picked)
	for _, s := range splits {
		for _, pt := range s.Parts {
			if !slices.Contains(out, pt.Key) {
				out = append(out, pt.Key)
			}
		}
	}
	return out
}

// classifyAll classifies each ticket in turn, recording each question as it
// is asked and each ticket once placed, of a plan of total tickets. Those
// the architect could not classify are held for a person.
func (p *Planner) classifyAll(ctx context.Context, total int, surfaces []Surface, tickets []Ticket) ([]Ticket, []HeldTicket, error) {
	var planned []Ticket
	var held []HeldTicket
	for _, t := range tickets {
		if err := p.asking(ctx, total, classifyQuestion(t.Key)); err != nil {
			return nil, nil, err
		}
		c, err := p.classify(ctx, surfaces, tickets, t)
		if errors.Is(err, ErrNeedsPerson) {
			h := HeldTicket{Key: t.Key, Reason: "the architect could not classify it, so a person was asked"}
			held = append(held, h)
			if err := p.planned(ctx, Planned{Key: h.Key, Held: h.Reason}); err != nil {
				return nil, nil, err
			}
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		planned = append(planned, c)
		if err := p.planned(ctx, Planned{Key: c.Key, Repo: c.Repo, RepoWhy: c.RepoWhy, Produces: c.Produces, Consumes: c.Consumes, Size: c.Size, BuildsOn: c.BuildsOn}); err != nil {
			return nil, nil, err
		}
	}
	return planned, held, p.asking(ctx, total, "")
}

func classifyQuestion(key string) string {
	return fmt.Sprintf("How does %s relate to each shared surface, what size is it, and which tickets does it build on?", key)
}

// bases records each repo's base branch in the plan, so the run builds on
// what a person approved.
func (p *Planner) bases(pl *Plan) {
	pl.Base = p.cfg.Base
	if p.multi() {
		pl.Repos = p.repos()
		pl.Repos[0].Base = p.cfg.Base
	}
	for _, r := range p.cfg.OtherRepos {
		if r.Base == "" {
			continue
		}
		if pl.RepoBases == nil {
			pl.RepoBases = map[string]string{}
		}
		pl.RepoBases[r.GitHubRepo] = r.Base
	}
}

// surfaceMap is the plan's surface map, where it came from and its file: a
// map kept for these very tickets, or else one the architect proposes for
// them, kept in the repo to be reviewed with the plan. A map kept for other
// tickets, or another epic, is never reused: its surfaces say nothing about
// these tickets, and classifying against them would put colliding tickets
// side by side.
// dir is the repo's clone; archDir is where the architect's turn runs, empty
// for its own repo.
func (p *Planner) surfaceMap(ctx context.Context, dir, archDir string, tickets []Ticket) ([]Surface, string, string, error) {
	keys := make([]string, len(tickets))
	for i, t := range tickets {
		keys[i] = t.Key
	}
	maps, err := ReadSurfaceMaps(dir)
	if err != nil {
		return nil, "", "", err
	}
	if m, ok := FindSurfaceMap(maps, p.cfg.Epic, keys); ok {
		return m.Surfaces, SurfacesFromFile, m.Path, nil
	}
	surfaces, err := p.arch.ProposeRepoSurfaces(ctx, archDir, tickets)
	if err != nil {
		return nil, "", "", err
	}
	path, err := WriteSurfaceMap(dir, SurfaceMap{Epic: p.cfg.Epic, Tickets: keys, Surfaces: surfaces})
	if err != nil {
		return nil, "", "", err
	}
	return surfaces, SurfacesFromArchitect, path, nil
}

// placeSurfaces puts each surface the map gives no repo in the run's own
// repo, where the store keeps it, when the tickets span several repos, so
// the plan names it repo:name like the rest. A plan of one repo is left as
// the map has it. surfaces is not changed.
func (p *Planner) placeSurfaces(surfaces []Surface, tickets []Ticket) []Surface {
	if p.cfg.GitHubRepo == "" || !multiRepo(surfaces, tickets) {
		return surfaces
	}
	out := slices.Clone(surfaces)
	for i := range out {
		if out[i].Repo == "" {
			out[i].Repo = p.cfg.GitHubRepo
		}
	}
	return out
}

// surfaceChoice names the choice asking how a ticket relates to a surface.
// The prefix keeps every surface apart from the size choice, whatever the
// surface is called: a surface named "size" would otherwise share its key.
func surfaceChoice(name string) string { return "surface:" + name }

// classify asks the architect how t relates to each surface offered it, its
// size, and which of the other tickets being planned it builds on.
func (p *Planner) classify(ctx context.Context, surfaces []Surface, all []Ticket, t Ticket) (Ticket, error) {
	own, contracts := p.offers(surfaces, t)
	edge, split := p.edges[t.Key]
	if split {
		// A split part's side of its contract was settled with the split.
		own = slices.DeleteFunc(own, func(s Surface) bool { return s.Name == edge.produces })
		contracts = slices.DeleteFunc(contracts, func(s Surface) bool { return store.SurfaceRef(s.Repo, s.Name) == edge.consumes })
	}
	choices := make([]Choice, 0, len(own)+len(contracts)+1)
	var list strings.Builder
	for _, s := range own {
		choices = append(choices, Choice{Name: surfaceChoice(s.Name), Options: relations})
		fmt.Fprintf(&list, "- %s: %s\n", s.Name, strings.Join(s.Paths, ", "))
	}
	if len(own) == 0 {
		list.WriteString("- none\n")
	}
	if len(contracts) > 0 {
		list.WriteString("\nContracts of the run's other repos, which it may consume but not produce:\n")
		for _, s := range contracts {
			ref := store.SurfaceRef(s.Repo, s.Name)
			choices = append(choices, Choice{Name: surfaceChoice(ref), Options: []string{store.RelConsumes, relNeither}})
			fmt.Fprintf(&list, "- %s: %s (%s)\n", ref, s.Contract, strings.Join(s.Paths, ", "))
		}
	}
	choices = append(choices, Choice{Name: "size", Options: []string{SizeS, SizeM, SizeL}})
	others, otherList := otherTickets(all, t.Key)
	ctxText := fmt.Sprintf("Ticket %s: %s\n%s\n\nUnfinished blockers: %s\n\nSurfaces:\n%s",
		t.Key, t.Title, t.Description, orNone(t.DependsOn), list.String()) + reference.Brief(p.refs[t.Key])
	rules := "\nA ticket produces a surface it changes and consumes one it only uses. Size is S, M or L." +
		"\nSay a ticket produces a surface only from the code it will touch, and name those files: a guess holds no other ticket back."
	if len(others) > 0 {
		ctxText += "\nOther tickets in this plan:\n" + otherList
		rules += "\nA ticket builds on another when it needs code that ticket adds (its store, migration, CLI or package), " +
			"not only a contract they share: it starts only once that ticket merges. List those in builds_on."
	}
	ans, err := p.arch.Decide(ctx, Question{
		Text:         classifyQuestion(t.Key),
		Context:      ctxText + rules,
		Tickets:      []string{t.Key},
		Choices:      choices,
		BuildsOnFrom: others,
		Holds:        t.Key,
		FilesFor:     surfaceChoices(own),
	})
	if err != nil {
		return Ticket{}, err
	}
	out := Ticket{Key: t.Key, Title: t.Title, Project: t.Project, Repo: t.Repo, RepoWhy: t.RepoWhy, DependsOn: t.DependsOn, ClosedBlockers: t.ClosedBlockers, BuildsOn: ans.BuildsOn, Size: ans.Choices["size"],
		Criteria: CriteriaSum(t.Description), CIQuotes: CIQuotes(t.Description), LocalOnly: LocalOnlyCriteria(t.Description, notOnPR(p.repoOf(t).Dir))}
	for _, s := range own {
		switch ans.Choices[surfaceChoice(s.Name)] {
		case store.RelProduces:
			out.Produces = append(out.Produces, s.Name)
		case store.RelConsumes:
			out.Consumes = append(out.Consumes, s.Name)
		}
	}
	for _, s := range contracts {
		if ref := store.SurfaceRef(s.Repo, s.Name); ans.Choices[surfaceChoice(ref)] == store.RelConsumes {
			out.Consumes = append(out.Consumes, ref)
		}
	}
	out.Guessed = guessed(Ticket{Description: t.Description, Produces: out.Produces}, own, ans.Files)
	switch {
	case edge.produces != "":
		out.Produces = append(out.Produces, edge.produces)
	case edge.consumes != "":
		out.Consumes = append(out.Consumes, edge.consumes)
	}
	return out, nil
}

// otherTickets are the keys of every ticket but key, and a line for each.
func otherTickets(all []Ticket, key string) ([]string, string) {
	var keys []string
	var list strings.Builder
	for _, o := range all {
		if o.Key == key {
			continue
		}
		keys = append(keys, o.Key)
		fmt.Fprintf(&list, "- %s: %s\n", o.Key, o.Title)
	}
	return keys, list.String()
}

func orNone(keys []string) string {
	if len(keys) == 0 {
		return "none"
	}
	return strings.Join(keys, ", ")
}

func (p *Planner) frozen(ctx context.Context, surfaces []Surface, tickets []Ticket) (map[string]bool, error) {
	out := map[string]bool{}
	for _, s := range surfaces {
		_, err := p.graph.FrozenContract(ctx, p.cfg.RunID, store.SurfaceRef(s.Repo, s.Name))
		switch {
		case err == nil:
			out[SurfaceKey(surfaces, tickets, s)] = true
		case !errors.Is(err, store.ErrNotFound):
			return nil, fmt.Errorf("plan: %w", err)
		}
	}
	return out, nil
}

// record stores the plan graph's edges and the plan itself. An edge to a
// surface the ticket's repo has is to that repo's; any other is left to the
// store to find in the one repo that has it.
func (p *Planner) record(ctx context.Context, pl Plan) error {
	return record(ctx, p.graph, p.cfg.RunID, pl)
}

// recorder is what recording a plan needs of the store.
type recorder interface {
	LinkTicketSurface(ctx context.Context, ts store.TicketSurface) error
	SavePlan(ctx context.Context, runID int64, body string) error
}

func record(ctx context.Context, g recorder, runID int64, pl Plan) error {
	for _, e := range pl.Tickets {
		if err := link(ctx, g, runID, pl.Surfaces, e); err != nil {
			return err
		}
	}
	body, err := json.Marshal(pl)
	if err != nil {
		return fmt.Errorf("plan: %w", err)
	}
	if err := g.SavePlan(ctx, runID, string(body)); err != nil {
		return fmt.Errorf("plan: %w", err)
	}
	return nil
}

// link stores e's edges to the surfaces it produces and consumes.
func link(ctx context.Context, g recorder, runID int64, surfaces []Surface, e Entry) error {
	for rel, names := range map[string][]string{store.RelProduces: e.Produces, store.RelConsumes: e.Consumes} {
		for _, s := range names {
			ts := store.TicketSurface{RunID: runID, TicketKey: e.Key, Surface: s, Relation: rel}
			if e.Repo != "" && slices.ContainsFunc(surfaces, func(sf Surface) bool { return sf.Repo == e.Repo && sf.Name == s }) {
				ts.Repo = e.Repo
			}
			if err := g.LinkTicketSurface(ctx, ts); err != nil {
				return fmt.Errorf("plan: %w", err)
			}
		}
	}
	return nil
}

// Load reads a plan the planner saved.
func Load(body string) (Plan, error) {
	var pl Plan
	if err := json.Unmarshal([]byte(body), &pl); err != nil {
		return Plan{}, fmt.Errorf("read plan: %w", err)
	}
	return pl, nil
}
