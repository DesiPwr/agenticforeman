package workerproto

import "time"

// JoinRequest is a machine asking the conductor to join, sent by afm
// worker join: its name, its owner's GitHub login, the public half of the
// key it will sign in with and that key's fingerprint, the servers it
// would serve, what its owner offers (slots, repos, hours), the afm and
// pack versions it runs, the addresses it can be reached at, and the
// checks it ran on itself. A person approves or declines it.
type JoinRequest struct {
	Name        string   `json:"name"`
	Owner       string   `json:"owner"`
	PublicKey   string   `json:"public_key"`
	Fingerprint string   `json:"fingerprint"`
	Servers     []string `json:"servers"`
	Slots       int      `json:"slots"`
	Repos       []string `json:"repos"`
	Hours       string   `json:"hours"`
	AFMVersion  string   `json:"afm_version"`
	PackVersion string   `json:"pack_version"`
	Addresses   []string `json:"addresses"`
	Checks      []Check  `json:"checks"`
}

// Kind is join_request.
func (*JoinRequest) Kind() Kind { return KindJoinRequest }

// Check is one check a machine ran on itself before asking to join, such
// as its Docker, its Claude login or its GitHub access: whether it passed
// and what it found. It says that a login works, never the login itself.
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// Approval is the conductor's answer to a join request: approved or
// declined, by whom, what the operator allows (slots, repos, hours, which
// may be less than offered), and why.
type Approval struct {
	Machine  string   `json:"machine"`
	Approved bool     `json:"approved"`
	By       string   `json:"by"`
	Slots    int      `json:"slots"`
	Repos    []string `json:"repos"`
	Hours    string   `json:"hours"`
	Why      string   `json:"why"`
}

// Kind is approval.
func (*Approval) Kind() Kind { return KindApproval }

// Hello is an approved machine connecting: the versions it runs, the
// addresses it can be reached at, and the leases it still holds from
// before, so the conductor can keep or take back each.
type Hello struct {
	Machine     string   `json:"machine"`
	AFMVersion  string   `json:"afm_version"`
	PackVersion string   `json:"pack_version"`
	Addresses   []string `json:"addresses"`
	Leases      []string `json:"leases"`
}

// Kind is hello.
func (*Hello) Kind() Kind { return KindHello }

// Heartbeat is a connected machine saying it is still there, how many of
// its slots are busy, and the leases it holds. A machine that stops
// sending them goes offline.
type Heartbeat struct {
	Machine   string    `json:"machine"`
	At        time.Time `json:"at"`
	SlotsBusy int       `json:"slots_busy"`
	Leases    []string  `json:"leases"`
}

// Kind is heartbeat.
func (*Heartbeat) Kind() Kind { return KindHeartbeat }

// Figures are one reading of a machine, which the conductor keeps over
// time: busy slots, load average, free memory and disk, its owner's plan
// usage as a fraction (never the account behind it), and the round trip
// to the conductor.
type Figures struct {
	Machine      string    `json:"machine"`
	At           time.Time `json:"at"`
	SlotsBusy    int       `json:"slots_busy"`
	Load         float64   `json:"load"`
	MemoryFreeMB int       `json:"memory_free_mb"`
	DiskFreeMB   int       `json:"disk_free_mb"`
	Usage        float64   `json:"usage"`
	RoundTripMS  int       `json:"round_trip_ms"`
}

// Kind is figures.
func (*Figures) Kind() Kind { return KindFigures }

// WorkRequest is a machine asking for work: how many slots it has free
// and the repos it may build now. Workers pull, so none opens a port.
type WorkRequest struct {
	Machine string   `json:"machine"`
	Slots   int      `json:"slots"`
	Repos   []string `json:"repos"`
	// Connectors are the MCP connectors the machine has, by name, which the
	// conductor places reviews by.
	Connectors []string `json:"connectors"`
	// Request names this ask: one sent again after its answer
	// was lost carries the same id, and the desk answers it with the grant
	// it gave until the worker holds it.
	Request string `json:"request,omitempty"`
}

// Kind is work_request.
func (*WorkRequest) Kind() Kind { return KindWorkRequest }

