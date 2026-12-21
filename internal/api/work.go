package api

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"
)

// What a ticket on the Work board waits on (docs/contracts/work.md).
const (
	WaitBuilder  = "builder"  // a free builder, or room on the machine
	WaitUsage    = "usage"    // plan usage under the run's limit; it goes on by itself
	WaitPlan     = "plan"     // its plan's blockers or conflict set
	WaitTicket   = "ticket"   // another ticket's lease or merge
	WaitYou      = "you"      // a person: held, stalled or a decision
	WaitCI       = "ci"       // CI, or afm's QA and review, on its pull request
	WaitApproval = "approval" // a person's approval on GitHub
	WaitMerge    = "merge"    // ready, for a person to merge
)

// StepPlan is the first step of a ticket's time on the Work board, before
// its performance steps: its run's plan, from made to approved.
const StepPlan = "plan"

// activityMax is the most activity lines one read of Work returns.
const activityMax = 200

// Work is the Work screen: every server's gauges, runs, tickets, agents,
// activity and epics (docs/contracts/work.md). Screens render it.
type Work struct {
	Servers  []WorkServer `json:"servers"`
	Runs     []WorkRun    `json:"runs"`
	Tickets  []WorkTicket `json:"tickets"`
	Agents   []WorkAgent  `json:"agents"`
	Activity []WorkEvent  `json:"activity"`
	Epics    []WorkEpic   `json:"epics"`
}

// WorkServer is one server and its gauges; Error says why it could not be
// read, when it could not.
type WorkServer struct {
	Name   string     `json:"name"`
	Error  string     `json:"error,omitempty"`
	Gauges WorkGauges `json:"gauges"`
}

// WorkGauges are a server's gauges. Building is how many tickets build at
// once and Builders the limit over its running runs. HeldApart is how many
// its plans hold apart, each in Holds with why. Usage is the plan's weekly
// usage, 0 to 1, nil when not known, and UsageMax the share at which no
// new ticket starts. Memory and disk are in bytes, zero when not read;
// BuilderMemory is what a running builder's ticket uses on average, so
// MemoryFree over it is how many more builders fit.
type WorkGauges struct {
	Building      int        `json:"building"`
	Builders      int        `json:"builders"`
	HeldApart     int        `json:"held_apart"`
	Holds         []WorkHold `json:"holds"`
	Usage         *float64   `json:"usage,omitempty"`
	UsageMax      float64    `json:"usage_max,omitempty"`
	MemoryFree    int64      `json:"memory_free_bytes"`
	MemoryTotal   int64      `json:"memory_total_bytes"`
	BuilderMemory int64      `json:"builder_memory_bytes,omitempty"`
	DiskFree      int64      `json:"disk_free_bytes"`
}

// WorkHold is a ticket a plan holds apart, and why.
type WorkHold struct {
	Run    int64  `json:"run"`
	Ticket string `json:"ticket"`
	Why    string `json:"why"`
}

// WorkRun is a run on the board, for its filter and its stop button.
type WorkRun struct {
	Server    string    `json:"server"`
	ID        int64     `json:"id"`
	Epic      string    `json:"epic"`
	State     string    `json:"state"`
	StartedAt time.Time `json:"started_at"`
	Tickets   int       `json:"tickets"`
	Merged    int       `json:"merged"`
	Building  int       `json:"building"`
}

