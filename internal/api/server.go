package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/setup"
)

// Backend does the work behind each call. The server only checks the
// token, reads the request and writes the answer.
type Backend interface {
	DraftBackend
	EpicBackend
	Plan(ctx context.Context, o PlanOptions) (PlanResult, error)
	// RunPlan is a run's plan laid out for the plan page. ApprovePlan and
	// RejectPlan decide a waiting one; a plan that waits no more is refused
	// with an error wrapping ErrConflict.
	RunPlan(ctx context.Context, run RunRef) (PlanView, error)
	ApprovePlan(ctx context.Context, run RunRef, by string) (PlanView, error)
	// ApprovePlanSplit approves a waiting plan with its proposed foundation
	// split out (SplitWith) or as planned (SplitWithout).
	ApprovePlanSplit(ctx context.Context, run RunRef, by, split string) (PlanView, error)
	// Decisions are every architect decision in a run, newest first.
	Decisions(ctx context.Context, run RunRef) ([]PlanDecision, error)
	RejectPlan(ctx context.Context, run RunRef, by, reason string) (PlanView, error)
	// DismissPlan marks a waiting plan superseded, kept with who dismissed
	// it and why, so it waits on nobody; a plan that waits no more is
	// refused with an error wrapping ErrConflict.
	DismissPlan(ctx context.Context, run RunRef, by, reason string) (PlanView, error)
	// MovePlanTicket builds a ticket of a waiting plan in another of the
	// run's repos, as by set it: its surfaces are classified again there.
	// A repo the run lacks is refused with ErrInvalid.
	MovePlanTicket(ctx context.Context, run RunRef, ticket, repo, by string) (PlanView, error)
	StartRun(ctx context.Context, o RunOptions) (Run, error)
	// Runs lists every run, newest first.
	Runs(ctx context.Context) ([]RunSummary, error)
	RunStatus(ctx context.Context, run RunRef) (Status, error)
	StopRun(ctx context.Context, run RunRef) (Run, error)
	Tickets(ctx context.Context, run RunRef) ([]Ticket, error)
	Ticket(ctx context.Context, run RunRef, key string) (Ticket, error)
	// TicketTimeline is a ticket's steps from planning to merge, oldest
	// first, built from the run's events about it.
	TicketTimeline(ctx context.Context, run RunRef, key string) ([]TimelineStep, error)
	Questions(ctx context.Context, run RunRef) ([]Question, error)
	// OpenDecisions are every run's decisions waiting for a person, oldest
	// first. AnswerDecision records one person's answer; one already
	// answered is refused with an error wrapping ErrConflict, and an option
	// that is not one of its own with one wrapping ErrInvalid.
	OpenDecisions(ctx context.Context) ([]PersonDecision, error)
	AnswerDecision(ctx context.Context, id int64, o AnswerOptions) (PersonDecision, error)
	// AskDecision files an open decision as a question ticket in the
	// pack's tracker and links it; one already linked is named, not filed
	// again. An answered one wraps ErrConflict, and a tracker that cannot
	// file questions ErrInvalid, as does a decision with no one-line
	// question when o gives none.
	AskDecision(ctx context.Context, id int64, o AskOptions) (PersonDecision, error)
	// MarkDecisionApplied records that a person already carried out an
	// answered decision's answer, so afm never applies it. One open, or
	// applied already, wraps ErrConflict; an unknown one ErrNotFound.
	MarkDecisionApplied(ctx context.Context, id int64, o AppliedOptions) (PersonDecision, error)
	// Decision is one decision, open or answered, with what afm did with
	// its answer so far; an unknown one wraps ErrNotFound. TicketDecisions
	// are every run's decisions that affect a ticket, newest first.
	Decision(ctx context.Context, id int64) (PersonDecision, error)
	TicketDecisions(ctx context.Context, key string) ([]PersonDecision, error)
	Inbox(ctx context.Context, run RunRef) ([]InboxItem, error)
	RequestApproval(ctx context.Context, run RunRef, key, reviewer string) error
	// Merge merges through the same re-checks as afm merge always has:
	// approval, checks and merge order.
	Merge(ctx context.Context, run RunRef, key string, o MergeOptions) (MergeResult, error)
	// Resume puts a held or stalled ticket back in the tracker's ready
	// status with a note for its builder. A ticket in any other state, or
	// one that still waits without o.Confirm, is refused with an error
	// wrapping ErrConflict.
	Resume(ctx context.Context, run RunRef, key string, o ResumeOptions) (ResumeResult, error)
	Say(ctx context.Context, run RunRef, agent string, o SayOptions) (Message, error)
	// Reply sends o's text to the agent who wrote message id to the
	// operator in run, as Say does, and answers that message, so it leaves
	// the inbox. A message not to the operator wraps ErrNotFound.
	Reply(ctx context.Context, run RunRef, id int64, o SayOptions) (Message, error)
	Events(ctx context.Context, run RunRef, after int64) ([]Event, error)
	// ResolveRun returns the ID of the run ref names, so a stream opened
	// on the latest run can stay on it.
	ResolveRun(ctx context.Context, run RunRef) (RunRef, error)
	Report(ctx context.Context, run RunRef) (Report, error)
	// WeekReport sums up every run that ended in the last seven days.
	WeekReport(ctx context.Context) (WeekReport, error)
	// EpicPerformance is the performance of every run of an epic; an
	// epic with no runs wraps ErrNotFound.
	EpicPerformance(ctx context.Context, epic string) (EpicPerformance, error)
	GC(ctx context.Context, o GCOptions) (GCResult, error)
	// Resources is a run's latest resource sample; RunResources is each
	// ticket's peaks and averages over all of them.
	Resources(ctx context.Context, run RunRef) (Sample, error)
	RunResources(ctx context.Context, run RunRef) (RunResources, error)
	// Projects are kept by name; the server checks a new one first.
	Projects(ctx context.Context) ([]Project, error)
	CreateProject(ctx context.Context, p Project) (Project, error)
	Project(ctx context.Context, name string) (Project, error)
	// UpdateProject keeps a project's new repo, GitHub repo, pack, base
	// branch and checks, recorded in its history as a settings change is,
	// and refuses a stale version as SetProjectSettings does.
	UpdateProject(ctx context.Context, name string, p Project, by string, version int64) (Project, error)
	// DeleteProject removes a kept project and its history, as by; one not
	// kept wraps ErrNotFound.
	DeleteProject(ctx context.Context, name, by string) error
	// SetProjectSettings keeps checked settings, records who changed what,
	// and has the project's runs take them from their next scaler tick.
	// version is the project's Version s was worked out from; a project
	// changed since is refused with an error wrapping ErrConflict.
	SetProjectSettings(ctx context.Context, name string, s Settings, by string, version int64) (Settings, error)
	// ProjectHistory lists a project's kept settings changes, oldest first.
	ProjectHistory(ctx context.Context, name string) ([]ProjectChange, error)
	// TicketAgents are a ticket's agent sessions in a run; AgentOutput what
	// one session wrote and called; RunLog the server's log lines of a run
	// that pass a filter.
	TicketAgents(ctx context.Context, run RunRef, key string) ([]AgentSession, error)
	// TicketTracker is a run's ticket as its tracker has it now. A tracker
	// that cannot be read is a Reason in the answer, not an error.
	TicketTracker(ctx context.Context, run RunRef, key string) (TrackerTicket, error)
	AgentOutput(ctx context.Context, session string, p Page) (OutputPage, error)
	RunLog(ctx context.Context, run RunRef, p Page, f LogFilter) (LogPage, error)
	// TryStack brings up a repo's ticket stack on a throwaway worktree,
	// runs its setup and checks, and tears it down, even when ctx ends,
	// telling step about each step. It pushes nothing and never touches the
	// tracker. A try that cannot start returns an error before any step.
	TryStack(ctx context.Context, o TryOptions, step func(TryStep)) (TryResult, error)
	// Intake splits a requirements document into clauses and keeps them. A
	// name and version already kept is refused with an error wrapping
	// ErrConflict; a format with no reader, or a missing or disagreeing
	// version, with one wrapping ErrInvalid. IntakeDocs lists every document
	// kept, newest first; IntakeClauses one's clauses in document order, an
	// unknown one wrapping ErrNotFound. A request with DeltaFrom compares
	// the document with that kept version, which must be the latest, else
	// it wraps ErrConflict; an unknown one wraps ErrNotFound.
	Intake(ctx context.Context, r IntakeRequest) (IntakeDoc, error)
	IntakeDocs(ctx context.Context) ([]IntakeDoc, error)
	IntakeClauses(ctx context.Context, id int64) ([]Clause, error)
	// IntakeDraft starts reviewing a kept document and drafting its tickets
	// and ledger, on the built-in prompts or the pack's skills, and returns
	// once the work has started, naming the stage in Started. A reviewed
	// document with questions open starts nothing and says Waiting. One
	// already at work wraps ErrConflict; an unknown document ErrNotFound.
	IntakeDraft(ctx context.Context, id int64, r IntakeDraftRequest) (IntakeDraft, error)
	// IntakeStatus says where an intake stands, at work included, and lists
	// review's questions with their owners; an unknown intake wraps
	// ErrNotFound. IntakeEvents lists an intake's own events after an ID.
	IntakeStatus(ctx context.Context, id int64) (IntakeStatus, error)
	IntakeEvents(ctx context.Context, id, after int64) ([]Event, error)
	// IntakeDrafts lists an intake's drafts in the order drafted, none
	// before drafting; IntakeLedger every clause with what carries it and
	// the clauses still uncarried. An unknown intake wraps ErrNotFound.
	IntakeDrafts(ctx context.Context, id int64) ([]Draft, error)
	IntakeLedger(ctx context.Context, id int64) (IntakeLedger, error)
	// SetLedger records what carries a clause: an unknown clause wraps
	// ErrNotFound, an entry whose ticket does not fit its state ErrInvalid.
	// IntakeProposals lists a delta's proposals in the order drafted.
	// IntakeDelta is what the delta that kept an intake found, its sent
	// back tickets left out; one taken in whole, or unknown, wraps
	// ErrNotFound. ApproveProposal applies one to the ledger: an unknown one wraps
	// ErrNotFound, one decided already ErrConflict, a new ticket with none
	// named ErrInvalid.
	SetLedger(ctx context.Context, e LedgerEntry) error
	IntakeProposals(ctx context.Context, id int64) ([]Proposal, error)
	IntakeDelta(ctx context.Context, id int64) (IntakeDelta, error)
	ApproveProposal(ctx context.Context, id int64, r ApproveRequest) (Proposal, error)
	// Follow starts following a document in a git repository and reads it
	// once: a path not in a working copy with an upstream, or a format with
	// no reader, wraps ErrInvalid; a document of that name followed already
	// ErrConflict. Following lists them, first followed first.
	Follow(ctx context.Context, r FollowRequest) (Followed, error)
	Following(ctx context.Context) ([]Followed, error)
}

