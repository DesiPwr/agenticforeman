// Package scheduler is afm's conductor loop for one run: it picks up ready
// tickets, builds up to N at once (worktree, builder agent, review gate, pull
// request), and moves each to done when a person merges its pull request.
package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/reference"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/waitgraph"
)

// Ticket states afm records in its store. The two the store reads itself
// are its constants, so its lease queries mean the same building.
const (
	StateQueued      = "queued" // ready to start, waiting for a builder
	StateBuilding    = store.TicketBuilding
	StateReview      = "review" // pull request open, waiting for a person to merge
	StateDone        = "done"
	StateStalled     = "stalled"
	StateHeld        = "held"
	StateInterrupted = store.TicketInterrupted
	StateClosed      = "closed"            // pull request closed without merging
	StateResumed     = store.TicketResumed // held, then a person put it back in the queue for a later run
	StateMoved       = "moved"             // resumed into a new run, which holds it now (store.Ticket.MovedTo)
)

// Tracker is the ticket tracker. *linear.Client is one.
type Tracker interface {
	ListReady(ctx context.Context, q tracker.Query) (tracker.ReadySet, error)
	// Get reads a ticket whose pull request the run takes up as it starts.
	Get(ctx context.Context, key string) (tracker.Ticket, error)
	MoveTo(ctx context.Context, key, state string) error
	Comment(ctx context.Context, key, body string) error
}

// Sandboxes makes, stops and retires ticket sandboxes. *sandbox.Manager is
// one.
type Sandboxes interface {
	Create(ctx context.Context, key, title string) (sandbox.Sandbox, error)
	// CreateFresh is Create on a new branch from the base, named as Create
	// names it plus suffix, for a ticket QA sent back.
	CreateFresh(ctx context.Context, key, title, suffix string) (sandbox.Sandbox, error)
	// CreateOn is Create on the branch the ticket already had, for one an
	// earlier start of afm left unfinished.
	CreateOn(ctx context.Context, key, branch string) (sandbox.Sandbox, error)
	Fail(ctx context.Context, sb sandbox.Sandbox) (string, error)
	Ready(ctx context.Context, sb sandbox.Sandbox) error
	Merged(ctx context.Context, sb sandbox.Sandbox) error
	// Changed summarises what a recovery ref changed against the base.
	Changed(ctx context.Context, sb sandbox.Sandbox, ref string) (string, error)
}

// Builder runs builder agents. Any runtime.Runtime is one, as is
// *runtime.Driver.
type Builder interface {
	Start(ctx context.Context, req runtime.Request) (runtime.Result, error)
	Resume(ctx context.Context, req runtime.Request) (runtime.Result, error)
}

// Gate reviews a built branch. *review.Gate is one.
type Gate interface {
	Run(ctx context.Context, in review.Input) (review.Outcome, error)
}

// Shipper opens pull requests and notices merges. *ship.Publisher is one.
type Shipper interface {
	Publish(ctx context.Context, t ship.Ticket, w ship.Work) (github.PR, error)
	Poll(ctx context.Context, waiting []ship.Waiting) (ship.Polled, error)
	// FinishMerge tries again to move a merged ticket Poll could not.
	FinishMerge(ctx context.Context, u ship.Unmoved) error
	// RecordNoChange posts on the ticket what its builder recorded, for one
	// Publish refused with a *ship.NoChange.
	RecordNoChange(ctx context.Context, key string, n *ship.NoChange) error
}

// Bases reads the remote base branch and merges it into tickets' branches.
// *sandbox.Manager is one.
type Bases interface {
	BaseHead(ctx context.Context) (string, error)
	Conflicts(ctx context.Context, sb sandbox.Sandbox) ([]string, error)
	MergeBase(ctx context.Context, sb sandbox.Sandbox) (sandbox.Merge, error)
	MergeBaseAgain(ctx context.Context, sb sandbox.Sandbox, tip string) (sandbox.Merge, error)
	Unresolved(ctx context.Context, sb sandbox.Sandbox, tip string) ([]string, error)
	// For a ticket that starts or resumes on a branch it already had:
	// PullBranch brings in the remote branch's commits, then CatchUp the base.
	PullBranch(ctx context.Context, sb sandbox.Sandbox) (sandbox.Merge, error)
	CatchUp(ctx context.Context, sb sandbox.Sandbox) (sandbox.Merge, error)
	// For a ticket continued after a restart, which merges only on a conflict.
	DryCatchUp(ctx context.Context, sb sandbox.Sandbox) (sandbox.DryMerge, error)
	Resolved(ctx context.Context, sb sandbox.Sandbox, m sandbox.Merge) ([]string, error)
}

// Store records tickets and sessions. *store.Store is one. The retry mark
// keeps a ticket's one retry across runs, and a resume request a person's
// note for the next run that builds the ticket.
type Store interface {
	SaveTicket(ctx context.Context, t store.Ticket) error
	SetTicketWaits(ctx context.Context, runID int64, key, waits string) error
	SaveSession(ctx context.Context, s store.Session) error
	AppendEvent(ctx context.Context, e store.Event) (store.Event, error)
	MarkTicketRetried(ctx context.Context, runID int64, key string) error
	TicketRetried(ctx context.Context, runID int64, key string) (bool, error)
	// TakeResume takes a person's request to resume a held ticket.
	TakeResume(ctx context.Context, runID int64, key string) (store.Resume, error)
	// ListResumes, GetRun and GetTicket find a resume waiting for this run
	// before it is taken, so a build that never starts leaves it; it is
	// matched on the ticket's repo in the run it was filed in.
	ListResumes(ctx context.Context, key string) ([]store.Resume, error)
	GetRun(ctx context.Context, id int64) (store.Run, error)
	GetTicket(ctx context.Context, runID int64, key string) (store.Ticket, error)
	// ListTickets, ListSessions and LatestTicketElsewhere find what an
	// earlier start of the run, or an earlier run, left unfinished.
	ListTickets(ctx context.Context, runID int64) ([]store.Ticket, error)
	ListSessions(ctx context.Context, runID int64) ([]store.Session, error)
	LatestTicketElsewhere(ctx context.Context, runID int64, key string) (store.Ticket, error)
	// LatestTicketInAnotherRun finds where a blocker of a waiting ticket
	// is built, so the run waits for it to merge there.
	LatestTicketInAnotherRun(ctx context.Context, runID int64, key string) (store.Ticket, error)
	// LeaveResumedElsewhere takes a ticket whose build here reached review
	// out of the other runs that had it only resumed.
	LeaveResumedElsewhere(ctx context.Context, runID int64, key string) ([]int64, error)
	// ListSubjectEvents finds the held tickets an earlier continue listed
	// queued, by their stall events (see repairRequeued).
	ListSubjectEvents(ctx context.Context, runID int64, subject string, kinds ...string) ([]store.Event, error)
	// ListKindEvents finds the tickets people added to the run by hand.
	ListKindEvents(ctx context.Context, runID int64, kinds ...string) ([]store.Event, error)
	// AddCriteriaEdit keeps a criteria edit afm could not write until the
	// operator closes it.
	AddCriteriaEdit(ctx context.Context, e store.CriteriaEdit) (store.CriteriaEdit, error)
}

// Surfaces is the plan graph and the leases on shared surfaces. *store.Store
// is one.
type Surfaces interface {
	UnfrozenConsumed(ctx context.Context, runID int64, ticket string) ([]string, error)
	// Beside lets a ticket hold a surface beside one it overlaps
	// additively there.
	GrantProducedLeasesBeside(ctx context.Context, runID int64, ticket string, beside store.Beside) ([]store.Lease, error)
	// For a fix round, which leases only the surfaces its push touches.
	GrantProducedLeasesOn(ctx context.Context, runID int64, ticket string, names []string, beside store.Beside) ([]store.Lease, error)
	// For any push, which leases the surfaces it touches outside its plan.
	GrantPushLeases(ctx context.Context, runID int64, ticket string, names []string, beside store.Beside) ([]store.Lease, error)
	ReleaseTicketLeases(ctx context.Context, runID int64, ticket, reason string) (int, error)
	KeepStoppedLeases(ctx context.Context, runID int64, ticket string) ([]store.Lease, error)
	ExpireIdleLeases(ctx context.Context, runID int64, idleSince time.Time) ([]store.Lease, error)
	// For the requests the architect or the DB agent decides during a
	// run, and the contracts a producer's brief asks for.
	ListSurfaces(ctx context.Context, runID int64) ([]store.Surface, error)
	ListLeases(ctx context.Context, runID int64) ([]store.Lease, error)
	PendingContracts(ctx context.Context, runID int64) ([]store.ContractVersion, error)
	ProducedWithConsumers(ctx context.Context, runID int64, ticket string) ([]store.Surface, error)
	// The frozen contracts a consumer reads in its brief: those of another
	// repo's surfaces, whose files are not in its worktree.
	FrozenFromOtherRepos(ctx context.Context, runID int64, ticket string) ([]store.ContractVersion, error)
	ProducersOf(ctx context.Context, runID int64, surface string) ([]string, error)
	ConsumersOf(ctx context.Context, runID int64, surface string) ([]string, error)
	// The frozen version its consumers keep when its writer is dropped
	FrozenContract(ctx context.Context, runID int64, surface string) (store.ContractVersion, error)
	// For requests to change a frozen contract, and the consumers with an
	// open pull request a new version sends back to building.
	PendingContractChanges(ctx context.Context, runID int64) ([]store.ContractChange, error)
	OpenPauses(ctx context.Context, runID int64, ticket string) ([]store.Pause, error)
	// For claims kept waiting for the ticket holding their surface alone,
	// granted once it lets go, or refused when the run ends first.
	WaitingLeases(ctx context.Context, runID int64) ([]store.LeaseWait, error)
	GrantWaitingLease(ctx context.Context, runID, id int64, reason string) error
	SetLeaseState(ctx context.Context, runID, id int64, state, reason string) error
}

