package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// WorkerHold pauses, drains or resumes a machine, saying why and who.
type WorkerHold struct {
	Why string `json:"why,omitempty"`
	By  string `json:"by,omitempty"`
}

// WorkerTicket is a ticket a machine holds now: its live lease's ticket,
// the run it builds in and since when.
type WorkerTicket struct {
	Ticket string    `json:"ticket"`
	Run    int64     `json:"run"`
	Since  time.Time `json:"since"`
}

// WorkerRow is one machine as Setup's list of remote resources shows it: the
// machine, whether it is online now (the live dot), the slots in use, the
// tickets it builds, and why it is or is not getting work, in words.
type WorkerRow struct {
	WorkerMachine
	Online    bool           `json:"online"`
	SlotsBusy int            `json:"slots_busy"`
	Building  []WorkerTicket `json:"building"`
	TakesWork bool           `json:"takes_work"`
	Work      string         `json:"work"`
}

// WorkerImpact is what removing a machine would do: the tickets that come
// back to the conductor, in words.
type WorkerImpact struct {
	Name    string         `json:"name"`
	Tickets []WorkerTicket `json:"tickets"`
	Says    string         `json:"says"`
}

// WorkerFigure is one reading of a machine's figures, for its charts.
type WorkerFigure struct {
	At           time.Time `json:"at"`
	SlotsBusy    int       `json:"slots_busy"`
	Load         float64   `json:"load"`
	MemoryFreeMB int       `json:"memory_free_mb"`
	DiskFreeMB   int       `json:"disk_free_mb"`
	Usage        float64   `json:"usage"`
	RoundTripMS  int       `json:"round_trip_ms"`
}