// ServerConfig holds the token every call must carry, how often the event
// stream looks for new events, and where failures are logged. UI is the
// built web app, index.html at its root; nil serves the API alone. Name
// and Version are what GET /server says the server is; Now is the clock
// for sign-in links and sessions, nil meaning time.Now.
type ServerConfig struct {
	Token     string
	Poll      time.Duration // default one second
	KeepAlive time.Duration // default 15 seconds
	Log       *slog.Logger
	UI        fs.FS
	Name      string
	Version   string
	Now       func() time.Time
	// Server is the name this server has in the operator's servers.toml,
	// empty for one started without --server. Servers lists the other
	// named servers that are up, for the UI's header; nil lists none.
	Server  string
	Servers func(ctx context.Context) []ServerLink
	// Setup checks this server's setup, changing nothing, for the UI's
	// Setup page; nil has none to show. progress, when not nil, is given
	// the report each time a row's check ends.
	Setup func(ctx context.Context, progress func(setup.Report)) (setup.Report, error)
	// Release reads how this server's release has done since it took it;
	// nil, or a nil trial, leaves it out of GET /server.
	Release func(ctx context.Context) (*ReleaseTrial, error)
	// Peers are the other named servers whose items the operator feed
	// joins to this one's; nil has none. UndoWindow is how long an
	// undoable feed action waits to be taken, zero meaning ten seconds.
	Peers      func(ctx context.Context) []FeedPeer
	UndoWindow time.Duration
	// MachineAuth checks the machine a worker route names, first, before
	// its body or any lease is read: an error wrapping
	// ErrUnauthorized answers 401, ErrForbidden 403, ErrNotFound 404.
	// nil lets every caller with the API token through.
	MachineAuth func(r *http.Request, machine string) error
	// Workers does joining and approval of worker machines;
	// nil leaves its routes answering that they are not built.
	Workers WorkerBackend
	// WorkerLinks are the links to worker machines; nil leaves
	// GET /workers/{name}/link not built and lists no links.
	WorkerLinks WorkerLinks
	// Presence is the watch over worker machines; nil leaves
	// their check-ins, going away and self-tests not built.
	Presence WorkerPresence
	// WorkerFleet is Setup's remote resources screens' side of worker
	// machines: rows, panels, pause, drain, resume, what removing
	// one affects, and step timings; nil leaves those routes unserved and
	// GET /workers/{name}/timings answering that it is not built.
	WorkerFleet WorkerFleet
}

