package api

import (
	"fmt"
	"net/http"
	"time"
)

// Where a run's plan stands, as PlanView.State says it.
const (
	PlanWaiting  = "waiting"  // waits for a person to approve or reject it
	PlanApproved = "approved" // a person approved it; its run starts, or afm run starts it
	PlanRejected = "rejected" // a person rejected it; it is never built
	// PlanSuperseded is a plan that waited for a person until a later plan
	// for the same epic and repository, or holding any of its tickets, took
	// its place, a person dismissed it, or it was older than the server's
	// plan age. afm run never builds it.
	PlanSuperseded = "superseded"
	// PlanClosed is a plan whose run left planning without a person
	// approving or rejecting it, such as a planned run that was stopped.
	PlanClosed = "closed"
	// PlanPlanning is a plan the architect is making: PlanView.Progress says
	// how far it has got. PlanFailed is one that failed before it was
	// recorded, PlanView.Error saying why; a new plan is made to go on.
	PlanPlanning = "planning"
	PlanFailed   = "failed"
)

// browserBy is who approves, rejects or answers when neither the call nor
// the browser's sign-in says, as with a browser signed in by an afm ui
// from before sign-ins carried a name.
const browserBy = "afm ui"

// PlanView is a run's plan as the plan page shows it: the surface map, the
// tickets in build order with the surfaces each produces and consumes, the
// conflict sets, the tickets held for a person and the architect's
// decisions with their reasons. Superseded says why a superseded plan
// waits no more, and Timeline is what happened to the plan, oldest first.
// Every list is [] when empty.
type PlanView struct {
	Run          Run           `json:"run"`
	State        string        `json:"state"`
	CreatedAt    time.Time     `json:"created_at"`
	ApprovedBy   string        `json:"approved_by,omitempty"`
	ApprovedAt   *time.Time    `json:"approved_at,omitempty"`
	RejectedBy   string        `json:"rejected_by,omitempty"`
	RejectReason string        `json:"reject_reason,omitempty"`
	Superseded   string        `json:"superseded,omitempty"`
	Timeline     []PlanStep    `json:"timeline"`
	Surfaces     []PlanSurface `json:"surfaces"`
	SurfacesFrom string        `json:"surfaces_from,omitempty"`
	SurfaceMap   string        `json:"surface_map,omitempty"`
	Tickets      []PlanTicket  `json:"tickets"`
	ConflictSets []ConflictSet `json:"conflict_sets"`
	// ContractCycles are the loops of tickets that write contracts for each
	// other, as a person reads them, each naming the ticket afm starts
	// first.
	ContractCycles []string `json:"contract_cycles"`
	// OrderLinks are the blocks links afm wrote in the tracker for the
	// order the plan infers, and OrderDisagrees each order whose tracker
	// link runs the other way, left as it is.
	OrderLinks     []PlanOrderLink `json:"order_links"`
	OrderDisagrees []string        `json:"order_disagrees"`
	Held           []HeldTicket    `json:"held"`
	// Picked is the keys a person picked, for a plan of picked tickets,
	// and LeftOut those of them not planned and why; both [] otherwise.
	Picked    []string       `json:"picked"`
	LeftOut   []HeldTicket   `json:"left_out"`
	Decisions []PlanDecision `json:"decisions"`
	Naming    *PlanNaming    `json:"naming,omitempty"`
	// Repos are the run's repos, owner/name, the run's own first, that a
	// person may move a ticket to while the plan waits; [] in a plan of
	// one repo.
	Repos []string `json:"repos"`
	// RepoProjects name, by owner/name, the kept project each repo's
	// options came from, where the plan recorded one; left out by plans
	// saved before.
	RepoProjects map[string]string `json:"repo_projects,omitempty"`
	// BuilderDeny are, by owner/name, the commands the pack's recipe for
	// each of the run's repos refuses its builders and QA; left out when
	// no recipe refuses any.
	BuilderDeny map[string][]string `json:"builder_deny,omitempty"`
	// RepoDetails are the run's repos, the run's own first, each with its
	// name, what it holds, its stack and base branch, as the architect
	// read them to route the tickets; [] in a plan of one repo.
	RepoDetails []PlanRepo `json:"repo_details"`
	// Splits are the tickets the architect split into one ticket per repo,
	// approved with the plan; [] when none.
	Splits []PlanSplit `json:"splits"`
	// Progress is how far a plan being made, or one that failed, got
	// before it was recorded; nil once it is. Error is why a failed plan
	// failed. CreatedAt is then when planning started.
	Progress *PlanProgress `json:"progress,omitempty"`
	Error    string        `json:"error,omitempty"`
	// Parallelism is how much of the plan builds at once, shown before it
	// is approved; nil while a plan is being made.
	Parallelism *Parallelism `json:"parallelism,omitempty"`
	// Foundation is the architect's proposal to split a foundation ticket
	// out of the plan, so tickets chained on shared new design build at
	// once, and what became of it; nil when none was proposed.
	// ChainStands says why a long chain got none.
	Foundation  *PlanFoundation `json:"foundation,omitempty"`
	ChainStands string          `json:"chain_stands,omitempty"`
}

