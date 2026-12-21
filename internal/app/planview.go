package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Events a person's decision on a plan records, under planSubject. Their
// body is a planDecided.
const (
	EventPlanApproved = "plan_approved"
	EventPlanRejected = "plan_rejected"
	planSubject       = "plan"
)

type planDecided struct {
	By     string `json:"by"`
	Reason string `json:"reason,omitempty"`
}

// planStanding is where a run's plan stands, who rejected it and why when
// someone did, and why it is superseded when it is.
type planStanding struct {
	state      string
	rejected   planDecided
	superseded string
}

// DefaultPlanAge is how long a plan waits for approval before it is
// superseded, unless a server sets its own. afm plan --approve and afm run
// outside a server use it.
const DefaultPlanAge = 7 * 24 * time.Hour

// supersededBy says why an unapproved plan of a planned run no longer waits
// for a person: afm recorded it superseded (as when a person dismissed it),
// a later plan for its epic and repository or holding any of its tickets
// was made, whatever became of that one, or it is older than age at now.
// "" when it still waits. afm run never builds a superseded plan.
func supersededBy(ctx context.Context, st *store.Store, r store.Run, saved store.Plan, now time.Time, age time.Duration) (string, error) {
	seen, err := st.ListSubjectEvents(ctx, r.ID, planSubject, EventPlanSuperseded)
	if err != nil {
		return "", err //nolint:wrapcheck // store errors say what failed
	}
	if len(seen) > 0 {
		return seen[0].Body, nil
	}
	later, err := st.LaterPlan(ctx, r)
	if err == nil {
		return fmt.Sprintf("replaced by run %d's plan", later.ID), nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return "", err //nolint:wrapcheck // store errors say what failed
	}
	id, err := laterPlanOfTickets(ctx, st, saved)
	if err != nil || id != 0 {
		return fmt.Sprintf("replaced by run %d's plan", id), err
	}
	if now.Sub(saved.CreatedAt) > age {
		return "waited more than " + days(age) + " for approval", nil
	}
	return "", nil
}

// laterPlanOfTickets is the newest later run whose plan holds any ticket
// saved holds, of any epic, as when one run was started with a ticket's key
// and the next with its epic's; zero when none does.
func laterPlanOfTickets(ctx context.Context, st *store.Store, saved store.Plan) (int64, error) {
	mine, err := planKeys(saved)
	if err != nil || len(mine) == 0 {
		return 0, err
	}
	later, err := st.PlansAfter(ctx, saved.RunID)
	if err != nil {
		return 0, err //nolint:wrapcheck // store errors say what failed
	}
	for _, p := range later {
		keys, err := planKeys(p)
		if err != nil {
			return 0, err
		}
		if slices.ContainsFunc(keys, func(k string) bool { return slices.Contains(mine, k) }) {
			return p.RunID, nil
		}
	}
	return 0, nil
}

// planKeys are the tickets a saved plan holds.
func planKeys(saved store.Plan) ([]string, error) {
	p, err := plan.Load(saved.Body)
	if err != nil {
		return nil, fmt.Errorf("read run %d's plan: %w", saved.RunID, err)
	}
	keys := slices.Clone(p.Picked)
	for _, t := range p.Tickets {
		keys = append(keys, t.Key)
	}
	return keys, nil
}

// planAge is how long this server's plans wait for approval.
func (b *backend) planAge() time.Duration {
	return cmp.Or(b.cfg.PlanAge, DefaultPlanAge)
}

// planState says where a run's saved plan stands. A plan waits only until
// it is superseded (see supersededBy).
func (b *backend) planState(ctx context.Context, r store.Run, saved store.Plan) (planStanding, error) {
	if saved.Approved() {
		return planStanding{state: api.PlanApproved}, nil
	}
	evs, err := b.st.ListSubjectEvents(ctx, r.ID, planSubject, EventPlanRejected)
	if err != nil {
		return planStanding{}, err //nolint:wrapcheck // store errors say what failed
	}
	if len(evs) > 0 {
		var d planDecided
		if err := json.Unmarshal([]byte(evs[len(evs)-1].Body), &d); err != nil {
			return planStanding{}, fmt.Errorf("read run %d's plan rejection: %w", r.ID, err)
		}
		return planStanding{state: api.PlanRejected, rejected: d}, nil
	}
	if r.State != store.RunPlanned {
		return planStanding{state: api.PlanClosed}, nil
	}
	why, err := supersededBy(ctx, b.st, r, saved, b.now(), b.planAge())
	if err != nil {
		return planStanding{}, err
	}
	if why != "" {
		return planStanding{state: api.PlanSuperseded, superseded: why}, nil
	}
	return planStanding{state: api.PlanWaiting}, nil
}

