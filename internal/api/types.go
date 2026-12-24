// Package api is afm's local HTTP API: the server that runs on 127.0.0.1 and
// answers only callers holding the token file's token, and the client the
// afm command line uses for every action it takes. The server does no work
// itself either: it hands each call to a Backend.
package api

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/resources"
)

// DefaultAddr is where the server listens and the client calls unless told
// otherwise. It is on the loopback interface, so only this machine can call.
const DefaultAddr = "127.0.0.1:7765"

// Errors a Backend wraps so the server answers with the right status.
var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
	ErrInvalid  = errors.New("invalid request")
)

// RunRef names a run: its ID, or the latest run when zero.
type RunRef int64

// Latest is the newest run.
const Latest RunRef = 0

func (r RunRef) String() string {
	if r == Latest {
		return "latest"
	}
	return strconv.FormatInt(int64(r), 10)
}

// ParseRunRef reads "latest", an empty string or a run ID.
func ParseRunRef(s string) (RunRef, error) {
	if s == "" || s == "latest" {
		return Latest, nil
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("run %q is not a run ID or latest: %w", s, ErrInvalid)
	}
	return RunRef(id), nil
}

// RunOptions is everything a run is started with. Empty Worktrees and Store
// mean the defaults under ~/.afm.
type RunOptions struct {
	// ProjectName is a project kept with POST /projects, whose options fill
	// in every one left out here. Project is the tracker's project (the epic).
	ProjectName string
	// Given names, by field, the options a run naming a project gives
	// itself even at their zero value; the client sends those and every
	// option not at its zero value, and the project fills in the rest.
	Given   []string `json:"-"`
	Project string
	// Tickets, when given, are the picked keys the run builds: its plan must
	// be of exactly these, made now with AutoApprovePlan when it is not.
	Tickets []string `json:",omitempty"`
	// On pins each of Tickets to a machine before the run builds it: a
	// worker's name or "conductor"; empty pins none. It needs Tickets, and is
	// refused for a machine that does not exist, or is removed or declined.
	On         string `json:",omitempty"`
	Team       string
	GitHubRepo string
	Pack       string // the pack directory this run uses; empty for the server's
	// The most builders, QA and reviewer agents at once, and the cap on
	// agents of all roles; zero keeps the pack's, else the defaults (4, 2,
	// 1 and 6).
	Builders        int
	QA              int
	Reviewers       int
	MaxAgents       int
	ReadyState      string
	InProgressState string
	ReviewState     string
	DoneState       string
	Repo            string
	// RepoName, RepoDescription and RepoStack are the run's own repo's, as
	// RepoOptions' Name, Description and Stack are another repo's.
	RepoName        string `json:",omitempty"`
	RepoDescription string `json:",omitempty"`
	RepoStack       string `json:",omitempty"`
	Base            string
	Remote          string
	Worktrees       string
	Store           string
	Model           string
	Checks          []string
	TestCommand     string // the one-test command QA may run, such as go test -run {test} {package}; empty means none
	TimeCap         time.Duration
	CheckTimeout    time.Duration
	UsageMax        float64
	ReviewRounds    int
	Poll            time.Duration
	LeaseIdle       time.Duration
	StalledKeep     time.Duration // how long a stalled ticket's sandbox is kept before a run's end reclaims it; zero means seven days
	Compose         []string      // the repo's Compose files; none means the repo has no stack
	SetupService    string        // Compose service whose image runs Setup
	Setup           string        // setup command, run inside each ticket's own stack
	// In-stack checks run inside each ticket's stack, in the StackImage
	// runner, where every service answers on localhost at its own port.
	// StackTestCommand is the one-test template builders and QA run there
	// through the hub; StackEgress gives the stack a route out.
	StackImage  string
	StackChecks []string
	// StackSetupChecks are the StackChecks that prepare the stack, as its
	// pack recipe names them: the gate runs them first and again on every
	// new stack.
	StackSetupChecks []string `json:",omitempty"`
	StackTestCommand string
	StackEgress      bool
	// ChecksFilled and StackChecksFilled say the run was not given its
	// checks or in-stack checks, so they came from its project, its pack's
	// recipe or the repo's make targets, and a continue reads them again
	// from there. Checks given with the run are kept.
	ChecksFilled      bool `json:",omitempty"`
	StackChecksFilled bool `json:",omitempty"`
	// CheckTimeoutGiven says the run was given its own check timeout, which a
	// continue keeps; one filled from its project is read from it again.
	CheckTimeoutGiven bool `json:",omitempty"`
	// ProjectSettings are its project's settings when the run took them,
	// kept with its options so a continue takes every setting the project
	// changed since, as the live tuner did before the restart, and keeps
	// those given with the run that the project has not. Nil for
	// a run with no project, or one an older afm kept.
	ProjectSettings *Settings `json:",omitempty"`
	// BuilderAllow are Claude Code tool patterns, such as Bash(npm *), added
	// to the builder's allowed tools for the run; none means exactly afm's
	// own. Each must pass toolallow.Check, and must be those the run's plan
	// was approved with.
	BuilderAllow []string
	// BuilderDeny are the patterns the repo's builders and QA are refused,
	// from its pack recipe's builder_deny. Only the server sets them, from
	// the pack, wherever it builds the repo, so no request can send or
	// clear them.
	BuilderDeny []string `json:"-"`
	// Prepare are shell commands afm runs on the host, with its own
	// permissions, in each new or resumed worktree before its stack and
	// builder start; none takes the pack recipe's.
	Prepare []string `json:",omitempty"`
	// CIIgnore name checks, as GitHub shows them ("workflow / job") or by
	// job alone, that do not count toward a pull request's CI verdict, on
	// top of the pack's [ci] ignore.
	CIIgnore []string `json:",omitempty"`
	// CILocalOnly name the checks the repo runs only locally or by hand,
	// never on a pull request, each by its command, on top of the pack's
	// [ci] local_only: builders run them through run_check, and a criterion
	// naming one is met by that recorded run on the head.
	CILocalOnly []string `json:",omitempty"`
	// TestCommands are named one-test commands, each a template like
	// TestCommand, for a repo with tests in more than one runner, such as
	// go and e2e. Builders pick one by name in run_check; TestCommand stays
	// the one used when none is named.
	TestCommands map[string]string `json:",omitempty"`
	// CheckRepeatMax is the most times one run_check may run its test
	// (zero: afm's default, 20).
	CheckRepeatMax int `json:",omitempty"`
	// CINoChecksGrace is how long a pull request's head may have no check
	// at all before afm decides the repo reports none, over the pack's [ci]
	// no_checks_grace (zero takes the pack's, then afm's 10 minutes).
	// CIAllowNoChecks treats CI as passed then, as the pack's
	// allow_no_checks does; either one allows it.
	CINoChecksGrace time.Duration `json:",omitempty"`
	CIAllowNoChecks bool          `json:",omitempty"`
	Version         string        // the running afm
	AllowDevBuild   bool
	AutoApprovePlan bool // plan now, if need be, and build without a person approving
	// Continue is the stopped run this start continues, with its own plan
	// and work, rather than a new run; zero starts a new one. Only the
	// server sets it (POST /runs/{run}/continue), so it is never sent.
	Continue int64 `json:"-"`
	// PlanAge is how long the server's plans wait for approval; zero is
	// afm's default. Only the server sets it, so it is never sent.
	PlanAge time.Duration `json:"-"`
	// Server is the name worker machines know the server by:
	// only the workers serving it are candidates for the run's tickets.
	// Only the server sets it, so it is never sent.
	Server string `json:"-"`
	// GateSkill and GateTools are the pack's [review] gate_skill and
	// gate_tools: its own review skill run as the review gate, and the
	// extra tools the reviewer may use for it. Taken from the pack when a
	// run is built, so never sent.
	GateSkill string   `json:"-"`
	GateTools []string `json:"-"`
	// GateMaySkip and GateMustRun are the pack's [review] gate_may_skip and
	// gate_must_run: what the gate may leave out without holding a ticket,
	// and what it must have run. Taken from the pack, so never sent.
	GateMaySkip []string `json:"-"`
	GateMustRun []string `json:"-"`
	// GateRanArg, GateNotesArg, GateWithQA, GateTimeCap and GateSkipsQA
	// are the pack's [review] gate_ran_arg, gate_notes_arg, gate_with_qa,
	// gate_time_cap and qa_with_gate (false): how the gate skill is given
	// the checks afm ran and its notes folder, whether it runs alongside
	// QA, how long it may run, and whether afm's QA is left out. Taken
	// from the pack, so never sent.
	GateRanArg   string        `json:"-"`
	GateNotesArg string        `json:"-"`
	GateWithQA   bool          `json:"-"`
	GateTimeCap  time.Duration `json:"-"`
	GateSkipsQA  bool          `json:"-"`
	// BuilderTools are the pack's [build] builder_tools: the extra tools,
	// read-only MCP tools and narrow command patterns, every builder of
	// the run may call. Taken from the pack, so never sent.
	BuilderTools []string `json:"-"`
	// OtherRepos are the repos the run holds besides GitHubRepo, whose
	// tickets each build in a lane of their own; none for a one-repo run.
	OtherRepos []RepoOptions `json:",omitempty"`

	// Capacity checks before each new builder. Zero takes the default.
	MaxSandbox      int     // live sandboxes allowed; default 4
	MemoryFloorMB   int     // MiB that must stay free after a new sandbox; default 1024
	SandboxMemoryMB int     // MiB a new sandbox is expected to take; default 600
	LoadCap         float64 // the 5-minute load average must be under this; default the number of CPUs
	// CPUIdleFloor, a percent, holds new tickets while CPU idle is under
	// it, in place of LoadCap. Zero with CPUIdleFloorOff unset and no
	// LoadCap takes the platform's default: 25 on macOS, none elsewhere.
	CPUIdleFloor float64
	// CPUIdleFloorOff is set when the floor was turned off, which zero
	// alone does not say.
	CPUIdleFloorOff bool
	WeeklyCap       float64 // weekly plan usage (0 to 1) that stops the run; default 0.95

	// A pull request waiting on a person. ReviewWait is how long review
	// stays required before afm asks reviewers, AskReviewers those it asks
	// when the repo has no CODEOWNERS for its files (logins or org/team),
	// and Webhook a Slack or Google Chat incoming webhook told of each wait. Each left
	// zero keeps the pack's [review]; the wait's default is two hours.
	// MergeOrder is pack.MergeInOrder to put a repo's pull requests to
	// people one at a time in build order, or pack.MergeAny; empty keeps
	// the pack's, else any.
	ReviewWait   time.Duration `json:",omitempty"`
	AskReviewers []string      `json:",omitempty"`
	Webhook      string        `json:",omitempty"`
	MergeOrder   string        `json:",omitempty"`
}

