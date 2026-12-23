package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

// EpicBackend runs intake by epic: an epic and its requirements document
// in, drafts out, and the tickets kept in step with each new version of
// the document until the epic is built. An unknown epic wraps ErrNotFound;
// starting one already started wraps ErrConflict.
type EpicBackend interface {
	StartEpic(ctx context.Context, r EpicRequest) (Epic, error)
	Epics(ctx context.Context) ([]EpicRow, error)
	Epic(ctx context.Context, epic string) (Epic, error)
	// RefreshEpic is Epic with its tickets' statuses read from the tracker
	// now rather than taken from the last read.
	RefreshEpic(ctx context.Context, epic string) (Epic, error)
	ApproveEpic(ctx context.Context, epic, by string) (EpicApproval, error)
	ApproveEpicChange(ctx context.Context, epic string, id int64, by string) (EpicApproval, error)
	// DismissEpicChange closes one waiting change without applying it,
	// and DismissEpicChanges every one; nothing is written to the tracker.
	// A blank reason wraps ErrInvalid.
	DismissEpicChange(ctx context.Context, epic string, id int64, by, reason string) (EpicDismissal, error)
	DismissEpicChanges(ctx context.Context, epic, by, reason string) (EpicDismissal, error)
	SetEpicSettings(ctx context.Context, epic string, s EpicSettings) (Epic, error)
	RestartEpic(ctx context.Context, epic, by string) (Epic, error)
	// BuildEpic plans the epic's tickets to build (Epic.ToBuild) as one run
	// and returns the page; the plan waits for a person's approval, and
	// approving it starts the run. One that may not build now wraps
	// ErrConflict, and bad options ErrInvalid.
	BuildEpic(ctx context.Context, epic string, o EpicBuildOptions) (Epic, error)
}

// EpicRequest starts an epic: its key in the tracker and its requirements
// document, a file in a git working copy on the server's machine. afm
// reads the version from the document, names it from the path and finds
// the repos itself. Existing says the epic's tickets exist already in the
// tracker: the document is taken in as their baseline without review or
// drafting, and nothing is created.
type EpicRequest struct {
	Epic     string `json:"epic"`
	Path     string `json:"path"`
	Existing bool   `json:"existing,omitempty"`
	By       string `json:"by,omitempty"`
}

// Where an epic stands, one stage at a time.
const (
	EpicReading     = "reading"      // its document is being read, or not read yet
	EpicReviewing   = "reviewing"    // review's agent is at work
	EpicWaiting     = "waiting"      // review's questions wait for people
	EpicDrafting    = "drafting"     // drafting's agent is at work
	EpicDraftsReady = "drafts ready" // drafts or changes wait for approval
	// EpicTicketsCreated is passed on the way to ready to build; an epic
	// rests there only with no ticket created, every draft dropped.
	EpicTicketsCreated = "tickets created"
	EpicReadyToBuild   = "ready to build" // created tickets no run holds wait for Start building
	EpicPlanning       = "planning"       // the architect makes the plan of its build (BuildRun, once recorded)
	// EpicPlanWaiting is the plan of BuildRun waiting for a person, on the
	// epic's page and Home alike.
	EpicPlanWaiting = "plan waiting for approval"
	EpicPlanFailed  = "plan failed" // its build's plan failed with BuildError; it may be planned again
	EpicBuilding    = "building"    // a run of its tickets is building, or they wait to merge
	EpicBuilt       = "built"       // every ticket is done; afm stops following the document
	EpicFailed      = "failed"      // reading, review or drafting failed with Error
)

// EpicNoRun is Home's alone, where a card builds only while a run of it
// runs: no run of it is going and HomeEpic.Outcome says what its runs did.
const EpicNoRun = "no run going"

// Following the document is not a stage: the page shows it as a badge
// beside the stages, from the epic's start until it is built, out of
// Latest, ReadAt, StoppedAt and StopReason.

