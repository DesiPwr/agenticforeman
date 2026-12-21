package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// InboxMachineJoin is the feed kind of a machine asking to join:
// its options approve it as recommended, approve it adjusted, or decline
// it. Its feed id is "machine_join:<name>".
const InboxMachineJoin = "machine_join"

// The feed options of a machine asking to join. Adjust takes JSON text,
// a WorkerApprove's servers, slots and repos.
const (
	OptionApprove = "approve"
	OptionAdjust  = "adjust"
	OptionDecline = "decline"
)

// The states a join link is in, as JoinLinkView gives them.
const (
	LinkNone    = "none"
	LinkOn      = "on"
	LinkOff     = "off"
	LinkUsed    = "used"
	LinkExpired = "expired"
)

// machineTokenPrefix starts a machine's bearer token, which
// names the machine and carries the key issued to it on approval, so a
// worker sends one Authorization header as the operator's commands do.
const machineTokenPrefix = "afm-machine:"

// MachineToken is the bearer token machine sends with key.
func MachineToken(machine, key string) string { return machineTokenPrefix + machine + ":" + key }

// machineToken reads a machine's name and key from an Authorization
// header, ok false when it holds no machine token.
func machineToken(auth string) (machine, key string, ok bool) {
	rest, ok := strings.CutPrefix(auth, "Bearer "+machineTokenPrefix)
	if !ok {
		return "", "", false
	}
	machine, key, _ = strings.Cut(rest, ":")
	return machine, key, true
}

// machineRoutes are the last part of the /workers/{name}/... routes a
// machine may call with its own key, from its slash: the ones it uses to
// stay connected, take work, use the hub and report. Everything else is
// the operator's. (With the slash, as the bare word push quoted here would
// read as a git push to the rule that only internal/github pushes.)
var machineRoutes = []string{"/hello", "/heartbeat", "/work", "/events", "/results", "/messages", "/figures", "/resources", "/hub", "/hook", "/push"}

// machineRoutePrefixes are the machine's routes with more below them, such
// as a lease's events.
var machineRoutePrefixes = []string{"/leases/"}

// MachineFrom is the machine a call was made by with its own key, which
// the API checked before routing it; ok false for the operator's calls.
func MachineFrom(ctx context.Context) (WorkerMachine, bool) {
	m, ok := ctx.Value(machineKey{}).(WorkerMachine)
	return m, ok
}