// What a plan call does.
const (
	PlanMake    = "make"    // have the architect plan a project's tickets
	PlanShow    = "show"    // print a project's latest plan
	PlanApprove = "approve" // approve a project's latest plan
)

// PlanOptions is what a plan call is told. By is the person asking, who
// approves.
type PlanOptions struct {
	ProjectName string // a kept project whose options fill in those left out
	Pack        string // the pack directory to plan with; empty for the server's
	Mode        string
	Project     string
	Team        string
	GitHubRepo  string
	ReadyState  string
	// ReadyStateGiven says --ready-state was given, so it is the state
	// planned from even when a pack names its own ready state.
	ReadyStateGiven bool `json:",omitempty"`
	// InProgressState is the tracker's state while building, and
	// RunReadyState the ready state the plan's run lists, when not
	// ReadyState: a picked ticket in neither, that no live run holds, is
	// planned and moved to the run's ready state. Only the
	// server sets them, so they are never sent.
	InProgressState string `json:"-"`
	RunReadyState   string `json:"-"`
	// QAFailedState and DoneState are the pack's QA failed and done
	// statuses: a planned ticket whose history moved it to QAFailedState
	// since it last moved to DoneState is a QA rework. Empty
	// QAFailedState turns that off. Only the server sets them.
	QAFailedState string `json:"-"`
	DoneState     string `json:"-"`
	Repo          string
	// RepoName, RepoDescription and RepoStack are the run's own repo's,
	// which the architect routes tickets by.
	RepoName        string `json:",omitempty"`
	RepoDescription string `json:",omitempty"`
	RepoStack       string `json:",omitempty"`
	Store           string
	Model           string
	TimeCap         time.Duration
	UsageMax        float64
	By              string
	Version         string
	// BuilderAllow are the patterns added to the builder's tools, kept with
	// the plan so a person approves them with it.
	BuilderAllow []string
	// PlanAge is how long the server's plans wait for approval; zero is
	// afm's default. Only the server sets it, so it is never sent.
	PlanAge time.Duration `json:"-"`
	// Server is the server the plan is made or shown on, as worker machines
	// name it, so its peak counts the workers serving it. Only the server
	// sets it, so it is never sent.
	Server string `json:"-"`
	// Split, with Mode PlanApprove, is SplitWith or SplitWithout: whether
	// the plan's proposed foundation is split out.
	Split string `json:",omitempty"`
	// Tickets, when given, are the keys to plan instead of every ready
	// ticket in Project, which then only names the run. A key in another
	// project is planned when the tracker can read it.
	Tickets []string
	// OtherRepos are the repos the plan may put tickets in besides
	// GitHubRepo; none for a one-repo plan.
	OtherRepos []RepoOptions `json:",omitempty"`
	// Base and Remote are the run's own repo's base branch and remote;
	// empty, its default branch on origin.
	Base   string `json:",omitempty"`
	Remote string `json:",omitempty"`
	// Run is what the plan's run starts with once a person approves it;
	// the plan's own repos, bases, tickets, patterns and usage limit
	// replace its. With a kept project, RunGiven names the fields it
	// gives, and the project fills in the rest. Nil means approving starts
	// nothing.
	Run      *RunOptions `json:",omitempty"`
	RunGiven []string    `json:",omitempty"`
	// ApproveOnly keeps approving from starting the run: afm run starts it.
	ApproveOnly bool `json:",omitempty"`
}

