package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/drafts"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/linear"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/notify"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/servers"
	"github.com/DesiPwr/agenticforeman/internal/stackimage"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Events the API adds to a run's stream for what the operator did.
const (
	EventApprovalRequested = "approval_requested"
	EventOperatorMerged    = "operator_merged"
	// EventOperatorMergeUnknown is a merge afm stopped waiting for after
	// asking GitHub: the person must check the pull request.
	EventOperatorMergeUnknown = "operator_merge_unknown"
	// EventOperatorMergeRequested is a person's afm merge reaching afm,
	// before anything is checked; EventOperatorMergeRefused is one that did
	// not merge, with the reason afm read then.
	EventOperatorMergeRequested = "operator_merge_requested"
	EventOperatorMergeRefused   = "operator_merge_refused"
)

// operator is who the person at the command line is to agents: messages
// from `afm say` come from it, and agents' messages to it fill the inbox.
const operator = hub.Operator

// Serve runs the local API on o.Addr until ctx ends. The address must be on
// the loopback interface; the token file is created on first start.
func Serve(ctx context.Context, o cli.ServeOptions) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("find home directory: %w", err)
	}
	// A server with a binary of its own runs its own release, which a
	// proven server keeps behind the latest servers'.
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find afm: %w", err)
	}
	bin, err := ownBinary(o.Server, home, exe, os.Getenv)
	if err != nil {
		return err
	}
	if bin != "" {
		return handOff(bin)
	}
	o, envFile, err := named(o, home)
	if err != nil {
		return err
	}
	if envFile != "" {
		if err := loadEnv(envFile, os.Setenv); err != nil {
			return err
		}
	}
	return serve(ctx, o, os.Getenv, home)
}

// servePack is the server's pack. A pack that fails its checks would fail
// every run, so the server refuses it before it starts. No pack is afm as
// it was: Linear and each call's own status names.
func servePack(ctx context.Context, o cli.ServeOptions, getenv func(string) string) (pack.Pack, error) {
	if o.Pack == "" {
		return pack.Default(), nil
	}
	return loadPack(ctx, o.Pack, getenv)
}

func serve(ctx context.Context, o cli.ServeOptions, getenv func(string) string, home string) error {
	o.Addr = cmp.Or(o.Addr, api.DefaultAddr)
	o.Store = cmp.Or(o.Store, filepath.Join(home, ".afm", "afm.db"))
	o.TokenFile = cmp.Or(o.TokenFile, filepath.Join(home, ".afm", "api.token"))
	if err := loopback(o.Addr); err != nil {
		return err
	}
	p, err := servePack(ctx, o, getenv)
	if err != nil {
		return err
	}
	if abs, err := filepath.Abs(o.Store); err == nil {
		o.Store = abs
	}
	token, err := api.EnsureToken(o.TokenFile)
	if err != nil {
		return err //nolint:wrapcheck // token errors name the file
	}
	if err := os.MkdirAll(filepath.Dir(o.Store), 0o700); err != nil {
		return fmt.Errorf("create store directory: %w", err)
	}
	// One server per store: recovery takes every run recorded as running
	// that this server is not building for a crashed one, so a second server
	// would interrupt the first's live runs.
	unlock, err := store.Lock(o.Store, fmt.Sprintf("afm serve, pid %d, listening on %s", os.Getpid(), o.Addr))
	if errors.Is(err, store.ErrLocked) {
		return fmt.Errorf("another afm serve already runs on this store; stop it first: %w", err)
	}
	if err != nil {
		return err //nolint:wrapcheck // lock errors name the store
	}
	defer func() { _ = unlock() }()
	st, err := store.Open(ctx, o.Store)
	if err != nil {
		return err //nolint:wrapcheck // store errors name the file already
	}
	defer func() { _ = st.Close() }()
	// Lines about a run are kept in the store too, for GET /runs/{id}/log.
	log := slog.New(newRunLog(st, slog.NewTextHandler(os.Stderr, nil)))
	// From now the release is on trial here, for any proven server on the
	// host that waits to take it.
	if err := takeRelease(ctx, st, o.Version); err != nil {
		log.Warn("record the release this server runs", "version", o.Version, "err", err)
	}
	b := newBackend(st, backendConfig{StorePath: o.Store, Version: o.Version, Log: log, Pack: p, PlanAge: o.PlanAge, ServerName: o.Server})
	// Runs started here stop, and are recorded as stopped, before the store
	// closes.
	defer b.Close()
	// Pull requests opened ready for review, by an afm before drafts, wait
	// as drafts until their CI is green and the sweep marks them ready.
	if err := b.draftUnsettled(ctx); err != nil {
		log.Warn("make open pull requests without green CI drafts", "err", err)
	}
	// Runs the last server stopped, as for an upgrade, or a crash left,
	// carry on where they were.
	b.continueRuns(ctx)
	// A stack image older than its pack folder is in Needs you from the
	// start, before any stack takes it.
	b.checkImagesAtStart(ctx)
	// Once they run, so each takes its resumed tickets at its next read.
	b.resumeAnsweredHolds(ctx)
	b.closeSettledProposals(ctx)
	// Held tickets merged by hand and plans nobody will approve are noticed
	// while the server runs, whether or not a run is building.
	stopSweep := b.startSweep(ctx, sweepInterval)
	defer stopSweep()
	// A branch update GitHub never makes is logged as failed within five
	// minutes, not at the sweep after next.
	stopUpdateChecks := b.startUpdateChecks(ctx, updateCheck)
	defer stopUpdateChecks()
	stopFollowing := b.startFollowing(ctx, followEvery(o))
	defer stopFollowing()
	cfg := serverConfig(o, token, log, hostname())
	cfg.MachineAuth = b.machineAuth
	cfg.Servers = otherServers(home, o.Addr, nil)
	cfg.Peers = feedPeers(home, o.Addr)
	cfg.Release = releaseTrial(st)
	cfg.Setup = serverSetup(o, setupDeps{home: home, getenv: getenv, docker: resources.Docker{}.Memory, verify: verify})
	serveJoin, stopLink, err := workerSides(ctx, b, o, st, &cfg, log)
	if err != nil {
		return err
	}
	defer stopLink()
	s, err := api.NewServer(b, cfg)
	if err != nil {
		return err //nolint:wrapcheck // configuration errors read on their own
	}
	serveJoin(s.JoinHandler())
	var lc net.ListenConfig
	l, err := lc.Listen(ctx, "tcp", o.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", o.Addr, err)
	}
	log.Info("afm API listening", "addr", o.Addr, "token_file", o.TokenFile)
	return serveHTTP(ctx, l, s.Handler())
}

// serveHTTP answers calls on l until ctx ends, then waits for the calls in
// flight to return, so none of them touches the store after the caller
// closes it. A run started during shutdown is then known to the backend,
// whose Close stops it.
func serveHTTP(ctx context.Context, l net.Listener, h http.Handler) error {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		// Every call's context ends with ctx, so an open event stream
		// returns instead of holding shutdown until its caller hangs up.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	stopped := make(chan error, 1)
	failed := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			stopped <- srv.Shutdown(context.WithoutCancel(ctx))
		case <-failed:
		}
	}()
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		close(failed)
		return fmt.Errorf("serve: %w", err)
	}
	if err := <-stopped; err != nil {
		return fmt.Errorf("shut down: %w", err)
	}
	return nil
}

// loopback refuses an address another machine could reach: the token is
// the only lock, so the door stays on this machine.
func loopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err == nil {
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
		if host == "localhost" {
			return nil
		}
	}
	return fmt.Errorf("API address %q is not a loopback address such as %s", addr, api.DefaultAddr)
}

// Connect returns a client of the local API: of the server named server, or
// with "" the one AFM_SERVER names, in ~/.afm/servers.toml; with neither the
// default server. AFM_API_ADDR and AFM_API_TOKEN_FILE win when set (see
// servers.Resolve).
func Connect(server string) (*api.Client, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find home directory: %w", err)
	}
	return connect(os.Getenv, home, server)
}

func connect(getenv func(string) string, home, server string) (*api.Client, error) {
	var list servers.List
	if cmp.Or(server, getenv("AFM_SERVER")) != "" {
		var err error
		if list, err = servers.Load(servers.Path(home), home); err != nil {
			return nil, err //nolint:wrapcheck // the error names the file
		}
	}
	t, err := servers.Resolve(list, server, getenv, home)
	if err != nil {
		return nil, err //nolint:wrapcheck // the error lists the known servers
	}
	if err := loopback(t.Addr); err != nil {
		return nil, err
	}
	tok, err := api.ReadToken(t.TokenFile)
	if err != nil {
		return nil, err //nolint:wrapcheck // token errors name the file
	}
	return api.NewClient("http://"+t.Addr, tok, nil) //nolint:wrapcheck // as above
}