// Server is the HTTP API over a Backend.
type Server struct {
	b       Backend
	cfg     ServerConfig
	browser *browserAuth
	actions feedActions // the operator feed's actions, pending and taken
	setupW  setupWatch  // the setup report the feed raises failing checks from
	conns   connWatch   // the last connection check, which the feed raises down connections from
}

// NewServer checks cfg and returns a server for b.
func NewServer(b Backend, cfg ServerConfig) (*Server, error) {
	if b == nil {
		return nil, errors.New("api: a backend is required")
	}
	if strings.TrimSpace(cfg.Token) == "" {
		return nil, errors.New("api: a token is required")
	}
	if cfg.Poll <= 0 {
		cfg.Poll = time.Second
	}
	if cfg.KeepAlive <= 0 {
		cfg.KeepAlive = 15 * time.Second
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Server{b: b, cfg: cfg, browser: newBrowserAuth(cfg.Token, cfg.Now)}, nil
}

// Handler routes every call, refusing any without the token or a signed-in
// browser's cookie before routing, so an unknown path tells a caller
// without them nothing. Only the page, its files and sign-in come first.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /plans", s.plan)
	s.draftRoutes(mux)
	s.epicRoutes(mux)
	s.mergeRoutes(mux)
	s.homeRoutes(mux)
	s.feedRoutes(mux)
	s.setupRoutes(mux)
	s.startRoutes(mux)
	s.workRoutes(mux)
	s.workerRoutes(mux)
	s.workerBuildRoutes(mux)
	s.workerResourceRoutes(mux)
	mux.HandleFunc("POST /runs", s.startRun)
	mux.HandleFunc("GET /runs", s.runs)
	mux.HandleFunc("GET /runs/{run}", s.runStatus)
	mux.HandleFunc("POST /runs/{run}/stop", s.stopRun)
	mux.HandleFunc("POST /runs/{run}/continue", s.continueRun)
	mux.HandleFunc("POST /runs/{run}/tickets", s.addRunTickets)
	mux.HandleFunc("POST /runs/{run}/first", s.markFirst)
	mux.HandleFunc("GET /runs/{run}/plan", s.runPlan)
	mux.HandleFunc("POST /runs/{run}/plan/approve", s.approvePlan)
	mux.HandleFunc("POST /runs/{run}/plan/reject", s.rejectPlan)
	mux.HandleFunc("POST /runs/{run}/plan/dismiss", s.dismissPlan)
	mux.HandleFunc("POST /runs/{run}/plan/overlap", s.classOverlap)
	mux.HandleFunc("POST /runs/{run}/plan/contract-wait", s.releaseContractWait)
	mux.HandleFunc("POST /runs/{run}/plan/tickets/{ticket}/repo", s.movePlanTicket)
	mux.HandleFunc("GET /runs/{run}/decisions", s.decisions)
	mux.HandleFunc("GET /runs/{run}/report", s.report)
	mux.HandleFunc("GET /reports/week", s.weekReport)
	mux.HandleFunc("GET /reports/epic/{epic}", s.epicPerformance)
	mux.HandleFunc("GET /repos/{owner}/{name}/surface-accuracy", s.surfaceAccuracy)
	mux.HandleFunc("GET /tickets", s.tickets)
	mux.HandleFunc("GET /tickets/{key}", s.ticket)
	mux.HandleFunc("GET /tickets/{key}/timeline", s.ticketTimeline)
	mux.HandleFunc("POST /tickets/{key}/approval-request", s.approvalRequest)
	mux.HandleFunc("POST /tickets/{key}/merge", s.merge)
	mux.HandleFunc("POST /tickets/{key}/resume", s.resume)
	mux.HandleFunc("POST /tickets/{key}/setup-fixed", s.setupFixed)
	mux.HandleFunc("POST /tickets/{key}/hold", s.holdTicket)
	mux.HandleFunc("POST /tickets/{key}/drop", s.dropTicket)
	mux.HandleFunc("POST /tickets/{key}/rework", s.rework)
	mux.HandleFunc("POST /repairs/release", s.releaseRepair)
	mux.HandleFunc("GET /questions", s.questions)
	mux.HandleFunc("GET /inbox", s.inbox)
	mux.HandleFunc("POST /inbox/{id}/dismiss", s.dismissInbox)
	mux.HandleFunc("POST /criteria-edits/{id}/made", s.criteriaEditMade)
	mux.HandleFunc("POST /criteria-edits/{id}/retry", s.criteriaEditRetry)
	mux.HandleFunc("GET /decisions/open", s.openDecisions)
	mux.HandleFunc("GET /decisions/{id}", s.decision)
	mux.HandleFunc("POST /decisions/{id}/answer", s.answerDecision)
	mux.HandleFunc("POST /decisions/{id}/ask", s.askDecision)
	mux.HandleFunc("POST /decisions/{id}/applied", s.markDecisionApplied)
	mux.HandleFunc("GET /tickets/{key}/decisions", s.ticketDecisions)
	mux.HandleFunc("POST /agents/{name}/messages", s.say)
	mux.HandleFunc("POST /messages/{id}/reply", s.reply)
	mux.HandleFunc("GET /events", s.events)
	mux.HandleFunc("POST /gc", s.gc)
	mux.HandleFunc("GET /resources", s.resources)
	mux.HandleFunc("GET /runs/{run}/resources", s.runResources)
	mux.HandleFunc("GET /projects", s.projects)
	mux.HandleFunc("POST /projects", s.createProject)
	mux.HandleFunc("GET /projects/{name}", s.project)
	mux.HandleFunc("PUT /projects/{name}", s.updateProject)
	mux.HandleFunc("DELETE /projects/{name}", s.deleteProject)
	mux.HandleFunc("GET /projects/{name}/settings", s.settings)
	mux.HandleFunc("PUT /projects/{name}/settings", s.setSettings)
	mux.HandleFunc("GET /projects/{name}/history", s.projectHistory)
	mux.HandleFunc("GET /projects/{name}/ready", s.readyTickets)
	mux.HandleFunc("GET /tickets/{key}/agents", s.ticketAgents)
	mux.HandleFunc("GET /tickets/{key}/tracker", s.ticketTracker)
	mux.HandleFunc("GET /agents/{session}/output", s.agentOutput)
	mux.HandleFunc("GET /runs/{run}/log", s.runLog)
	mux.HandleFunc("POST /stacks/try", s.tryStack)
	mux.HandleFunc("POST /intake", s.takeIn)
	mux.HandleFunc("GET /intake", s.intakeDocs)
	mux.HandleFunc("GET /intake/{id}/clauses", s.intakeClauses)
	mux.HandleFunc("POST /intake/{id}/draft", s.intakeDraft)
	mux.HandleFunc("GET /intake/{id}/status", s.intakeStatus)
	mux.HandleFunc("GET /intake/{id}/events", s.intakeEvents)
	mux.HandleFunc("GET /intake/{id}/drafts", s.intakeDrafts)
	mux.HandleFunc("GET /intake/{id}/ledger", s.intakeLedger)
	mux.HandleFunc("POST /intake/ledger", s.setLedger)
	mux.HandleFunc("GET /intake/{id}/proposals", s.intakeProposals)
	mux.HandleFunc("GET /intake/{id}/delta", s.intakeDelta)
	mux.HandleFunc("POST /intake/proposals/{id}/approve", s.approveProposal)
	mux.HandleFunc("POST /intake/follow", s.followDoc)
	mux.HandleFunc("GET /intake/following", s.following)
	mux.HandleFunc("GET /server", s.serverInfo)
	s.usageLimitRoutes(mux)
	mux.HandleFunc("GET /setup", s.setup)
	mux.HandleFunc("GET /setup/stream", s.setupStream)
	return s.routes(mux)
}