// Architect decides what builders ask for during a run, each in fresh
// turns through the hub's tools. *plan.Architect is one.
type Architect interface {
	DecideContract(ctx context.Context, p plan.Proposal) (plan.Ruling, error)
	DecideClaim(ctx context.Context, c plan.Claim) (plan.Ruling, error)
	DecideChange(ctx context.Context, c plan.ChangeRequest) (plan.Ruling, error)
	DecideStall(ctx context.Context, st plan.Stall) (plan.Ruling, error)
	DecideApply(ctx context.Context, ap plan.Apply) (plan.Applied, error)
	AnswerQuestion(ctx context.Context, q plan.BuilderQuestion) (plan.Ruling, error)
}

// DBAgent decides claims on the surfaces it owns and reviews schema changes
// before a push, each in fresh turns. *plan.DB is one.
type DBAgent interface {
	DecideClaim(ctx context.Context, c plan.Claim) (plan.Ruling, error)
	ReviewChange(ctx context.Context, ch plan.SchemaChange) (plan.Ruling, error)
}

// Schema reads what a ticket's branch changes inside the DB-owned surfaces
// of its repo: the files and their diff, none when it changes nothing there.
// *pushcheck.Checker is one.
type Schema interface {
	SchemaChange(ctx context.Context, ticket, dir, branch string) ([]string, string, error)
}

// Pushes names the surfaces of a ticket's repo that pushing its branch
// changes files in, for a fix round to lease before it pushes,
// and those of them the ticket was never granted, for any push to lease
type Pushes interface {
	PushSurfaces(ctx context.Context, ticket, dir, branch string) ([]string, error)
	UnleasedSurfaces(ctx context.Context, ticket, dir, branch string) ([]string, error)
}

// Plan is the run's approved plan graph. plan.Plan is one.
type Plan interface {
	Planned(key string) bool             // placed in the plan graph
	Keys() []string                      // every planned ticket, in build order
	Rank(key string) int                 // place in the build order
	Shared(a, b string) (string, bool)   // the surface of a conflict set both are in
	Held(key string) (string, bool)      // held for a person, and why
	HeldOnReference(key string) bool     // held on the reference repo check
	WaitsFor(key string) []string        // planned tickets to see merged first: built on, or blockers
	TrackerBlockers(key string) []string // those of WaitsFor its own tracker links gave it at planning
	// ContractLink reports whether afm wrote blocker blocking key in the
	// tracker for a contract wait, which is not read back as a blocker
	ContractLink(blocker, key string) bool
	// WithoutBlocker is the plan with one of key's TrackerBlockers dropped,
	// its tracker link removed; false when it is not one.
	WithoutBlocker(key, blocker string) (plan.Plan, bool)
	MergesAfter(key string) []string     // planned tickets its pull request merges after
	ContractOf(key, other string) string // a surface key uses whose contract other writes, "" when none
	Additive(a, b, surface string) bool  // a and b only add to surface, so neither waits for the other there
	// WithOverlap is the plan with an overlap the operator classed while
	// the run builds, and ReclassedAdditive whether the operator or the
	// planner classed a pair additive the rule could not.
	WithOverlap(o plan.Overlap) (plan.Plan, error)
	ReclassedAdditive(a, b, surface string) bool
	// WithContractRelease is the plan with a contract wait the operator
	// released while the run builds, and ContractReleased whether one was
	WithContractRelease(r plan.ContractRelease) (plan.Plan, error)
	ContractReleased(ticket, writer string) bool
	// WithoutHeld is the plan with key off its held list, as when it is
	// dropped from the run; false when the plan does not hold it.
	WithoutHeld(key string) (plan.Plan, bool)
	// Untouched reports whether a pull request's changed files leave the
	// surface alone, by the plan's paths for it.
	Untouched(surface string, files []string) bool
	// HoldsContract is whether consumer waits on producer's contract on
	// surface by the one rule the inbox and afm merge read too, and
	// whether the plan knows the pair to say.
	HoldsContract(consumer, producer, surface string) (holds, decided bool)
}

// Deps are the pieces the scheduler drives. Without Surfaces, no ticket
// waits for a contract and no lease is ended. Without a Plan, tickets build
// in the tracker's order and none conflict. Without an Architect, nothing
// decides proposed contracts, lease claims or stalls during the run, and a
// stalled ticket stays stalled for a person. Without Bases,
// a moved base branch is not noticed. Without CI, a failed check waits for a
// person. Without Capacity, a ticket starts whenever a builder is free.
// Without DB and Schema, claims on DB-owned surfaces go to the architect,
// which refuses them, and schema changes are pushed unreviewed.
type Deps struct {
	Tracker   Tracker
	Sandboxes Sandboxes
	Builder   Builder
	Gate      Gate
	Shipper   Shipper
	Store     Store
	Surfaces  Surfaces
	Plan      Plan
	Architect Architect
	DB        DBAgent
	Schema    Schema
	Pushes    Pushes // optional: without it a fix round pushes with no lease, the push check judging it
	Bases     Bases
	CI        CI
	Reviews   Reviews // optional: without it a person's requested changes wait for a person
	// PRFiles is optional: without it a ticket held behind another's open
	// pull request waits for it to merge, whatever it changes.
	PRFiles PRFiles
	// Packages is optional: what the run's own repo's Go tests reach, from
	// its clone, so a failing test outside the change is rerun.
	Packages  GoPackages
	Reworks   Reworks // optional: without it no person sends an open pull request back with a note
	Capacity  Capacity
	Commits   Commits   // optional: without it a refused commit subject stalls the ticket
	Decisions Decisions // optional: without it no ticket waits for a person's decision
	// Questions are builders' questions to the architect. Optional: without
	// it none is put to the architect or raised to the person.
	Questions Questions
	// Lanes are the run's other repos, by owner/name in any case: a ticket
	// Config.TicketRepos puts in one is built, shipped, checked and merged
	// through its lane, and every other ticket through the pieces above.
	Lanes map[string]Lane
	// Repairs say which tickets wait for a red base's fix ticket to build
	// first. Optional: without it no ticket waits for one.
	Repairs Repairs
	// BlockerPRs read blockers' pull requests in other repos from GitHub,
	// for QA and the architect. Optional: without it neither is told.
	BlockerPRs BlockerPRs
	// MergedBlockers find blockers merged on GitHub that the tracker still
	// lists not done. Optional: without it only the tracker's status counts.
	MergedBlockers MergedBlockers
	// Joiner places tickets that join the run after planning in its plan.
	// Optional: without it none joins.
	Joiner Joiner
	// Builders are the builders the store records running. Optional:
	// without it a restart stops no stray builder, and the scaler knows
	// only this run's.
	Builders Builders
	// Procs finds and stops the processes builders run in. Optional:
	// without it the system's are used.
	Procs Procs
	// Readier marks a ticket's draft ready once CI passed on it. Optional:
	// without it only the server's sweep marks drafts ready.
	Readier Readier
	// Rerouter plans a ticket the run took out, as it belongs in another
	// repo, on that repo. Optional: without it the ticket only goes back
	// to the tracker's ready state.
	Rerouter Rerouter
	// Ledger is afm's clause ledger, which a moved criterion's clauses
	// follow. Optional: without it only the tickets change.
	Ledger Ledger
	// RequestNotes reads a person's note on a ticket request into the
	// edits afm makes. Optional: without it an answer with a note to a
	// request moving a criterion goes back to its person.
	RequestNotes RequestNotes
	// MCPProbe tries a pack-named MCP server afm holds tickets for, so
	// they retry once it answers. Optional: without it only a person's
	// answer retries them.
	MCPProbe MCPProbe
	// Placement chooses the machine each ticket builds on. Optional:
	// without it every ticket builds on the conductor (ConductorOnly).
	Placement Placement
	// Workers build tickets placed on worker machines, each adding its
	// slots to how many build at once. Optional: without it a
	// ticket placed on a worker builds on the conductor, or through Remote
	// when the run has one.
	Workers Workers
	// Remote builds a ticket placed on a worker machine as the conductor's
	// own job, handing its builder's step to the worker, when
	// the run has no Workers. Optional: without either every ticket builds
	// on the conductor, wherever it was placed.
	Remote Remote
	// Health hears how each ticket's build went on each machine.
	// Optional.
	Health Health
	// Pins are the machines people pinned tickets to. Optional:
	// without it no ticket is pinned.
	Pins Pins
	Log  *slog.Logger // optional
}