// pullRequests is what the API needs of GitHub: what merging needs, and
// asking for a review. *github.Client is one.
type pullRequests interface {
	merge.Host
	RequestReview(ctx context.Context, number int, reviewer string) error
	MergeMethods(ctx context.Context) (github.MergeMethods, error)
	// ChangedFiles lists the files a pull request changes.
	ChangedFiles(ctx context.Context, number int) ([]string, error)
	// PullCommits are the subjects of a pull request's commits.
	PullCommits(ctx context.Context, number int) ([]string, error)
	// CodeOwners is the repo's CODEOWNERS text at ref (.github/, root,
	// then docs/); ok false when the repo has none.
	CodeOwners(ctx context.Context, ref string) (text string, ok bool, err error)
	// RequestReviewers asks users (logins) and teams (org/slug, or slug)
	// to review a pull request in one call.
	RequestReviewers(ctx context.Context, number int, users, teams []string) error
	// ReviewDecision is GitHub's review decision for a pull request, as
	// its GraphQL API names it: APPROVED, CHANGES_REQUESTED or
	// REVIEW_REQUIRED, or empty when the branch rules require no review.
	ReviewDecision(ctx context.Context, number int) (string, error)
	// UpdateBranch asks GitHub to merge the base into a pull request's
	// branch at head, with a merge commit.
	UpdateBranch(ctx context.Context, number int, head string) error
	// MarkReady marks a draft ready for review, and MarkDraft converts a
	// pull request back to a draft, its error wrapping github.ErrNoDrafts
	// where the repo has none.
	MarkReady(ctx context.Context, number int) error
	MarkDraft(ctx context.Context, number int) error
}

// eventSource starts writing GitHub's events for run r's pull requests into
// its event stream. The returned stop ends that and returns once it has.
type eventSource func(ctx context.Context, r store.Run) (stop func())

// reclaimer is what gc needs of a repository's sandboxes.
type reclaimer interface {
	Reclaim(ctx context.Context, keep time.Duration, building map[string]bool) ([]string, error)
	Reclaimable(ctx context.Context, keep time.Duration, building map[string]bool) ([]string, error)
}

// backendConfig is what the API's backend is built with. Nil functions use
// the real GitHub and sandboxes.
type backendConfig struct {
	StorePath string
	Version   string // the server's own build, which is what runs
	Log       *slog.Logger
	PRs       func(repo string) (pullRequests, error)
	// WorkerPRs opens the pull requests of tickets built on worker
	// machines. Nil opens them through GitHub.
	WorkerPRs func(repo string) (conductor.PROpener, error)
	Sandboxes func(ctx context.Context, o api.GCOptions) (reclaimer, error)
	// Events is the GitHub event source of a run about to start, so
	// approvals, checks and merges reach its stream as they did from afm
	// run in a terminal.
	Events func(o cli.RunOptions) (eventSource, error)
	// Pack is the organisation's pack runs and plans use; the zero Pack
	// is pack.Default, afm with no pack.
	Pack pack.Pack
	// Tracker opens the pack's tracker, which merging asks about a producer
	// built before the run. Nil opens the real one.
	Tracker func() (ticketGetter, error)
	// Queue opens the pack's tracker to put a resumed ticket back in its
	// ready status. Nil opens the real one.
	Queue func() (ticketQueue, error)
	// Editor opens the pack's tracker to write an approved proposal to its
	// ticket. Nil opens the real one.
	Editor func() (ticketEditor, error)
	// Ready opens a project's pack's tracker to list the tickets the New
	// run form offers. Nil opens the real one.
	Ready func(p pack.Pack) (readyLister, error)
	// MergeLimit is the longest a merge may take; zero is merge.Limit.
	MergeLimit time.Duration
	// StopWait is the longest afm merge --stop-running waits for the run
	// to stop what runs on the ticket; zero is defaultStopWait.
	StopWait time.Duration
	// LoadPack loads and checks a project's pack directory. Nil loads the
	// real one with the server's environment.
	LoadPack func(ctx context.Context, dir string) (pack.Pack, error)
	// Merges lists a repository's merged pull requests, so the sweep
	// notices a held ticket merged by hand. Nil asks the real GitHub.
	Merges func(repo string) (mergeFinder, error)
	// Mover opens the pack's tracker to move a ticket merged by hand to
	// done. Nil opens the real one.
	Mover func() (ticketMover, error)
	// Architect starts the architect's turns when a person moves a plan's
	// ticket to another repo. Nil runs the Claude CLI with the pack's rules.
	Architect func() (plan.Runner, error)
	// LocalTest runs one test of a red base on its tip with the run's
	// one-test command, saying whether it passed. Nil is testAt.
	LocalTest func(ctx context.Context, o cli.RunOptions, sha, test, pkg string) (bool, error)
	// PlanAge is how long a plan waits for approval before it is
	// superseded; zero is DefaultPlanAge.
	PlanAge time.Duration
	// ServerName is the server's name in the operator's servers.toml, ""
	// for an unnamed one: worker machines serving it count toward its
	// plans' expected peak.
	ServerName string
	// Now is the time plans are aged by (see PlanAge), and a failed
	// question filing waits out its backoff by; nil is time.Now.
	Now func() time.Time
	// Answers opens the pack's tracker to read answers to decisions given
	// on their question tickets after their run ended. Nil opens the real
	// one; a tracker that cannot read comments returns an error.
	Answers func() (tracker.CommentLister, error)
	// Bounces opens the pack's tracker to find done tickets a tester sent
	// back, read their comments and put them back in the queue. Nil opens
	// the real one; a tracker that cannot read comments returns an error.
	Bounces func() (bounceTracker, error)
	// TryDocker runs a stack try's docker commands, and TryMemory reads its
	// stack's memory. Nil runs the docker CLI.
	TryDocker sandbox.Docker
	TryMemory func(ctx context.Context, project string) (int64, error)
	// DockerMemory reads Docker's memory limit and use, for a try's
	// warning that its stack cannot fit. Nil runs the docker CLI.
	DockerMemory func(ctx context.Context) (resources.DockerMemory, error)
	// IntakeRuntime runs intake's review and draft turns with a pack's
	// plugins and rules. Nil runs the Claude Code CLI.
	IntakeRuntime func(p pack.Pack) (intake.Runner, error)
	// Questions opens a pack's tracker to file intake questions as question
	// tickets, when the pack sends them there. Nil opens the real one.
	Questions func(p pack.Pack) (decision.Filer, error)
	// Creator opens a pack's tracker to create an intake's approved drafts.
	// Nil opens the real one.
	Creator func(p pack.Pack) (drafts.Tracker, error)
	// PlanUsage reads the plan's weekly usage for GET /resources. Nil runs
	// `claude -p /usage`, the probe runs use.
	PlanUsage func(ctx context.Context) (claudecli.Probe, error)
	// Notify posts text to a Slack or Google Chat incoming webhook at url.
	// Nil posts it with net/http and a 10 second timeout.
	Notify func(ctx context.Context, url, text string) error
	// GitHub is the server's one GitHub client per repository, shared by
	// its runs' schedulers, pull request watchers, merges and inbox, and
	// counting their calls. Nil makes one on gh.
	GitHub *github.Pool
	// Linear is the rate limit every Linear client of the server waits
	// on, its runs', sweeps' and pages' alike, since Linear limits the API
	// key. Nil makes one.
	Linear *linear.Limiter
	// GroupRuns reports whether a process group still runs, so Resources
	// of a run that ended lists only agents still running. Nil asks the
	// system.
	GroupRuns func(pgid int) bool
	// Probes check the Setup screen's connections; each nil one is checked
	// for real.
	Probes connProbes
	// Machine reads this machine for the Setup screen's capacity. Nil
	// reads the real one.
	Machine capacity.MachineReader
	// Clones is where a repo added by its address is cloned; empty is
	// repos beside the store.
	Clones string
	// ImageDocker looks at and rebuilds the packs' stack images.
	// Nil runs the docker CLI.
	ImageDocker stackimage.Docker
}