func (s *Server) plan(w http.ResponseWriter, r *http.Request) {
	var o PlanOptions
	if !decode(w, r, &o) {
		return
	}
	o.By = who(r, o.By)
	if o.ProjectName != "" {
		p, err := s.b.Project(r.Context(), o.ProjectName)
		if err != nil {
			s.answer(w, nil, err)
			return
		}
		o = o.WithProject(p)
	}
	o = o.WithDefaults()
	if err := CheckBuilderAllow(o.BuilderAllow); err != nil {
		s.answer(w, nil, fmt.Errorf("plan option --builder-allow %w: %w", err, ErrInvalid))
		return
	}
	var err error
	if o.Tickets, err = CleanTickets(o.Tickets); err != nil {
		s.answer(w, nil, fmt.Errorf("plan option %w", err))
		return
	}
	p, err := s.b.Plan(r.Context(), o)
	s.answer(w, p, err)
}

// recipeFiller is a Backend whose packs hold stack recipes. It fills the
// stack options a run left out from its repo's recipe, so the options are
// checked as the run will use them.
type recipeFiller interface {
	WithRecipe(ctx context.Context, o RunOptions) (RunOptions, error)
}

func (s *Server) startRun(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.answer(w, nil, fmt.Errorf("read request: %w: %w", err, ErrInvalid))
		return
	}
	var o RunOptions
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &o); err != nil {
			writeJSON(w, http.StatusBadRequest, errorResponse{Error: fmt.Sprintf("read request: %v", err)})
			return
		}
	}
	if o.Tickets, err = CleanTickets(o.Tickets); err != nil {
		s.answer(w, nil, fmt.Errorf("run option %w", err))
		return
	}
	// A project's options are checked as if they had been sent.
	if o.ProjectName != "" {
		p, err := s.b.Project(r.Context(), o.ProjectName)
		if err != nil {
			s.answer(w, nil, err)
			return
		}
		given, err := givenFields(o, body)
		if err != nil {
			s.answer(w, nil, err)
			return
		}
		o = o.WithProject(p, given)
	}
	if rb, ok := s.b.(recipeFiller); ok {
		if o, err = rb.WithRecipe(r.Context(), o); err != nil {
			s.answer(w, nil, err)
			return
		}
	}
	o = o.WithDefaults()
	if err := o.Validate(); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: err.Error()})
		return
	}
	run, err := s.b.StartRun(r.Context(), o)
	s.answer(w, run, err)
}