// Ledger records which tickets carry each requirement clause. *store.Store
// is one.
type Ledger interface {
	SetLedger(ctx context.Context, e store.LedgerEntry) error
	RemoveCarrier(ctx context.Context, clause, ticket string) error
	TicketClauses(ctx context.Context, ticket string) ([]string, error)
}

// RequestNotes reads a person's note on a ticket request into the edits
// it makes to each ticket. *plan.Architect is one.
type RequestNotes interface {
	ApplyRequestNote(ctx context.Context, n plan.RequestNote) (plan.RequestEdits, error)
}

// Readier marks the ticket's draft pull request ready for review when the
// same rules as the server's sweep allow it (CI passed, afm's review
// clean, its turn in the merge line), and does nothing otherwise.
type Readier interface {
	MarkReady(ctx context.Context, key string) error
}

// Repairs say whether a ticket waits for the fix ticket of a red base in
// its repo: why it waits, empty when it does not.
type Repairs interface {
	FixFirst(ctx context.Context, key string) (string, error)
}

// Config is one run's settings. Query.State is the tracker's ready state;
// interrupted tickets go back to it.
type Config struct {
	RunID int64
	Query tracker.Query
	// Pools are the role pools the scaler grows, one agent per
	// ScaleInterval (zero means every 30 seconds). QAWait is how long a
	// build waits for QA before another QA agent is added; zero means five
	// minutes. Clock is the scaler's clock, and the one idle leases are
	// timed by; nil means time.Now.
	Pools           Pools
	ScaleInterval   time.Duration
	QAWait          time.Duration
	Clock           func() time.Time
	PollInterval    time.Duration
	InProgressState string
	// DoneState is the tracker's done status, where afm moves a question
	// ticket once its answer is applied; empty leaves them where they are.
	DoneState string
	// DecisionsInTracker are the kinds of decision the run files in the
	// tracker as question tickets, as the pack's [decisions] in_tracker
	// lists them; nil files none. The others stay in afm's inbox, but for
	// a decision only the product owner can decide, which is filed whatever
	// its kind.
	DecisionsInTracker []string
	Base               string   // what branches are compared with, such as origin/main
	BuilderArgs        []string // CLI flags for builder turns
	// References are the pack's reference repos, copied read-only under
	// ReferenceRoot for each ticket's builder and QA; none when either is
	// empty.
	References    []reference.Repo
	ReferenceRoot string
	Runtime       string // recorded with each session
	// CommitShape is the repo's commit subject shape, such as
	// "type(scope): summary (KEY)", told to each builder; empty says none.
	CommitShape string
	// LeaseIdle ends a granted lease after this long with no edit under
	// it; zero keeps leases until their ticket leaves building.
	LeaseIdle time.Duration
	// CIRounds is how many times a red CI goes back to the builder before
	// the ticket stalls; zero means defaultCIRounds.
	CIRounds int
	// CIInfraBackoff is how long afm waits before rerunning a check that
	// failed for infrastructure reasons a second time on the same head;
	// zero means defaultCIInfraBackoff.
	CIInfraBackoff time.Duration
	// ChangeRounds is how many times a person's requested changes go back
	// to the builder before the ticket is held; zero means
	// DefaultChangeRounds.
	ChangeRounds int
	// ReviewChecks name the checks that are reviews, such as
	// "ai-review / Claude review": a failed one goes straight to a fix
	// round, as a verdict does not change on a rerun.
	ReviewChecks []string
	// RerunFailed reads the operator's switch to re-run a failed check
	// once before a fix round: false sends a failure the branch
	// cannot have caused, flaky or outside its reach, straight to a fix
	// round. Nil is on, afm's behaviour before the switch.
	RerunFailed func(ctx context.Context) bool
	// CIIgnore name the checks that do not count toward a pull request's CI
	// verdict, as the pack's and project's ci.ignore list them; every other
	// check on its head counts, required by the branch rules or not.
	CIIgnore []string
	// LocalChecks are the pack's [ci] local_only checks, by command: checks
	// the repo runs only locally or by hand. Builders run them through
	// run_check, and a criterion naming one is met by that recorded run on
	// the pull request's head, never by waiting on GitHub.
	LocalChecks []string
	// TestCommands are the run's named one-test commands, such as go and
	// e2e for a repo with tests in two runners, which builders pick by name
	// in run_check; CheckRepeatMax is the most times one run_check may run
	// (zero: checkrun's default).
	TestCommands   map[string]string
	CheckRepeatMax int
	// CINoChecksGrace is how long a pull request's head may have no check at
	// all before afm decides its repo reports none; zero means
	// defaultCINoChecksGrace. CINoChecksAllowed, set by the pack or project,
	// treats CI as passed then, rather than holding the ticket.
	CINoChecksGrace   time.Duration
	CINoChecksAllowed bool
	// Tune, when set, is read at each scaler tick for settings a person
	// changed while the run builds; nil keeps Pools and PollInterval.
	Tune func(ctx context.Context) (Tuning, error)
	// TicketRepos is the repo each planned ticket is built in, owner/name,
	// from the approved plan; a ticket it does not name is recorded in the
	// run's repo.
	TicketRepos map[string]string
	// Repos are every repo the run holds, owner/name: a ticket whose Repo:
	// line names another, stalled, is rerouted. Empty: unknown.
	Repos []string
	// QuestionWait is how long a builder's question or blocking message to
	// the architect waits for its reply before afm raises it to the person;
	// zero means five minutes.
	QuestionWait time.Duration
	// PersonWait is how long a builder whose turn ended on a decision put
	// to a person waits for their answer before afm holds its ticket; zero
	// means thirty minutes.
	PersonWait time.Duration
	// GitHubLow, when set, says GitHub's REST allowance is low: polls then
	// read pull requests on GitHub only one in lowEvery, until it resets.
	GitHubLow func() bool
	// Epic is the epic whose ready tickets filed after planning join the
	// run, as Query lists them; empty for a run that takes only its named
	// tickets. Tickets added by hand join either way.
	Epic string
	// TrackerGrace is how long a run rides out a tracker whose ready
	// listing fails, retrying with backoff, before it stops; zero means
	// DefaultTrackerGrace.
	TrackerGrace time.Duration
	// MissingServers are the MCP servers the pack names that the operator
	// has not added, each put to the operator at run start.
	MissingServers []MissingServer
	// MCPProbeEvery is how often an unreachable server is probed; zero
	// means DefaultMCPProbeEvery.
	MCPProbeEvery time.Duration
}

// Scheduler runs one afm run.
type Scheduler struct {
	d     Deps
	cfg   Config
	log   *slog.Logger
	scale *scaler
	// scaleTicks replaces the scaler's ticker when set, so a test decides
	// when each tick comes.
	scaleTicks <-chan time.Time
	// tuned is the tuning in force and refused the last one refused; only
	// Run's goroutine touches them.
	tuned, refused Tuning
	// planMu guards d.Plan and cfg.TicketRepos, which a ticket joining the
	// run changes while builds read them (see planNow).
	planMu sync.RWMutex
	// marksMu guards marks, which builds set as their builder's turn ends
	// and clear at their next step (see watchEndedTurns).
	marksMu sync.Mutex
	marks   turnMarks
	// linksMu guards links, the tracker's blocker links of the last
	// listing, which builds read (see blockersOf).
	linksMu sync.Mutex
	links   map[string][]string
	// placedMu guards placed, the machine each ticket was placed on as it
	// started, which its build reads (see place).
	placedMu sync.Mutex
	placed   map[string]string
}

// New checks cfg and returns a scheduler.
func New(d Deps, cfg Config) (*Scheduler, error) {
	if err := cfg.Pools.Validate(); err != nil {
		return nil, err
	}
	if err := checkLanes(d.Lanes); err != nil {
		return nil, err
	}
	switch {
	case cfg.PollInterval <= 0:
		return nil, errors.New("scheduler: a poll interval is required")
	case cfg.RunID == 0:
		return nil, errors.New("scheduler: a run is required")
	case cfg.Query.State == "" || cfg.InProgressState == "":
		return nil, errors.New("scheduler: the ready and in-progress states are required")
	case cfg.Base == "":
		return nil, errors.New("scheduler: a base is required")
	}
	log := d.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	cfg.ScaleInterval = cmp.Or(cfg.ScaleInterval, scaleInterval)
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	s := &Scheduler{d: d, cfg: cfg, log: log, tuned: Tuning{Pools: cfg.Pools, Poll: cfg.PollInterval},
		marks: turnMarks{at: map[string]time.Time{}, warned: map[string]bool{}}}
	s.scale = newScaler(cfg.Pools, cfg.Clock, cmp.Or(cfg.QAWait, defaultQAWait), s.appendEvent)
	return s, nil
}