// PlanResult is the plan, laid out for a terminal.
type PlanResult struct {
	Text string `json:"text"`
}

// EventRunEnded is the last event of a run started through the API. Its body
// is "finished", or "stopped: " and why.
const EventRunEnded = "run_ended"

// EventChecksChanged is recorded, with subject "run", when a run continues
// with other checks than it last used, as its pack or project changed them.
// Its body is a ChecksChanged.
const EventChecksChanged = "checks_changed"

// ChecksChanged names the checks a continued run no longer runs and those
// it now runs, in-stack checks as "in-stack: " and the command, as the gate
// names them.
type ChecksChanged struct {
	Removed []string `json:"removed,omitempty"`
	Added   []string `json:"added,omitempty"`
}

// Run is one run for an epic.
type Run struct {
	ID        int64     `json:"id"`
	Epic      string    `json:"epic"`
	StartedBy string    `json:"started_by"`
	State     string    `json:"state"`
	StartedAt time.Time `json:"started_at"`
	Version   string    `json:"version"`
	Repo      string    `json:"repo"`
	Repos     []string  `json:"repos,omitempty"` // every repo it holds, owner/name, Repo first
	Base      string    `json:"base,omitempty"`  // empty until it starts building
	// BuilderAllow are the tool patterns its plan added to the builder's.
	BuilderAllow []string `json:"builder_allow,omitempty"`
	// BuilderRisks says, for each of those patterns that lets a builder run
	// any program or fetch and run code, why in one line.
	BuilderRisks map[string]string `json:"builder_risks,omitempty"`
	// UsageMax is the plan usage (0 to 1) at which no new ticket starts and
	// WeeklyCap the weekly usage that stops the run; left out until it starts.
	UsageMax  float64 `json:"usage_max,omitempty"`
	WeeklyCap float64 `json:"weekly_cap,omitempty"`
	// Following says a start found the run already started, as approving
	// its plan does, and follows it rather than starting another.
	Following bool `json:"following,omitempty"`
	// FromEvent is the run's last event before it was continued: a client
	// following a continued run reads the events after it, past the end
	// it had before.
	FromEvent int64 `json:"from_event,omitempty"`
	// Ended says why a finished or stopped run ended, as its end event
	// says; empty for a run still going, or one that ended without saying.
	Ended string `json:"ended,omitempty"`
	// Continuable says afm run --continue takes it up: a stopped run, or a
	// finished one an older afm left with planned tickets not done.
	Continuable bool `json:"continuable,omitempty"`
	// CannotContinue says why a stopped run cannot be continued; empty when
	// it can, or is not stopped. Its tickets are then offered to a new build.
	CannotContinue string `json:"cannot_continue,omitempty"`
	// Decisions are those still to come to an end for its tickets: open,
	// or answered and not yet applied, oldest first.
	Decisions []PersonDecision `json:"decisions,omitempty"`
	// TrackerWait is a running run waiting on a tracker whose reads fail:
	// the last error, since when, and when it next tries; nil while the
	// tracker answers, and for a run not running.
	TrackerWait *TrackerWait `json:"tracker_wait,omitempty"`
}

// TrackerWait is a run riding out a failing tracker. After the run's grace
// (fifteen minutes) of failures it stops, and is continued with afm run
// --continue.
type TrackerWait struct {
	Error   string    `json:"error"`
	Since   time.Time `json:"since"`
	NextTry time.Time `json:"next_try"`
	Tries   int       `json:"tries"`
}

// RunSummary is one run as GET /runs lists it: the run, its tickets' keys
// in key order, how many tickets it has and how many of them merged.
type RunSummary struct {
	Run     Run      `json:"run"`
	Keys    []string `json:"keys,omitempty"`
	Tickets int      `json:"tickets"`
	Merged  int      `json:"merged"`
}