func (s *Server) runs(w http.ResponseWriter, r *http.Request) {
	runs, err := s.b.Runs(r.Context())
	s.answer(w, runs, err)
}

func (s *Server) runStatus(w http.ResponseWriter, r *http.Request) {
	withRun(w, r.PathValue("run"), func(run RunRef) {
		st, err := s.b.RunStatus(r.Context(), run)
		s.answer(w, st, err)
	})
}

func (s *Server) stopRun(w http.ResponseWriter, r *http.Request) {
	withRun(w, r.PathValue("run"), func(run RunRef) {
		got, err := s.b.StopRun(r.Context(), run)
		s.answer(w, got, err)
	})
}

func (s *Server) report(w http.ResponseWriter, r *http.Request) {
	withRun(w, r.PathValue("run"), func(run RunRef) {
		rep, err := s.b.Report(r.Context(), run)
		s.answer(w, rep, err)
	})
}

func (s *Server) weekReport(w http.ResponseWriter, r *http.Request) {
	rep, err := s.b.WeekReport(r.Context())
	s.answer(w, rep, err)
}

func (s *Server) epicPerformance(w http.ResponseWriter, r *http.Request) {
	rep, err := s.b.EpicPerformance(r.Context(), r.PathValue("epic"))
	s.answer(w, rep, err)
}