// commentReaders fills the trackers the sweep reads comments with, for
// answers and QA bounces, that cfg leaves nil.
func commentReaders(cfg *backendConfig, projects projectLister) {
	p, lim := cfg.Pack, cfg.Linear
	if cfg.Answers == nil {
		cfg.Answers = func() (tracker.CommentLister, error) {
			return commentLister(openServerTracker(p, os.Getenv, lim, projects))
		}
	}
	if cfg.Bounces == nil {
		cfg.Bounces = func() (bounceTracker, error) { return bouncer(openServerTracker(p, os.Getenv, lim, projects)) }
	}
}

// ticketGetter is what merging needs of the tracker. Every tracker is one.
type ticketGetter interface {
	Get(ctx context.Context, key string) (tracker.Ticket, error)
}

// backend does the API's work on the store, GitHub and the runs this
// server started.
type backend struct {
	st    *store.Store
	cfg   backendConfig
	start func(ctx context.Context, o cli.RunOptions) (store.Run, buildFunc, error)
	plan  func(ctx context.Context, o cli.PlanOptions, w io.Writer) error

	// resuming makes the callers of resumeMergeWaits, the sweep and each
	// afm merge, take turns, so none resumes a held ticket another already
	// resumed.
	resuming sync.Mutex

	// cpu measures CPU idle for the Setup screen, since it was last read.
	cpu capacity.CPUMeter

	mu       sync.Mutex
	active   map[int64]context.CancelFunc
	stopped  map[int64]bool   // active runs a person stopped, which the server does not continue
	projects map[int64]string // the project each active run started from, if any
	starting int              // StartRun calls between recovery and registering their run
	wg       sync.WaitGroup   // the active runs, and the intakes at work
	// closed is set by Close, so a run a StartRun registers after it is
	// stopped as Close stopped the others, rather than building on unseen.
	closed bool

	// intakeMu guards intakes, the intakes whose review or drafting this
	// server runs, and is held while their stage starts and ends, so a
	// status read sees the stage and the work agree.
	intakeMu sync.Mutex
	intakes  map[int64]context.CancelFunc

	packMu sync.Mutex
	packs  map[string]pack.Pack // projects' packs, each checked once

	epicReads epicReads // Home's read of tickets' epics, one at a time

	lapsed lapseLog // the base updates GitHub never made, logged once each

	workers workerDesk // hands tickets to worker machines

	workerChecks workerCheckQueue // the worker machines' in-stack checks wait in it

	figureTidy figureTidy // when worker figures were last thinned

	// draftMu serialises decisions on intake drafts and their creation, so
	// two people approving at once cannot create a ticket twice.
	draftMu sync.Mutex

	// askMu serialises asking decisions in the tracker, so two asks at
	// once file one ticket.
	askMu sync.Mutex

	// followMu serialises reads of followed documents, so a read the
	// interval starts and one a new follow starts cannot take one version
	// in twice.
	followMu sync.Mutex
	// followEvery is how often the documents are read, in nanoseconds,
	// so a failed read can say when the next one is; zero until reading
	// starts.
	followEvery atomic.Int64

	planUsage *planWatch // the server's own plan usage reading

	fleet  *fleet.Watcher // the watch over worker machines; nil watches none
	builds *workerBuilds  // building tickets on worker machines; nil builds all here

	images *imageWatch // the packs' stack images as last looked at

	statuses *ticketStatuses // epics' ticket statuses as last read
	prReads  *prReads        // open pull requests being read from GitHub

	queueTold sync.Map // the repo@base merge queues logged, each once
	cycleTold sync.Map // the merge line's contract cycles logged, each choice once
	dropTold  sync.Map // the merge line's waits on dropped tickets released, each logged once

	// buildMu serialises starting epics' builds, so two clicks plan one.
	buildMu   sync.Mutex
	approveMu sync.Mutex // serialises approving plans, so one starts its run once
	epicPlans *epicPlans // epics whose build plan is being made

	// hooks posts to webhooks, each paced on its own across every run and
	// project on this server.
	hooks *notify.Pacer
}

// withRealTrackers is cfg with each tracker it leaves nil, but those
// commentReaders fills, opened from its pack with the server's environment
// and waiting on one Linear rate limit, cfg's or, without one, a new one.
func withRealTrackers(cfg backendConfig, projects projectLister) backendConfig {
	if cfg.Linear == nil {
		cfg.Linear = linear.NewLimiter()
	}
	p, lim := cfg.Pack, cfg.Linear
	if cfg.Tracker == nil {
		cfg.Tracker = func() (ticketGetter, error) { return openServerTracker(p, os.Getenv, lim, projects) }
	}
	if cfg.Queue == nil {
		cfg.Queue = func() (ticketQueue, error) { return openServerTracker(p, os.Getenv, lim, projects) }
	}
	if cfg.Ready == nil {
		cfg.Ready = func(p pack.Pack) (readyLister, error) { return openServerTracker(p, os.Getenv, lim, projects) }
	}
	if cfg.Editor == nil {
		cfg.Editor = func() (ticketEditor, error) { return openServerTracker(p, os.Getenv, lim, projects) }
	}
	return cfg
}

func newBackend(st *store.Store, cfg backendConfig) *backend {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.GitHub == nil {
		cfg.GitHub = github.NewPool(github.Config{Reuse: true, Meter: github.NewMeter(nil, cfg.Log)})
	}
	gh := cfg.GitHub
	if cfg.PRs == nil {
		cfg.PRs = func(repo string) (pullRequests, error) { return gh.Client(repo) }
	}
	if cfg.Sandboxes == nil {
		cfg.Sandboxes = realSandboxes
	}
	if cfg.Events == nil {
		cfg.Events = realEvents(st, cfg.Log, gh)
	}
	if cfg.Pack.Tracker.Kind == "" {
		cfg.Pack = pack.Default()
	}
	cfg = withRealTrackers(cfg, st)
	if cfg.LoadPack == nil {
		cfg.LoadPack = func(ctx context.Context, dir string) (pack.Pack, error) { return loadPack(ctx, dir, os.Getenv) }
	}
	commentReaders(&cfg, st)
	if cfg.PlanUsage == nil {
		cfg.PlanUsage = probeUsage(cfg.Pack)
	}
	if cfg.Notify == nil {
		client := &http.Client{Timeout: 10 * time.Second}
		cfg.Notify = func(ctx context.Context, url, text string) error { return notify.Post(ctx, client, url, text) }
	}
	b := &backend{st: st, cfg: cfg, active: map[int64]context.CancelFunc{}, stopped: map[int64]bool{}, projects: map[int64]string{}, packs: map[string]pack.Pack{},
		intakes: map[int64]context.CancelFunc{}, planUsage: newPlanWatch(cfg.PlanUsage, time.Now), statuses: newTicketStatuses(), epicPlans: newEpicPlans(),
		prReads: newPRReads(), images: &imageWatch{docker: cmp.Or[stackimage.Docker](cfg.ImageDocker, sandbox.CLI())}}
	b.hooks = notify.NewPacer(func(ctx context.Context, url, text string) error { return b.cfg.Notify(ctx, url, text) }, nil)
	b.plan = func(ctx context.Context, o cli.PlanOptions, w io.Writer) error {
		p, err := b.packOf(ctx, o.Pack)
		if err != nil {
			return err
		}
		o.PlanAge, o.Server = b.planAge(), b.workerServer()
		return planWith(ctx, o, p, os.Getenv, b.cfg.Linear, w)
	}
	b.start = func(ctx context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
		home, err := os.UserHomeDir()
		if err != nil {
			return store.Run{}, nil, fmt.Errorf("find home directory: %w", err)
		}
		p, err := b.packOf(ctx, o.Pack)
		if err != nil {
			return store.Run{}, nil, err
		}
		o.PlanAge, o.Server = b.planAge(), b.workerServer()
		return prepareLogged(ctx, o, p, os.Getenv, home, b.cfg.GitHub, b.cfg.Linear, b.readier, b.runWorkers, b.cfg.Log)
	}
	return b
}

// packOf is the pack in dir, loaded and checked the first time it is asked
// for; no dir is the server's own. A pack changed on disk is read again
// only when the server restarts, as the server's own is.
func (b *backend) packOf(ctx context.Context, dir string) (pack.Pack, error) {
	if dir == "" || dir == b.cfg.Pack.Dir {
		return b.cfg.Pack, nil
	}
	b.packMu.Lock()
	defer b.packMu.Unlock()
	if p, ok := b.packs[dir]; ok {
		return p, nil
	}
	p, err := b.cfg.LoadPack(ctx, dir)
	if err != nil {
		return pack.Pack{}, fmt.Errorf("%w: %w", api.ErrInvalid, err)
	}
	b.packs[dir] = p
	return p, nil
}