// StepTime is one step of a ticket's build: when it started and ended
// (none while it runs) and how long it took, in seconds.
type StepTime struct {
	Step      string     `json:"step"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
	Seconds   float64    `json:"seconds"`
	Outcome   string     `json:"outcome"`
}

// TicketTiming is a ticket's latest build, step by step, on the machine
// that built it; Done when it ended with its pull request.
type TicketTiming struct {
	Run     int64      `json:"run"`
	Ticket  string     `json:"ticket"`
	Repo    string     `json:"repo"`
	Machine string     `json:"machine"`
	Steps   []StepTime `json:"steps"`
	Seconds float64    `json:"seconds"`
	Done    bool       `json:"done"`
}

// RepoSpeed is a machine's speed on one repo against the conductor's: the
// average minutes of a finished ticket on each, and in words.
type RepoSpeed struct {
	Repo             string  `json:"repo"`
	Tickets          int     `json:"tickets"`
	Minutes          float64 `json:"minutes"`
	ConductorTickets int     `json:"conductor_tickets"`
	ConductorMinutes float64 `json:"conductor_minutes"`
	Says             string  `json:"says"`
}

// WorkerTimings are the step timings of the tickets a machine built, or
// every machine's when Machine is empty, with its speed per repo.
type WorkerTimings struct {
	Machine string         `json:"machine"`
	Tickets []TicketTiming `json:"tickets"`
	Speed   []RepoSpeed    `json:"speed"`
}

// WorkerPanel is a machine's panel: its row, its figures over the last day
// for the charts, its history, and its timings and speed.
type WorkerPanel struct {
	Row     WorkerRow      `json:"row"`
	Figures []WorkerFigure `json:"figures"`
	Timings WorkerTimings  `json:"timings"`
}

// WorkerFleet is what Setup's remote resources screens do with machines: list
// them as rows, open one's panel, pause, drain and resume it, say what
// removing it affects, and export the step timings. Lookup misses wrap
// ErrNotFound, a call in the wrong state ErrConflict.
type WorkerFleet interface {
	WorkerBoard(ctx context.Context) ([]WorkerRow, error)
	WorkerPanel(ctx context.Context, name string) (WorkerPanel, error)
	PauseWorker(ctx context.Context, name string, h WorkerHold) (WorkerRow, error)
	DrainWorker(ctx context.Context, name string, h WorkerHold) (WorkerRow, error)
	ResumeWorker(ctx context.Context, name string, h WorkerHold) (WorkerRow, error)
	RemoveImpact(ctx context.Context, name string) (WorkerImpact, error)
	// WorkerTimings are machine's, the conductor's when it is
	// scheduler.Conductor's name, or every machine's when it is "".
	WorkerTimings(ctx context.Context, machine string) (WorkerTimings, error)
}

// fleetRoutes are the remote resources screens' routes, served
// when a WorkerFleet is configured. GET /workers/{name}/timings is the
// route named for this part.
func (s *Server) fleetRoutes(mux handleFuncer) {
	if s.cfg.WorkerFleet == nil {
		return
	}
	mux.HandleFunc("GET /workers/board", s.workerBoard)
	mux.HandleFunc("GET /workers/timings", s.allTimings)
	mux.HandleFunc("GET /workers/{name}/panel", s.workerPanel)
	mux.HandleFunc("GET /workers/{name}/timings", s.workerTimings)
	mux.HandleFunc("GET /workers/{name}/impact", s.removeImpact)
	mux.HandleFunc("POST /workers/{name}/pause", s.pauseWorker)
	mux.HandleFunc("POST /workers/{name}/drain", s.drainWorker)
	mux.HandleFunc("POST /workers/{name}/resume", s.resumeWorker)
}

func (s *Server) workerBoard(w http.ResponseWriter, r *http.Request) {
	rows, err := s.cfg.WorkerFleet.WorkerBoard(r.Context())
	s.answer(w, rows, err)
}

func (s *Server) workerPanel(w http.ResponseWriter, r *http.Request) {
	p, err := s.cfg.WorkerFleet.WorkerPanel(r.Context(), r.PathValue("name"))
	s.answer(w, p, err)
}

func (s *Server) allTimings(w http.ResponseWriter, r *http.Request) {
	t, err := s.cfg.WorkerFleet.WorkerTimings(r.Context(), "")
	s.answer(w, t, err)
}

func (s *Server) workerTimings(w http.ResponseWriter, r *http.Request) {
	t, err := s.cfg.WorkerFleet.WorkerTimings(r.Context(), r.PathValue("name"))
	s.answer(w, t, err)
}

func (s *Server) removeImpact(w http.ResponseWriter, r *http.Request) {
	i, err := s.cfg.WorkerFleet.RemoveImpact(r.Context(), r.PathValue("name"))
	s.answer(w, i, err)
}

func (s *Server) pauseWorker(w http.ResponseWriter, r *http.Request) {
	s.holdWorker(w, r, s.cfg.WorkerFleet.PauseWorker)
}

func (s *Server) drainWorker(w http.ResponseWriter, r *http.Request) {
	s.holdWorker(w, r, s.cfg.WorkerFleet.DrainWorker)
}

func (s *Server) resumeWorker(w http.ResponseWriter, r *http.Request) {
	s.holdWorker(w, r, s.cfg.WorkerFleet.ResumeWorker)
}

func (s *Server) holdWorker(w http.ResponseWriter, r *http.Request, do func(context.Context, string, WorkerHold) (WorkerRow, error)) {
	var h WorkerHold
	if !decodeStrict(w, r, &h) {
		return
	}
	h.By = who(r, h.By)
	row, err := do(r.Context(), r.PathValue("name"), h)
	s.answer(w, row, err)
}

// Fleet calls, for afm worker timings and tests.

// WorkerBoard reads GET /workers/board.
func (c *Client) WorkerBoard(ctx context.Context) ([]WorkerRow, error) {
	var out []WorkerRow
	return out, c.do(ctx, http.MethodGet, "/workers/board", nil, nil, &out)
}

// WorkerTimings reads GET /workers/timings, or one machine's.
func (c *Client) WorkerTimings(ctx context.Context, machine string) (WorkerTimings, error) {
	path := "/workers/timings"
	if machine != "" {
		path = "/workers/" + url.PathEscape(machine) + "/timings"
	}
	var out WorkerTimings
	return out, c.do(ctx, http.MethodGet, path, nil, nil, &out)
}