func (s *Server) tickets(w http.ResponseWriter, r *http.Request) {
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		ts, err := s.b.Tickets(r.Context(), run)
		s.answer(w, ts, err)
	})
}

func (s *Server) ticket(w http.ResponseWriter, r *http.Request) {
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		t, err := s.b.Ticket(r.Context(), run, r.PathValue("key"))
		s.answer(w, t, err)
	})
}

func (s *Server) ticketTimeline(w http.ResponseWriter, r *http.Request) {
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		steps, err := s.b.TicketTimeline(r.Context(), run, r.PathValue("key"))
		s.answer(w, steps, err)
	})
}

func (s *Server) approvalRequest(w http.ResponseWriter, r *http.Request) {
	var req approvalRequest
	if !decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Reviewer) == "" {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "a reviewer is required"})
		return
	}
	key := r.PathValue("key")
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		err := s.b.RequestApproval(r.Context(), run, key, req.Reviewer)
		s.answer(w, approvalResponse{Ticket: key, Reviewer: req.Reviewer}, err)
	})
}

func (s *Server) merge(w http.ResponseWriter, r *http.Request) {
	var o MergeOptions
	if !decode(w, r, &o) {
		return
	}
	// No method is the repo's own: a squash where it allows one.
	if o.Method != "" && o.Method != "squash" && o.Method != "merge" {
		// Rebasing rewrites the branch's commits, so afm never offers it.
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: fmt.Sprintf("merge method %q is not squash or merge", o.Method)})
		return
	}
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		res, err := s.b.Merge(r.Context(), run, r.PathValue("key"), o)
		s.answer(w, res, err)
	})
}