// realEvents polls GitHub, through pool's shared clients, for a run's open
// pull requests every poll interval, writing what changes into st, the
// server's store. Each repo the run holds is polled for its own tickets'
// pull requests.
func realEvents(st *store.Store, log *slog.Logger, pool *github.Pool) func(o cli.RunOptions) (eventSource, error) {
	return func(o cli.RunOptions) (eventSource, error) {
		gh, err := pool.Client(o.GitHubRepo)
		if err != nil {
			return nil, err //nolint:wrapcheck // configuration errors read on their own
		}
		return func(ctx context.Context, r store.Run) func() {
			r.Repo = cmp.Or(r.Repo, o.GitHubRepo)
			stops := append([]func(){startWatching(ctx, gh, st, r.ID, watchingIn(st, r, r.Repo), o.Poll, log)},
				followOtherRepos(ctx, st, r, pool, o.Poll, log)...)
			return func() {
				for _, stop := range stops {
					stop()
				}
			}
		}, nil
	}
}

// followOtherRepos starts polling each repo run r holds besides its own,
// and returns what stops each. A repo that cannot be followed is logged.
func followOtherRepos(ctx context.Context, st *store.Store, r store.Run, pool *github.Pool, poll time.Duration, log *slog.Logger) []func() {
	repos, err := eventRepos(ctx, st, r)
	if err != nil {
		log.Error("read the run's repos; only its own repo's pull requests are followed", "run", r.ID, "err", err)
		return nil
	}
	var stops []func()
	for _, repo := range repos[1:] {
		gh, err := pool.Client(repo)
		if err != nil {
			log.Error("follow a repo's pull requests", "run", r.ID, "repo", repo, "err", err)
			continue
		}
		stops = append(stops, startWatching(ctx, gh, st, r.ID, watchingIn(st, r, repo), poll, log.With("repo", repo)))
	}
	return stops
}

func realSandboxes(ctx context.Context, o api.GCOptions) (reclaimer, error) {
	root := o.Worktrees
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("find home directory: %w", err)
		}
		root = filepath.Join(home, ".afm", "worktrees", filepath.Base(o.Repo))
	}
	remote := cmp.Or(o.Remote, "origin")
	base, err := sandbox.ResolveBase(ctx, o.Repo, remote, o.Base)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", api.ErrInvalid, err)
	}
	m, err := sandbox.New(sandbox.Config{Repo: o.Repo, Root: root, Base: base, Remote: remote})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", api.ErrInvalid, err)
	}
	return m, nil
}

// Close stops the runs and intake work this server started and waits for
// them to record how they ended. Runs no person stopped are marked to be
// continued when the server next starts, so stopping the server, as for an
// upgrade, loses no run. It may be called more than once.
func (b *backend) Close() {
	b.mu.Lock()
	b.closed = true
	b.markToContinue(context.Background())
	for _, cancel := range b.active {
		cancel()
	}
	b.mu.Unlock()
	b.stopIntakes()
	b.prReads.close()
	b.wg.Wait()
	// The sweep that queued them has stopped, so queued posts end now.
	b.hooks.Wait()
}

// Plan makes, shows or approves a plan in the server's records, and
// returns what it printed.
func (b *backend) Plan(ctx context.Context, o cli.PlanOptions) (api.PlanResult, error) {
	if o.Store != "" && o.Store != b.cfg.StorePath {
		return api.PlanResult{}, fmt.Errorf("this server keeps its records in %s, not %s: %w", b.cfg.StorePath, o.Store, api.ErrInvalid)
	}
	o.Store, o.Version = b.cfg.StorePath, b.cfg.Version
	p, err := b.packOf(ctx, o.Pack)
	if err != nil {
		return api.PlanResult{}, err
	}
	o = withPlanStates(o, p)
	if o, err = b.withLatestProject(ctx, o); err != nil {
		return api.PlanResult{}, err
	}
	switch o.Mode {
	case cli.PlanApprove:
		return b.approveLatest(ctx, o)
	case cli.PlanMake:
		return b.servePlan(ctx, o)
	}
	var out strings.Builder
	if err := b.plan(ctx, o, &out); err != nil {
		return api.PlanResult{}, apiErr(err)
	}
	return api.PlanResult{Text: out.String()}, nil
}

// servePlan makes a plan on the server: its run's options checked, its
// tickets' tracker project found, and each ticket planned in a run on its
// own repo.
func (b *backend) servePlan(ctx context.Context, o cli.PlanOptions) (api.PlanResult, error) {
	if o.Run != nil {
		ro, err := b.planRunOptions(ctx, o)
		if err != nil {
			return api.PlanResult{}, err
		}
		o.Run = &ro
		o.Project = ro.Project
	}
	var err error
	if o.Project, err = b.ticketsProject(ctx, o.Pack, tracker.Query{Team: o.Team, Project: o.Project, State: o.ReadyState, Keys: o.Tickets}); err != nil {
		return api.PlanResult{}, err
	}
	if o.Run != nil {
		o.Run.Project = o.Project
	}
	route, err := b.routeTickets(ctx, o)
	if err != nil {
		return api.PlanResult{}, apiErr(err)
	}
	if route.split() {
		return b.planRouted(ctx, o, route)
	}
	var out strings.Builder
	if err := b.plan(ctx, o, &out); err != nil {
		return api.PlanResult{}, apiErr(err)
	}
	// A ticket planned is placed, so Home no longer says it waits for a
	// project.
	if err := b.st.ClearUnplaced(ctx, route.own); err != nil {
		return api.PlanResult{}, err //nolint:wrapcheck // the store says what it was doing
	}
	return api.PlanResult{Text: out.String()}, nil
}

// withPlanStates is o with the tracker states its plan reads: a loaded
// pack's ready state unless --ready-state was given, the run's
// ready state its tickets must be in, and the in-progress state from
// which a ticket no live run holds is planned, and the QA failed and done
// states by which a ticket planned is told to be a QA rework.
func withPlanStates(o cli.PlanOptions, p pack.Pack) cli.PlanOptions {
	o.InProgressState = "In Progress"
	if o.Run != nil && o.Run.InProgressState != "" {
		o.InProgressState = o.Run.InProgressState
	}
	if !p.Loaded() {
		return o
	}
	o.RunReadyState, o.InProgressState = p.Statuses.Ready, p.Statuses.Building
	o.QAFailedState, o.DoneState = p.Statuses.QAFailed, p.Statuses.Done
	if !o.ReadyStateGiven {
		o.ReadyState = p.Statuses.Ready
	}
	return o
}

// approveLatest does afm plan --approve: it approves the project's latest
// waiting plan, then starts its run as approving in the UI does, on the
// server's own context, so a request that ends early cannot cut it short.
func (b *backend) approveLatest(ctx context.Context, o cli.PlanOptions) (api.PlanResult, error) {
	b.approveMu.Lock()
	defer b.approveMu.Unlock()
	ctx = context.WithoutCancel(ctx)
	// readPlan approves the same run, found the same way.
	r, findErr := b.st.LatestPlannedRun(ctx, o.Project, o.GitHubRepo)
	var out strings.Builder
	if err := b.plan(ctx, o, &out); err != nil {
		return api.PlanResult{}, apiErr(err)
	}
	if findErr != nil {
		return api.PlanResult{Text: out.String()}, nil
	}
	r, err := b.startApproved(ctx, r)
	if err != nil {
		return api.PlanResult{}, fmt.Errorf("%sbut could not start its run: %w", out.String(), apiErr(err))
	}
	out.WriteString(approvedText(r))
	return api.PlanResult{Text: out.String()}, nil
}

// serverRun is o as this server runs it: its own store and build, and the
// tracker project its tickets share when o names none.
func (b *backend) serverRun(ctx context.Context, o cli.RunOptions) (cli.RunOptions, error) {
	if o.Store != "" && o.Store != b.cfg.StorePath {
		return o, fmt.Errorf("this server keeps its records in %s, not %s: %w", b.cfg.StorePath, o.Store, api.ErrInvalid)
	}
	// The server's records are where status and events are read, and the
	// server's build is what runs, so those are its own.
	o.Store, o.Version = b.cfg.StorePath, b.cfg.Version
	var err error
	o.Project, err = b.ticketsProject(ctx, o.Pack, tracker.Query{Team: o.Team, Project: o.Project, State: o.ReadyState, Keys: o.Tickets})
	if err != nil {
		return o, err
	}
	// Limits left at zero are its project's as it stands now, whenever
	// the options were taken, as a plan's are when it is made.
	return withProjectLimits(ctx, b.st, o)
}