// WorkGrant is the conductor giving a machine one ticket to build: the
// lease it holds the ticket under, the run, the ticket, the builder's
// brief and the ticket's part of the approved plan. Every later message
// about the work names the lease.
type WorkGrant struct {
	Lease  string   `json:"lease"`
	Run    int64    `json:"run"`
	Ticket Ticket   `json:"ticket"`
	Brief  string   `json:"brief"`
	Plan   PlanPart `json:"plan"`
	// Task is what to do (TaskBuild, TaskReview); Remote is the
	// git remote the machine clones and pushes, with its own GitHub
	// access; Role is the agent role the task starts with; Checks are the
	// commands behind the plan's checks; Gate says whether and how the
	// review gate runs here; BuilderSession is the builder's session a
	// review on the machine that built resumes for fix rounds, empty
	// elsewhere.
	Task           string      `json:"task"`
	Remote         string      `json:"remote"`
	Role           string      `json:"role"`
	Checks         []CheckSpec `json:"checks"`
	Gate           GateSpec    `json:"gate"`
	BuilderSession string      `json:"builder_session"`
	// Stack is the repo's Compose stack, which the machine brings up for
	// the ticket in its worktree as the conductor would; nil for a repo
	// with none.
	Stack *StackSpec `json:"stack,omitempty"`
	// Hooks are what the grant's agents' hooks and MCP servers need.
	Hooks HookSpec `json:"hooks"`
	// Earlier is the ticket's earlier work the machine builds on, nil for
	// a ticket with none: Plan.Branch is then its pushed branch,
	// and the conductor keeps its open pull request.
	Earlier *EarlierWork `json:"earlier,omitempty"`
	// CommitTemplate is the repo's commit subject template, such as
	// "{type}({scope}): {summary} ({KEY})", which the machine holds its
	// builder's commits to before every push, as the conductor does
	//; empty when the repo sets none.
	CommitTemplate string `json:"commit_template,omitempty"`
	// Builder are the commands and tools the ticket's builder and QA are
	// allowed and refused beyond afm's own, as on the conductor.
	Builder BuilderSpec `json:"builder"`
}

// BuilderSpec is what a run adds to, and takes from, the tools of its
// builder and QA: Allow the run's and its stack recipe's builder_allow
// patterns, Tools the pack's builder_tools, and Deny the recipe's
// builder_deny. The machine checks each again before it uses any.
type BuilderSpec struct {
	Allow []string `json:"allow,omitempty"`
	Tools []string `json:"tools,omitempty"`
	Deny  []string `json:"deny,omitempty"`
}

// EarlierWork is a ticket's earlier work: its pushed branch and its open
// pull request's number and address, 0 and "" when it has none.
type EarlierWork struct {
	Branch string `json:"branch"`
	PR     int    `json:"pr,omitempty"`
	URL    string `json:"url,omitempty"`
	// MergeBase is set for a round on a pull request whose base moved: the
	// machine merges the base into the branch before its builder runs,
	// leaving any conflict for the builder to resolve.
	MergeBase bool `json:"merge_base,omitempty"`
}

// StackSpec is a repo's Compose stack as a machine brings it up: its
// Compose files, in the repo or in the pack; the service whose image runs
// Setup, if any; the image of the check runner sharing the stack's network,
// and whether it may reach out; the one-test command stack_test fills in;
// and the checks the review gate runs inside the stack. No value of the
// conductor's environment is carried.
type StackSpec struct {
	// Files are named from the repo's root, or from the pack's where InPack
	// marks them: the machine opens those in its own copy of the
	// pack, which must be at PackVersion, the conductor's.
	Files        []string `json:"files"`
	InPack       []bool   `json:"in_pack,omitempty"`
	PackVersion  string   `json:"pack_version,omitempty"`
	SetupService string   `json:"setup_service,omitempty"`
	Setup        []string `json:"setup,omitempty"`
	RunnerImage  string   `json:"runner_image,omitempty"`
	RunnerEgress bool     `json:"runner_egress,omitempty"`
	TestCommand  string   `json:"test_command,omitempty"`
	Checks       []string `json:"checks,omitempty"`
	// SetupChecks are the Checks that prepare the stack: the machine runs
	// them as the stack comes up, and its gate never reuses their result
	// on another stack.
	SetupChecks []string `json:"setup_checks,omitempty"`
}

// The tasks of a work grant: build the ticket, or run its review gate on a
// branch another machine built.
const (
	TaskBuild  = "build"
	TaskReview = "review"
)

