package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/intake"
)

// IntakeRequest is a requirements document to take in for an epic. Version
// is needed only when the document does not state its own, and must agree
// with it when it does. DeltaFrom, when given, is the kept version this one
// is compared with, which must be the latest kept. Repo, when given, is the
// folder it is to be reviewed against; a delta given none inherits its
// previous version's.
type IntakeRequest struct {
	Name      string `json:"name"`
	Epic      string `json:"epic"`
	Format    string `json:"format"`
	Text      string `json:"text"`
	Version   string `json:"version,omitempty"`
	DeltaFrom string `json:"delta_from,omitempty"`
	Repo      string `json:"repo,omitempty"`
	By        string `json:"by,omitempty"`
}

// IntakeDoc is a document taken in: one version of it, and how many
// clauses it was split into. DeltaFrom is the version a delta compared it
// with; Delta is what that found, only in the answer to the delta itself.
// Repo is the folder it is reviewed and drafted against, once known.
type IntakeDoc struct {
	ID        int64        `json:"id"`
	Name      string       `json:"name"`
	Epic      string       `json:"epic"`
	Format    string       `json:"format"`
	Version   string       `json:"version"`
	Clauses   int          `json:"clauses"`
	By        string       `json:"by"`
	Created   time.Time    `json:"created"`
	DeltaFrom string       `json:"delta_from,omitempty"`
	Repo      string       `json:"repo,omitempty"`
	Delta     *IntakeDelta `json:"delta,omitempty"`
	// Stage is set while its agents are at work (reviewing, drafting) or
	// when they failed, with when that stage began. An epic's page sets it
	// to IntakeSuperseded for a version never drafted that a newer one
	// replaced.
	Stage     string     `json:"stage,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
}

// Clause is one sentence of a numbered requirement, or one row of a table
// in it, with the id later steps trace to, and what carries it. Answers
// are people's answers to review's questions about it, which drafting reads
// with its text.
type Clause struct {
	ID          string        `json:"id"`
	Requirement string        `json:"requirement"`
	Sentence    int           `json:"sentence"`
	Label       string        `json:"label,omitempty"`
	Text        string        `json:"text"`
	Ledger      []LedgerEntry `json:"ledger,omitempty"`
	Answers     []string      `json:"answers,omitempty"`
}

// takeIn checks what the server can before the backend reads the
// document: the reading itself, its format and version, are the backend's.
func (s *Server) takeIn(w http.ResponseWriter, r *http.Request) {
	var o IntakeRequest
	if !decode(w, r, &o) {
		return
	}
	if err := checkIntake(o); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: err.Error()})
		return
	}
	o.By = who(r, o.By)
	d, err := s.b.Intake(r.Context(), o)
	s.answer(w, d, err)
}

func checkIntake(o IntakeRequest) error {
	switch {
	case strings.TrimSpace(o.Epic) == "":
		return fmt.Errorf("an intake needs an epic")
	case strings.TrimSpace(o.Text) == "":
		return fmt.Errorf("an intake needs the document's text")
	}
	return intake.CheckName(o.Name) //nolint:wrapcheck // it says what is wrong
}

func (s *Server) intakeDocs(w http.ResponseWriter, r *http.Request) {
	ds, err := s.b.IntakeDocs(r.Context())
	s.answer(w, ds, err)
}

func (s *Server) intakeClauses(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: fmt.Sprintf("intake %q is not an id", r.PathValue("id"))})
		return
	}
	cs, err := s.b.IntakeClauses(r.Context(), id)
	s.answer(w, cs, err)
}

// Intake takes a document in. A version already taken in is refused with
// an error wrapping ErrConflict.
func (c *Client) Intake(ctx context.Context, o IntakeRequest) (IntakeDoc, error) {
	var d IntakeDoc
	return d, c.do(ctx, http.MethodPost, "/intake", nil, o, &d)
}

// IntakeDocs lists every document taken in, newest first.
func (c *Client) IntakeDocs(ctx context.Context) ([]IntakeDoc, error) {
	var ds []IntakeDoc
	return ds, c.do(ctx, http.MethodGet, "/intake", nil, nil, &ds)
}

// IntakeClauses lists one document's clauses in document order.
func (c *Client) IntakeClauses(ctx context.Context, id int64) ([]Clause, error) {
	var cs []Clause
	return cs, c.do(ctx, http.MethodGet, fmt.Sprintf("/intake/%d/clauses", id), nil, nil, &cs)
}

// IntakeDraftRequest says where intake's stages run: Repo is the target
// repo they read, which replaces the one the intake recorded, or, left
// empty, is that one; Pack, when set, is the pack whose [intake] skills
// they use instead of the server's.
type IntakeDraftRequest struct {
	Repo string `json:"repo,omitempty"`
	Pack string `json:"pack,omitempty"`
}

// IntakeDraft is what review and draft wrote, checked against the output
// contract, and the intake directory they wrote it in. Decisions are
// review's questions for people as decisions, open or answered. While one
// is open Waiting is true and nothing is drafted. Uncarried lists the
// clauses the drafts and their marks leave uncarried, which hold the
// intake back until carried or marked. Started names the stage a call
// started in the background (reviewing or drafting); the rest is then
// empty, and the intake's status and events say how it goes.
type IntakeDraft struct {
	ID        int64            `json:"id"`
	Dir       string           `json:"dir"`
	Started   string           `json:"started,omitempty"`
	Questions intake.Questions `json:"questions"`
	Decisions []PersonDecision `json:"decisions"`
	Waiting   bool             `json:"waiting"`
	Drafts    intake.Drafts    `json:"drafts"`
	Ledger    intake.Ledger    `json:"ledger"`
	Uncarried []string         `json:"uncarried"`
	// Creation is what the pack's auto approval created as soon as the
	// drafts were kept; left out when a person approves them.
	Creation *CreateResult `json:"creation,omitempty"`
}

// Where an intake stands.
const (
	IntakeIndexed = "indexed" // not reviewed yet
	IntakeWaiting = "waiting" // reviewed, with questions open
	IntakeReady   = "ready"   // reviewed and every question answered: drafting may start
	// Drafted with a clause no draft or ticket carries and nobody marked:
	// intake does not move on, and Uncarried lists them.
	IntakeUncarried = "uncarried"
	IntakeDrafted   = "drafted" // drafted, every clause carried, nothing to build or deferred
	// Never drafted, and a newer version of its document was taken in:
	// it is history, and nothing drafts it.
	IntakeSuperseded = "superseded"
	// Its agents are at work, since StartedAt.
	IntakeReviewing = "reviewing"
	IntakeDrafting  = "drafting"
	// Review or drafting failed with Error; starting it again is allowed.
	IntakeFailed = "failed"
)

// EventIntakeStage is the intake event saying its agents moved to a stage:
// reviewing, drafting, or the end of their work, finished or failed. Its
// body is IntakeStageEvent as JSON.
const EventIntakeStage = "intake_stage"

// Ends of an intake's work, as EventIntakeStage names them.
const (
	IntakeFinished = "finished"
)

// IntakeStageEvent is the body of an EventIntakeStage event.
type IntakeStageEvent struct {
	Stage string `json:"stage"`
	Error string `json:"error,omitempty"`
}

// IntakeStatus is where an intake stands: its stage, and review's
// questions as decisions, open or answered, each with its owner. Open
// counts those still open; Uncarried lists the clauses that hold a
// drafted intake back. StartedAt is when the stage its agents are at, or
// failed at, began; Error why it failed. Repo is the folder it is
// reviewed and drafted against; while it has none, Repos are the repos to
// pick one from.
type IntakeStatus struct {
	ID        int64            `json:"id"`
	Name      string           `json:"name"`
	Version   string           `json:"version"`
	Epic      string           `json:"epic"`
	Stage     string           `json:"stage"`
	StartedAt *time.Time       `json:"started_at,omitempty"`
	Error     string           `json:"error,omitempty"`
	Open      int              `json:"open"`
	Questions []PersonDecision `json:"questions"`
	Uncarried []string         `json:"uncarried,omitempty"`
	Repo      string           `json:"repo,omitempty"`
	Repos     []RepoChoice     `json:"repos,omitempty"`
}

// RepoChoice is a repo the pack has a stack recipe for: the recipe's name,
// its GitHub repo, and the folder on the server's machine a kept project
// has it in, empty when no project says.
type RepoChoice struct {
	Recipe string `json:"recipe"`
	GitHub string `json:"github"`
	Dir    string `json:"dir,omitempty"`
}

func (s *Server) intakeStatus(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: fmt.Sprintf("intake %q is not an id", r.PathValue("id"))})
		return
	}
	st, err := s.b.IntakeStatus(r.Context(), id)
	st.Questions = allWithLists(st.Questions)
	s.answer(w, st, err)
}

// IntakeStatus says where an intake stands and which questions are open.
func (c *Client) IntakeStatus(ctx context.Context, id int64) (IntakeStatus, error) {
	var st IntakeStatus
	return st, c.do(ctx, http.MethodGet, fmt.Sprintf("/intake/%d/status", id), nil, nil, &st)
}

func (s *Server) intakeDraft(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: fmt.Sprintf("intake %q is not an id", r.PathValue("id"))})
		return
	}
	var o IntakeDraftRequest
	if !decode(w, r, &o) {
		return
	}
	d, err := s.b.IntakeDraft(r.Context(), id, o)
	d.Decisions = allWithLists(d.Decisions)
	s.answer(w, d, err)
}

// IntakeDraft reviews a kept document and drafts its tickets. It runs
// agents, so it takes as long as they do.
func (c *Client) IntakeDraft(ctx context.Context, id int64, o IntakeDraftRequest) (IntakeDraft, error) {
	var d IntakeDraft
	return d, c.do(ctx, http.MethodPost, fmt.Sprintf("/intake/%d/draft", id), nil, o, &d)
}