// appendEvent records a scaler event in this run. A store failure is
// logged, not fatal, as for tickets.
func (s *Scheduler) appendEvent(ctx context.Context, e store.Event) {
	e.RunID = s.cfg.RunID
	if _, err := s.d.Store.AppendEvent(context.WithoutCancel(ctx), e); err != nil {
		s.log.Warn("record scaler event", "kind", e.Kind, "subject", e.Subject, "err", err)
	}
}

// loop is the state one Run owns. Only Run's goroutine touches it; workers
// report back over a channel.
type loop struct {
	// overlapsSeen is the last overlap class event taken into the plan.
	overlapsSeen int64
	// releasesSeen is the last contract wait release event taken into it.
	releasesSeen int64
	seen         map[string]bool
	awaiting     map[string]string // ready but waiting, held if the run ends first, to the reason last logged
	ciWaits      map[string]string // pull requests whose CI fix round waits, to why as recorded on the ticket
	// waits is why each ticket not yet started waits, as last saved, and
	// marked those given a reason at this listing.
	waits    map[string]string
	marked   map[string]bool
	inflight map[string]bool
	// onWorker are the inflight tickets building on a worker machine, to
	// its name: they take a slot of that worker, not a conductor builder.
	onWorker map[string]string
	left     map[string]bool // built in this run and no longer building
	// builderWaits is each ticket not assigned a builder as the store
	// records one running for it, to why as last logged.
	builderWaits map[string]string
	merged       map[string]bool // built in this run, its pull request merged
	closed       map[string]bool // built in this run, its pull request closed unmerged
	dropped      map[string]bool // dropped from the run: it will never build nor merge
	// mergeWait is the merge a consumer waits for, by ticket, as last
	// recorded (see setMergeWait).
	mergeWait map[string]string
	// depWaits marks the merge waits mergesFirst set, and needs the planned
	// tickets each ticket's builder reported needing (see needs.go).
	depWaits map[string]bool
	needs    map[string][]string
	known    map[string]tracker.Ticket
	blocked  map[string]bool // waiting on blockers at the last listing, so may still become ready
	waiting  map[string]waitingPR
	// mergedBlockers are the blockers found merged on GitHub, by key;
	// blockerNoted the "ticket blocker" pairs whose timeline says so, and
	// blockerLooked when each blocker not found merged was last looked for
	mergedBlockers map[string]BlockerPR
	blockerNoted   map[string]bool
	blockerLooked  map[string]time.Time
	// unmoved are merged tickets whose tracker move failed, tried again
	// with backoff (unmoved.go).
	unmoved map[string]*unmovedMerge
	stopErr error // auth failure or usage cap: start nothing more
	results chan result

	brokering bool            // an architect turn is deciding a request
	tried     map[string]bool // requests put to the architect, by request key
	rulings   chan ruled
	// filingFails counts, by decision, the polls in a row a ticket request's
	// filing has failed.
	filingFails map[int64]int

	baseDue  bool   // a poll came since the base was last fetched
	baseHead string // the base commit last fetched
	// laneHeads are the base commits last fetched in the run's other repos,
	// by lane name (see headOf).
	laneHeads map[string]string

	ciDue       bool // a poll came since CI was last read
	rulesWarned bool // unreadable branch rules were logged, once a run

	pauseDue bool // a poll came since open pull requests were last checked for contract pauses

	changesDue bool                    // a poll came since open pull requests' reviews were last read
	changes    map[string]*changeState // what afm did about each ticket's requested changes
	reworksDue bool                    // a poll came since people's reworks were last read
	// slowSkipped counts the polls that skipped GitHub's reads in a row
	// while its allowance is low.
	slowSkipped int

	starting int             // builders started since the last poll tick, which a reading may not see yet
	roomWait map[string]bool // tickets waiting for capacity

	stalls  map[string]*stalled // waiting for the architect to decide
	retries map[string]*stalled // to build again with a new builder
	retried map[string]bool     // retried once in this run already

	claimWaits map[string]*claimWait // builders paused while their claims wait
	// requestWaits are tickets waiting on their builder's ticket request,
	// which a person decides.
	requestWaits map[string]*requestWait

	queued      map[string]bool // could start at the last listing but for a free builder
	retryQueued bool            // a retry waited for a free builder at the last try
	// Open pull requests whose update (base, CI fix, rebuild) waits for a
	// free builder.
	updateQueued map[string]bool
	// fixQueued are the open pull requests whose CI or review fix round
	// waits for a builder, each by where the wait came from; new work
	// leaves them one each (see fixesWaitingForABuilder).
	fixQueued map[string]map[string]bool

	sendBacks map[string]string // open pull requests a person's decision sends back to building, with the prompt

	// decisionWaits are the ready tickets held for a person's decision at
	// the last listing: the run waits for those rather than ending.
	decisionWaits map[string]bool
	// fixWaits are the ready tickets waiting at the last listing for a red
	// base's fix ticket to build first: the run waits for those too.
	fixWaits map[string]bool
	// pinWaits are the ready tickets waiting at the last listing for the
	// machine they are pinned to: the run waits for those too.
	pinWaits map[string]bool
	// roundOn are the open pull requests whose round may go to the worker
	// each is pinned to, by ticket; while the round builds, its slot there
	// counts busy.
	roundOn map[string]string
	// workerBaseRounds counts the base update rounds handed to a pinned
	// worker since its pull request last merged cleanly.
	workerBaseRounds map[string]int

	// continuing is the work an earlier start left for tickets to build
	// again, taken as each starts (see carryOn).
	continuing map[string]*carried
	// usageWaits are why the tickets placement found no machine under the
	// plan usage limit for, this pass, wait.
	usageWaits map[string]string
	// turnNotes are what a ticket's next turn, being decided, would tell
	// its builder, which a turn moved for plan usage takes to the other
	// machine's builder.
	turnNotes map[string]string
	// moved are the turns moved to a worker for plan usage whose results
	// have not come back.
	moved map[string]*movedTurn
	// restartLeft are the tickets continuing from what the run left when
	// it last stopped that nothing in this start has touched since, with
	// when they were continued; holdEndedContinued judges only these
	// leaves it, though its work stays in continuing for its build.
	restartLeft map[string]time.Time
	// began is when this Run began, so a turn that ended after it is told
	// from one an earlier start saw end.
	began time.Time
	// kept are the tickets that were building when the run last stopped
	// and got their leases back, to the surfaces kept, until each starts
	// (see keepLeases).
	kept map[string][]string
	// stuck is why each planned ticket afm left in progress, but is not
	// building, can never become ready, as saved (see markStuck).
	stuck map[string]string
	// movedHere are the tickets a build this start launched moves to the
	// in-progress status, until the tracker lists them ready again; one
	// listPlanned finds there with nothing building it goes back to the
	// queue rather than being held as stuck (see unstick).
	movedHere map[string]bool
	// cycleWins are the tickets each ticket may build beside despite
	// their conflict set, as afm broke a circular wait for it, and
	// cyclesTold the circular waits already told (see unwindWaits).
	cycleWins  map[string]map[string]bool
	cyclesTold map[string]bool
	// orphans are the consumers held because no producer would freeze a
	// contract or merge, requeued tracks the tickets held for afm's own
	// failure already built again in this start, and heldWaits are the
	// tickets held for a wait at the last poll (see requeueHeld).
	orphans   map[string]bool
	requeued  map[string]bool
	heldWaits map[string]bool
	// blockers are the tracker's unfinished blockers of each ticket
	// waiting on them at the last listing, and graphSaid the wait graph
	// last written to the event log (see unwindWaits).
	blockers  map[string][]string
	graphSaid string
	// linked are the tracker's blocker links of each ticket at the last
	// listing, finished or not; a ticket missing was not read for links.
	linked map[string][]string
	// splitOf are the run's split tickets, each to the ticket it was split
	// off, as last read: a split never waits for its source to merge
	splitOf map[string]string
	// graph is the wait graph of the last poll, and holdWins the merges
	// each ticket goes on without waiting for, as afm broke a circular
	// wait for it.
	graph    *waitgraph.Graph
	holdWins map[string]map[string]bool
	// firstWaits are the tickets each ticket not started waited for at the
	// last start pass, as they share a conflict set and others wait on
	// those (behindWaitedOn), so the wait graph sees them.
	firstWaits map[string]waitEdge
	// contractMerges are the producers each consumer is held until they
	// merge, as a contract it uses was never frozen (see contractsFrozen).
	contractMerges map[string][]string
	// contractWaits are the contracts each consumer not started waits to
	// see frozen, on each producer, and contractWins the producers each
	// goes on without waiting for, as afm broke a circular wait for it
	contractWaits map[string][]contractWait
	contractWins  map[string]map[string]bool

	// joining are the tickets the architect is placing in the plan, each
	// result coming on joins, and joinTried those already tried (see
	// joinNew).
	joining   map[string]bool
	joinTried map[string]bool
	joins     chan joinResult
	// refused are the tickets added to the run that cannot join it, each
	// listed queued with why (see notJoining), until one joins.
	refused map[string]bool

	// cancels stops each ticket's build in progress, for an operator's
	// hold, and holdsTaken are the hold requests already carried out (see
	// takeHolds).
	cancels    map[string]context.CancelCauseFunc
	holdsTaken map[int64]bool
	// rounds stops each round or turn on an open pull request in progress,
	// for afm merge --stop-running; mergeStops are those it stopped, until
	// they end, and mergeStopsTaken the requests carried out (see
	// takeMergeStops).
	rounds          map[string]context.CancelCauseFunc
	mergeStops      map[string]MergeStop
	mergeStopsTaken map[int64]bool
	// roundHolds are the rounds an operator's hold stopped, until they end.
	roundHolds map[string]HoldAsked
	// dropsTaken are the operator's drop requests already carried out, and
	// closedPolls the polls since the tracker was last read for tickets it
	// closed (see takeDrops and syncClosed).
	dropsTaken  map[int64]bool
	closedPolls int
	// replansTaken are the operator's replan requests already carried
	// out (see takeReplans).
	replansTaken map[int64]bool
	// addsPolled is how many tickets were added to the run by hand as of
	// its last poll (see addedSincePoll).
	addsPolled int
	// outage is the run's wait on a tracker whose ready listing fails,
	// nil while it answers (see trackerFailed).
	outage *TrackerWait
	// probedAt is when each unreachable MCP server was last probed.
	probedAt map[string]time.Time
	// probeRetries counts, per server, the retries a probe brought.
	probeRetries map[string]int
}

