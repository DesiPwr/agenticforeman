package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// ErrForbidden is a machine's own check (ServerConfig.MachineAuth)
// refusing a machine it knows but may not serve; one it does not accept
// at all wraps ErrUnauthorized.
var ErrForbidden = errors.New("not allowed")

// WorkerBuildBackend is a Backend that builds tickets on worker machines.
// Every call names the machine it came from; one under a lease the machine
// does not hold wraps ErrConflict.
type WorkerBuildBackend interface {
	// WorkerWork answers a work request: a grant, or nil for none now.
	WorkerWork(ctx context.Context, name string, r *workerproto.WorkRequest) (*workerproto.WorkGrant, error)
	WorkerEvent(ctx context.Context, name string, e *workerproto.EventReport) error
	WorkerResult(ctx context.Context, name string, r *workerproto.Result) error
	// WorkerHub answers one hub call's MCP line, nil for a notification.
	WorkerHub(ctx context.Context, name string, c *workerproto.HubCall) ([]byte, error)
	// WorkerHook decides one hook of an agent on the machine: its output,
	// nil when it lets the call go ahead.
	WorkerHook(ctx context.Context, name string, c *workerproto.HookCall) ([]byte, error)
	// WorkerPush says whether the machine may push its leased branch.
	WorkerPush(ctx context.Context, name string, p *workerproto.PushRequest) error
	// WorkerLeaseEvents are the leased ticket's events after an id.
	WorkerLeaseEvents(ctx context.Context, name, lease string, after int64) ([]Event, error)
}

// maxWorkerBody bounds a worker's message; a hub call carrying a contract
// proposal is the largest.
const maxWorkerBody = 9 << 20

// The routes a machine's build sends to: its work, events and results.
const (
	workRoute    = "/workers/{name}/work"
	eventsRoute  = "/workers/{name}/events"
	resultsRoute = "/workers/{name}/results"
)

// buildHandler is a build route's handler on server s.
type buildHandler func(s *Server, w http.ResponseWriter, r *http.Request, b WorkerBuildBackend, name string)

// buildRoutes are the routes of a machine's build, by pattern: the API
// serves them to a machine with its key or the operator's token, and the
// worker link to the machine its key proved (MachineHandler).
func buildRoutes() map[string]buildHandler {
	return map[string]buildHandler{
		"POST " + workRoute:                         (*Server).workerWork,
		"POST " + eventsRoute:                       (*Server).workerEvent,
		"POST " + resultsRoute:                      (*Server).workerResult,
		"POST /workers/{name}/hub":                  (*Server).workerHub,
		"POST /workers/{name}/hook":                 (*Server).workerHook,
		"POST /workers/{name}/push":                 (*Server).workerPush,
		"GET /workers/{name}/leases/{lease}/events": (*Server).workerLeaseEvents,
	}
}

func (s *Server) workerBuildRoutes(mux *http.ServeMux) {
	for pattern, h := range buildRoutes() {
		mux.HandleFunc(pattern, s.machine(func(w http.ResponseWriter, r *http.Request, b WorkerBuildBackend, name string) {
			h(s, w, r, b, name)
		}))
	}
	s.workerCheckRoutes(mux)
}

// workerBuildRoute is whether the worker build part serves a route of
// WorkerRoutes, so it no longer answers 501.
func workerBuildRoute(r WorkerRoute) bool {
	switch r.Method + " " + r.Path {
	case "POST /workers/{name}/work", "POST /workers/{name}/events", "POST /workers/{name}/results":
		return true
	}
	return false
}

// machineHandler is a worker route's handler, given the backend.
type machineHandler func(w http.ResponseWriter, r *http.Request, b WorkerBuildBackend, name string)