// WorkTicket is one ticket of a run: its stage (its state), what it waits
// on (one of the Wait kinds, "" while afm works on it or it is done) and
// why, and where its time went. Total is in seconds, Steps each step's
// seconds in order, Slowest the step it spent longest in.
type WorkTicket struct {
	Server    string     `json:"server"`
	Run       int64      `json:"run"`
	Epic      string     `json:"epic"`
	Key       string     `json:"key"`
	Repo      string     `json:"repo,omitempty"`
	Stage     string     `json:"stage"`
	Waits     string     `json:"waits,omitempty"`
	Why       string     `json:"why,omitempty"`
	PR        int        `json:"pr,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	Total     int64      `json:"total_seconds"`
	Steps     []WorkStep `json:"steps"`
	Slowest   string     `json:"slowest,omitempty"`
	// Machine is where the ticket was last placed to build and PlacedWhy the
	// reason, in plain words; both empty before it was placed.
	Machine   string `json:"machine,omitempty"`
	PlacedWhy string `json:"placed_why,omitempty"`
	// First says an operator marked it first in its run.
	First bool `json:"first,omitempty"`
	// Pin is the machine a person pinned it to, which builds every turn
	// of it; empty when placement chooses.
	Pin string `json:"pin,omitempty"`
}

// WorkStep is the seconds a ticket spent in one step.
type WorkStep struct {
	Step    string `json:"step"`
	Seconds int64  `json:"seconds"`
}

// WorkAgent is an agent running now: its role, ticket and what it is doing.
type WorkAgent struct {
	Server string     `json:"server"`
	Run    int64      `json:"run"`
	Ticket string     `json:"ticket,omitempty"`
	Agent  string     `json:"agent"`
	Role   string     `json:"role"`
	Doing  string     `json:"doing"`
	Since  *time.Time `json:"since,omitempty"`
}

// WorkEvent is one line of activity.
type WorkEvent struct {
	Server string    `json:"server"`
	Run    int64     `json:"run"`
	Ticket string    `json:"ticket,omitempty"`
	Agent  string    `json:"agent"`
	Text   string    `json:"text"`
	At     time.Time `json:"at"`
}

// WorkEpic is an epic's card: its stage, how many of its tickets are done,
// and what afm does now and next.
type WorkEpic struct {
	Server string       `json:"server"`
	Epic   string       `json:"epic"`
	Name   string       `json:"name,omitempty"`
	Stage  string       `json:"stage"`
	Done   int          `json:"done"`
	Total  int          `json:"total"`
	Now    ActivityLine `json:"now"`
	Next   ActivityLine `json:"next"`
	Runs   []int64      `json:"runs"`
}

// WorkBackend is a Backend that lays out its own part of the Work screen.
type WorkBackend interface {
	Work(ctx context.Context) (Work, error)
}

// SlowestStep is the step with the most seconds, the first on a tie, and
// "" when none took any time.
func SlowestStep(steps []WorkStep) string {
	var best WorkStep
	for _, s := range steps {
		if s.Seconds > best.Seconds {
			best = s
		}
	}
	return best.Step
}

func (w Work) withLists() Work {
	w.Servers, w.Runs, w.Tickets = orEmpty(w.Servers), orEmpty(w.Runs), orEmpty(w.Tickets)
	w.Agents, w.Activity, w.Epics = orEmpty(w.Agents), orEmpty(w.Activity), orEmpty(w.Epics)
	for i := range w.Servers {
		w.Servers[i].Gauges.Holds = orEmpty(w.Servers[i].Gauges.Holds)
	}
	for i := range w.Tickets {
		w.Tickets[i].Steps = orEmpty(w.Tickets[i].Steps)
	}
	for i := range w.Epics {
		w.Epics[i].Runs = orEmpty(w.Epics[i].Runs)
	}
	return w
}

// stamped is w with every entry that names no server named server.
func (w Work) stamped(server string) Work {
	for i := range w.Servers {
		w.Servers[i].Name = cmp.Or(w.Servers[i].Name, server)
	}
	stamp(w.Runs, func(x *WorkRun) *string { return &x.Server }, server)
	stamp(w.Tickets, func(x *WorkTicket) *string { return &x.Server }, server)
	stamp(w.Agents, func(x *WorkAgent) *string { return &x.Server }, server)
	stamp(w.Activity, func(x *WorkEvent) *string { return &x.Server }, server)
	stamp(w.Epics, func(x *WorkEpic) *string { return &x.Server }, server)
	return w
}

func stamp[T any](xs []T, field func(*T) *string, server string) {
	for i := range xs {
		f := field(&xs[i])
		*f = cmp.Or(*f, server)
	}
}

func (w Work) join(o Work) Work {
	w.Servers = append(w.Servers, o.Servers...)
	w.Runs = append(w.Runs, o.Runs...)
	w.Tickets = append(w.Tickets, o.Tickets...)
	w.Agents = append(w.Agents, o.Agents...)
	w.Activity = append(w.Activity, o.Activity...)
	w.Epics = append(w.Epics, o.Epics...)
	return w
}

func (s *Server) workRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /work", s.work)
	call := func(w http.ResponseWriter, r *http.Request) { s.serverCall(mux, w, r) }
	// mux holds only the API's routes, so serverCall reads it to send a
	// call on only when the API serves it.
	mux.HandleFunc("GET /servers/{name}/{path...}", call)
	mux.HandleFunc("POST /servers/{name}/{path...}", call)
	mux.HandleFunc("PUT /servers/{name}/{path...}", call)
	mux.HandleFunc("DELETE /servers/{name}/{path...}", call)
}

func (s *Server) work(w http.ResponseWriter, r *http.Request) {
	wb, ok := s.b.(WorkBackend)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server has no Work screen: %w", ErrNotFound))
		return
	}
	out, err := wb.Work(r.Context())
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	if len(out.Servers) == 0 {
		out.Servers = []WorkServer{{}}
	}
	out = out.stamped(s.cfg.Server)
	if r.URL.Query().Get("local") != "1" {
		out = s.withPeerWork(r.Context(), out)
	}
	slices.SortStableFunc(out.Activity, func(a, b WorkEvent) int { return b.At.Compare(a.At) })
	out.Activity = out.Activity[:min(len(out.Activity), activityMax)]
	writeJSON(w, http.StatusOK, out.withLists())
}

// withPeerWork joins every peer's part to w, read in parallel; one that
// does not answer is a server with its error.
func (s *Server) withPeerWork(ctx context.Context, w Work) Work {
	if s.cfg.Peers == nil {
		return w
	}
	peers := s.cfg.Peers(ctx)
	parts := make([]Work, len(peers))
	var wg sync.WaitGroup
	for i, p := range peers {
		wg.Go(func() { parts[i] = peerWork(ctx, p) })
	}
	wg.Wait()
	for _, p := range parts {
		w = w.join(p)
	}
	return w
}

func peerWork(ctx context.Context, p FeedPeer) Work {
	err := p.Err
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, peerTimeout)
		defer cancel()
		var w Work
		if w, err = p.Client.Work(ctx, true); err == nil {
			return w.stamped(p.Name)
		}
	}
	return Work{Servers: []WorkServer{{Name: p.Name, Error: err.Error()}}}
}

// Work is the Work screen: this server's part alone when local.
func (c *Client) Work(ctx context.Context, local bool) (Work, error) {
	var q url.Values
	if local {
		q = url.Values{"local": {"1"}}
	}
	var w Work
	return w, c.do(ctx, http.MethodGet, "/work", q, nil, &w)
}