// EpicRow is one epic as the Intake list shows it. Intake is the latest
// version's intake, whose events carry live progress; Open counts the
// questions waiting for people; Waiting the drafts and changes waiting for
// approval; Created the tickets created and Built those done.
type EpicRow struct {
	Epic   string `json:"epic"`
	Path   string `json:"path"`
	Name   string `json:"name"`
	Latest string `json:"latest,omitempty"`
	// Prototype is the commit or ref the latest version pins its
	// prototype to, empty when it pins none.
	Prototype string     `json:"prototype,omitempty"`
	Intake    int64      `json:"intake,omitempty"`
	Stage     string     `json:"stage"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	Error     string     `json:"error,omitempty"`
	Open      int        `json:"open"`
	Waiting   int        `json:"waiting"`
	Created   int        `json:"created"`
	Built     int        `json:"built"`
	// CountsAt is when the tracker statuses Built and the changes' actions
	// rest on were read; nil while they never have been. CountsRefreshing
	// says a read is under way, and CountsError why the last one failed.
	CountsAt         *time.Time `json:"counts_at,omitempty"`
	CountsRefreshing bool       `json:"counts_refreshing,omitempty"`
	CountsError      string     `json:"counts_error,omitempty"`
}

// Epic is one epic's page: its row, the setting to apply changes without
// asking, when afm last read the document, when following stopped and why,
// where building stands, review's open questions, every draft across
// versions, the changes new versions propose, what afm applied on its own,
// the repos its drafts are for, its versions for the history view, and
// what it waits on a person for, as Home shows it. Existing says it was
// started from tickets that existed already, and Uncarried are the latest
// version's clauses no ticket carries, for a person to settle.
type Epic struct {
	EpicRow
	Existing   bool       `json:"existing,omitempty"`
	Uncarried  []string   `json:"uncarried"`
	AutoApply  bool       `json:"auto_apply"`
	ReadAt     *time.Time `json:"read_at,omitempty"` // nil before the first read
	StoppedAt  *time.Time `json:"stopped_at,omitempty"`
	StopReason string     `json:"stop_reason,omitempty"`
	EpicBuildState
	Questions []PersonDecision `json:"questions"`
	Drafts    []EpicDraft      `json:"drafts"`
	Changes   []EpicChange     `json:"changes"`
	Applied   []string         `json:"applied"`
	Repos     []string         `json:"repos"`
	Versions  []IntakeDoc      `json:"versions"`
	NeedsMe   NeedsMe          `json:"needs_me"`
	// GitHubLimit says GitHub's API allowance is low and when it resets,
	// while it is: afm polls slowly until then.
	GitHubLimit string `json:"github_limit,omitempty"`
	// Activity is what afm does on it now and what comes next, as Home
	// shows it.
	Activity Activity `json:"activity"`
}

// EpicBuildState is where building an epic stands. ToBuild are its created
// tickets not done that no run of the epic holds, which a build plans;
// CanBuild says a build may start: every draft is created, no plan is being
// made and no run of the epic is planned or building. BuildRun is the
// epic's run planned or building now, else its last, with BuildRunState;
// zero before any, and PlanState where its plan stands, as PlanView.State
// says it. Planning says its plan is being made, and BuildError
// why the last plan or start failed. BuildOptions are the project and
// options its builds use, nil until the first build keeps them.
// FreedRuns are the epic's stopped runs that cannot be continued, newest
// first: they hold none of their tickets, so those not done are in ToBuild
// again, and OfferedAgain says why; both empty when there is none.
type EpicBuildState struct {
	ToBuild       []string          `json:"to_build"`
	CanBuild      bool              `json:"can_build"`
	BuildRun      int64             `json:"build_run,omitempty"`
	BuildRunState string            `json:"build_run_state,omitempty"`
	PlanState     string            `json:"plan_state,omitempty"`
	Planning      bool              `json:"planning,omitempty"`
	BuildError    string            `json:"build_error,omitempty"`
	BuildOptions  *EpicBuildOptions `json:"build_options,omitempty"`
	FreedRuns     []int64           `json:"freed_runs,omitempty"`
	OfferedAgain  string            `json:"offered_again,omitempty"`
}

// EpicBuildOptions are what an epic's builds run with: the kept project
// whose repos and options they use, or else Repos, the kept project each
// repo takes its options from, and the builders and usage limits set over
// the projects'. Sent to start a build, they are kept the first time; once
// kept, a build uses the kept ones and those sent are not read. Zero takes
// DefaultEpicBuild's.
type EpicBuildOptions struct {
	Project   string     `json:"project"`
	Repos     []EpicRepo `json:"repos,omitempty"`
	Builders  int        `json:"builders"`
	UsageMax  float64    `json:"usage_max"`
	WeeklyCap float64    `json:"weekly_cap"`
	By        string     `json:"by,omitempty"`
}

// EpicRepo is one repo of an epic, as its drafts name it, and the kept
// project whose folder, base, checks, one-test command and builder
// patterns it takes. The first is the run's own repo.
type EpicRepo struct {
	Repo    string `json:"repo"`
	Project string `json:"project"`
}

// DefaultEpicBuild is the builders and usage limits an epic's first build
// offers.
var DefaultEpicBuild = EpicBuildOptions{Builders: 6, UsageMax: 0.93, WeeklyCap: 0.95}

// WithDefaults is o with each option left at zero given its default.
func (o EpicBuildOptions) WithDefaults() EpicBuildOptions {
	if o.Builders == 0 {
		o.Builders = DefaultEpicBuild.Builders
	}
	if o.UsageMax == 0 {
		o.UsageMax = DefaultEpicBuild.UsageMax
	}
	if o.WeeklyCap == 0 {
		o.WeeklyCap = DefaultEpicBuild.WeeklyCap
	}
	return o
}

// Check refuses options no build could run with, wrapping ErrInvalid.
func (o EpicBuildOptions) Check() error {
	for _, r := range o.Repos {
		if strings.TrimSpace(r.Project) == "" {
			return fmt.Errorf("%w: repo %s needs a kept project", ErrInvalid, r.Repo)
		}
	}
	switch {
	case strings.TrimSpace(o.Project) != "" && len(o.Repos) > 0:
		return fmt.Errorf("%w: give one project holding the epic's repos or each repo's project, not both", ErrInvalid)
	case strings.TrimSpace(o.Project) == "" && len(o.Repos) == 0:
		return fmt.Errorf("%w: the first build needs a kept project holding the epic's repos, or one for each repo", ErrInvalid)
	case o.Builders < 1:
		return fmt.Errorf("%w: builders must be at least 1, not %d", ErrInvalid, o.Builders)
	case o.UsageMax <= 0 || o.UsageMax > 1:
		return fmt.Errorf("%w: usage max must be above 0 and at most 1, not %v", ErrInvalid, o.UsageMax)
	case o.WeeklyCap <= 0 || o.WeeklyCap > 1:
		return fmt.Errorf("%w: weekly cap must be above 0 and at most 1, not %v", ErrInvalid, o.WeeklyCap)
	}
	return nil
}

// EpicDraft is a draft with the intake and version it belongs to, which
// its Edit, Drop and Approve go to.
type EpicDraft struct {
	Draft
	Intake  int64  `json:"intake"`
	Version string `json:"version"`
}

// What approving a change does to its ticket.
const (
	ChangeEdit      = "edit"       // rewrites an open ticket
	ChangeNewTicket = "new ticket" // drafts a ticket in the epic: its ticket is finished or under way out of a builder's reach, or it carries a new clause
	ChangeRemove    = "remove"     // comments a removed clause on its ticket
)

// EpicChange is a change a new version proposes, waiting for approval,
// with what approving it does.
type EpicChange struct {
	Proposal
	Version string `json:"version"`
	Action  string `json:"action"`
}

// EpicApproval is what approving every draft and change of an epic did:
// how many it approved, the tickets it created, and what did not go
// through. Skipped are the changes it closed instead of applying, each
// saying why: a new ticket for a clause a ticket already carries.
type EpicApproval struct {
	Epic     string   `json:"epic"`
	Approved int      `json:"approved"`
	Created  []string `json:"created"`
	Problems []string `json:"problems"`
	Skipped  []string `json:"skipped"`
}

// EpicDismissal is the changes a person dismissed, by id.
type EpicDismissal struct {
	Epic      string  `json:"epic"`
	Dismissed []int64 `json:"dismissed"`
}

// dismissRequest is a dismissal's body: who, and why, which is required.
type dismissRequest struct {
	By     string `json:"by,omitempty"`
	Reason string `json:"reason"`
}

// EpicSettings are an epic's settings. AutoApply applies a new version's
// edits and new tickets without asking, and lists what it did.
type EpicSettings struct {
	AutoApply bool   `json:"auto_apply"`
	By        string `json:"by,omitempty"`
}

func (s *Server) epicRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /epics", s.startEpic)
	mux.HandleFunc("GET /epics", s.epics)
	mux.HandleFunc("GET /epics/{epic}", s.epic)
	mux.HandleFunc("POST /epics/{epic}/approve", s.approveEpic)
	mux.HandleFunc("POST /epics/{epic}/changes/{id}/approve", s.approveEpicChange)
	mux.HandleFunc("POST /epics/{epic}/changes/{id}/dismiss", s.dismissEpicChange)
	mux.HandleFunc("POST /epics/{epic}/changes/dismiss", s.dismissEpicChanges)
	mux.HandleFunc("PUT /epics/{epic}/settings", s.epicSettings)
	mux.HandleFunc("POST /epics/{epic}/restart", s.restartEpic)
	mux.HandleFunc("POST /epics/{epic}/refresh", s.refreshEpic)
	mux.HandleFunc("POST /epics/{epic}/build", s.buildEpic)
}

func (s *Server) buildEpic(w http.ResponseWriter, r *http.Request) {
	var o EpicBuildOptions
	if !decode(w, r, &o) {
		return
	}
	o.By = who(r, o.By)
	e, err := s.b.BuildEpic(r.Context(), r.PathValue("epic"), o)
	s.answer(w, e.withLists(), err)
}

func (s *Server) startEpic(w http.ResponseWriter, r *http.Request) {
	var o EpicRequest
	if !decode(w, r, &o) {
		return
	}
	if err := checkEpic(o); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: err.Error()})
		return
	}
	o.By = who(r, o.By)
	e, err := s.b.StartEpic(r.Context(), o)
	s.answer(w, e.withLists(), err)
}

func checkEpic(o EpicRequest) error {
	switch {
	case strings.TrimSpace(o.Epic) == "":
		return fmt.Errorf("an epic needs its key")
	case strings.TrimSpace(o.Path) == "":
		return fmt.Errorf("an epic needs its requirements document's path")
	case !filepath.IsAbs(o.Path):
		return fmt.Errorf("the document's path %q must be absolute: the server reads it", o.Path)
	}
	return nil
}

func (s *Server) epics(w http.ResponseWriter, r *http.Request) {
	es, err := s.b.Epics(r.Context())
	if es == nil {
		es = []EpicRow{}
	}
	s.answer(w, es, err)
}

func (s *Server) epic(w http.ResponseWriter, r *http.Request) {
	e, err := s.b.Epic(r.Context(), r.PathValue("epic"))
	s.answer(w, e.withLists(), err)
}

func (s *Server) refreshEpic(w http.ResponseWriter, r *http.Request) {
	e, err := s.b.RefreshEpic(r.Context(), r.PathValue("epic"))
	s.answer(w, e.withLists(), err)
}

func (s *Server) approveEpic(w http.ResponseWriter, r *http.Request) {
	var o struct {
		By string `json:"by,omitempty"`
	}
	if !decode(w, r, &o) {
		return
	}
	a, err := s.b.ApproveEpic(r.Context(), r.PathValue("epic"), who(r, o.By))
	a.Created, a.Problems, a.Skipped = nonNil(a.Created), nonNil(a.Problems), nonNil(a.Skipped)
	s.answer(w, a, err)
}

// approveEpicChange approves one change of an epic as approve all would,
// so a change for a new clause gets a draft to carry it.
func (s *Server) approveEpicChange(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "change")
	if !ok {
		return
	}
	var o struct {
		By string `json:"by,omitempty"`
	}
	if !decode(w, r, &o) {
		return
	}
	a, err := s.b.ApproveEpicChange(r.Context(), r.PathValue("epic"), id, who(r, o.By))
	a.Created, a.Problems, a.Skipped = nonNil(a.Created), nonNil(a.Problems), nonNil(a.Skipped)
	s.answer(w, a, err)
}

// decodeDismiss reads a dismissal's body, refusing one with no reason.
func decodeDismiss(w http.ResponseWriter, r *http.Request) (dismissRequest, bool) {
	var o dismissRequest
	if !decode(w, r, &o) {
		return o, false
	}
	if strings.TrimSpace(o.Reason) == "" {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "a dismissal needs a reason"})
		return o, false
	}
	o.By = who(r, o.By)
	return o, true
}

func (s *Server) dismissEpicChange(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "change")
	if !ok {
		return
	}
	o, ok := decodeDismiss(w, r)
	if !ok {
		return
	}
	d, err := s.b.DismissEpicChange(r.Context(), r.PathValue("epic"), id, o.By, o.Reason)
	d.Dismissed = nonNil(d.Dismissed)
	s.answer(w, d, err)
}

func (s *Server) dismissEpicChanges(w http.ResponseWriter, r *http.Request) {
	o, ok := decodeDismiss(w, r)
	if !ok {
		return
	}
	d, err := s.b.DismissEpicChanges(r.Context(), r.PathValue("epic"), o.By, o.Reason)
	d.Dismissed = nonNil(d.Dismissed)
	s.answer(w, d, err)
}

func (s *Server) epicSettings(w http.ResponseWriter, r *http.Request) {
	var o EpicSettings
	if !decode(w, r, &o) {
		return
	}
	o.By = who(r, o.By)
	e, err := s.b.SetEpicSettings(r.Context(), r.PathValue("epic"), o)
	s.answer(w, e.withLists(), err)
}

func (s *Server) restartEpic(w http.ResponseWriter, r *http.Request) {
	var o struct {
		By string `json:"by,omitempty"`
	}
	if !decode(w, r, &o) {
		return
	}
	e, err := s.b.RestartEpic(r.Context(), r.PathValue("epic"), who(r, o.By))
	s.answer(w, e.withLists(), err)
}

// withLists is e with every list [] rather than nil.
func (e Epic) withLists() Epic {
	e.Questions = allWithLists(e.Questions)
	if e.Drafts == nil {
		e.Drafts = []EpicDraft{}
	}
	for i := range e.Drafts {
		e.Drafts[i].Draft = e.Drafts[i].WithLists()
	}
	if e.Changes == nil {
		e.Changes = []EpicChange{}
	}
	if e.Versions == nil {
		e.Versions = []IntakeDoc{}
	}
	e.Applied, e.Repos, e.ToBuild, e.Uncarried = nonNil(e.Applied), nonNil(e.Repos), nonNil(e.ToBuild), nonNil(e.Uncarried)
	e.NeedsMe = e.NeedsMe.withLists()
	e.Activity = e.Activity.withLists()
	return e
}

func epicPath(epic string) string { return "/epics/" + url.PathEscape(epic) }

// StartEpic starts an epic from its key and its document's path.
func (c *Client) StartEpic(ctx context.Context, o EpicRequest) (Epic, error) {
	var e Epic
	return e, c.do(ctx, http.MethodPost, "/epics", nil, o, &e)
}

// Epics lists every epic, one row each.
func (c *Client) Epics(ctx context.Context) ([]EpicRow, error) {
	var es []EpicRow
	return es, c.do(ctx, http.MethodGet, "/epics", nil, nil, &es)
}

// Epic is one epic's page.
func (c *Client) Epic(ctx context.Context, epic string) (Epic, error) {
	var e Epic
	return e, c.do(ctx, http.MethodGet, epicPath(epic), nil, nil, &e)
}

// RefreshEpic is one epic's page with its tickets' statuses read afresh.
func (c *Client) RefreshEpic(ctx context.Context, epic string) (Epic, error) {
	var e Epic
	return e, c.do(ctx, http.MethodPost, epicPath(epic)+"/refresh", nil, nil, &e)
}

// ApproveEpic approves every draft and change of an epic waiting for a
// person and creates the tickets.
func (c *Client) ApproveEpic(ctx context.Context, epic, by string) (EpicApproval, error) {
	var a EpicApproval
	return a, c.do(ctx, http.MethodPost, epicPath(epic)+"/approve", nil, map[string]string{"by": by}, &a)
}

// ApproveEpicChange approves one change a new version of an epic proposes.
func (c *Client) ApproveEpicChange(ctx context.Context, epic string, id int64, by string) (EpicApproval, error) {
	var a EpicApproval
	return a, c.do(ctx, http.MethodPost, fmt.Sprintf("%s/changes/%d/approve", epicPath(epic), id), nil, map[string]string{"by": by}, &a)
}

// DismissEpicChange dismisses one change of an epic, with a reason.
func (c *Client) DismissEpicChange(ctx context.Context, epic string, id int64, by, reason string) (EpicDismissal, error) {
	var d EpicDismissal
	return d, c.do(ctx, http.MethodPost, fmt.Sprintf("%s/changes/%d/dismiss", epicPath(epic), id), nil, dismissRequest{By: by, Reason: reason}, &d)
}

// DismissEpicChanges dismisses every waiting change of an epic, with a reason.
func (c *Client) DismissEpicChanges(ctx context.Context, epic, by, reason string) (EpicDismissal, error) {
	var d EpicDismissal
	return d, c.do(ctx, http.MethodPost, epicPath(epic)+"/changes/dismiss", nil, dismissRequest{By: by, Reason: reason}, &d)
}

// SetEpicSettings sets an epic's settings.
func (c *Client) SetEpicSettings(ctx context.Context, epic string, s EpicSettings) (Epic, error) {
	var e Epic
	return e, c.do(ctx, http.MethodPut, epicPath(epic)+"/settings", nil, s, &e)
}

// BuildEpic plans an epic's tickets to build as one run, for a person to
// approve.
func (c *Client) BuildEpic(ctx context.Context, epic string, o EpicBuildOptions) (Epic, error) {
	var e Epic
	return e, c.do(ctx, http.MethodPost, epicPath(epic)+"/build", nil, o, &e)
}

// RestartEpic follows a stopped epic's document again.
func (c *Client) RestartEpic(ctx context.Context, epic, by string) (Epic, error) {
	var e Epic
	return e, c.do(ctx, http.MethodPost, epicPath(epic)+"/restart", nil, map[string]string{"by": by}, &e)
}