// machine checks the machine first, before the body is read or any lease
// looked at, so a machine refused learns nothing of leases; then it finds
// the backend that builds on workers.
func (s *Server) machine(h machineHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if s.cfg.MachineAuth != nil {
			if err := s.cfg.MachineAuth(r, name); err != nil {
				s.answer(w, nil, err)
				return
			}
		}
		b, ok := s.b.(WorkerBuildBackend)
		if !ok {
			s.answer(w, nil, fmt.Errorf("this server builds on no worker machines: %w", ErrNotFound))
			return
		}
		h(w, r, b, name)
	}
}

// readMessage reads one message of the kind T from the body.
func readMessage[T workerproto.Message](r *http.Request) (T, error) {
	var zero T
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxWorkerBody))
	if err != nil {
		return zero, fmt.Errorf("read the message: %w", err)
	}
	m, err := workerproto.Decode(raw)
	if err != nil {
		return zero, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	v, ok := m.(T)
	if !ok {
		return zero, fmt.Errorf("%w: a %s message does not go here", ErrInvalid, m.Kind())
	}
	return v, nil
}

func (s *Server) workerWork(w http.ResponseWriter, r *http.Request, b WorkerBuildBackend, name string) {
	req, err := readMessage[*workerproto.WorkRequest](r)
	if err == nil && req.Machine != name {
		err = fmt.Errorf("%w: the request names machine %q, not %q", ErrInvalid, req.Machine, name)
	}
	var g *workerproto.WorkGrant
	if err == nil {
		g, err = b.WorkerWork(r.Context(), name, req)
	}
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	if g == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	out, err := workerproto.Encode(g)
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	writeRaw(w, out)
}

func (s *Server) workerEvent(w http.ResponseWriter, r *http.Request, b WorkerBuildBackend, name string) {
	e, err := readMessage[*workerproto.EventReport](r)
	if err == nil {
		err = b.WorkerEvent(r.Context(), name, e)
	}
	s.noContent(w, err)
}

func (s *Server) workerResult(w http.ResponseWriter, r *http.Request, b WorkerBuildBackend, name string) {
	res, err := readMessage[*workerproto.Result](r)
	if err == nil {
		err = b.WorkerResult(r.Context(), name, res)
	}
	s.noContent(w, err)
}

func (s *Server) workerPush(w http.ResponseWriter, r *http.Request, b WorkerBuildBackend, name string) {
	p, err := readMessage[*workerproto.PushRequest](r)
	if err == nil {
		err = b.WorkerPush(r.Context(), name, p)
	}
	s.noContent(w, err)
}

func (s *Server) workerHub(w http.ResponseWriter, r *http.Request, b WorkerBuildBackend, name string) {
	c, err := readMessage[*workerproto.HubCall](r)
	var out []byte
	if err == nil {
		out, err = b.WorkerHub(r.Context(), name, c)
	}
	if err != nil || out == nil {
		s.noContent(w, err)
		return
	}
	writeRaw(w, out)
}

func (s *Server) workerHook(w http.ResponseWriter, r *http.Request, b WorkerBuildBackend, name string) {
	c, err := readMessage[*workerproto.HookCall](r)
	var out []byte
	if err == nil {
		out, err = b.WorkerHook(r.Context(), name, c)
	}
	if err != nil || out == nil {
		s.noContent(w, err)
		return
	}
	writeRaw(w, out)
}

func (s *Server) workerLeaseEvents(w http.ResponseWriter, r *http.Request, b WorkerBuildBackend, name string) {
	var after int64
	if v := r.URL.Query().Get("after"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			s.answer(w, nil, fmt.Errorf("%w: after %q is not an event id", ErrInvalid, v))
			return
		}
		after = n
	}
	evs, err := b.WorkerLeaseEvents(r.Context(), name, r.PathValue("lease"), after)
	s.answer(w, orEmpty(evs), err)
}

// noContent answers 204, or err.
func (s *Server) noContent(w http.ResponseWriter, err error) {
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeRaw answers 200 with b, already JSON.
func writeRaw(w http.ResponseWriter, b []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(b, '\n')) //nolint:gosec // G705: JSON the conductor encoded, served as application/json, never HTML
}