// JoinLinkView is the conductor's join link as Setup shows it. Link is the
// text to copy, empty unless it is on. Hours is how long a new link
// lasts (a setting).
type JoinLinkView struct {
	State       string     `json:"state"`
	Link        string     `json:"link"`
	Fingerprint string     `json:"fingerprint"`
	Addresses   []string   `json:"addresses"`
	MadeBy      string     `json:"made_by,omitempty"`
	MadeAt      *time.Time `json:"made_at,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	UsedBy      string     `json:"used_by,omitempty"`
	UsedAt      *time.Time `json:"used_at,omitempty"`
	OffBy       string     `json:"off_by,omitempty"`
	OffAt       *time.Time `json:"off_at,omitempty"`
	Hours       int        `json:"hours"`
}

// JoinLinkRequest makes a new link, or with Hours alone changes how long
// new links last.
type JoinLinkRequest struct {
	Hours int    `json:"hours,omitempty"`
	By    string `json:"by,omitempty"`
}

// WorkerMachine is a machine as the operator sees it: what it offered and
// what it is allowed, its checks, afm's recommendation, and its history.
type WorkerMachine struct {
	Name           string   `json:"name"`
	Owner          string   `json:"owner"`
	Fingerprint    string   `json:"fingerprint"`
	State          string   `json:"state"`
	Servers        []string `json:"servers"`
	ServersOffered []string `json:"servers_offered"`
	// ServerChoices are the servers it may be set to serve: those it
	// offered, or every one of the conductor's when it offered all.
	ServerChoices  []string                   `json:"server_choices"`
	SlotsOffered   int                        `json:"slots_offered"`
	SlotsAllowed   int                        `json:"slots_allowed"`
	ReposOffered   []string                   `json:"repos_offered"`
	ReposAllowed   []string                   `json:"repos_allowed"`
	HoursOffered   string                     `json:"hours_offered"`
	HoursAllowed   string                     `json:"hours_allowed"`
	AFMVersion     string                     `json:"afm_version"`
	LastSeen       *time.Time                 `json:"last_seen,omitempty"`
	CreatedAt      time.Time                  `json:"created_at"`
	Checks         []workerproto.Check        `json:"checks"`
	Facts          *workerjoin.Facts          `json:"facts,omitempty"`
	Recommendation *workerjoin.Recommendation `json:"recommendation,omitempty"`
	History        []WorkerEvent              `json:"history"`
}

// WorkerEvent is one thing done to or by a machine: who, what and when.
type WorkerEvent struct {
	By     string    `json:"by"`
	What   string    `json:"what"`
	Detail string    `json:"detail"`
	At     time.Time `json:"at"`
}

// WorkerRefusal is one join or machine call the conductor refused.
type WorkerRefusal struct {
	Who    string    `json:"who"`
	What   string    `json:"what"`
	Detail string    `json:"detail"`
	At     time.Time `json:"at"`
}

// WorkerApprove approves a machine. A part left out is approved as
// recommended; a part given may narrow what the machine offered, never
// widen it.
type WorkerApprove struct {
	Servers *[]string `json:"servers,omitempty"`
	Slots   *int      `json:"slots,omitempty"`
	Repos   *[]string `json:"repos,omitempty"`
	Hours   *string   `json:"hours,omitempty"`
	By      string    `json:"by,omitempty"`
}

// WorkerDecline declines a machine asking to join.
type WorkerDecline struct {
	Why string `json:"why,omitempty"`
	By  string `json:"by,omitempty"`
}

// WorkerChange changes an approved machine's allowances; a part left out
// stays as it is. Servers [] serves none, ["*"] every server.
type WorkerChange struct {
	Servers *[]string `json:"servers,omitempty"`
	Slots   *int      `json:"slots,omitempty"`
	Repos   *[]string `json:"repos,omitempty"`
	Hours   *string   `json:"hours,omitempty"`
	By      string    `json:"by,omitempty"`
}

// WorkerRemove removes a machine.
type WorkerRemove struct {
	Why string `json:"why,omitempty"`
	By  string `json:"by,omitempty"`
}

// ErrUnauthorized is a machine call without a key the conductor accepts:
// an unknown machine, a wrong key, or a machine not approved or removed.
var ErrUnauthorized = errors.New("not authorized")

// WorkerBackend does joining and approval. Lookup misses wrap
// ErrNotFound, a call in the wrong state ErrConflict, a bad request or a
// widening approval ErrInvalid, a refused machine ErrUnauthorized.
type WorkerBackend interface {
	JoinLink(ctx context.Context) (JoinLinkView, error)
	MakeJoinLink(ctx context.Context, by string) (JoinLinkView, error)
	TurnOffJoinLink(ctx context.Context, by string) (JoinLinkView, error)
	SetJoinLinkHours(ctx context.Context, hours int, by string) (JoinLinkView, error)
	// JoinHello, Join and JoinAnswer are a joining machine's calls, made
	// before it has a key; from is the address it called from.
	JoinHello(ctx context.Context, req workerjoin.HelloRequest, from string) (workerjoin.Hello, error)
	Join(ctx context.Context, s workerjoin.Submission, from string) (workerjoin.Asked, error)
	JoinAnswer(ctx context.Context, requestID string) (workerjoin.Answer, error)
	Workers(ctx context.Context) ([]WorkerMachine, error)
	Worker(ctx context.Context, name string) (WorkerMachine, error)
	ApproveWorker(ctx context.Context, name string, a WorkerApprove) (WorkerMachine, error)
	DeclineWorker(ctx context.Context, name string, d WorkerDecline) (WorkerMachine, error)
	ChangeWorker(ctx context.Context, name string, c WorkerChange) (WorkerMachine, error)
	RemoveWorker(ctx context.Context, name string, r WorkerRemove) (WorkerMachine, error)
	WorkerRefusals(ctx context.Context) ([]WorkerRefusal, error)
	// AuthenticateWorker checks a machine's key and that it may call this
	// server, recording a refusal; Serves says whether it serves it.
	AuthenticateWorker(ctx context.Context, name, key, what string) (WorkerMachine, bool, error)
	// RefuseWorker records a refused call by a machine whose key was
	// accepted: a route not its own, or a server it does not serve.
	RefuseWorker(ctx context.Context, name, what, why string)
	// WorkerFeed are the machines asking to join, as feed items, and
	// TakeWorkerOption takes one's option, saying what it did.
	WorkerFeed(ctx context.Context) ([]FeedItem, error)
	TakeWorkerOption(ctx context.Context, it FeedItem, option, text, by string) (string, error)
}

// builtWorkerRoutes are the worker routes this part builds, by method and
// path; the rest of WorkerRoutes still answer 501 naming their part.
// They are registered by literal HandleFunc calls, as every other route
// is, so the web's routes test reads them from this file.
func (s *Server) builtWorkerRoutes(mux handleFuncer) {
	if s.cfg.Workers == nil {
		return
	}
	mux.HandleFunc("GET /workers", s.listWorkers)
	mux.HandleFunc("GET /workers/{name}", s.showWorker)
	mux.HandleFunc("POST /workers/{name}/approve", s.approveWorker)
	mux.HandleFunc("POST /workers/{name}/decline", s.declineWorker)
	mux.HandleFunc("PUT /workers/{name}", s.changeWorker)
	mux.HandleFunc("DELETE /workers/{name}", s.removeWorker)
	mux.HandleFunc("GET /workers/me", s.workerSelf)
	mux.HandleFunc("GET /workers/link", s.joinLink)
	mux.HandleFunc("POST /workers/link", s.makeJoinLink)
	mux.HandleFunc("PUT /workers/link", s.setJoinLink)
	mux.HandleFunc("DELETE /workers/link", s.turnOffJoinLink)
	mux.HandleFunc("GET /workers/refusals", s.workerRefusals)
	mux.HandleFunc("POST /workers/join", s.notJoinHere)
}

// handleFuncer is what builtWorkerRoutes registers on: the mux, or a
// patterns set that only notes which are built.
type handleFuncer interface {
	HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request))
}

// patterns notes the patterns registered on it.
type patterns map[string]bool

func (p patterns) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	p[pattern] = true
}

// joinRoutes are a joining machine's calls, which carry no token: the
// join link's code, or the request's id, is all that lets them in.
func (s *Server) joinRoutes(mux *http.ServeMux) {
	if s.cfg.Workers == nil {
		return
	}
	mux.HandleFunc("POST "+workerjoin.PathHello, s.joinHello)
	mux.HandleFunc("POST "+workerjoin.PathJoin, s.join)
	mux.HandleFunc("GET "+workerjoin.PathAnswer+"{id}", s.joinAnswer)
}

// JoinHandler serves a joining machine's calls alone, for the port other
// machines reach: the API itself stays on loopback, and nothing that takes
// the operator's token or a machine's key is served here.
func (s *Server) JoinHandler() http.Handler {
	mux := http.NewServeMux()
	s.joinRoutes(mux)
	mux.HandleFunc("/", s.notJoinHere)
	return mux
}

// notJoinHere answers every route but joining's on the join handler. On
// the API it is never reached: the join routes are served before the token
// is checked, and it is there so the authorized routes name them too.
func (s *Server) notJoinHere(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusNotFound, errorResponse{Error: "not found"})
}

func remoteAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) joinHello(w http.ResponseWriter, r *http.Request) {
	var req workerjoin.HelloRequest
	if !decodeStrict(w, r, &req) {
		return
	}
	h, err := s.cfg.Workers.JoinHello(r.Context(), req, remoteAddr(r))
	s.answer(w, h, err)
}

func (s *Server) join(w http.ResponseWriter, r *http.Request) {
	var sub workerjoin.Submission
	if !decodeStrict(w, r, &sub) {
		return
	}
	a, err := s.cfg.Workers.Join(r.Context(), sub, remoteAddr(r))
	s.answer(w, a, err)
}

func (s *Server) joinAnswer(w http.ResponseWriter, r *http.Request) {
	a, err := s.cfg.Workers.JoinAnswer(r.Context(), r.PathValue("id"))
	s.answer(w, a, err)
}

func (s *Server) listWorkers(w http.ResponseWriter, r *http.Request) {
	ms, err := s.cfg.Workers.Workers(r.Context())
	s.answer(w, ms, err)
}

func (s *Server) showWorker(w http.ResponseWriter, r *http.Request) {
	m, err := s.cfg.Workers.Worker(r.Context(), r.PathValue("name"))
	s.answer(w, m, err)
}

func (s *Server) approveWorker(w http.ResponseWriter, r *http.Request) {
	var a WorkerApprove
	if !decodeStrict(w, r, &a) {
		return
	}
	a.By = who(r, a.By)
	m, err := s.cfg.Workers.ApproveWorker(r.Context(), r.PathValue("name"), a)
	s.answer(w, m, err)
}

func (s *Server) declineWorker(w http.ResponseWriter, r *http.Request) {
	var d WorkerDecline
	if !decodeStrict(w, r, &d) {
		return
	}
	d.By = who(r, d.By)
	m, err := s.cfg.Workers.DeclineWorker(r.Context(), r.PathValue("name"), d)
	s.answer(w, m, err)
}

func (s *Server) changeWorker(w http.ResponseWriter, r *http.Request) {
	var c WorkerChange
	if !decodeStrict(w, r, &c) {
		return
	}
	c.By = who(r, c.By)
	m, err := s.cfg.Workers.ChangeWorker(r.Context(), r.PathValue("name"), c)
	s.answer(w, m, err)
}

func (s *Server) removeWorker(w http.ResponseWriter, r *http.Request) {
	var rm WorkerRemove
	if !decodeStrict(w, r, &rm) {
		return
	}
	rm.By = who(r, rm.By)
	m, err := s.cfg.Workers.RemoveWorker(r.Context(), r.PathValue("name"), rm)
	s.answer(w, m, err)
}

func (s *Server) workerRefusals(w http.ResponseWriter, r *http.Request) {
	rs, err := s.cfg.Workers.WorkerRefusals(r.Context())
	s.answer(w, rs, err)
}

// workerSelf is what a machine reads of itself with its key. The
// operator's token reads nothing here: it is not a machine.
func (s *Server) workerSelf(w http.ResponseWriter, r *http.Request) {
	m, ok := MachineFrom(r.Context())
	if !ok {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "GET /workers/me is a machine's call, made with its key"})
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) joinLink(w http.ResponseWriter, r *http.Request) {
	l, err := s.cfg.Workers.JoinLink(r.Context())
	s.answer(w, l, err)
}

func (s *Server) makeJoinLink(w http.ResponseWriter, r *http.Request) {
	var req JoinLinkRequest
	if !decodeStrict(w, r, &req) {
		return
	}
	by := who(r, req.By)
	if req.Hours != 0 {
		if _, err := s.cfg.Workers.SetJoinLinkHours(r.Context(), req.Hours, by); err != nil {
			s.answer(w, nil, err)
			return
		}
	}
	l, err := s.cfg.Workers.MakeJoinLink(r.Context(), by)
	s.answer(w, l, err)
}

func (s *Server) setJoinLink(w http.ResponseWriter, r *http.Request) {
	var req JoinLinkRequest
	if !decodeStrict(w, r, &req) {
		return
	}
	l, err := s.cfg.Workers.SetJoinLinkHours(r.Context(), req.Hours, who(r, req.By))
	s.answer(w, l, err)
}

func (s *Server) turnOffJoinLink(w http.ResponseWriter, r *http.Request) {
	var req JoinLinkRequest
	if !decodeStrict(w, r, &req) {
		return
	}
	l, err := s.cfg.Workers.TurnOffJoinLink(r.Context(), who(r, req.By))
	s.answer(w, l, err)
}

// machineKey keys the machine a call was made by, in its context.
type machineKey struct{}

// machineCall lets a machine's call through with its own key, to its own
// routes alone, while it is approved and serves this server. Everything
// else is refused: 401 for a key the conductor does not accept, 403 for a
// route that is not the machine's.
func (s *Server) machineCall(w http.ResponseWriter, r *http.Request, next http.Handler) {
	name, key, _ := machineToken(r.Header.Get("Authorization"))
	if s.cfg.Workers == nil {
		writeJSON(w, http.StatusUnauthorized, errorResponse{Error: "a valid token is required"})
		return
	}
	what := r.Method + " " + r.URL.Path
	m, serves, err := s.cfg.Workers.AuthenticateWorker(r.Context(), name, key, what)
	if err != nil {
		code := http.StatusUnauthorized
		if !errors.Is(err, ErrUnauthorized) {
			code = http.StatusInternalServerError
			s.cfg.Log.Error("check a machine's key", "machine", name, "err", err)
		}
		writeJSON(w, code, errorResponse{Error: err.Error()})
		return
	}
	why := ""
	switch {
	case !machineMay(name, r):
		why = fmt.Sprintf("machine %s may call only its own worker routes, not %s", name, what)
	case !serves && r.URL.Path != "/workers/me":
		why = fmt.Sprintf("machine %s does not serve this server", name)
	}
	if why != "" {
		s.cfg.Workers.RefuseWorker(r.Context(), name, what, why)
		writeJSON(w, http.StatusForbidden, errorResponse{Error: why})
		return
	}
	next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), machineKey{}, m)))
}

// machineMay reports whether the machine named name may make call r.
func machineMay(name string, r *http.Request) bool {
	if r.Method == http.MethodGet && r.URL.Path == "/workers/me" {
		return true
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/workers/"+url.PathEscape(name))
	if !ok {
		return false
	}
	if slices.Contains(machineRoutes, rest) {
		return true
	}
	return slices.ContainsFunc(machineRoutePrefixes, func(p string) bool {
		below, ok := strings.CutPrefix(rest, p)
		return ok && below != ""
	})
}

// workerFeed is the backend's feed with the machines asking to join.
type workerFeed struct {
	FeedBackend
	w WorkerBackend
}

func (f workerFeed) Feed(ctx context.Context) (Feed, error) {
	out, err := f.FeedBackend.Feed(ctx)
	if err != nil {
		return Feed{}, err //nolint:wrapcheck // the backend says what it was doing
	}
	items, err := f.w.WorkerFeed(ctx)
	if err != nil {
		return Feed{}, err //nolint:wrapcheck // the workers say what they were doing
	}
	out.Items = append(out.Items, items...)
	return out, nil
}

func (f workerFeed) TakeFeedOption(ctx context.Context, it FeedItem, option, text, by string) (string, error) {
	if it.Kind == InboxMachineJoin {
		return f.w.TakeWorkerOption(ctx, it, option, text, by) //nolint:wrapcheck // the workers say what they did
	}
	return f.FeedBackend.TakeFeedOption(ctx, it, option, text, by) //nolint:wrapcheck // as the backend says
}

// JoinLink is the conductor's join link.
func (c *Client) JoinLink(ctx context.Context) (JoinLinkView, error) {
	var l JoinLinkView
	return l, c.do(ctx, http.MethodGet, "/workers/link", nil, nil, &l)
}

// MakeJoinLink makes a new join link, turning the last off; hours above
// zero first sets how long links last.
func (c *Client) MakeJoinLink(ctx context.Context, hours int, by string) (JoinLinkView, error) {
	var l JoinLinkView
	return l, c.do(ctx, http.MethodPost, "/workers/link", nil, JoinLinkRequest{Hours: hours, By: by}, &l)
}

// SetJoinLinkHours sets how long new join links last.
func (c *Client) SetJoinLinkHours(ctx context.Context, hours int, by string) (JoinLinkView, error) {
	var l JoinLinkView
	return l, c.do(ctx, http.MethodPut, "/workers/link", nil, JoinLinkRequest{Hours: hours, By: by}, &l)
}

// TurnOffJoinLink turns the join link off.
func (c *Client) TurnOffJoinLink(ctx context.Context, by string) (JoinLinkView, error) {
	var l JoinLinkView
	return l, c.do(ctx, http.MethodDelete, "/workers/link", nil, JoinLinkRequest{By: by}, &l)
}

// Workers lists the machines.
func (c *Client) Workers(ctx context.Context) ([]WorkerMachine, error) {
	var ms []WorkerMachine
	return ms, c.do(ctx, http.MethodGet, "/workers", nil, nil, &ms)
}

// Worker is one machine.
func (c *Client) Worker(ctx context.Context, name string) (WorkerMachine, error) {
	var m WorkerMachine
	return m, c.do(ctx, http.MethodGet, "/workers/"+url.PathEscape(name), nil, nil, &m)
}

// ApproveWorker approves a machine.
func (c *Client) ApproveWorker(ctx context.Context, name string, a WorkerApprove) (WorkerMachine, error) {
	var m WorkerMachine
	return m, c.do(ctx, http.MethodPost, "/workers/"+url.PathEscape(name)+"/approve", nil, a, &m)
}

// DeclineWorker declines a machine.
func (c *Client) DeclineWorker(ctx context.Context, name string, d WorkerDecline) (WorkerMachine, error) {
	var m WorkerMachine
	return m, c.do(ctx, http.MethodPost, "/workers/"+url.PathEscape(name)+"/decline", nil, d, &m)
}

// ChangeWorker changes a machine's allowances.
func (c *Client) ChangeWorker(ctx context.Context, name string, ch WorkerChange) (WorkerMachine, error) {
	var m WorkerMachine
	return m, c.do(ctx, http.MethodPut, "/workers/"+url.PathEscape(name), nil, ch, &m)
}

// RemoveWorker removes a machine.
func (c *Client) RemoveWorker(ctx context.Context, name string, rm WorkerRemove) (WorkerMachine, error) {
	var m WorkerMachine
	return m, c.do(ctx, http.MethodDelete, "/workers/"+url.PathEscape(name), nil, rm, &m)
}

// WorkerRefusals are the join and machine calls the conductor refused.
func (c *Client) WorkerRefusals(ctx context.Context) ([]WorkerRefusal, error) {
	var rs []WorkerRefusal
	return rs, c.do(ctx, http.MethodGet, "/workers/refusals", nil, nil, &rs)
}