func newLoop() *loop {
	return &loop{
		seen: map[string]bool{}, awaiting: map[string]string{}, ciWaits: map[string]string{}, waits: map[string]string{}, marked: map[string]bool{}, inflight: map[string]bool{}, left: map[string]bool{},
		builderWaits: map[string]string{},
		merged:       map[string]bool{}, closed: map[string]bool{}, dropped: map[string]bool{}, mergeWait: map[string]string{}, depWaits: map[string]bool{}, needs: map[string][]string{},
		known: map[string]tracker.Ticket{}, waiting: map[string]waitingPR{}, unmoved: map[string]*unmovedMerge{}, results: make(chan result),
		filingFails: map[int64]int{}, tried: map[string]bool{}, rulings: make(chan ruled), baseDue: true, ciDue: true, pauseDue: true,
		stalls: map[string]*stalled{}, retries: map[string]*stalled{}, retried: map[string]bool{}, probedAt: map[string]time.Time{}, probeRetries: map[string]int{},
		queued: map[string]bool{}, updateQueued: map[string]bool{}, fixQueued: map[string]map[string]bool{}, roomWait: map[string]bool{},
		claimWaits: map[string]*claimWait{}, sendBacks: map[string]string{}, decisionWaits: map[string]bool{}, fixWaits: map[string]bool{},
		changesDue: true, reworksDue: true, changes: map[string]*changeState{}, laneHeads: map[string]string{},
		continuing: map[string]*carried{}, usageWaits: map[string]string{}, turnNotes: map[string]string{}, moved: map[string]*movedTurn{}, restartLeft: map[string]time.Time{}, kept: map[string][]string{}, stuck: map[string]string{}, movedHere: map[string]bool{}, requestWaits: map[string]*requestWait{},
		cycleWins: map[string]map[string]bool{}, cyclesTold: map[string]bool{},
		orphans: map[string]bool{}, requeued: map[string]bool{}, heldWaits: map[string]bool{}, blockers: map[string][]string{},
		graph: waitgraph.New(), holdWins: map[string]map[string]bool{}, firstWaits: map[string]waitEdge{}, contractMerges: map[string][]string{},
		contractWaits: map[string][]contractWait{}, contractWins: map[string]map[string]bool{},
		mergedBlockers: map[string]BlockerPR{}, blockerNoted: map[string]bool{}, blockerLooked: map[string]time.Time{},
		joining: map[string]bool{}, joinTried: map[string]bool{}, joins: make(chan joinResult), refused: map[string]bool{},
		cancels: map[string]context.CancelCauseFunc{}, holdsTaken: map[int64]bool{}, dropsTaken: map[int64]bool{},
		replansTaken: map[int64]bool{},
		rounds:       map[string]context.CancelCauseFunc{}, mergeStops: map[string]MergeStop{}, mergeStopsTaken: map[int64]bool{},
		roundHolds: map[string]HoldAsked{},
	}
}

// waitingPR is an open pull request. checked is the base commit it was last
// checked against, and conflicts the files it conflicts in with that commit.
// checkFailed is set when that check failed, so it is tried again next poll.
// ci is where its CI stands.
type waitingPR struct {
	pr          int
	sb          sandbox.Sandbox
	t           tracker.Ticket
	session     string
	checked     string
	conflicts   []string
	checkFailed bool
	ci          ciState
	attempt     int
	files       prFiles
	// stoppedAt is when afm merge --stop-running stopped its round, so no
	// other starts while the merge is under way (mergeUnderWay).
	stoppedAt time.Time
}

// Run builds ready tickets until nothing is building, waiting for a merge, or
// ready, then returns. It returns early, once running builders finish, on an
// auth failure or the usage cap (wrapped), or when ctx is cancelled.
func (s *Scheduler) Run(ctx context.Context) error {
	l := newLoop()
	l.began = s.cfg.Clock()
	// Tickets added before the start are taken in by carryOn and the
	// first listing.
	l.addsPolled = s.addsCount(ctx)
	tick := time.NewTicker(s.cfg.PollInterval)
	defer tick.Stop()
	scaleTicks, stop := s.scaleTicker()
	defer stop()
	s.stopStrayBuilders(ctx)
	s.closeEarlierWait(ctx)
	s.carryOn(ctx, l)
	s.syncClosed(ctx, l)
	s.repairRequests(ctx)
	s.askMissingServers(ctx)
	for {
		s.expireIdleLeases(ctx)
		s.applyOverlapClasses(ctx, l)
		s.readReviewFiles(ctx, l)
		s.list(ctx, l)
		s.launchRetries(ctx, l)
		// A merge can make a blocked ticket ready, and a merge or a close
		// ends a consumer's wait for its producer, so list once more before
		// deciding the run is finished.
		if s.pollWaiting(ctx, l) > 0 {
			s.list(ctx, l)
		}
		s.retryUnmoved(ctx, l)
		s.checkBase(ctx, l)
		s.checkCI(ctx, l)
		s.checkPaused(ctx, l)
		s.checkSendBacks(ctx, l)
		s.checkChanges(ctx, l)
		s.checkReworks(ctx, l)
		s.grantWaiting(ctx, l)
		s.applyRequests(ctx, l)
		s.readAskedKeys(ctx)
		s.applyCIReruns(ctx, l)
		s.applyServerAnswers(ctx, l)
		s.probeServers(ctx, l)
		s.raiseLate(ctx)
		s.broker(ctx, l)
		if s.ends(ctx, l) {
			return l.stopErr
		}
		select {
		case r := <-l.results:
			s.collect(ctx, l, r)
		case ru := <-l.rulings:
			s.ruled(ctx, l, ru)
		case j := <-l.joins:
			s.joined(ctx, l, j)
		case <-tick.C:
			s.polled(ctx, l)
		case <-scaleTicks:
			s.retune(ctx, tick)
			s.scaleUp(ctx, l)
		case <-ctx.Done():
			err := fmt.Errorf("run stopped: %w", ctx.Err())
			// Set before draining, so a stall that arrives now is held
			// rather than queued for an architect that will not be asked.
			if l.stopErr == nil {
				l.stopErr = err
			}
			s.drain(ctx, l)
			s.stopKept(ctx, l)
			s.holdUndecided(ctx, l, l.stopErr)
			return err
		}
	}
}

// ends reports whether the run ends now, nothing being left to do nor any
// cycle of waits afm could break (unwindAtEnd) nor ticket a decision still
// holds (heldForDecisions) nor ticket waiting on a blocker not held for a
// person (waitsOnBlockers), holding what is undecided.
func (s *Scheduler) ends(ctx context.Context, l *loop) bool {
	if !l.finished() || l.ridingOutTracker() || s.unwindAtEnd(ctx, l) || s.freeHeld(ctx, l) || s.heldForDecisions(ctx, l) || s.waitsOnBlockers(ctx, l) ||
		s.addedSincePoll(ctx, l) || s.replanning(ctx, l) {
		return false
	}
	s.stopKept(ctx, l)
	stoppedBy(ctx, l)
	s.holdUndecided(ctx, l, l.stopErr)
	return true
}