// StartRun prepares a run in the foreground, so a refusal reaches the
// caller, then builds it in the background until it ends or is stopped.
func (b *backend) StartRun(ctx context.Context, o cli.RunOptions) (api.Run, error) {
	o, err := b.serverRun(ctx, o)
	if err != nil {
		return api.Run{}, err
	}
	// A run already started, as approving its plan starts it, is followed.
	if r, ok, err := b.startedRun(ctx, o); err != nil || ok {
		return toFollowedRun(r), err
	}
	// A pack's status names are its tracker's, checked when it was loaded,
	// so they replace the flags' defaults.
	p, err := b.packOf(ctx, o.Pack)
	if err != nil {
		return api.Run{}, err
	}
	if s := p.Statuses; p.Loaded() {
		o.ReadyState, o.InProgressState, o.ReviewState, o.DoneState = s.Ready, s.Building, s.Review, s.Done
	}
	if err := b.checkTicketRepos(ctx, o); err != nil {
		return api.Run{}, err
	}
	// Pinned before the run starts, so its first placement keeps them.
	if err := b.pinRunTickets(ctx, o); err != nil {
		return api.Run{}, err
	}
	// The event source is made first, so a repository GitHub cannot be
	// asked about refuses the run before it is recorded as running.
	events, err := b.cfg.Events(o)
	if err != nil {
		return api.Run{}, err
	}
	if err := b.beginStart(ctx); err != nil {
		return api.Run{}, err
	}
	defer b.endStart()
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	r, build, err := b.start(runCtx, o)
	if err != nil {
		cancel()
		return api.Run{}, apiErr(err)
	}
	if err := b.keepRunStart(ctx, r, o); err != nil {
		cancel()
		return api.Run{}, b.unstart(ctx, r, o, build, err)
	}
	b.register(ctx, r.ID, o.ProjectName, cancel)
	go func() {
		defer b.wg.Done()
		defer b.forget(r.ID)
		stopEvents := events(runCtx, r)
		err := build(runCtx)
		stopEvents()
		end := "finished"
		if err != nil {
			end = "stopped: " + err.Error()
			b.cfg.Log.Error("run ended", "run", r.ID, "err", err)
		}
		// The last event, so a client following the run (afm run) knows it
		// is over and how.
		if err := b.event(runCtx, r.ID, api.EventRunEnded, "run", end); err != nil {
			b.cfg.Log.Error("record run end", "run", r.ID, "err", err)
		}
	}()
	return toRun(r), nil
}

// unstart undoes a start whose run must not build, for why: build, given a
// done context, releases what preparing the run took and builds nothing,
// then the run goes back to how it stood, a continued run stopped and any
// other planned, so its approved plan can be started again.
func (b *backend) unstart(ctx context.Context, r store.Run, o cli.RunOptions, build buildFunc, why error) error {
	ctx = context.WithoutCancel(ctx)
	done, cancel := context.WithCancel(ctx)
	cancel()
	_ = build(done) //nolint:errcheck // cancelled before it began, so its error says only that
	state := store.RunPlanned
	if o.Continue != 0 {
		state = store.RunStopped
	}
	return errors.Join(why, b.st.SetRunState(ctx, r.ID, state))
}

// beginStart marks a start under way, first interrupting the runs a crashed
// server left recorded as running, unless another start is under way: a run
// being started is recorded as running before it is registered as active, so
// it would look crashed too.
func (b *backend) beginStart(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.starting == 0 {
		if err := b.interruptCrashed(ctx); err != nil {
			return err
		}
	}
	b.starting++
	return nil
}

// register records run id as active, started from project (if any), and
// counts it in the runs Close waits for. Close may have run while it
// started: it then stops at once and is continued when the server next
// starts, as Close's own runs are, rather than building on unseen.
func (b *backend) register(ctx context.Context, id int64, project string, cancel context.CancelFunc) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.active[id] = cancel
	if project != "" {
		b.projects[id] = project
	}
	b.wg.Add(1)
	if !b.closed {
		return
	}
	if err := b.st.MarkContinueOnStart(ctx, id, true); err != nil {
		b.cfg.Log.Error("mark a run to continue when the server next starts", "run", id, "err", err)
	}
	cancel()
}

func (b *backend) endStart() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.starting--
}

// interruptCrashed ends every run recorded as running that this server is
// not building. Every run starts through a server, so such a run's server
// ended without saying (a crash): its building tickets would keep their
// leases forever, as building leases never expire. They are saved as
// interrupted and the leases released. b.mu must be held.
func (b *backend) interruptCrashed(ctx context.Context) error {
	running, err := b.st.ListRuns(ctx, store.RunRunning)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	for _, r := range running {
		if _, ok := b.active[r.ID]; ok {
			continue
		}
		keys, err := b.st.InterruptRun(ctx, r.ID, "afm ended without saying while the ticket built")
		if errors.Is(err, store.ErrNotFound) {
			continue // it ended meanwhile
		}
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		b.cfg.Log.Warn("interrupted a run afm left running", "run", r.ID, "tickets", keys)
		end := "stopped: afm ended without saying; interrupted " + cmp.Or(strings.Join(keys, ", "), "no tickets")
		if err := b.event(ctx, r.ID, api.EventRunEnded, "run", end); err != nil {
			return err
		}
	}
	return nil
}

func (b *backend) forget(id int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cancel, ok := b.active[id]; ok {
		cancel()
		delete(b.active, id)
	}
	delete(b.stopped, id)
	delete(b.projects, id)
}

// StopRun stops a run this server started. A run started elsewhere (afm
// run in a terminal) is stopped where it runs.
func (b *backend) StopRun(ctx context.Context, ref api.RunRef) (api.Run, error) {
	r, err := b.run(ctx, ref)
	if err != nil {
		return api.Run{}, err
	}
	b.mu.Lock()
	cancel, ok := b.active[r.ID]
	if ok {
		b.stopped[r.ID] = true
	}
	b.mu.Unlock()
	switch {
	case ok:
		cancel()
		r.State = "stopping"
		return toRun(r), nil
	case r.State == store.RunRunning:
		// Recorded as running, but no process here builds it: an earlier
		// server, or an older afm, started it and ended without saying.
		return api.Run{}, fmt.Errorf("run %d was not started by this server, which cannot stop it: %w", r.ID, api.ErrConflict)
	default:
		return api.Run{}, fmt.Errorf("run %d is already %s: %w", r.ID, r.State, api.ErrConflict)
	}
}

// run reads the run ref names.
func (b *backend) run(ctx context.Context, ref api.RunRef) (store.Run, error) {
	var r store.Run
	var err error
	if ref == api.Latest {
		r, err = b.st.LatestRun(ctx)
		if errors.Is(err, store.ErrNotFound) {
			return store.Run{}, fmt.Errorf("no runs yet: %w", api.ErrNotFound)
		}
	} else {
		r, err = b.st.GetRun(ctx, int64(ref))
	}
	return r, apiErr(err)
}

// apiErr marks err with the API error it is, so the server answers with the
// right status: a miss in afm's records or on GitHub is not found, and a
// refusal because of their state is a conflict. Anything else, such as a
// missing LINEAR_API_KEY or a failing store, stays an internal failure.
func apiErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrNotFound), errors.Is(err, github.ErrNotFound):
		return fmt.Errorf("%w: %w", api.ErrNotFound, err)
	case errors.Is(err, ErrRefused), errors.Is(err, merge.ErrRefused):
		return fmt.Errorf("%w: %w", api.ErrConflict, err)
	}
	return err
}

// ResolveRun returns the ID of the run ref names.
func (b *backend) ResolveRun(ctx context.Context, ref api.RunRef) (api.RunRef, error) {
	r, err := b.run(ctx, ref)
	return api.RunRef(r.ID), err
}