func (s *Server) resume(w http.ResponseWriter, r *http.Request) {
	var o ResumeOptions
	if !decode(w, r, &o) {
		return
	}
	o.By = who(r, o.By)
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		res, err := s.b.Resume(r.Context(), run, r.PathValue("key"), o)
		s.answer(w, res, err)
	})
}

func (s *Server) questions(w http.ResponseWriter, r *http.Request) {
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		qs, err := s.b.Questions(r.Context(), run)
		s.answer(w, qs, err)
	})
}

func (s *Server) inbox(w http.ResponseWriter, r *http.Request) {
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		items, err := s.b.Inbox(r.Context(), run)
		if run == Latest {
			// An item a feed action waits to take has left the feed, and
			// so the inbox, until it is undone.
			pending := s.actions.pendingItems()
			items = slices.DeleteFunc(items, func(it InboxItem) bool { return pending[FeedID(it)] })
		}
		s.answer(w, items, err)
	})
}

func (s *Server) say(w http.ResponseWriter, r *http.Request) {
	var req SayOptions
	if !decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Body) == "" {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "a message body is required"})
		return
	}
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		m, err := s.b.Say(r.Context(), run, r.PathValue("name"), req)
		s.answer(w, m, err)
	})
}

func (s *Server) gc(w http.ResponseWriter, r *http.Request) {
	var o GCOptions
	if !decode(w, r, &o) {
		return
	}
	res, err := s.b.GC(r.Context(), o)
	s.answer(w, res, err)
}

func (s *Server) resources(w http.ResponseWriter, r *http.Request) {
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		smp, err := s.b.Resources(r.Context(), run)
		s.answer(w, smp, err)
	})
}

func (s *Server) runResources(w http.ResponseWriter, r *http.Request) {
	withRun(w, r.PathValue("run"), func(run RunRef) {
		res, err := s.b.RunResources(r.Context(), run)
		s.answer(w, res, err)
	})
}

// withRun parses the run named in a request and calls fn with it, or
// answers 400.
func withRun(w http.ResponseWriter, s string, fn func(RunRef)) {
	run, err := ParseRunRef(s)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: err.Error()})
		return
	}
	fn(run)
}

// decode reads a JSON body into v, or answers 400. An empty body leaves v
// as it is.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeWith(w, json.NewDecoder(r.Body), v)
}

// decodeStrict is decode refusing a field v does not have, so a setting
// named wrong is not quietly dropped.
func decodeStrict(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	return decodeWith(w, d, v)
}

func decodeWith(w http.ResponseWriter, d *json.Decoder, v any) bool {
	err := d.Decode(v)
	if err == nil || errors.Is(err, io.EOF) {
		return true
	}
	writeJSON(w, http.StatusBadRequest, errorResponse{Error: fmt.Sprintf("read request: %v", err)})
	return false
}

// answer writes v, or the backend's error with the status it maps to.
func (s *Server) answer(w http.ResponseWriter, v any, err error) {
	if err == nil {
		writeJSON(w, http.StatusOK, v)
		return
	}
	if fe, ok := AsFieldError(err); ok {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: err.Error(), Field: fe.Field, Reason: fe.Reason})
		return
	}
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, ErrConflict):
		code = http.StatusConflict
	case errors.Is(err, ErrInvalid):
		code = http.StatusBadRequest
	case errors.Is(err, ErrUnauthorized):
		code = http.StatusUnauthorized
	case errors.Is(err, ErrForbidden):
		code = http.StatusForbidden
	default:
		s.cfg.Log.Error("api call failed", "err", err)
	}
	writeJSON(w, code, errorResponse{Error: err.Error()})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	// A nil slice encodes as null; clients read lists, so an empty one is [].
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Slice && rv.IsNil() {
		v = reflect.MakeSlice(rv.Type(), 0, 0).Interface()
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