// polled marks what a poll tick makes due. Reads of pull requests on
// GitHub come due less often while its allowance is low.
func (s *Scheduler) polled(ctx context.Context, l *loop) {
	l.baseDue, l.pauseDue = true, true
	if s.githubDue(l) {
		l.ciDue, l.changesDue, l.reworksDue = true, true, true
	}
	l.starting = 0
	l.addsPolled = s.addsCount(ctx)
	s.syncDecisions(ctx)
	s.takeHolds(ctx, l)
	s.takeMergeStops(ctx, l)
	s.takeDrops(ctx, l)
	s.applyDrops(ctx, l)
	s.takeReplans(ctx, l)
	s.applyPlanAnswers(ctx, l)
	if l.closedDue() {
		s.syncClosed(ctx, l)
	}
	s.requeueHeld(ctx, l)
	s.unwindWaits(ctx, l)
	s.watchEndedTurns(ctx, l)
}

// lowEvery is how many polls apart the scheduler reads pull requests' CI,
// reviews and reworks on GitHub while its allowance is low: every five
// minutes at the 30-second poll.
const lowEvery = 10

// githubDue says this poll reads pull requests on GitHub: every poll,
// unless GitHub's allowance is low, then one in lowEvery until it resets.
func (s *Scheduler) githubDue(l *loop) bool {
	if s.cfg.GitHubLow == nil || !s.cfg.GitHubLow() {
		l.slowSkipped = 0
		return true
	}
	if l.slowSkipped++; l.slowSkipped < lowEvery {
		return false
	}
	l.slowSkipped = 0
	return true
}

// stoppedBy records a cancelled ctx as why a finished run stopped: the last
// builder can end on the cancel and be collected before the loop sees
// ctx.Done, and the run still stopped on it.
func stoppedBy(ctx context.Context, l *loop) {
	if l.stopErr == nil && ctx.Err() != nil {
		l.stopErr = fmt.Errorf("run stopped: %w", ctx.Err())
	}
}

// scaleTicker is when the scaler ticks, and what stops it.
func (s *Scheduler) scaleTicker() (<-chan time.Time, func()) {
	if s.scaleTicks != nil {
		return s.scaleTicks, func() {}
	}
	t := time.NewTicker(s.cfg.ScaleInterval)
	return t.C, t.Stop
}

// scaleUp lets the scaler add an agent, telling it whether a ticket waits
// for a builder. After a stop error nothing new starts, so none is added.
func (s *Scheduler) scaleUp(ctx context.Context, l *loop) {
	if l.stopErr == nil {
		s.scale.tick(ctx, len(l.queued) > 0 || l.retryQueued || l.updateWaits())
	}
}

// updateWaits reports whether an open pull request's update waits for a
// builder, forgetting those no longer open (merged, closed or started).
func (l *loop) updateWaits() bool {
	for key := range l.updateQueued {
		if _, open := l.waiting[key]; !open {
			delete(l.updateQueued, key)
		}
	}
	return len(l.updateQueued) > 0
}

// finished reports whether nothing is building or being decided and nothing
// waits for a merge, the architect, a retry, capacity, a claim, a person's
// decision, a ticket request, a red base's fix or a builder the ticket has
// running elsewhere, or, once a stop error came in, nothing is building or
// being decided.
func (l *loop) finished() bool {
	idle := len(l.waiting) == 0 && len(l.unmoved) == 0 && len(l.stalls) == 0 && len(l.retries) == 0 && len(l.roomWait) == 0 && len(l.claimWaits) == 0 &&
		len(l.decisionWaits) == 0 && len(l.fixWaits) == 0 && len(l.requestWaits) == 0 && len(l.builderWaits) == 0 && len(l.pinWaits) == 0
	return len(l.inflight) == 0 && !l.brokering && len(l.joining) == 0 && (idle || l.stopErr != nil)
}

// list launches ready tickets unless a stop error came in. A failed
// listing is ridden out, the run going on and listing again after a
// backoff, until the tracker has failed for the grace: then it is the
// run's stop error, so nothing new starts and the run stops once what is
// building finishes.
func (s *Scheduler) list(ctx context.Context, l *loop) {
	if l.stopErr != nil {
		return
	}
	if err := s.launchReady(ctx, l); errors.Is(err, ErrTrackerDown) {
		l.stopErr = err
	}
}

// drain waits for running builds and the architect's turn to wind down
// after a cancel. Their leases are still released, so the store is not left
// with holders that are gone.
func (s *Scheduler) drain(ctx context.Context, l *loop) {
	for len(l.inflight) > 0 || l.brokering || len(l.joining) > 0 {
		select {
		case r := <-l.results:
			s.collect(context.WithoutCancel(ctx), l, r)
		case ru := <-l.rulings:
			s.ruled(context.WithoutCancel(ctx), l, ru)
		case j := <-l.joins:
			s.joined(context.WithoutCancel(ctx), l, j)
		}
	}
}

// launchReady starts builders for unseen ready tickets while builders are
// free, in the tracker's priority order, and records held tickets once. A
// ticket that could start but for a free builder is queued, which asks the
// scaler for another.
func (s *Scheduler) launchReady(ctx context.Context, l *loop) error {
	if !s.trackerDue(l) {
		return errTrackerRetrying
	}
	set, err := s.d.Tracker.ListReady(ctx, s.listQuery(ctx))
	if err != nil {
		s.trackerUnread(ctx, l, err)
		return s.trackerFailed(ctx, l, err)
	}
	s.trackerBack(ctx, l)
	s.reopenResumed(ctx, l)
	s.leaveMoved(ctx, l)
	added := s.addedByHand(ctx)
	set, out := s.withAdded(ctx, set, added)
	set = s.withoutContractLinks(set)
	set = s.withMergedBlockers(ctx, l, set)
	s.joinNew(ctx, l, set, added, out)
	for _, h := range set.Held {
		// An added ticket held is listed with why by joinNew.
		if _, ok := added[h.Key]; !ok && !l.seen[h.Key] && !isQuestion(h.Ticket) {
			l.seen[h.Key] = true
			s.save(ctx, store.Ticket{Key: h.Key, State: StateHeld})
			s.log.Info("held", "ticket", h.Key, "reason", h.Reason)
		}
	}
	ready := map[string]bool{}
	for _, t := range set.Ready {
		l.known[t.Key] = t
		ready[t.Key] = true
		delete(l.movedHere, t.Key)
	}
	l.forgetRoomWaits(ready)
	l.forgetBuilderWaits(ready)
	l.blocked = map[string]bool{}
	l.blockers = map[string][]string{}
	for _, b := range set.Blocked {
		l.blocked[b.Key] = true
		l.blockers[b.Key] = b.By
	}
	l.linked = set.Linked
	s.readSplits(ctx, l)
	s.setLinks(set.Linked)
	s.dropUnlinked(ctx, l)
	l.marked = map[string]bool{}
	s.queue(ctx, l, s.startReady(ctx, l, set.Ready))
	s.settleKept(ctx, l)
	s.listPlanned(ctx, l, set, ready)
	return nil
}

// startReady starts a builder for each ready ticket that may start, in plan
// order, while builders are free, and returns those left waiting for one.
func (s *Scheduler) startReady(ctx context.Context, l *loop, ready []tracker.Ticket) map[string]bool {
	queued := map[string]bool{}
	open, readable := s.holdingDecisions(ctx)
	if readable {
		l.decisionWaits = map[string]bool{}
	}
	l.fixWaits = map[string]bool{}
	l.pinWaits = map[string]bool{}
	l.firstWaits = map[string]waitEdge{}
	ps := &startPass{waited: s.waitedOn(l), open: open, readable: readable}
	for _, t := range firstOnes(l.keptFirst(s.inPlanOrder(ready, ps.waited)), s.markedFirst(ctx)) {
		// Tickets marked first come first, then kept leases, so
		// those of a ticket that will not start are let go before any
		// other ticket is tried.
		s.settleKept(ctx, l)
		if !s.mayStart(ctx, l, ps, t.Key) {
			continue
		}
		p, worker, wait := s.whereNow(ctx, l, t)
		switch wait {
		case "":
		case WaitBuilder:
			queued[t.Key] = true
			ps.keepFirst(t.Key)
			continue
		default:
			// Its pinned machine cannot take it: it waits for that one
			// machine, never a builder elsewhere.
			s.markQueued(ctx, l, t.Key, wait)
			l.pinWaits[t.Key] = true
			continue
		}
		if worker == "" && !s.roomOnConductor(ctx, l, ps, t.Key) {
			continue
		}
		// Last, since it grants: a ticket skipped for any other reason
		// must not hold a surface it is not editing.
		s.yieldKeptTo(ctx, l, t.Key)
		if !s.grantToStart(ctx, l, t.Key, worker) {
			continue
		}
		if l.queued[t.Key] {
			s.scale.ticketEvent(ctx, EventSlotTaken, t.Key, RoleBuilder)
		}
		l.seen[t.Key] = true
		l.inflight[t.Key] = true
		l.touched(t.Key)
		delete(l.cycleWins, t.Key)
		delete(l.contractWaits, t.Key)
		s.recordPlaced(ctx, t.Key, p)
		s.started(ctx, l, t.Key)
		s.launch(ctx, l, t, worker)
	}
	return queued
}