// RunStatus returns a run, its tickets and the status table.
func (b *backend) RunStatus(ctx context.Context, ref api.RunRef) (api.Status, error) {
	r, tickets, err := b.shownTickets(ctx, ref)
	if err != nil {
		return api.Status{}, err
	}
	probe, err := lastUsageProbe(ctx, b.st, r.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return api.Status{}, err
	}
	run, err := b.fullRun(ctx, r)
	if err != nil {
		return api.Status{}, err
	}
	scope, err := b.runScope(ctx, r)
	if err != nil {
		return api.Status{}, err
	}
	graph, err := b.st.ListKindEvents(ctx, r.ID, scheduler.EventWaitGraph)
	if err != nil {
		return api.Status{}, err //nolint:wrapcheck // store errors say what failed
	}
	refused, err := b.st.ListKindEvents(ctx, r.ID, scheduler.EventWaitRefused)
	if err != nil {
		return api.Status{}, err //nolint:wrapcheck // store errors say what failed
	}
	ready, err := b.readyTickets(ctx, r)
	if err != nil {
		return api.Status{}, err
	}
	marks, err := b.firstMarks(ctx, r.ID)
	if err != nil {
		return api.Status{}, err
	}
	shown := toTickets(tickets)
	for i := range shown {
		shown[i].First = marks[shown[i].Key]
	}
	shown, pinned, err := b.withPins(ctx, shown)
	if err != nil {
		return api.Status{}, err
	}
	paths := scheduler.FormatWaitPaths(scheduler.WaitGraphOf(graph), tickets) + scheduler.FormatCircularWaits(refused)
	return api.Status{Run: run, Tickets: shown, UsageProbe: probe,
		Text: scheduler.FormatStatusReady(r, tickets, ready, time.Now()) + firstText(marks) + pinned + paths + scope + trackerText(run) + endText(run)}, nil
}

// readyTickets are run r's tickets whose pull request is ready to merge, as
// Home lists them: GitHub is read as Home reads it (readPRs), waiting only
// briefly, then the recorded waits answer, so status and Home agree.
func (b *backend) readyTickets(ctx context.Context, r store.Run) (map[string]bool, error) {
	open, err := b.runsPRs(ctx, []store.Run{r})
	if err != nil || len(open) == 0 {
		return nil, err
	}
	b.readPRs(ctx, open)
	recs, err := b.st.PRWaits(ctx, r.ID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	ready := map[string]bool{}
	for _, o := range open {
		if w, ok := storedWait(o, recs[o.ticket.Key]); ok && w.rec.Kind == store.PRWaitReady {
			ready[o.ticket.Key] = true
		}
	}
	return ready, nil
}

// runScope is the status line saying which tickets r takes, from its plan:
// none for a run with no plan.
func (b *backend) runScope(ctx context.Context, r store.Run) (string, error) {
	saved, err := b.st.GetPlan(ctx, r.ID)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err //nolint:wrapcheck // store errors say what failed
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return "", err //nolint:wrapcheck // plan errors say what failed
	}
	stuck, err := cannotContinue(ctx, b.st, r)
	if err != nil {
		return "", err
	}
	return "\n" + scopeText(r, p, stuck) + plan.OverlapsText(p) + plan.ContractReleasesText(p), nil
}