func (b *backend) now() time.Time {
	if b.cfg.Now == nil {
		return time.Now()
	}
	return b.cfg.Now()
}

// days says an age in whole days, or in hours when under two days.
func days(d time.Duration) string {
	if d < 48*time.Hour {
		return fmt.Sprintf("%d hours", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

// RunPlan is a run's plan laid out for the plan page, with the architect's
// decisions and where the plan stands. A plan not recorded yet is shown as
// far as it got (see unsavedPlan), never as not found.
func (b *backend) RunPlan(ctx context.Context, ref api.RunRef) (api.PlanView, error) {
	r, err := b.run(ctx, ref)
	if err != nil {
		return api.PlanView{}, err
	}
	saved, err := b.st.GetPlan(ctx, r.ID)
	if errors.Is(err, store.ErrNotFound) {
		return b.unsavedPlan(ctx, r)
	}
	if err != nil {
		return api.PlanView{}, apiErr(err)
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return api.PlanView{}, fmt.Errorf("read run %d's plan: %w", r.ID, err)
	}
	st, err := b.planState(ctx, r, saved)
	if err != nil {
		return api.PlanView{}, err
	}
	ds, err := b.st.ListDecisions(ctx, r.ID)
	if err != nil {
		return api.PlanView{}, err //nolint:wrapcheck // store errors say what failed
	}
	v := planView(p, ds)
	if v.Run, err = b.fullRun(ctx, r); err != nil {
		return api.PlanView{}, err
	}
	builders, _, err := b.allowedAgents(ctx, r.ID)
	if err != nil {
		return api.PlanView{}, err
	}
	// Limits count per machine: each online worker serving this server
	// adds its slots to the conductor's builders.
	workers, err := b.onlineWorkerSlots(ctx, b.workerServer())
	if err != nil {
		return api.PlanView{}, err
	}
	par := p.Parallelism(capacity.TotalSlots(builders, workers))
	v.Parallelism = &api.Parallelism{Tickets: par.Tickets, Chain: orEmpty(par.Chain), Peak: par.Peak, Builders: par.Builders}
	v.Foundation, v.ChainStands = planFoundation(p), p.ChainStands
	// A pack that no longer loads costs the page only this list.
	if pk, err := b.runPack(ctx, r); err != nil {
		b.cfg.Log.Warn("read the pack of a run's plan for its builder_deny", "run", r.ID, "err", err)
	} else {
		v.BuilderDeny = repoDeny(pk, runRepos(r, p))
	}
	v.State, v.CreatedAt = st.state, saved.CreatedAt
	v.RejectedBy, v.RejectReason, v.Superseded = st.rejected.By, st.rejected.Reason, st.superseded
	if v.Timeline, err = b.planTimeline(ctx, r.ID); err != nil {
		return api.PlanView{}, err
	}
	if saved.Approved() {
		at := saved.ApprovedAt
		v.ApprovedBy, v.ApprovedAt = saved.ApprovedBy, &at
	}
	return v, nil
}

// ApprovePlan approves a waiting plan, as afm plan --approve does, then
// starts its run with the options it was made with, unless it was made
// approve only. A run that cannot start says why on the plan's timeline;
// one whose options could not be kept is not started, and the approval
// answers with that error. From the approval on, the work is on the
// server's own context, so a request that ends early cannot cut it short.
func (b *backend) ApprovePlan(ctx context.Context, ref api.RunRef, by string) (api.PlanView, error) {
	return b.ApprovePlanSplit(ctx, ref, by, "")
}

// ApprovePlanSplit approves a waiting plan as ApprovePlan does, first
// splitting out its proposed foundation or declining it, as split says.
// A plan whose proposal waits is refused unless split says.
func (b *backend) ApprovePlanSplit(ctx context.Context, ref api.RunRef, by, split string) (api.PlanView, error) {
	// One approval at a time, so two clicks cannot start the run twice.
	b.approveMu.Lock()
	defer b.approveMu.Unlock()
	r, err := b.waitingRun(ctx, ref)
	if err != nil {
		return api.PlanView{}, err
	}
	ctx = context.WithoutCancel(ctx)
	if _, err := decideFoundation(ctx, b.st, b.foundationOpener(), r, split); err != nil {
		return api.PlanView{}, apiErr(err)
	}
	if err := b.takePlanned(ctx, r.ID); err != nil {
		return api.PlanView{}, err
	}
	if err := b.st.ApprovePlan(ctx, r.ID, by); err != nil {
		return api.PlanView{}, apiErr(err)
	}
	if err := b.decided(ctx, r.ID, EventPlanApproved, planDecided{By: by}); err != nil {
		return api.PlanView{}, err
	}
	if _, err := b.startApproved(ctx, r); errors.Is(err, errOptionsNotKept) {
		return api.PlanView{}, fmt.Errorf("approved the plan for run %d, but %w", r.ID, err)
	} else if err != nil {
		b.cfg.Log.Error("start an approved plan's run", "run", r.ID, "err", err)
	}
	return b.RunPlan(ctx, api.RunRef(r.ID))
}

// RejectPlan rejects a waiting plan: its run stops, so afm run never builds
// it, and the rejection says who and why. A new plan is made with afm plan.
func (b *backend) RejectPlan(ctx context.Context, ref api.RunRef, by, reason string) (api.PlanView, error) {
	r, err := b.waitingRun(ctx, ref)
	if err != nil {
		return api.PlanView{}, err
	}
	// The rejection is recorded first: a run stopped without it would read
	// as closed, not rejected.
	if err := b.decided(ctx, r.ID, EventPlanRejected, planDecided{By: by, Reason: reason}); err != nil {
		return api.PlanView{}, err
	}
	if err := b.st.SetRunState(ctx, r.ID, store.RunStopped); err != nil {
		return api.PlanView{}, apiErr(err)
	}
	return b.RunPlan(ctx, api.RunRef(r.ID))
}

// DismissPlan marks a waiting plan superseded, saying who dismissed it and
// why: it waits on nobody and is never built, and stays in the run's
// history. Its run stays planned, as a plan replaced by a later one does.
func (b *backend) DismissPlan(ctx context.Context, ref api.RunRef, by, reason string) (api.PlanView, error) {
	r, err := b.waitingRun(ctx, ref)
	if err != nil {
		return api.PlanView{}, err
	}
	why := "dismissed by " + by
	if reason = strings.TrimSpace(reason); reason != "" {
		why += ": " + reason
	}
	if err := b.event(ctx, r.ID, EventPlanSuperseded, planSubject, why); err != nil {
		return api.PlanView{}, err
	}
	return b.RunPlan(ctx, api.RunRef(r.ID))
}

// waitingRun is the run ref names when its plan waits for a person, or an
// error wrapping api.ErrConflict that says where the plan stands.
func (b *backend) waitingRun(ctx context.Context, ref api.RunRef) (store.Run, error) {
	r, err := b.run(ctx, ref)
	if err != nil {
		return store.Run{}, err
	}
	saved, err := b.st.GetPlan(ctx, r.ID)
	if err != nil {
		return store.Run{}, apiErr(err)
	}
	st, err := b.planState(ctx, r, saved)
	if err != nil {
		return store.Run{}, err
	}
	if st.state != api.PlanWaiting {
		return store.Run{}, fmt.Errorf("the plan for run %d is %s, so it no longer waits for a person: %w", r.ID, st.state, api.ErrConflict)
	}
	return r, nil
}

func (b *backend) decided(ctx context.Context, runID int64, kind string, d planDecided) error {
	body, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("record %s: %w", kind, err)
	}
	return b.event(ctx, runID, kind, planSubject, string(body))
}

// planTimeline is what happened to a run's plan, oldest first: who approved
// or rejected it and why, and when afm noticed it was superseded.
func (b *backend) planTimeline(ctx context.Context, runID int64) ([]api.PlanStep, error) {
	evs, err := b.st.ListSubjectEvents(ctx, runID, planSubject, EventPlanApproved, EventPlanRejected, EventPlanSuperseded, EventPlanStartFailed)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	steps := make([]api.PlanStep, 0, len(evs))
	for _, e := range evs {
		text, err := planStepText(e.Kind, e.Body)
		if err != nil {
			return nil, fmt.Errorf("read run %d's %s: %w", runID, e.Kind, err)
		}
		steps = append(steps, api.PlanStep{At: e.CreatedAt, Kind: e.Kind, Text: text})
	}
	return steps, nil
}

// planStepText says what one plan event was, from its kind and body.
func planStepText(kind, body string) (string, error) {
	switch kind {
	case EventPlanSuperseded:
		return body, nil
	case EventPlanStartFailed:
		return "could not start its run: " + body, nil
	}
	var d planDecided
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		return "", err //nolint:wrapcheck // the caller names the event
	}
	if kind != EventPlanRejected {
		return "approved by " + d.By, nil
	}
	if d.Reason == "" {
		return "rejected by " + d.By, nil
	}
	return "rejected by " + d.By + ": " + d.Reason, nil
}

// planView lays out a saved plan: its tickets in build order, and the rest
// as the plan has them.
func planView(p plan.Plan, ds []store.Decision) api.PlanView {
	var v api.PlanView
	v.SurfacesFrom, v.SurfaceMap = p.SurfacesFrom, p.SurfaceMap
	for _, s := range p.Surfaces {
		v.Surfaces = append(v.Surfaces, api.PlanSurface{Name: p.ShowSurface(s), Paths: s.Paths, Contract: s.Contract, Owner: s.Owner, Additive: s.Additive, Docs: s.IsDocs(),
			Design: s.IsDesign(), Symbols: s.Symbols, SharedAppend: s.SharedAppend, Learned: s.Learned})
	}
	for _, key := range p.Order {
		e, ok := p.Ticket(key)
		if !ok {
			continue
		}
		v.Tickets = append(v.Tickets, api.PlanTicket{Key: e.Key, Title: e.Title, Project: e.Project, Repo: e.Repo, RepoWhy: e.RepoWhy,
			Role: e.Role, Size: e.Size, Ready: e.Ready(),
			DependsOn: e.DependsOn, BuildsOn: e.BuildsOn, Produces: e.Produces, Consumes: e.Consumes,
			WaitsForTickets: e.WaitsForTickets, WaitsForContracts: e.WaitsForContracts, BuildsOnBase: e.BuildsOnBase,
			Waits: p.Waits(e.Key), Branch: e.Branch, PRTitle: e.PRTitle})
	}
	if n := p.Naming; n != nil {
		v.Naming = &api.PlanNaming{Branch: api.NameRule(n.Branch), Title: api.NameRule(n.Title), Commit: api.NameRule(n.Commit), Note: n.Note}
	}
	for _, cs := range p.ConflictSets {
		v.ConflictSets = append(v.ConflictSets, api.ConflictSet{Surface: cs.Shown(), Tickets: cs.Tickets, Things: cs.Things, Why: cs.Why})
	}
	v.ContractCycles = p.ContractCycles()
	v.OrderLinks, v.OrderDisagrees = planOrderLinks(p)
	for _, h := range p.HeldTickets {
		v.Held = append(v.Held, api.HeldTicket{Ticket: h.Key, Reason: h.Reason})
	}
	v.Splits, v.RepoDetails = planSplits(p), planRepoDetails(p)
	for _, r := range p.Repos {
		v.Repos = append(v.Repos, r.GitHubRepo)
		if r.Project != "" {
			if v.RepoProjects == nil {
				v.RepoProjects = map[string]string{}
			}
			v.RepoProjects[r.GitHubRepo] = r.Project
		}
	}
	v.Picked = p.Picked
	for _, h := range p.LeftOut {
		v.LeftOut = append(v.LeftOut, api.HeldTicket{Ticket: h.Key, Reason: h.Reason})
	}
	for _, d := range ds {
		v.Decisions = append(v.Decisions, toDecision(d))
	}
	return v
}

// planOrderLinks are the tracker links written for the plan's order, and
// the orders a tracker link runs against, as the plan page shows them.
func planOrderLinks(p plan.Plan) ([]api.PlanOrderLink, []string) {
	var links []api.PlanOrderLink
	for _, o := range p.OrderLinks {
		links = append(links, api.PlanOrderLink{Link: o.Link(), Why: o.Why, Error: o.Error})
	}
	var disagrees []string
	for _, o := range p.OrderDisagrees {
		disagrees = append(disagrees, o.Disagreement())
	}
	return links, disagrees
}

// planSplits are the plan's splits as the plan page shows them.
func planSplits(p plan.Plan) []api.PlanSplit {
	var out []api.PlanSplit
	for _, s := range p.Splits {
		ps := api.PlanSplit{Ticket: s.Key, Title: s.Title, Reason: s.Reason,
			Contract: api.PlanContract{Surface: s.Contract.Ref(), Producer: s.Contract.Producer, Path: s.Contract.Path, Text: s.Contract.Text}}
		for _, pt := range s.Parts {
			ps.Parts = append(ps.Parts, api.PlanSplitPart{Ticket: pt.Key, Repo: pt.Repo, Title: pt.Title, Criteria: pt.Criteria})
		}
		out = append(out, ps)
	}
	return out
}

// planRepoDetails are the plan's repos with what the architect read of
// each: its name, what it holds, its stack, base and project.
func planRepoDetails(p plan.Plan) []api.PlanRepo {
	var out []api.PlanRepo
	for _, r := range p.Repos {
		out = append(out, api.PlanRepo{Repo: r.GitHubRepo, Name: r.Name, Description: r.Description, Stack: r.Stack,
			Base: cmp.Or(r.Base, p.RepoBases[r.GitHubRepo]), Project: r.Project})
	}
	return out
}

func toDecision(d store.Decision) api.PlanDecision {
	return api.PlanDecision{ID: d.ID, Kind: d.Kind, Question: d.Question, Answer: d.Answer, Reason: d.Reason,
		Tickets: d.Tickets, At: d.CreatedAt}
}