// How a plan proposing a foundation is approved.
const (
	SplitWith    = "with"
	SplitWithout = "without"
)

// PlanFoundation is a proposed foundation ticket: its title, criteria and
// why, the tickets that would build on it and the line each gains, and
// the plan's shape as planned and with the split, in numbers and in plain
// words. Decision is "accepted" or "declined" once the plan was approved,
// empty while it waits; Key is the foundation's ticket once filed.
type PlanFoundation struct {
	Title         string      `json:"title"`
	Criteria      []string    `json:"criteria"`
	Reason        string      `json:"reason"`
	Tickets       []string    `json:"tickets"`
	Surfaces      []string    `json:"surfaces"`
	BuildsOn      string      `json:"builds_on"`
	Planned       Parallelism `json:"planned"`
	WithSplit     Parallelism `json:"with_split"`
	PlannedText   string      `json:"planned_text"`
	WithSplitText string      `json:"with_split_text"`
	Decision      string      `json:"decision,omitempty"`
	Key           string      `json:"key,omitempty"`
}

// Parallelism is a plan's tickets, its longest chain of holds and
// blockers (each ticket waiting for the one before), and the expected
// peak of builders running at once under the cap Builders, 0 for none.
type Parallelism struct {
	Tickets  int      `json:"tickets"`
	Chain    []string `json:"chain"`
	Peak     int      `json:"peak"`
	Builders int      `json:"builders,omitempty"`
}

// PlanRepo is one of a plan's repos: owner/name, its name, what it holds,
// what it is built with, its base branch and the kept project its options
// come from.
type PlanRepo struct {
	Repo        string `json:"repo"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Stack       string `json:"stack,omitempty"`
	Base        string `json:"base,omitempty"`
	Project     string `json:"project,omitempty"`
}

// PlanSplit is a ticket split into one ticket per repo at planning: why,
// its parts in the order filed (the producer first), and the contract
// between them. The split ticket is held; its parts are built.
type PlanSplit struct {
	Ticket   string          `json:"ticket"`
	Title    string          `json:"title,omitempty"`
	Reason   string          `json:"reason"`
	Parts    []PlanSplitPart `json:"parts"`
	Contract PlanContract    `json:"contract"`
}

// PlanSplitPart is one part of a split: the ticket filed, its repo, title
// and criteria.
type PlanSplitPart struct {
	Ticket   string   `json:"ticket"`
	Repo     string   `json:"repo"`
	Title    string   `json:"title"`
	Criteria []string `json:"criteria"`
}

// PlanContract is the contract between a split's parts: its surface as
// repo:name, the repo that produces it, where it is kept and what it says.
type PlanContract struct {
	Surface  string `json:"surface"`
	Producer string `json:"producer"`
	Path     string `json:"path,omitempty"`
	Text     string `json:"text"`
}

// PlanProgress is how far the architect has got with a plan: the tickets
// planned of the total, what it is asked now ("" between questions), each
// ticket planned so far, oldest first, and when planning started.
type PlanProgress struct {
	Planned   int              `json:"planned"`
	Total     int              `json:"total"`
	Question  string           `json:"question,omitempty"`
	StartedAt time.Time        `json:"started_at"`
	Tickets   []PlanningTicket `json:"tickets"`
}

// PlanningTicket is the architect's decision on one ticket while planning:
// the surfaces it produces and consumes, its size and the planned tickets
// it builds on, the repo it is built in and why in a plan of several repos,
// or why it was held for a person.
type PlanningTicket struct {
	Key      string    `json:"key"`
	Repo     string    `json:"repo,omitempty"`
	RepoWhy  string    `json:"repo_why,omitempty"`
	Produces []string  `json:"produces"`
	Consumes []string  `json:"consumes"`
	Size     string    `json:"size,omitempty"`
	BuildsOn []string  `json:"builds_on"`
	Held     string    `json:"held,omitempty"`
	At       time.Time `json:"at"`
}

// PlanStep is one thing that happened to a plan: a person approved or
// rejected it, or afm noticed it was superseded. Kind is the event's kind.
type PlanStep struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`
	Text string    `json:"text"`
}