// where decides where t builds now, as limits count per machine: the
// conductor's builders and each worker's slots. It returns the
// place, the worker to build on ("" for the conductor), and false when
// nowhere has room and t waits for a builder.
func (s *Scheduler) where(ctx context.Context, l *loop, t tracker.Ticket) (Place, string, bool) {
	delete(l.usageWaits, t.Key)
	room := s.room(ctx, l)
	if !room.free() {
		return Place{}, "", false
	}
	p, worker := s.choose(ctx, l, t, room)
	if l.usageWaits[t.Key] != "" {
		return Place{}, "", false
	}
	if worker == "" && room.ConductorFree == 0 {
		return Place{}, "", false
	}
	return p, worker, true
}

// launch starts t's build on worker, or on the conductor when worker is "".
func (s *Scheduler) launch(ctx context.Context, l *loop, t tracker.Ticket, worker string) {
	bctx := l.stoppable(ctx, t.Key)
	l.movesInProgress(t.Key)
	c := s.takeCarried(ctx, l, t.Key)
	if worker != "" {
		if l.onWorker == nil {
			l.onWorker = map[string]string{}
		}
		l.onWorker[t.Key] = worker
		go func() { l.results <- s.buildOnWorker(bctx, worker, t, c) }()
		return
	}
	go func() { l.results <- s.buildCarried(bctx, t, c) }()
}

// queue records each ticket newly waiting for a builder, once, and keeps
// the set for the scaler's next tick.
func (s *Scheduler) queue(ctx context.Context, l *loop, queued map[string]bool) {
	for _, key := range slices.Sorted(maps.Keys(queued)) {
		s.markQueued(ctx, l, key, cmp.Or(l.usageWaits[key], WaitBuilder))
		if l.queued[key] {
			continue
		}
		delete(l.awaiting, key)
		s.scale.ticketEvent(ctx, EventSlotWaiting, key, RoleBuilder)
		s.log.Info("queued for a builder", "ticket", key)
	}
	// One that left the queue but not to build, now held or gone, waits
	// for no builder any more.
	for _, key := range slices.Sorted(maps.Keys(l.queued)) {
		if !queued[key] && !l.inflight[key] {
			s.scale.ticketEvent(ctx, EventSlotTaken, key, "")
		}
	}
	l.queued = queued
}

// planHeld reports whether the plan keeps the ticket from building,
// recording it as held once: held for a person, or not in the plan at all.
// A ticket added after approval has no surface edges, so building it would
// skip both the person's approval and the wait for frozen contracts.
func (s *Scheduler) planHeld(ctx context.Context, l *loop, key string) bool {
	why, held := s.planHold(key)
	// An added ticket that cannot join keeps the reason it was listed with.
	if held && l.refused[key] {
		return true
	}
	if held && s.recheckReference(ctx, l, key) {
		return true
	}
	if held {
		l.seen[key] = true
		s.save(ctx, store.Ticket{Key: key, State: StateHeld, Waits: s.otherRepoWaits(l, key)})
		s.log.Info("held", "ticket", key, "reason", why)
	}
	return held
}

// otherRepoWaits says which repo a ticket the run lists but cannot build
// needs, when its Repo: line names one the run does not hold;
// "" otherwise.
func (s *Scheduler) otherRepoWaits(l *loop, key string) string {
	if repo, other := s.otherRepo(l.known[key]); other {
		return otherRepoWhy(repo, s.cfg.Repos, s.cfg.Query.State)
	}
	return ""
}

// planHold says whether the plan keeps the ticket from building, and why.
func (s *Scheduler) planHold(key string) (string, bool) {
	p := s.planNow()
	if p == nil {
		return "", false
	}
	why, held := p.Held(key)
	if !held && !p.Planned(key) {
		why, held = "not in the approved plan; plan and approve it again with afm plan", true
		if s.cfg.Epic == "" {
			why = fmt.Sprintf("not in the approved plan: run %d takes only its named tickets; add it with afm run --continue %d --ticket %s", s.cfg.RunID, s.cfg.RunID, key)
		}
	}
	return why, held
}

// conflictsWithBuilding reports whether the ticket shares a conflict set
// with one being built, or paused while a claim waits, so must wait for it.
func (s *Scheduler) conflictsWithBuilding(l *loop, key string) bool {
	_, _, ok := s.conflictWith(l, key)
	return ok
}

// conflictWith is the ticket being built, paused while a claim waits, or
// holding the leases it kept across a restart, that shares a conflict set
// with key, and the set's surface. One afm let key pass to break a circular
// wait does not count, nor one holding kept leases that gives way to key's
// open pull request (yieldsTo).
func (s *Scheduler) conflictWith(l *loop, key string) (other, surface string, ok bool) {
	p := s.planNow()
	if p == nil {
		return "", "", false
	}
	kept := slices.DeleteFunc(l.keptHolders(), func(h string) bool { return l.yieldsTo(h, key) })
	others := slices.Concat(slices.Collect(maps.Keys(l.inflight)), slices.Collect(maps.Keys(l.claimWaits)), kept)
	slices.Sort(others)
	for _, other := range others {
		if l.cycleWins[key][other] {
			continue
		}
		if surface, ok := p.Shared(key, other); ok {
			return other, surface, true
		}
	}
	return "", "", false
}

// startConflict is the ticket a ticket not yet started waits for in its
// conflict set, and the set's surface: one building (conflictWith), or one
// whose pull request is open (openPRWith).
func (s *Scheduler) startConflict(l *loop, key string) (other, surface string, ok bool) {
	if other, surface, ok := s.conflictWith(l, key); ok {
		return other, surface, ok
	}
	return s.openPRWith(l, key)
}

// openPRWith is the ticket with a pull request open, not yet merged or
// closed, that shares a conflict set with key, and the set's surface. Two
// tickets the plan keeps apart do not overlap until the first merges:
// building the second while the first's pull request is open builds it on
// a base the first's merge then moves under it. A key with a
// pull request of its own waits for none, as its fix round is as near to
// merging, nor does one afm let pass to break a circular wait, nor one
// whose pull request the plan merges after key's: that one cannot merge
// until key does.
func (s *Scheduler) openPRWith(l *loop, key string) (other, surface string, ok bool) {
	p := s.planNow()
	if p == nil || l.nearMerge(key) {
		return "", "", false
	}
	for _, other := range slices.Sorted(maps.Keys(l.waiting)) {
		if other == key || l.cycleWins[key][other] || slices.Contains(p.MergesAfter(other), key) {
			continue
		}
		// One whose pull request leaves the surface alone holds key back no
		// longer: key starts beside it.
		if surface, ok := p.Shared(key, other); ok && !s.leavesAlone(l, other, surface) {
			return other, surface, true
		}
	}
	return "", "", false
}

// queuedBehind reports whether a ticket not yet started must wait for one it
// shares a conflict set with, building or with its pull request open,
// recording it queued with that ticket and the surface they share.
func (s *Scheduler) queuedBehind(ctx context.Context, l *loop, key string) bool {
	other, surface, ok := s.startConflict(l, key)
	if ok {
		delete(l.awaiting, key)
		s.markQueued(ctx, l, key, ConflictWaitText(other, surface))
	}
	return ok
}

// fixFirst reports whether a red base's fix ticket builds before key,
// recording it waiting for that fix, which keeps the run going. A gate that
// cannot be read lets it start, as before afm repaired red bases.
func (s *Scheduler) fixFirst(ctx context.Context, l *loop, key string) bool {
	if s.d.Repairs == nil {
		return false
	}
	why, err := s.d.Repairs.FixFirst(ctx, key)
	if err != nil {
		s.log.Warn("read whether a fix ticket builds first", "ticket", key, "err", err)
		return false
	}
	if why == "" {
		return false
	}
	l.fixWaits[key] = true
	s.holdWaiting(ctx, l, key, slog.LevelInfo, why)
	return true
}

// holdWaiting records a ticket that waits as queued with why, logging each
// new reason once: the ticket is checked again on every tick, and what it
// waits for can change between ticks. One still waiting when the run ends
// is held (holdWaits).
func (s *Scheduler) holdWaiting(ctx context.Context, l *loop, key string, level slog.Level, why string, attrs ...any) {
	s.markQueued(ctx, l, key, why)
	if l.awaiting[key] == why {
		return
	}
	l.awaiting[key] = why
	msg := "held"
	if strings.HasPrefix(why, WaitCapacity) || strings.HasPrefix(why, WaitPlanUsage) {
		// A wait for the machine, never for a person: it keeps the run
		// going, so it is not logged as a hold.
		msg = "waits"
	}
	s.log.Log(ctx, level, msg, append([]any{"ticket", key, "reason", why}, attrs...)...)
}