// Runs lists every run, newest first, with its tickets' keys, how many
// tickets each has and how many of them merged.
func (b *backend) Runs(ctx context.Context) ([]api.RunSummary, error) {
	runs, err := b.st.AllRuns(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	out := make([]api.RunSummary, 0, len(runs))
	for _, r := range runs {
		tickets, err := b.st.ListTickets(ctx, r.ID)
		if err != nil {
			return nil, err //nolint:wrapcheck // store errors say what failed
		}
		run, err := b.fullRun(ctx, r)
		if err != nil {
			return nil, err
		}
		s := api.RunSummary{Run: run, Tickets: len(tickets)}
		for _, t := range tickets {
			s.Keys = append(s.Keys, t.Key)
			if t.State == scheduler.StateDone {
				s.Merged++
			}
		}
		out = append(out, s)
	}
	return out, nil
}

func (b *backend) runTickets(ctx context.Context, ref api.RunRef) (store.Run, []store.Ticket, error) {
	r, err := b.run(ctx, ref)
	if err != nil {
		return store.Run{}, nil, err
	}
	tickets, err := b.st.ListTickets(ctx, r.ID)
	if err != nil {
		return store.Run{}, nil, err //nolint:wrapcheck // store errors say what failed
	}
	return r, tickets, nil
}

// shownTickets are a run's tickets as a person reads them: a ticket held
// with afm hold shows as held from the moment it is asked (see
// scheduler.WithAskedHolds).
func (b *backend) shownTickets(ctx context.Context, ref api.RunRef) (store.Run, []store.Ticket, error) {
	r, tickets, err := b.runTickets(ctx, ref)
	if err != nil {
		return store.Run{}, nil, err
	}
	holds, err := b.st.ListKindEvents(ctx, r.ID, scheduler.EventHoldAsked, scheduler.EventHeldByOperator, scheduler.EventHoldCleared)
	if err != nil {
		return store.Run{}, nil, err //nolint:wrapcheck // store errors say what failed
	}
	return r, scheduler.WithAskedHolds(tickets, holds), nil
}

// Tickets returns a run's tickets.
func (b *backend) Tickets(ctx context.Context, ref api.RunRef) ([]api.Ticket, error) {
	r, tickets, err := b.shownTickets(ctx, ref)
	if err != nil {
		return nil, err
	}
	return b.withFirst(ctx, r.ID, toTickets(tickets))
}

// Ticket returns one of a run's tickets, with where its CI, any contract
// change and its last stall stand, what agent it waits for, why it waits
// for capacity, where it stands with the DB agent, the merge it waits for
// and its base merges, read from the ticket's events. A ticket in the run's
// plan that no run has started building is the plan's view of it.
func (b *backend) Ticket(ctx context.Context, ref api.RunRef, key string) (api.Ticket, error) {
	r, t, err := b.ticket(ctx, ref, key)
	switch {
	case errors.Is(err, api.ErrNotFound) && r.ID != 0:
		return b.planned(ctx, r, key, err)
	case err != nil:
		return api.Ticket{}, err
	}
	out, err := b.builtTicket(ctx, r, t)
	if err == nil {
		out, err = b.withPin(ctx, out)
	}
	if err != nil || t.State != scheduler.StateMoved {
		return out, err
	}
	// Moved to a new run by a resume: say which run holds it now, and its
	// state there.
	if out.MovedTo, out.MovedState, err = b.holder(ctx, t); err != nil {
		return api.Ticket{}, err
	}
	return out, nil
}

// builtTicket is a ticket a run has started building, with what its events
// say of it.
func (b *backend) builtTicket(ctx context.Context, r store.Run, t store.Ticket) (api.Ticket, error) {
	key := t.Key
	kinds := slices.Concat(scheduler.CIEventKinds, hub.ContractChangeEventKinds, scheduler.StallEventKinds, scheduler.SlotEventKinds,
		scheduler.CapacityEventKinds, plan.DBEventKinds, scheduler.MergeWaitEventKinds, scheduler.BaseMergeEventKinds,
		[]string{EventOperatorMerged, github.EventMerged, EventMergeNoticed})
	evs, err := b.st.ListSubjectEvents(ctx, r.ID, key, kinds...)
	if err != nil {
		return api.Ticket{}, err //nolint:wrapcheck // store errors say what failed
	}
	out := toTicket(t)
	out.CI, out.CIRounds = scheduler.CIState(evs)
	out.CIReason = scheduler.CIReason(evs)
	out.CIWaiting = scheduler.CIWaiting(evs, time.Now())
	out.DraftWait = b.draftWait(ctx, r.ID, t, out.CI)
	out.CIActions = toCIActions(scheduler.CIActions(evs))
	for _, c := range scheduler.CIResults(evs) {
		out.CIChecks = append(out.CIChecks, api.CIResult(c))
	}
	out.ContractChange = hub.ContractChangeState(evs)
	out.Stall, out.StallReason = scheduler.StallState(evs)
	withStallLabel(&out, evs)
	out.Waits = scheduler.SlotState(evs)
	out.Capacity, out.CapacityReason = scheduler.CapacityState(evs)
	out.DB, out.DBReason, out.Migration = plan.DBState(evs)
	out.MergeWait = scheduler.MergeWaitState(evs)
	cw, waits, err := b.claimWait(ctx, r.ID, key)
	if err != nil {
		return api.Ticket{}, err
	}
	if waits {
		out.ClaimWait = &cw
	}
	out.MergeCommit = mergedAs(evs)
	if out.Leases, err = b.ticketLeases(ctx, r.ID, key); err != nil {
		return api.Ticket{}, err
	}
	if t.State == scheduler.StateHeld || t.State == scheduler.StateStalled {
		p, err := b.approvedPlan(ctx, r.ID)
		if err != nil {
			return api.Ticket{}, err
		}
		if out.WaitsFor, err = b.waitsFor(ctx, r.ID, key, evs, p); err != nil {
			return api.Ticket{}, err
		}
	}
	for _, m := range scheduler.BaseMerges(evs) {
		out.BaseMerges = append(out.BaseMerges, api.BaseMerge(m))
	}
	stack, ok, err := b.ticketStack(ctx, r.ID, key)
	if err != nil {
		return api.Ticket{}, err
	}
	if ok {
		out.Stack = &stack
	}
	rc, err := b.ticketReach(ctx, r, t)
	if err != nil {
		return api.Ticket{}, err
	}
	out.Message = &rc
	return out, nil
}

// ticketLeases are the ticket's leases in the run with their migration ids,
// and the earlier run and request a carried one came from.
func (b *backend) ticketLeases(ctx context.Context, runID int64, key string) ([]api.TicketLease, error) {
	leases, err := b.st.ListLeases(ctx, runID)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	ms, err := b.st.ListMigrations(ctx, runID)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	multi, err := b.st.MultiRepo(ctx, runID)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	var out []api.TicketLease
	for _, l := range leases {
		if l.TicketKey != key {
			continue
		}
		tl := api.TicketLease{Request: l.ID, Surface: store.ShowSurface(multi, l.Repo, l.Surface), State: l.State, Reason: l.Reason, CarriedRun: l.CarriedRun, CarriedRequest: l.CarriedFrom}
		if i := slices.IndexFunc(ms, func(m store.Migration) bool { return m.LeaseID == l.ID }); i >= 0 {
			tl.Migration = ms[i].ID
		}
		out = append(out, tl)
	}
	return out, nil
}

// claimWait is the ticket's oldest claim kept waiting for another ticket,
// and whether one waits.
func (b *backend) claimWait(ctx context.Context, runID int64, key string) (api.ClaimWait, bool, error) {
	waits, err := b.st.WaitingLeases(ctx, runID)
	if err != nil {
		return api.ClaimWait{}, false, err //nolint:wrapcheck // store errors say what failed
	}
	i := slices.IndexFunc(waits, func(w store.LeaseWait) bool { return w.Ticket == key })
	if i < 0 {
		return api.ClaimWait{}, false, nil
	}
	w := waits[i]
	shown, err := b.st.ShowSurface(ctx, runID, w.Repo, w.Surface)
	if err != nil {
		return api.ClaimWait{}, false, err //nolint:wrapcheck // as above
	}
	return api.ClaimWait{Request: w.Request, Surface: shown, Holder: w.Holder, Reason: w.Reason}, true, nil
}

func toCIActions(acts []scheduler.CIAction) []api.CIAction {
	var out []api.CIAction
	for _, a := range acts {
		c := api.CIAction{Action: a.Action, Head: a.Head, Round: a.Round, Rule: a.Rule, Attempt: a.Attempt, At: a.At}
		for _, ch := range a.Checks {
			c.Checks = append(c.Checks, api.CICheck(ch))
		}
		for _, l := range a.Logs {
			c.Logs = append(c.Logs, api.CILog(l))
		}
		out = append(out, c)
	}
	return out
}

func (b *backend) ticket(ctx context.Context, ref api.RunRef, key string) (store.Run, store.Ticket, error) {
	r, err := b.run(ctx, ref)
	if err != nil {
		return store.Run{}, store.Ticket{}, err
	}
	t, err := b.st.GetTicket(ctx, r.ID, key)
	return r, t, apiErr(err)
}

// Questions returns every question agents asked in a run, oldest first.
func (b *backend) Questions(ctx context.Context, ref api.RunRef) ([]api.Question, error) {
	r, err := b.run(ctx, ref)
	if err != nil {
		return nil, err
	}
	msgs, err := b.st.ListMessages(ctx, r.ID)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	var qs []api.Question
	for _, m := range msgs {
		if m.Kind != store.KindQuestion {
			continue
		}
		state := "open"
		if !m.ReadAt.IsZero() {
			state = "read"
		}
		qs = append(qs, api.Question{ID: m.ID, From: m.From, To: m.To, Body: m.Body, State: state, Asked: m.CreatedAt})
	}
	return qs, nil
}

// RequestApproval asks reviewer to approve a ticket's pull request.
func (b *backend) RequestApproval(ctx context.Context, ref api.RunRef, key, reviewer string) error {
	r, t, prs, err := b.withPR(ctx, ref, key, "")
	if err != nil {
		return err
	}
	if err := prs.RequestReview(ctx, t.PR, reviewer); err != nil {
		return apiErr(err)
	}
	return b.event(ctx, r.ID, EventApprovalRequested, key, fmt.Sprintf("asked %s to approve #%d", reviewer, t.PR))
}

// Merge merges a ticket's pull request through the merger afm merge has
// always used, which re-checks approval, checks and the plan's merge order
// first, with o.Method or, when empty, the repo's own. The run's event
// source then sees the merge and moves the ticket on, as for a merge on
// GitHub.
func (b *backend) Merge(ctx context.Context, ref api.RunRef, key string, o api.MergeOptions) (api.MergeResult, error) {
	if o.AheadOfOrder != "" && o.By == "" {
		return api.MergeResult{}, fmt.Errorf("%w: a merge ahead of the merge order says who merges it", api.ErrInvalid)
	}
	r, t, prs, err := b.withPR(ctx, ref, key, o.GitHubRepo)
	if err != nil {
		return api.MergeResult{}, err
	}
	p, err := b.approvedPlan(ctx, r.ID)
	if err != nil {
		return api.MergeResult{}, err
	}
	op := openPR{run: r, ticket: t, plan: p}
	res, err := b.recordedMerge(ctx, op, prs, o.By, func() (api.MergeResult, error) {
		if o.Unconfirmed {
			return b.unconfirmedMerge(ctx, op, prs)
		}
		return b.confirmedMerge(ctx, op, prs, o)
	})
	if err == nil {
		b.resumeAfterMerge(ctx, key)
	}
	return res, err
}

// confirmedMerge merges op's pull request a person confirmed, once nothing
// afm runs on it holds it (settleRunning).
func (b *backend) confirmedMerge(ctx context.Context, op openPR, prs pullRequests, o api.MergeOptions) (api.MergeResult, error) {
	if err := b.settleRunning(ctx, &op, o); err != nil {
		return api.MergeResult{}, err
	}
	// A draft afm would mark ready is marked ready first, as is one only
	// its merge order holds back when a person merges it ahead of that;
	// the merge reads it again and refuses any other draft with its wait.
	view, f := b.mergeAssess(ctx, op)
	ahead := o.AheadOfOrder != "" && view.AheadOfOrder && f.Pull.Draft
	if view.MarksReady || ahead {
		if err := b.readyToMerge(ctx, op, f.Pull); err != nil {
			return api.MergeResult{}, err
		}
	}
	return b.mergePR(ctx, op, prs, mergeBy{method: o.Method, by: o.By, ahead: o.AheadOfOrder})
}

// resumeAfterMerge moves on a ticket a decision held until key merged now,
// not at the next sweep minutes later. The merge has happened
// either way, so a failure here is the sweep's to retry.
func (b *backend) resumeAfterMerge(ctx context.Context, key string) {
	if err := b.resumeMergeWaits(context.WithoutCancel(ctx)); err != nil {
		b.cfg.Log.Warn("resume held tickets whose awaited ticket merged", "ticket", key, "err", err)
	}
}

// withPR finds the run and ticket a call names, and GitHub for its
// repository. The latest run means the newest run with a pull request for
// the ticket, in repo when it is given: the newest run overall may be
// another repository's, or one only planned so far. A ticket with no pull
// request is not found.
func (b *backend) withPR(ctx context.Context, ref api.RunRef, key, repo string) (store.Run, store.Ticket, pullRequests, error) {
	var r store.Run
	var err error
	if ref == api.Latest {
		r, err = runWithPR(ctx, b.st, repo, key)
	} else {
		r, err = b.run(ctx, ref)
	}
	if err != nil {
		return store.Run{}, store.Ticket{}, nil, apiErr(err)
	}
	if err := b.runBuildsIn(ctx, r, repo); err != nil {
		return store.Run{}, store.Ticket{}, nil, err
	}
	t, err := b.st.GetTicket(ctx, r.ID, key)
	if err != nil {
		return store.Run{}, store.Ticket{}, nil, apiErr(err)
	}
	if t.PR == 0 {
		return store.Run{}, store.Ticket{}, nil, fmt.Errorf("%s has no pull request yet (it is %s): %w", key, t.State, api.ErrNotFound)
	}
	// The pull request is in the repo the ticket was built in, which may be
	// one of the run's with-repos rather than its own: the same
	// number in the run's own repo is another pull request.
	prs, err := b.cfg.PRs(ticketRepo(r, t))
	if err != nil {
		return store.Run{}, store.Ticket{}, nil, err
	}
	return r, t, prs, nil
}

// runBuildsIn refuses a repo that is neither run r's own nor one of its
// with-repos; an empty repo names none and is not refused.
func (b *backend) runBuildsIn(ctx context.Context, r store.Run, repo string) error {
	if repo == "" || strings.EqualFold(r.Repo, repo) {
		return nil
	}
	repos, err := b.st.RunRepos(ctx, r.ID)
	if err != nil {
		return apiErr(err)
	}
	names := make([]string, 0, len(repos))
	for _, rr := range repos {
		if strings.EqualFold(rr.Repo, repo) {
			return nil
		}
		names = append(names, rr.Repo)
	}
	if len(names) == 0 {
		names = []string{r.Repo}
	}
	return fmt.Errorf("run %d is of %s, not %s: %w", r.ID, strings.Join(names, ", "), repo, api.ErrInvalid)
}

func (b *backend) event(ctx context.Context, runID int64, kind, subject, body string) error {
	_, err := b.st.AppendEvent(context.WithoutCancel(ctx), store.Event{RunID: runID, Kind: kind, Subject: subject, Body: body})
	return err //nolint:wrapcheck // store errors say what failed
}

// Events returns a run's events after the given ID.
func (b *backend) Events(ctx context.Context, ref api.RunRef, after int64) ([]api.Event, error) {
	r, err := b.run(ctx, ref)
	if err != nil {
		return nil, err
	}
	evs, err := b.st.ListEvents(ctx, r.ID, after)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	out := make([]api.Event, len(evs))
	for i, e := range evs {
		out[i] = api.Event{ID: e.ID, RunID: e.RunID, Kind: e.Kind, Subject: e.Subject, Body: e.Body, At: e.CreatedAt}
	}
	return out, nil
}

// Report returns a run's morning report: what needs a person, each ticket's
// line, and the run's totals and plan usage.
func (b *backend) Report(ctx context.Context, ref api.RunRef) (api.Report, error) {
	r, tickets, err := b.runTickets(ctx, ref)
	if err != nil {
		return api.Report{}, err
	}
	in := reportInput{run: r, tickets: tickets}
	if in.events, err = b.st.ListEvents(ctx, r.ID, 0); err != nil {
		return api.Report{}, err //nolint:wrapcheck // store errors say what failed
	}
	p, planned, err := b.runPlan(ctx, r.ID)
	if err != nil {
		return api.Report{}, err
	}
	if planned {
		in.plan = &p
		saved, err := b.st.GetPlan(ctx, r.ID)
		if err != nil {
			return api.Report{}, err //nolint:wrapcheck // store errors say what failed
		}
		in.approved = saved.ApprovedAt
	}
	if in.questions, err = b.Questions(ctx, api.RunRef(r.ID)); err != nil {
		return api.Report{}, err
	}
	totals, err := b.st.UsageTotals(ctx, r.ID)
	if err != nil {
		return api.Report{}, err //nolint:wrapcheck // store errors say what failed
	}
	in.usage = sumUsage(totals)
	if in.samples, err = b.samples(ctx, r.ID); err != nil {
		return api.Report{}, err
	}
	in.peaks = resources.Summarise(r.ID, in.samples)
	if err := b.perfExtras(ctx, &in); err != nil {
		return api.Report{}, err
	}
	rep := buildReport(in, time.Now())
	run, err := b.fullRun(ctx, r)
	if err != nil {
		return api.Report{}, err
	}
	rep.Run.Repos = run.Repos
	return rep, nil
}

// runPlan reads a run's approved plan, and whether it has one: a run from an
// older afm, or one whose plan was never approved, holds nothing by it.
// Tickets that joined the run go after the pull requests open as they
// joined, whenever they joined.
func (b *backend) runPlan(ctx context.Context, runID int64) (plan.Plan, bool, error) {
	p, planned, err := b.savedPlan(ctx, runID)
	if err != nil || !planned {
		return p, planned, err
	}
	p, _, err = joinedPlan(ctx, b.st, runID, p)
	if err != nil {
		return plan.Plan{}, false, err
	}
	return p, true, nil
}

// savedPlan is runPlan as the store holds it.
func (b *backend) savedPlan(ctx context.Context, runID int64) (plan.Plan, bool, error) {
	saved, err := b.st.GetPlan(ctx, runID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return plan.Plan{}, false, nil
	case err != nil:
		return plan.Plan{}, false, err //nolint:wrapcheck // store errors say what failed
	case !saved.Approved():
		return plan.Plan{}, false, nil
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return plan.Plan{}, false, fmt.Errorf("read run %d's plan: %w", runID, err)
	}
	return p, true, nil
}

// GC removes, or on a dry run lists, stalled tickets' worktrees past the
// keep period. Tickets the latest run is building are kept.
func (b *backend) GC(ctx context.Context, o api.GCOptions) (api.GCResult, error) {
	if o.Keep < 0 {
		return api.GCResult{}, fmt.Errorf("keep %s is negative: %w", o.Keep, api.ErrInvalid)
	}
	building, err := building(ctx, b.st)
	if err != nil {
		return api.GCResult{}, err
	}
	m, err := b.cfg.Sandboxes(ctx, o)
	if err != nil {
		return api.GCResult{}, err
	}
	var keys []string
	if o.DryRun {
		keys, err = m.Reclaimable(ctx, o.Keep, building)
	} else {
		keys, err = m.Reclaim(ctx, o.Keep, building)
	}
	if err != nil {
		return api.GCResult{}, err //nolint:wrapcheck // sandbox errors name what failed
	}
	return api.GCResult{DryRun: o.DryRun, Removed: keys}, nil
}

func toRun(r store.Run) api.Run {
	out := api.Run{ID: r.ID, Epic: r.Epic, StartedBy: r.StartedBy, State: r.State, StartedAt: r.StartedAt, Version: r.Version, Repo: r.Repo,
		Base: r.Base, UsageMax: r.UsageMax, WeeklyCap: r.WeeklyCap}
	if r.BuilderAllow != "" {
		out.BuilderAllow = strings.Split(r.BuilderAllow, "\n")
		out.BuilderRisks = builderRisks(out.BuilderAllow)
	}
	return out
}

// fullRun is r with the repos it holds, for the pages that show them.
func (b *backend) fullRun(ctx context.Context, r store.Run) (api.Run, error) {
	out := toRun(r)
	repos, err := b.st.RunRepos(ctx, r.ID)
	if err != nil {
		return api.Run{}, err //nolint:wrapcheck // store errors say what failed
	}
	for _, rr := range repos {
		out.Repos = append(out.Repos, rr.Repo)
	}
	if err := b.withEnd(ctx, r, &out); err != nil {
		return api.Run{}, err
	}
	if out.Decisions, err = b.runDecisions(ctx, r.ID); err != nil {
		return api.Run{}, err
	}
	if out.TrackerWait, err = b.trackerWait(ctx, r); err != nil {
		return api.Run{}, err
	}
	return out, nil
}

func toTicket(t store.Ticket) api.Ticket {
	return api.Ticket{RunID: t.RunID, Key: t.Key, Repo: t.Repo, State: t.State, WaitReason: t.Waits, Branch: t.Branch, PR: t.PR, Attempts: t.Attempts,
		StartedAt: t.StartedAt, PROpenedAt: t.PROpenedAt, UpdatedAt: t.UpdatedAt, MovedTo: t.MovedTo}
}

func toTickets(ts []store.Ticket) []api.Ticket {
	out := make([]api.Ticket, len(ts))
	for i, t := range ts {
		out[i] = toTicket(t)
	}
	return out
}