// PlanSurface is one surface of the surface map: the paths it covers, its
// contract and owner, whether tickets may add to it side by side, and
// whether it is documentation, which no ticket holds alone.
type PlanSurface struct {
	Name     string   `json:"name"`
	Paths    []string `json:"paths"`
	Contract string   `json:"contract,omitempty"`
	Owner    string   `json:"owner,omitempty"`
	Additive bool     `json:"additive,omitempty"`
	Docs     bool     `json:"docs,omitempty"`
	// Design marks a contract, schema or migration order tickets rely on,
	// the only surface that holds its producers apart; Symbols
	// are the functions, routes or types it names; SharedAppend marks a
	// file every ticket appends to, which holds nobody; Learned says what
	// an earlier run's record changed about it.
	Design       bool     `json:"design,omitempty"`
	Symbols      []string `json:"symbols,omitempty"`
	SharedAppend bool     `json:"shared_append,omitempty"`
	Learned      string   `json:"learned,omitempty"`
}

// PlanTicket is one ticket of the plan, in build order. Ready is whether it
// waits for nothing when the run starts.
type PlanTicket struct {
	Key     string `json:"key"`
	Title   string `json:"title,omitempty"`
	Project string `json:"project,omitempty"` // named in plans of picked tickets
	// Repo is the repo it is built in, owner/name, and RepoWhy why: its
	// Repo: line, what it names that only that repo has, or who set it.
	// Empty in plans saved before.
	Repo              string   `json:"repo,omitempty"`
	RepoWhy           string   `json:"repo_why,omitempty"`
	Role              string   `json:"role"`
	Size              string   `json:"size,omitempty"`
	Ready             bool     `json:"ready"`
	DependsOn         []string `json:"depends_on"`
	BuildsOn          []string `json:"builds_on"` // planned tickets whose code it needs, so must merge first
	Produces          []string `json:"produces"`
	Consumes          []string `json:"consumes"`
	WaitsForTickets   []string `json:"waits_for_tickets"`
	WaitsForContracts []string `json:"waits_for_contracts"`
	BuildsOnBase      []string `json:"builds_on_base"`
	// Waits is each thing it waits for in plain words: which ticket, which
	// surface, and whether it is a contract, a blocker or a conflict set.
	Waits []string `json:"waits"`
	// Branch and PRTitle are what afm names the ticket's branch and pull
	// request; empty in plans saved before names were recorded.
	Branch  string `json:"branch,omitempty"`
	PRTitle string `json:"pr_title,omitempty"`
}

// PlanNaming is the branch, pull request title and commit subject shapes a
// plan is approved with, and where each came from.
type PlanNaming struct {
	Branch NameRule `json:"branch"`
	Title  NameRule `json:"pr_title"`
	Commit NameRule `json:"commit"`
	Note   string   `json:"note,omitempty"`
}

// NameRule is one naming template. From is the CLAUDE.md file it was
// quoted from, "pack", or "afm" for afm's own shape (no template).
type NameRule struct {
	Template string `json:"template,omitempty"`
	From     string `json:"from"`
	Quote    string `json:"quote,omitempty"`
}

// PlanOrderLink is a tracker blocks link afm wrote for an order the plan
// infers, as "B blocks A", with why; Error says why writing it failed.
type PlanOrderLink struct {
	Link  string `json:"link"`
	Why   string `json:"why"`
	Error string `json:"error,omitempty"`
}

// ConflictSet is tickets never built at the same time, and the surface
// they collide on.
type ConflictSet struct {
	Surface string   `json:"surface"`
	Tickets []string `json:"tickets"`
	// Things are the exact functions, routes or types the tickets all
	// change, and Why why each relies on them; empty in older plans.
	Things []string `json:"things,omitempty"`
	Why    string   `json:"why,omitempty"`
}

// PlanDecision is one of the architect's decisions: what it asked itself,
// what it chose, why, and the tickets it touches. Kind says what it ruled
// on: lease, contract, change, stall, push, plan or other.
type PlanDecision struct {
	ID       int64     `json:"id"`
	Kind     string    `json:"kind"`
	Question string    `json:"question"`
	Answer   string    `json:"answer"`
	Reason   string    `json:"reason"`
	Tickets  []string  `json:"tickets"`
	At       time.Time `json:"at"`
}

// planDecision is what approving or rejecting a plan is sent. Both may be
// left out; By then names the web UI.
type planDecision struct {
	By     string `json:"by"`
	Reason string `json:"reason"`
	// Split, on approval, is SplitWith or SplitWithout when the plan
	// proposes a foundation; empty approves as before.
	Split string `json:"split"`
}

func (s *Server) runPlan(w http.ResponseWriter, r *http.Request) {
	withRun(w, r.PathValue("run"), func(run RunRef) {
		v, err := s.b.RunPlan(r.Context(), run)
		s.answer(w, v.withLists(), err)
	})
}