// CheckSpec is one of the run's checks as the machine runs it: its name,
// the command behind it, and whether it is local, run only by hand or by
// run_check and never by the gate.
type CheckSpec struct {
	Name    string `json:"name"`
	Command string `json:"command"`
	Local   bool   `json:"local"`
}

// GateSpec is how the review gate runs for a grant: Here when it runs on
// this machine, its fix rounds, how long one check may run, and the
// connectors the review needs.
type GateSpec struct {
	Here         bool          `json:"here"`
	MaxRounds    int           `json:"max_rounds"`
	CheckTimeout time.Duration `json:"check_timeout"`
	Connectors   []string      `json:"connectors"`
	// Waivers are the review findings a person waived on the ticket, which
	// the gate here does not raise as must-fix; none for most.
	Waivers []Waiver `json:"waivers,omitempty"`
}

// Waiver is a person's waiver of one review finding: the finding's file,
// rule and summary, their note, who and how ("decision <id>" or "resume").
type Waiver struct {
	File    string `json:"file"`
	Rule    string `json:"rule,omitempty"`
	Summary string `json:"summary"`
	Note    string `json:"note,omitempty"`
	By      string `json:"by"`
	Via     string `json:"via"`
}

// Kind is work_grant.
func (*WorkGrant) Kind() Kind { return KindWorkGrant }

// Ticket is a granted ticket as the builder needs it.
type Ticket struct {
	Key      string   `json:"key"`
	Title    string   `json:"title"`
	Criteria []string `json:"criteria"`
}

// PlanPart is a ticket's part of the approved plan: its repo, base and
// branch, the checks it must pass, the surfaces it produces and consumes,
// and the paths it was planned to touch.
type PlanPart struct {
	Repo     string   `json:"repo"`
	Base     string   `json:"base"`
	Branch   string   `json:"branch"`
	Checks   []string `json:"checks"`
	Produces []string `json:"produces"`
	Consumes []string `json:"consumes"`
	Surfaces []string `json:"surfaces"`
}

// EventReport is a machine reporting one event of a leased ticket, such as
// its builder starting or a check passing, for the conductor's record.
type EventReport struct {
	Lease  string    `json:"lease"`
	Ticket string    `json:"ticket"`
	At     time.Time `json:"at"`
	Event  string    `json:"event"`
	Detail string    `json:"detail"`
	// Session is the agent session an agent's event came from, empty for
	// any other.
	Session string `json:"session"`
}

// Kind is event_report.
func (*EventReport) Kind() Kind { return KindEventReport }

// The outcomes of a leased ticket.
const (
	OutcomeDone    = "done"
	OutcomeStalled = "stalled"
	OutcomeFailed  = "failed"
	// OutcomeRefused is a machine refusing the ticket before doing any of
	// it, as it cannot bring its stack up as the conductor would, or will
	// not give its agents the grant's commands; the conductor builds it.
	OutcomeRefused = "refused"
	// OutcomeHeld is a machine stopping the ticket for a person's decision
	// that no builder can make, such as commits already pushed out of the
	// repo's shape, which only a force push could reword.
	OutcomeHeld = "held"
)

// Result is how a leased ticket ended on the machine: its outcome, the
// branch and commit it pushed, and why.
type Result struct {
	Lease   string `json:"lease"`
	Ticket  string `json:"ticket"`
	Outcome string `json:"outcome"`
	Branch  string `json:"branch"`
	Head    string `json:"head"`
	Why     string `json:"why"`
}

// Kind is result.
func (*Result) Kind() Kind { return KindResult }

// LeaseRevoked is the conductor taking a ticket back from a machine: the
// machine stops its work on it and pushes what it has, and anything it
// sends later under the lease is refused.
type LeaseRevoked struct {
	Lease  string `json:"lease"`
	Ticket string `json:"ticket"`
	Why    string `json:"why"`
}

// Kind is lease_revoked.
func (*LeaseRevoked) Kind() Kind { return KindLeaseRevoked }

// Drop ends a machine's connection, from either side, saying why: the
// conductor removing or declining it, or the machine leaving.
type Drop struct {
	Machine string `json:"machine"`
	Why     string `json:"why"`
}

// Kind is drop.
func (*Drop) Kind() Kind { return KindDrop }