// grantProduced grants the ticket a lease on every surface the approved plan
// says it produces, so its builder need not claim them: the plan already
// decided who produces what. Claims on other surfaces go to the architect
// (broker). It reports
// whether the ticket may start. While another ticket holds one of those
// surfaces alone, the ticket waits, recorded as held once; conflict sets
// normally prevent that, so this is the backstop. A grant that fails for any
// other reason also makes it wait, held with the error, as the edits would be
// blocked anyway.
func (s *Scheduler) grantProduced(ctx context.Context, l *loop, key string) bool {
	if s.d.Surfaces == nil {
		return true
	}
	granted, err := s.d.Surfaces.GrantProducedLeasesBeside(ctx, s.cfg.RunID, key, s.beside(key))
	if errors.Is(err, store.ErrLeaseHeld) {
		s.holdWaiting(ctx, l, key, slog.LevelInfo, grantWaits(err), "err", err)
		return false
	}
	if err != nil {
		s.holdWaiting(ctx, l, key, slog.LevelWarn, "could not grant the surfaces it produces", "err", err)
		return false
	}
	s.logGranted(key, granted)
	return true
}

// grantWaits is why a ticket waits for a surface another ticket holds: a
// surface carried from an earlier run names itself, the run and its holder
func grantWaits(err error) string {
	var held *store.LeaseHeldError
	if errors.As(err, &held) {
		return held.Waits()
	}
	return "waits for a surface it produces"
}

// logGranted logs the leases a ticket was given: by the plan, carried from
// an earlier run that left it held or stalled, or for a push that touches
// the surface outside its plan.
func (s *Scheduler) logGranted(key string, granted []store.Lease) {
	for _, g := range granted {
		if g.CarriedFrom != 0 {
			s.log.Info("lease carried from an earlier run", "ticket", key, "surface", g.Surface, "from_run", g.CarriedRun, "from_request", g.CarriedFrom)
			continue
		}
		if g.Reason == store.PushGrantReason {
			s.log.Info("lease granted for a push that touches the surface", "ticket", key, "surface", g.Surface)
			continue
		}
		s.log.Info("lease granted by the plan", "ticket", key, "surface", g.Surface)
	}
}

// endLeases releases a ticket's leases once it leaves building.
func (s *Scheduler) endLeases(ctx context.Context, key string) {
	if s.d.Surfaces == nil {
		return
	}
	if _, err := s.d.Surfaces.ReleaseTicketLeases(ctx, s.cfg.RunID, key, "ticket left building"); err != nil {
		s.log.Warn("release leases", "ticket", key, "err", err)
	}
}

// expireIdleLeases ends granted leases with no edit for LeaseIdle, so a
// builder that went quiet does not keep a surface from others.
func (s *Scheduler) expireIdleLeases(ctx context.Context) {
	if s.d.Surfaces == nil || s.cfg.LeaseIdle <= 0 {
		return
	}
	expired, err := s.d.Surfaces.ExpireIdleLeases(ctx, s.cfg.RunID, s.cfg.Clock().Add(-s.cfg.LeaseIdle))
	if err != nil {
		s.log.Warn("expire idle leases", "err", err)
	}
	for _, l := range expired {
		s.log.Info("lease expired", "ticket", l.TicketKey, "surface", l.Surface)
	}
}

func (s *Scheduler) collect(ctx context.Context, l *loop, r result) {
	if r.refusedOn != "" {
		r = s.refusedPinned(ctx, r)
	}
	if r.refusedOn != "" && l.stopErr == nil && ctx.Err() == nil {
		s.buildRefused(ctx, l, r)
		return
	}
	delete(l.inflight, r.key)
	s.collectMoved(ctx, l, &r)
	delete(l.onWorker, r.key)
	delete(l.roundOn, r.key)
	l.stopped(r.key)
	s.nextStep(r.key)
	if s.endForMerge(ctx, l, r) {
		return
	}
	l.heldRound(&r)
	if r.held != "" {
		l.keepHeld(r.key)
		l.left[r.key] = true
		s.endLeases(ctx, r.key)
		return
	}
	// A builder the store refused, as the ticket has one running, means a
	// check that should have stopped it did not: the ticket is held for a
	// person rather than built twice. Continuing the run builds
	// it again once any stray builder is stopped.
	if r.refused != nil {
		l.left[r.key] = true
		s.endLeases(ctx, r.key)
		s.holdStall(ctx, r.refused, EventStallHeld, "afm refused a second builder for it: "+r.err.Error())
		return
	}
	// A paused ticket keeps its leases: its work under them is not done.
	if len(r.wait) > 0 {
		w := &claimWait{t: r.t, sb: r.sb, session: r.session, pr: r.waitPR, attempt: r.attempt, waits: r.wait}
		l.claimWaits[r.key] = w
		s.noteWaits(ctx, r.key, w)
		return
	}
	// So does one waiting on its ticket request.
	if len(r.requestWait) > 0 {
		s.waitOnRequest(ctx, l, r)
		return
	}
	if r.noChange {
		s.finishUnchanged(ctx, l, r)
		return
	}
	if s.waitOnNeeds(ctx, l, &r) {
		s.endLeases(ctx, r.key)
		return
	}
	l.left[r.key] = true
	s.endLeases(ctx, r.key)
	if r.pr != nil {
		l.waiting[r.key] = waitingPR{pr: r.pr.Number, sb: r.sb, t: r.t, session: r.session, checked: r.checked,
			ci: ciState{rounds: r.ciRounds}, attempt: r.attempt}
	}
	// A login failure ends the run; a plan usage refusal never does: its
	// ticket waits on usage while the others go on.
	if l.stopErr == nil && errors.Is(r.err, runtime.ErrAuth) {
		l.stopErr = fmt.Errorf("run stopped by %s: %w", r.key, r.err)
	}
	if r.stall != nil {
		s.onStall(ctx, l, r.stall)
	}
}

// pollWaiting checks open pull requests once; a merged one retires its
// worktree and is done. It returns how many merged or closed.
func (s *Scheduler) pollWaiting(ctx context.Context, l *loop) int {
	if len(l.waiting) == 0 {
		return 0
	}
	// Each repo's pull requests are polled in that repo, as their numbers
	// are its own.
	byLane := map[string][]ship.Waiting{}
	for key, w := range l.waiting {
		name := s.laneOf(key)
		byLane[name] = append(byLane[name], ship.Waiting{Key: key, PR: w.pr})
	}
	var polled ship.Polled
	for _, name := range slices.Sorted(maps.Keys(byLane)) {
		p, err := s.laneNamed(name).Shipper.Poll(ctx, byLane[name])
		if err != nil {
			s.log.Warn("poll pull requests", "repo", name, "err", err)
		}
		polled.Merged = append(polled.Merged, p.Merged...)
		polled.Closed = append(polled.Closed, p.Closed...)
		polled.Unmoved = append(polled.Unmoved, p.Unmoved...)
	}
	// A merged ticket is done whatever its tracker move did: one
	// that failed is tried again later, never by polling it as open.
	for _, u := range polled.Unmoved {
		s.noteUnmoved(l, u)
	}
	for _, m := range polled.Merged {
		w := l.waiting[m.Key]
		delete(l.waiting, m.Key)
		l.merged[m.Key] = true
		if err := s.lane(m.Key).Sandboxes.Merged(ctx, w.sb); err != nil {
			s.log.Warn("retire worktree", "ticket", m.Key, "err", err)
		}
		s.save(ctx, store.Ticket{Key: m.Key, State: StateDone, Branch: w.sb.Branch, PR: w.pr, Attempts: max(w.attempt, 1)})
		// A lease it still held, as a base update's, frees for a claim
		// that waits on it.
		s.endLeases(ctx, m.Key)
		s.log.Info("merged", "ticket", m.Key, "pr", m.PR)
	}
	for _, c := range polled.Closed {
		w := l.waiting[c.Key]
		delete(l.waiting, c.Key)
		l.closed[c.Key] = true
		s.save(ctx, store.Ticket{Key: c.Key, State: StateClosed, Branch: w.sb.Branch, PR: w.pr, Attempts: max(w.attempt, 1)})
		s.endLeases(ctx, c.Key)
		s.log.Info("closed without merging", "ticket", c.Key, "pr", c.PR)
	}
	return len(polled.Merged) + len(polled.Closed)
}

// save records a ticket in this run. A store failure is logged, not fatal:
// the tracker and GitHub stay the source of truth.
func (s *Scheduler) save(ctx context.Context, t store.Ticket) {
	t.RunID = s.cfg.RunID
	if t.Repo == "" {
		t.Repo = s.repoOf(t.Key) // empty: the store records the run's repo
	}
	s.keepWork(ctx, &t)
	if err := s.d.Store.SaveTicket(ctx, t); err != nil {
		s.log.Warn("record ticket", "ticket", t.Key, "err", err)
	}
}