func (s *Server) approvePlan(w http.ResponseWriter, r *http.Request) {
	var d planDecision
	if !decode(w, r, &d) {
		return
	}
	withRun(w, r.PathValue("run"), func(run RunRef) {
		var v PlanView
		var err error
		if d.Split != "" {
			v, err = s.b.ApprovePlanSplit(r.Context(), run, who(r, d.By), d.Split)
		} else {
			v, err = s.b.ApprovePlan(r.Context(), run, who(r, d.By))
		}
		s.answer(w, v.withLists(), err)
	})
}

func (s *Server) rejectPlan(w http.ResponseWriter, r *http.Request) {
	var d planDecision
	if !decode(w, r, &d) {
		return
	}
	withRun(w, r.PathValue("run"), func(run RunRef) {
		v, err := s.b.RejectPlan(r.Context(), run, who(r, d.By), d.Reason)
		s.answer(w, v.withLists(), err)
	})
}

func (s *Server) dismissPlan(w http.ResponseWriter, r *http.Request) {
	var d planDecision
	if !decode(w, r, &d) {
		return
	}
	withRun(w, r.PathValue("run"), func(run RunRef) {
		v, err := s.b.DismissPlan(r.Context(), run, who(r, d.By), d.Reason)
		s.answer(w, v.withLists(), err)
	})
}

// ticketMove is what moving a plan's ticket to another repo is sent. By may
// be left out; it then names the web UI.
type ticketMove struct {
	Repo string `json:"repo"`
	By   string `json:"by"`
}

func (s *Server) movePlanTicket(w http.ResponseWriter, r *http.Request) {
	var m ticketMove
	if !decode(w, r, &m) {
		return
	}
	if m.Repo == "" {
		s.answer(w, nil, fmt.Errorf("move %s: name the repo to build it in: %w", r.PathValue("ticket"), ErrInvalid))
		return
	}
	withRun(w, r.PathValue("run"), func(run RunRef) {
		v, err := s.b.MovePlanTicket(r.Context(), run, r.PathValue("ticket"), m.Repo, who(r, m.By))
		s.answer(w, v.withLists(), err)
	})
}

// withLists is v with every nil list made empty, so a client reads [].
func (v PlanView) withLists() PlanView {
	v.Repos, v.RepoDetails = orEmpty(v.Repos), orEmpty(v.RepoDetails)
	v.Splits = orEmpty(v.Splits)
	for i := range v.Splits {
		v.Splits[i].Parts = orEmpty(v.Splits[i].Parts)
		for j := range v.Splits[i].Parts {
			v.Splits[i].Parts[j].Criteria = orEmpty(v.Splits[i].Parts[j].Criteria)
		}
	}
	v.Surfaces = orEmpty(v.Surfaces)
	v.Tickets = orEmpty(v.Tickets)
	v.ConflictSets = orEmpty(v.ConflictSets)
	v.ContractCycles = orEmpty(v.ContractCycles)
	v.OrderLinks, v.OrderDisagrees = orEmpty(v.OrderLinks), orEmpty(v.OrderDisagrees)
	v.Held = orEmpty(v.Held)
	v.Picked, v.LeftOut = orEmpty(v.Picked), orEmpty(v.LeftOut)
	v.Decisions = orEmpty(v.Decisions)
	v.Timeline = orEmpty(v.Timeline)
	for i := range v.Surfaces {
		v.Surfaces[i].Paths = orEmpty(v.Surfaces[i].Paths)
	}
	for i := range v.Tickets {
		t := &v.Tickets[i]
		t.DependsOn, t.BuildsOn, t.Produces, t.Consumes = orEmpty(t.DependsOn), orEmpty(t.BuildsOn), orEmpty(t.Produces), orEmpty(t.Consumes)
		t.WaitsForTickets, t.WaitsForContracts, t.BuildsOnBase = orEmpty(t.WaitsForTickets), orEmpty(t.WaitsForContracts), orEmpty(t.BuildsOnBase)
		t.Waits = orEmpty(t.Waits)
	}
	for i := range v.ConflictSets {
		v.ConflictSets[i].Tickets = orEmpty(v.ConflictSets[i].Tickets)
	}
	for i := range v.Decisions {
		v.Decisions[i].Tickets = orEmpty(v.Decisions[i].Tickets)
	}
	if v.Progress != nil {
		pr := *v.Progress
		pr.Tickets = orEmpty(pr.Tickets)
		for i := range pr.Tickets {
			t := &pr.Tickets[i]
			t.Produces, t.Consumes, t.BuildsOn = orEmpty(t.Produces), orEmpty(t.Consumes), orEmpty(t.BuildsOn)
		}
		v.Progress = &pr
	}
	return v
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