// Ticket is one ticket of a run, with its branch and pull request. CI is
// where the pull request stands in CI (pending, passed, failed, rerunning,
// fixing or stalled; empty before afm has read it), CIRounds the fix
// rounds spent on it and CIReason how its checks were judged (empty unless
// the branch rules could not be read, when a required check not reported
// yet is not waited for). CIActions
// are its reruns and fix rounds, oldest first, each check with why it got
// one. ContractChange is where it stands on a change to a
// frozen contract (requested, refused, accepted, paused, adapted,
// rebuilding, rebuilt or rebuild_stopped; empty when it has none). Stall is where its last stall stands (stalled,
// deciding, retried, split or held; empty if it never stalled) and
// StallReason why: the architect's or conductor's reason once decided, else
// the stall's. Waits is the role it waits for a free agent of (builder, qa
// or reviewer; empty when it waits for none). Capacity is where it stands
// with the capacity checks before its builder starts (waiting, cleared or
// stopped; empty if no check ever held it) and CapacityReason why. DB is
// where it stands with the DB agent (deciding, granted or refused for a
// claim; reviewing, approved or change_refused for a schema change before
// a push; empty if it never went to the DB agent), DBReason the last
// decision's reason and Migration the migration id it was given. MergeWait
// is the merge a consumer waits for before it builds against a surface with
// no frozen contract, such as "waiting for DEV-108 to merge" (empty when it
// waits for none). WaitsFor is what a held ticket still waits for, another
// ticket or a person, such as "waiting for DEV-108 to merge", which a
// resume must confirm (empty when nothing). Only a single ticket's read
// fills these in.
type Ticket struct {
	RunID      int64  `json:"run_id"`
	Key        string `json:"key"`
	Repo       string `json:"repo,omitempty"` // owner/name it is built in
	State      string `json:"state"`
	WaitReason string `json:"wait_reason,omitempty"` // why a queued ticket waits, in words
	// First says an operator marked the ticket first in its run, so it
	// takes the next free builder ahead of the unmarked ones.
	First bool `json:"first,omitempty"`
	// Pin is the machine a person pinned the ticket to, which builds every
	// turn of it, and PinnedBy who; empty when placement chooses.
	Pin      string `json:"pin,omitempty"`
	PinnedBy string `json:"pinned_by,omitempty"`
	// MovedTo is the run a person's resume moved the ticket to, which
	// holds it now, when State is "moved"; MovedState is its state there,
	// read only for one ticket.
	MovedTo    int64     `json:"moved_to,omitempty"`
	MovedState string    `json:"moved_state,omitempty"`
	Branch     string    `json:"branch"`
	PR         int       `json:"pr"`
	Attempts   int       `json:"attempts"`
	StartedAt  time.Time `json:"started_at"`
	PROpenedAt time.Time `json:"pr_opened_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	CI         string    `json:"ci,omitempty"`
	CIRounds   int       `json:"ci_rounds,omitempty"`
	CIReason   string    `json:"ci_reason,omitempty"`
	// CIWaiting says how long the pull request has waited with no check
	// reported on its head, such as "waiting for CI: no checks reported yet
	// (4 min)"; empty unless it waits so.
	CIWaiting string `json:"ci_waiting,omitempty"`
	// DraftWait says why the pull request is still a draft though CI
	// passed on its head, as afm last recorded it, such as "1 must-fix
	// finding"; empty unless it is a green draft.
	DraftWait string     `json:"draft_wait,omitempty"`
	CIActions []CIAction `json:"ci_actions,omitempty"`
	// CIChecks are the checks the last CI verdict was made from, each with
	// its result, ignored ones marked, so a page shows why CI passed or
	// failed.
	CIChecks []CIResult `json:"ci_checks,omitempty"`

	ContractChange string `json:"contract_change,omitempty"`
	Stall          string `json:"stall,omitempty"`
	StallReason    string `json:"stall_reason,omitempty"`
	// StallClass labels its newest stall "setup" (environment, CI
	// configuration, pack, permissions, base conflict) or "code" (criteria,
	// tests, review findings), with its cause, what to fix and who owns
	// the fix. Empty with no stall.
	StallClass     string `json:"stall_class,omitempty"`
	StallCause     string `json:"stall_cause,omitempty"`
	StallFix       string `json:"stall_fix,omitempty"`
	StallOwner     string `json:"stall_owner,omitempty"`
	Waits          string `json:"waits,omitempty"`
	Capacity       string `json:"capacity,omitempty"`
	CapacityReason string `json:"capacity_reason,omitempty"`
	DB             string `json:"db,omitempty"`
	DBReason       string `json:"db_reason,omitempty"`
	Migration      string `json:"migration,omitempty"`
	MergeWait      string `json:"merge_wait,omitempty"`
	WaitsFor       string `json:"waits_for,omitempty"`
	// ClaimWait is the claim the ticket's builder waits for, while another
	// ticket holds its surface alone; nil when none waits.
	ClaimWait *ClaimWait `json:"claim_wait,omitempty"`
	// Leases are the ticket's leases in the run, oldest first.
	Leases []TicketLease `json:"leases,omitempty"`

	BaseMerges []BaseMerge `json:"base_merges,omitempty"`
	// MergeCommit is the commit the pull request was merged as, once it is.
	MergeCommit string `json:"merge_commit,omitempty"`

	Stack *TicketStack `json:"stack,omitempty"`

	// Message is who a message about the ticket reaches in its run.
	Message *Reach `json:"message,omitempty"`

	// Planned is the plan's view of a ticket in the run's plan that no
	// run has started building; State is then TicketPlanned.
	Planned *PlannedTicket `json:"planned,omitempty"`
}

// TicketPlanned is the state of a ticket in a run's plan that the run has
// not started building, so afm keeps no record of it beyond the plan.
const TicketPlanned = "planned"

// PlannedTicket is a planned ticket as its run's plan sees it: its summary,
// its criteria read from the tracker and where they were found, the
// repository, size and role, the surfaces it produces and consumes, what it
// waits for, its place in the build order (Order of Of, from 1) and its
// tracker link. CriteriaReason says why no criteria are shown.
type PlannedTicket struct {
	Summary           string   `json:"summary"`
	Criteria          []string `json:"criteria"`
	CriteriaSource    string   `json:"criteria_source,omitempty"` // "description" when read from it
	CriteriaReason    string   `json:"criteria_reason,omitempty"`
	Repo              string   `json:"repo"`
	Project           string   `json:"project,omitempty"`
	Role              string   `json:"role"`
	Size              string   `json:"size,omitempty"`
	Produces          []string `json:"produces"`
	Consumes          []string `json:"consumes"`
	DependsOn         []string `json:"depends_on"`
	BuildsOn          []string `json:"builds_on"`
	WaitsForTickets   []string `json:"waits_for_tickets"`
	WaitsForContracts []string `json:"waits_for_contracts"`
	BuildsOnBase      []string `json:"builds_on_base"`
	Waits             []string `json:"waits"` // what it waits for in plain words, as the plan page says it
	Order             int      `json:"order"`
	Of                int      `json:"of"`
	URL               string   `json:"url,omitempty"`
}

// TicketLease is one of a ticket's leases in a run: the request it was
// granted under, its state, the migration id that came with it, and, for a
// lease carried from an earlier run that left the ticket held or stalled,
// that run and its request.
type TicketLease struct {
	Request        int64  `json:"request"`
	Surface        string `json:"surface"`
	State          string `json:"state"`
	Reason         string `json:"reason,omitempty"`
	Migration      string `json:"migration,omitempty"`
	CarriedRun     int64  `json:"carried_run,omitempty"`
	CarriedRequest int64  `json:"carried_request,omitempty"`
}

// ClaimWait is a claim kept waiting: the lease request, the surface, the
// ticket holding it alone, and why the architect would grant it. afm grants
// it and resumes the builder once Holder releases the surface or leaves
// building.
type ClaimWait struct {
	Request int64  `json:"request"`
	Surface string `json:"surface"`
	Holder  string `json:"holder"`
	Reason  string `json:"reason,omitempty"`
}

// Reach is who a message about a ticket reaches. To is the ticket's builder,
// the only one of its agents with an inbox. Working is the role whose turn
// runs now, when one does: while QA or the reviewer works, the builder reads
// the message only if the work comes back to it. Reason says why nobody is
// working on the ticket, and is empty when somebody is.
type Reach struct {
	To      string `json:"to"`
	Working string `json:"working,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// TrackerTicket is a run's ticket as its tracker has it now: its title,
// link and status, and the steps its description leaves for a person after
// merge. When the tracker cannot be read, Reason says why and Title is the
// plan's, if the plan has one.
type TrackerTicket struct {
	Key        string   `json:"key"`
	Title      string   `json:"title,omitempty"`
	URL        string   `json:"url,omitempty"`
	Status     string   `json:"status,omitempty"`
	AfterMerge []string `json:"after_merge,omitempty"`
	Reason     string   `json:"reason,omitempty"`
}

// TicketStack is a ticket's Compose stack: its project and health (healthy,
// failed, stopped or removed) with why it failed, the memory it used at the
// last resource sample, and the latest result of each command run inside
// it, in the order each was first run.
type TicketStack struct {
	Project     string       `json:"project"`
	Health      string       `json:"health"`
	Reason      string       `json:"reason,omitempty"`
	MemoryBytes int64        `json:"memory_bytes"`
	Checks      []StackCheck `json:"checks,omitempty"`
}

// BaseMerge is one merge of the base into a ticket's branch during a base
// update. Merge counts the merges within one update from 1: a base that
// moved again before the push is merged again, up to three times. Reviewed
// says the review gate ran on it; a clean merge that changed no file is
// only checked.
type BaseMerge struct {
	Merge     int       `json:"merge"`
	Base      string    `json:"base"`
	Conflicts []string  `json:"conflicts,omitempty"`
	Files     []string  `json:"files,omitempty"`
	Reviewed  bool      `json:"reviewed"`
	Reason    string    `json:"reason,omitempty"`
	At        time.Time `json:"at"`
}

// CIAction is one rerun or fix round on a ticket's pull request. Action is
// rerun or fix_round, Head the commit it was for and Round a fix round's
// number, from 1. Logs, for a fix round, are the job logs the builder was
// sent.
type CIAction struct {
	Action string    `json:"action"`
	Head   string    `json:"head"`
	Round  int       `json:"round,omitempty"`
	Checks []CICheck `json:"checks"`
	Logs   []CILog   `json:"logs,omitempty"`
	// Rule names the rule that decided a rerun, and Attempt which rerun on
	// the head it is.
	Rule    string    `json:"rule,omitempty"`
	Attempt int       `json:"attempt,omitempty"`
	At      time.Time `json:"at"`
}

// CICheck is one check a rerun or fix round was for, why it got that and,
// for a rerun decided on them, its failing tests.
type CICheck struct {
	Name  string   `json:"name"`
	Why   string   `json:"why,omitempty"`
	Tests []string `json:"tests,omitempty"`
}

// CIResult is one check a CI verdict was made from: its result (passed,
// failed or pending) and whether the pack or project ignores it, in which
// case it did not count.
type CIResult struct {
	Name    string `json:"name"`
	Result  string `json:"result"`
	Ignored bool   `json:"ignored,omitempty"`
}

// CILog is one GitHub Actions job's log sent in a fix round. For names the
// failed required check it explains when it is another job of that check's
// workflow run, such as a test shard under a summary check. Unread is why
// afm could not read the log, gh's words, when it could not.
type CILog struct {
	Check  string `json:"check"`
	Job    int64  `json:"job"`
	For    string `json:"for,omitempty"`
	Unread string `json:"unread,omitempty"`
}

// Status is a run and its tickets, with Text laid out for a terminal.
// UsageProbe is the run's last read of the plan's weekly usage outside a
// turn; it is left out before the run's first.
type Status struct {
	Run        Run         `json:"run"`
	Tickets    []Ticket    `json:"tickets"`
	UsageProbe *UsageProbe `json:"usage_probe,omitempty"`
	Text       string      `json:"text"`
}

// UsageProbe is one read of the plan's weekly usage from `claude -p
// "/usage"`, taken before a run's first builder and every ten minutes
// after. Weekly is 0 to 1. Known is false when the CLI's text could not be
// read, and Reason then says why; the capacity checks then count only what
// turns reported.
type UsageProbe struct {
	Known  bool      `json:"known"`
	Weekly float64   `json:"weekly"`
	At     time.Time `json:"at"`
	Reason string    `json:"reason,omitempty"`
}

// Question is a question an agent asked, and whether it has been read.
type Question struct {
	ID    int64     `json:"id"`
	From  string    `json:"from"`
	To    string    `json:"to"`
	Body  string    `json:"body"`
	State string    `json:"state"` // open or read
	Asked time.Time `json:"asked"`
}

// InboxLease is the inbox kind of a ticket whose builder waits for a lease
// another ticket holds; its Reason says "waits for <surface>, held by
// <ticket>". afm grants the lease and resumes the builder once it frees.
const InboxLease = "lease"

// InboxPinned is the inbox kind of a ticket waiting for the machine it is
// pinned to; its Reason names the machine and why it cannot take
// the ticket now. afm resume <ticket> --on any gives it back to placement.
const InboxPinned = "pinned"

// InboxAnswerNotApplied is the inbox kind of the notice that an answered
// decision's run ended before it applied the answer, with the command that
// applies it.
const InboxAnswerNotApplied = "answer_not_applied"

// InboxItem is one thing that needs the operator: a plan to approve, a pull
// request to get approved and merge, a ticket held or stalled, or a
// question or other message to them. Kind is plan, merge, held, stalled,
// lease, question or message; Subject and Text are what afm inbox prints.
//
// The rest say where the item's page is: RunID its run, Ticket its ticket
// (for a question, the asking builder's), PR its pull request. Reason is
// why a ticket is held, stalled or waits, Ref and Kept where its work is kept.
// Message is the message's ID.
type InboxItem struct {
	// ID names a held or stalled ticket's item to dismiss it by, as
	// "<run>:<ticket>", or a run's tracker filing stopped at its hourly
	// cap (kind tracker), as "<run>:tracker-filing", which dismissing
	// lets file again; empty on other items.
	ID      string `json:"id,omitempty"`
	Kind    string `json:"kind"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
	RunID   int64  `json:"run_id,omitempty"`
	Ticket  string `json:"ticket,omitempty"`
	PR      int    `json:"pr,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Ref     string `json:"ref,omitempty"`
	Kept    string `json:"kept,omitempty"`
	Message int64  `json:"message,omitempty"`
	// Decision is the decision a person is asked, or the one a held
	// ticket waits for; Options are a decision's options, numbered from 1.
	Decision int64    `json:"decision,omitempty"`
	Options  []string `json:"options,omitempty"`
	// CanAsk is true when the decision can be asked in the pack's tracker.
	CanAsk bool `json:"can_ask,omitempty"`
	// CriteriaEdit is the pending edit of a criteria_edit item, which
	// afm inbox made and retry name.
	CriteriaEdit int64 `json:"criteria_edit,omitempty"`
	// Intake is the intake a followed document's item is about, and
	// Version what its new version brought; both only on document items.
	Intake  int64        `json:"intake,omitempty"`
	Version *VersionNews `json:"version,omitempty"`
	// On a pull request waiting on a person: its link, since when it waits
	// (Reason says on what), and whom afm asked to review it and when.
	URL     string     `json:"url,omitempty"`
	Since   *time.Time `json:"since,omitempty"`
	Asked   []string   `json:"asked,omitempty"`
	AskedAt *time.Time `json:"asked_at,omitempty"`
}

// Message is one message sent to an agent.
type Message struct {
	ID   int64     `json:"id"`
	From string    `json:"from"`
	To   string    `json:"to"`
	Body string    `json:"body"`
	Sent time.Time `json:"sent"`
}

// TimelineStep is one step of a ticket's timeline. Kind is one of planned,
// lease, contract, build, qa, review, pr, ci_rerun, ci_fix, base_merge,
// merged, waiting (for capacity, never for a person), held, stalled or
// resumed; Title is one line and Detail a sentence.
// Actor is who did it.
type TimelineStep struct {
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	Title  string    `json:"title"`
	Detail string    `json:"detail"`
	Actor  Actor     `json:"actor"`
}

// Who did a timeline step, as Actor.Kind says it.
const (
	ActorAgent  = "agent"  // one of afm's agents; Role says which
	ActorAFM    = "afm"    // afm itself, such as the conductor or a check of CI
	ActorPerson = "person" // a person, such as the operator who merged or resumed
)

// Actor is who did a timeline step. Role is an agent's role: builder, qa,
// reviewer, architect or db. Name is the agent's name, or the person's when
// afm knows it.
type Actor struct {
	Kind string `json:"kind"`
	Role string `json:"role,omitempty"`
	Name string `json:"name,omitempty"`
}

// Event is one entry in a run's event stream, or in an intake's, which
// has IntakeID set and no run.
type Event struct {
	ID       int64     `json:"id"`
	RunID    int64     `json:"run_id"`
	IntakeID int64     `json:"intake_id,omitempty"`
	Kind     string    `json:"kind"`
	Subject  string    `json:"subject"`
	Body     string    `json:"body"`
	At       time.Time `json:"at"`
}

// Report is a run's morning report, with Text laid out for a terminal and
// Markdown the same page for pasting into a chat. What needs a person comes
// first: Ready, the pull requests waiting to be approved and merged; Held
// and Stalled, the tickets afm holds for a person and those whose builder
// stalled, each with why; and Questions, the agents' questions nobody has
// read. Lines is each ticket's time to pull request, rounds, cost and peak
// memory. PlanStart and PlanEnd are the plan's usage at the first and last
// resource samples that had a reading, nil when no turn reported one.
//
// Usage is what agents used by ticket and role, TicketUsage the same summed
// per ticket (Role empty), and TotalUsage the whole run. A turn on no
// ticket, such as the architect's, has an empty Ticket. Resources is each
// ticket's peak and average CPU and memory over the run's samples.
//
// PlanApprovedAt is when a person approved the run's plan and LastMergedAt
// when its last merged ticket merged; each is left out when there is none.
type Report struct {
	Run          Run            `json:"run"`
	Tickets      []Ticket       `json:"tickets"`
	States       map[string]int `json:"states"`
	Events       int            `json:"events"`
	Ready        []ReadyPR      `json:"ready"`
	Held         []HeldTicket   `json:"held"`
	Stalled      []HeldTicket   `json:"stalled"`
	Questions    []Question     `json:"questions"`
	Lines        []TicketLine   `json:"lines"`
	PlanStart    *PlanReading   `json:"plan_start,omitempty"`
	PlanEnd      *PlanReading   `json:"plan_end,omitempty"`
	PlanApproved *time.Time     `json:"plan_approved_at,omitempty"`
	LastMerged   *time.Time     `json:"last_merged_at,omitempty"`
	Usage        []Usage        `json:"usage"`
	TicketUsage  []Usage        `json:"ticket_usage"`
	TotalUsage   Usage          `json:"total_usage"`
	Resources    []TicketPeak   `json:"resources"`
	Performance  Performance    `json:"performance"`
	Text         string         `json:"text"`
	Markdown     string         `json:"markdown"`
	// Waiting is "waiting for your decision" while the run runs, nothing
	// builds, and a ticket left waits for a person's decision.
	Waiting string `json:"waiting,omitempty"`
	// Pairs are the run's record of its plan's holds: each pair
	// the plan held apart, whether their changes overlapped, and each pair
	// built together that changed a common file, whether they conflicted
	// and how it was resolved.
	Pairs []PairOutcome `json:"pairs"`
}

// PairOutcome is one pair of a run's tickets as the run went. Held says
// the plan held them apart, Hold how (a conflict set or a contract) and
// Surface on what; Overlapped whether their changes did overlap, in Files.
// For a pair built together, Conflicted says whether they conflicted, in
// Conflicts, and Resolved how: resolved by the builder, shared-append
// (confined to files every ticket appends to), or held for the operator.
type PairOutcome struct {
	Tickets    []string `json:"tickets"`
	Held       bool     `json:"held"`
	Hold       string   `json:"hold,omitempty"`
	Surface    string   `json:"surface,omitempty"`
	Overlapped bool     `json:"overlapped"`
	Files      []string `json:"files,omitempty"`
	Conflicted bool     `json:"conflicted"`
	Conflicts  []string `json:"conflicts,omitempty"`
	Resolved   string   `json:"resolved,omitempty"`
	// OverClaim marks a contract hold whose consumer, Consumer, changed
	// none of the surface's paths.
	OverClaim bool   `json:"over_claim,omitempty"`
	Consumer  string `json:"consumer,omitempty"`
}

// WeekReport sums up every run that ended in the seven days from From to
// To, with Text laid out for a terminal and Markdown the same page for
// pasting into a chat. Open comes first: the held and stalled tickets still
// open, each in the latest of the week's runs that had it, with why.
// Merged, Held and Stalled count tickets by where each last stood.
// MedianTimeToPR is over every pull request the runs opened, zero with
// none; CIRounds and CostUSD are the runs' CI fix rounds and agent cost at
// API prices. PlanStart and PlanEnd are the plan's usage at the week's
// first and last readings, nil when no run had one.
type WeekReport struct {
	From           time.Time     `json:"from"`
	To             time.Time     `json:"to"`
	Runs           []WeekRun     `json:"runs"`
	Open           []WeekTicket  `json:"open"`
	Merged         int           `json:"merged"`
	Held           int           `json:"held"`
	Stalled        int           `json:"stalled"`
	MedianTimeToPR time.Duration `json:"median_time_to_pr"`
	CIRounds       int           `json:"ci_rounds"`
	CostUSD        float64       `json:"cost_usd"`
	PlanStart      *PlanReading  `json:"plan_start,omitempty"`
	PlanEnd        *PlanReading  `json:"plan_end,omitempty"`
	Text           string        `json:"text"`
	Markdown       string        `json:"markdown"`
}

// WeekRun is one of the week's runs: when it ended (its last event), its
// tickets, how many merged and what its agents cost.
type WeekRun struct {
	Run     Run       `json:"run"`
	EndedAt time.Time `json:"ended_at"`
	Tickets int       `json:"tickets"`
	Merged  int       `json:"merged"`
	CostUSD float64   `json:"cost_usd"`
}

// WeekTicket is a held or stalled ticket still open at the week's end: the
// run it last stood in, its state there, and why.
type WeekTicket struct {
	Run   int64  `json:"run"`
	State string `json:"state"`
	HeldTicket
}

// ReadyPR is a ticket's open pull request, waiting for a person to approve
// and merge it. CI is where its checks stand (empty before afm read them);
// OpenedAt is zero when the opening time was never recorded.
type ReadyPR struct {
	Ticket   string    `json:"ticket"`
	PR       int       `json:"pr"`
	CI       string    `json:"ci,omitempty"`
	OpenedAt time.Time `json:"opened_at"`
}

// ResumeOptions are a request to put a held or stalled ticket back in the
// queue. Note is for its builder; By is who asks (the UI's name when
// empty). Confirm resumes a ticket that still waits for another ticket or a
// person; without it such a ticket is refused, naming what it waits for.
//
// A ticket whose run has ended is built again at once, in a new run of
// its approved plan, unless Replan asks for a new plan instead. Checks and
// BuilderAllow, when given, replace the plan's for that run; builder
// patterns other than the plan's widen what builders may run, so they are
// refused, naming the change, unless ConfirmPatterns is set.
type ResumeOptions struct {
	Note            string   `json:"note,omitempty"`
	By              string   `json:"by,omitempty"`
	Confirm         bool     `json:"confirm,omitempty"`
	Replan          bool     `json:"replan,omitempty"`
	Checks          []string `json:"checks,omitempty"`
	BuilderAllow    []string `json:"builder_allow,omitempty"`
	ConfirmPatterns bool     `json:"confirm_patterns,omitempty"`
	// On pins the ticket to a machine: a worker's name or
	// "conductor", which then builds every turn of it, or "any" to remove
	// its pin. A machine that does not exist, or is removed or declined, is
	// refused. A ticket neither held nor stalled is only pinned.
	On string `json:"on,omitempty"`
}

// PinAny is the On that removes a ticket's pin, giving its machine back to
// placement.
const PinAny = "any"

// ResumeResult is a resume as recorded: the run the ticket was held in, why
// it was held, what it waited for (empty when nothing), the builder session
// the next run resumes (empty when a new builder starts), and the tracker
// status it was moved to. Rerun is the run started to build it again on
// its approved plan, 0 when none was; Replan then says why it waits for
// the next plan instead.
type ResumeResult struct {
	Ticket  string `json:"ticket"`
	RunID   int64  `json:"run_id"`
	By      string `json:"by"`
	Note    string `json:"note,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Waits   string `json:"waits,omitempty"`
	Session string `json:"session,omitempty"`
	Status  string `json:"status,omitempty"`
	Rerun   int64  `json:"rerun,omitempty"`
	Replan  string `json:"replan,omitempty"`
	Next    string `json:"next,omitempty"`
	// Placed says how the architect places a ticket the plan held for a
	// person, or one dropped from it, again; empty otherwise.
	Placed string `json:"placed,omitempty"`
	// Waived says which open review finding the note waived, or that it
	// waived none and why; empty when the note did not ask to
	// waive and no finding was open.
	Waived string `json:"waived,omitempty"`
	// Answered says which open decision holding the ticket the resume
	// answered as applied; empty when none held it.
	Answered string `json:"answered,omitempty"`
	// Pinned says what the resume's On did to the ticket's pin;
	// empty when it gave none.
	Pinned string `json:"pinned,omitempty"`
}

// HeldTicket is a ticket held or stalled, and why. Ref is the recovery ref
// its work is kept in, empty when none was made. Kept is afm's sentence on
// where the work is, such as "worktree <dir>, recovery ref <ref>" or "no
// worktree was made"; both are empty when the ticket never built.
type HeldTicket struct {
	Ticket string `json:"ticket"`
	Reason string `json:"reason"`
	PR     int    `json:"pr,omitempty"`
	Ref    string `json:"ref,omitempty"`
	Kept   string `json:"kept,omitempty"`
}

// TicketLine is one ticket's line of the report. Title is the approved
// plan's, empty without one. TimeToPR is from its start
// to its pull request, zero with none or no recorded opening. ReviewRounds
// is the reviewer's turns on it, CIRounds its CI fix rounds, and PeakMemory
// its highest resident memory over the run's samples.
type TicketLine struct {
	Ticket       string        `json:"ticket"`
	Title        string        `json:"title,omitempty"`
	Repo         string        `json:"repo,omitempty"` // owner/name it is built in
	State        string        `json:"state"`
	WaitReason   string        `json:"wait_reason,omitempty"`
	MovedTo      int64         `json:"moved_to,omitempty"` // the run that holds it now, when State is "moved"
	PR           int           `json:"pr,omitempty"`
	TimeToPR     time.Duration `json:"time_to_pr"`
	ReviewRounds int           `json:"review_rounds"`
	CIRounds     int           `json:"ci_rounds"`
	CostUSD      float64       `json:"cost_usd"`
	PeakMemory   int64         `json:"peak_memory_bytes"`
}

// PlanReading is the plan's usage, 0 to 1, at a moment of the run: the
// highest window not yet reset, and the seven-day window.
type PlanReading struct {
	At      time.Time `json:"at"`
	Current float64   `json:"current"`
	Weekly  float64   `json:"weekly"`
}

// Usage is the tokens and cost of some agent turns, as their runtime
// reported them.
type Usage struct {
	Ticket           string  `json:"ticket,omitempty"`
	Role             string  `json:"role,omitempty"`
	Turns            int     `json:"turns"`
	InputTokens      int64   `json:"input_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	CostUSD          float64 `json:"cost_usd"`
}

// Resource readings are the resources package's, so the sampler, the server
// and the client read the same JSON.
type (
	// ResourceUsage is CPU and resident memory; Usage is already token usage here.
	ResourceUsage = resources.Usage
	// Machine is the machine's size and what all of it uses.
	Machine = resources.Machine
	// AgentUsage is one agent turn's process group.
	AgentUsage = resources.AgentUsage
	// TicketUsage is one ticket's agents and Compose stack.
	TicketUsage = resources.TicketUsage
	// StackCheck is the latest result of one command run inside a stack.
	StackCheck = resources.StackCheck
	// Sample is one reading of a run, heaviest first.
	Sample = resources.Sample
	// PlanUsage is the plan's usage on a sample, with each of its windows.
	PlanUsage = resources.PlanUsage
	// PlanWindow is one plan usage window: its model, use and reset time.
	PlanWindow = resources.PlanWindow
	// TicketPeak is a ticket's peaks and averages over a run.
	TicketPeak = resources.TicketPeak
	// RunResources is every ticket's peaks over a run.
	RunResources = resources.RunResources
)

// GCOptions says which repository's leftovers to clean up and how.
type GCOptions struct {
	Repo      string        `json:"repo"`
	Worktrees string        `json:"worktrees"`
	Base      string        `json:"base"`
	Remote    string        `json:"remote"`
	Keep      time.Duration `json:"keep"`
	DryRun    bool          `json:"dry_run"`
}

// GCResult names the tickets whose leftovers were (or, on a dry run, would
// be) removed.
type GCResult struct {
	DryRun  bool     `json:"dry_run"`
	Removed []string `json:"removed"`
}

// MergeOptions says how to merge a ticket's pull request. An empty Method
// is the repo's own: a squash, with the conventions' subject, where the
// repo allows one, else a merge commit. GitHubRepo, when given, picks the newest run of that
// repository with a pull request for the ticket, as `afm merge` always has.
type MergeOptions struct {
	GitHubRepo string `json:"github_repo"`
	Method     string `json:"method"`
	By         string `json:"by,omitempty"` // who merged, for the ticket's timeline
	// Unconfirmed is a merge the person was not asked to confirm, as its
	// pull request was not ready when afm merge checked it: afm records the
	// request and merges nothing. It answers Merged only for a pull request
	// an earlier afm merge of the ticket merged, and otherwise refuses with
	// what it waits on now.
	Unconfirmed bool `json:"unconfirmed,omitempty"`
	// AheadOfOrder, when set, is why a person merges the ticket ahead of
	// its merge order, though a ticket it merges after has not merged;
	// afm records it with By.
	AheadOfOrder string `json:"ahead_of_order,omitempty"`
	// StopRunning merges a pull request while afm runs a CI fix round, a
	// builder turn or the review gate on it: the run stops that first and
	// records it. Without it such a merge is refused.
	StopRunning bool `json:"stop_running,omitempty"`
}

// MergeResult is a merged pull request.
type MergeResult struct {
	Ticket string `json:"ticket"`
	RunID  int64  `json:"run_id"`
	PR     int    `json:"pr"`
	Commit string `json:"commit"`
	URL    string `json:"url"`
	// Skipped names each producer the merge did not wait for and why, as
	// "merged without waiting for <ticket> (produces <surface>): <why>";
	// empty when it skipped none.
	Skipped []string `json:"skipped,omitempty"`
}

type approvalRequest struct {
	Reviewer string `json:"reviewer"`
}

type approvalResponse struct {
	Ticket   string `json:"ticket"`
	Reviewer string `json:"reviewer"`
}

// SayOptions is a message for an agent. A message to an agent with no turn
// running or to come in the run is refused, since nobody would read it,
// unless Queue asks to store it anyway. Answers is the message to the
// operator it answers, which leaves the inbox; with none, a message to a
// builder answers that builder's oldest unread question in the run.
type SayOptions struct {
	Body    string `json:"body"`
	Queue   bool   `json:"queue,omitempty"`
	Answers int64  `json:"answers,omitempty"`
}

// errorResponse is a refusal. A refused value also names its field and why.
type errorResponse struct {
	Error  string `json:"error"`
	Field  string `json:"field,omitempty"`
	Reason string `json:"reason,omitempty"`
}
