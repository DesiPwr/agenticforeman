package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// WorkerPresence is the conductor's watch over its worker machines: each
// machine's check-in, its word that it is going away, a paused machine's
// self-test, and every machine's presence. It is the server's
// ServerConfig.Presence. An error wrapping store.ErrNotFound is an unknown
// machine, 404; one wrapping ErrConflict a machine that may not check in,
// 409.
type WorkerPresence interface {
	CheckIn(ctx context.Context, hb workerproto.Heartbeat) (workerproto.CheckInAnswer, error)
	Away(ctx context.Context, g workerproto.GoingAway) error
	SelfTest(ctx context.Context, st workerproto.SelfTest) error
	// Publish allows a machine to push a ticket's branch or open its pull
	// request only while it holds the ticket's lease: one taken back, or
	// held by another machine, is a conflict, 409.
	Publish(ctx context.Context, p workerproto.Publish) error
	Presence(ctx context.Context) ([]MachinePresence, error)
}

// MachinePresence is one machine as GET /workers/presence shows it: its
// state, when it was last heard from, since when it is in that state and
// why, and what happened to the work it held when it went offline or was
// paused.
type MachinePresence struct {
	Machine  string      `json:"machine"`
	State    string      `json:"state"`
	LastSeen time.Time   `json:"last_seen"`
	Since    time.Time   `json:"since"`
	Why      string      `json:"why"`
	Work     []MovedWork `json:"work"`
}

// MovedWork is a ticket taken back from a machine: its run, and the
// machine it builds on now ("" while it waits to be placed again).
type MovedWork struct {
	Ticket string `json:"ticket"`
	Run    int64  `json:"run"`
	To     string `json:"to"`
}

// The inbox kinds of worker machines' notices, one item per
// kind however many machines it names, machine_offline:workers
// and machine_paused:workers in the feed: the machines offline, saying
// since when and what happened to each one's work, and those paused,
// naming the cause each one's self-test found.
const (
	InboxMachineOffline = "machine_offline"
	InboxMachinePaused  = "machine_paused"
)

// The routes of the presence watch.
const (
	heartbeatRoute = "/workers/{name}/heartbeat"
	awayRoute      = "/workers/{name}/away"
	selfTestRoute  = "/workers/{name}/selftest"
	publishRoute   = "/workers/{name}/publish"
)

// presenceRoutes registers the presence watch's own routes: a machine going away, its
// self-test and the presence list. Without a watch the first two say they
// are not built.
func (s *Server) presenceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /workers/presence", s.workerPresence)
	for _, r := range []WorkerRoute{
		{"POST", awayRoute, "workers-3", "a machine says it is going away"},
		{"POST", selfTestRoute, "workers-3", "a paused machine reports its self-test"},
		{"POST", publishRoute, "workers-3", "a machine asks before it pushes or opens a pull request"},
	} {
		if h := s.presenceRoute(r); h != nil {
			mux.HandleFunc(r.Method+" "+r.Path, h)
			continue
		}
		mux.HandleFunc(r.Method+" "+r.Path, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusNotImplemented, NotBuilt{Error: NotBuiltMessage(r.What, r.Part), Part: r.Part})
		})
	}
}

// presenceRoute is the handler of a presence route on a server with a
// watch, nil otherwise. The heartbeat route belongs to the worker
// foundation, listed in WorkerRoutes; the presence watch owns the check-in
// it carries.
func (s *Server) presenceRoute(r WorkerRoute) http.HandlerFunc {
	if s.cfg.Presence == nil || r.Method != http.MethodPost {
		return nil
	}
	switch r.Path {
	case heartbeatRoute:
		return s.heartbeat
	case awayRoute:
		return s.goingAway
	case selfTestRoute:
		return s.selfTest
	case publishRoute:
		return s.publish
	}
	return nil
}

// readWorkerMessage reads the body as one protocol message for the
// machine the path names, answering 400 when it cannot.
func readWorkerMessage[T workerproto.Message](w http.ResponseWriter, r *http.Request, machine func(T) string) (T, bool) {
	var zero T
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err == nil {
		var m workerproto.Message
		if m, err = workerproto.Decode(raw); err == nil {
			got, ok := m.(T)
			switch {
			case !ok:
				err = fmt.Errorf("a %s message here, not %s", zero.Kind(), m.Kind())
			case machine(got) != r.PathValue("name"):
				err = fmt.Errorf("the message is from %s, not %s", machine(got), r.PathValue("name"))
			default:
				return got, true
			}
		}
	}
	writeJSON(w, http.StatusBadRequest, errorResponse{Error: fmt.Sprintf("read request: %v", err)})
	return zero, false
}

// presenceError answers a watch's error with its status.
func (s *Server) presenceError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, errorResponse{Error: err.Error()})
		return
	}
	s.answer(w, nil, err)
}

func (s *Server) heartbeat(w http.ResponseWriter, r *http.Request) {
	hb, ok := readWorkerMessage(w, r, func(m *workerproto.Heartbeat) string { return m.Machine })
	if !ok {
		return
	}
	ans, err := s.cfg.Presence.CheckIn(r.Context(), *hb)
	if err != nil {
		s.presenceError(w, err)
		return
	}
	body, err := workerproto.Encode(&ans)
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	writeJSON(w, http.StatusOK, json.RawMessage(body))
}

func (s *Server) goingAway(w http.ResponseWriter, r *http.Request) {
	g, ok := readWorkerMessage(w, r, func(m *workerproto.GoingAway) string { return m.Machine })
	if !ok {
		return
	}
	if err := s.cfg.Presence.Away(r.Context(), *g); err != nil {
		s.presenceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) selfTest(w http.ResponseWriter, r *http.Request) {
	st, ok := readWorkerMessage(w, r, func(m *workerproto.SelfTest) string { return m.Machine })
	if !ok {
		return
	}
	if err := s.cfg.Presence.SelfTest(r.Context(), *st); err != nil {
		s.presenceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) publish(w http.ResponseWriter, r *http.Request) {
	p, ok := readWorkerMessage(w, r, func(m *workerproto.Publish) string { return m.Machine })
	if !ok {
		return
	}
	if err := s.cfg.Presence.Publish(r.Context(), *p); err != nil {
		s.presenceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// MachineHandler serves a worker's own presence routes (check-in, going
// away, self-test and publish) on the worker link, where the machine's key
// is its credential rather than the operator's token. proved names the
// machine the request's key proved; a request for any other machine, or
// one no key proved, is refused, 403. With builds, the backend that builds
// on worker machines, it also serves what a build sends: the machine's
// asking for work, its events and result, and its agents' hub calls,
// hooks, pushes and reads of the ticket's events, the same routes as the
// API's and answered by the same desk, so a ticket a run places on a
// worker reaches the worker that asks over the link. log is nil
// for none.
func MachineHandler(p WorkerPresence, builds WorkerBuildBackend, proved func(*http.Request) (string, bool), log *slog.Logger) http.Handler {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &Server{cfg: ServerConfig{Presence: p, Log: log}}
	mux := http.NewServeMux()
	routes := map[string]http.HandlerFunc{
		"POST " + heartbeatRoute: s.heartbeat, "POST " + awayRoute: s.goingAway, "POST " + selfTestRoute: s.selfTest,
		"POST " + publishRoute: s.publish,
	}
	if builds != nil {
		for pattern, h := range buildRoutes() {
			routes[pattern] = func(w http.ResponseWriter, r *http.Request) { h(s, w, r, builds, r.PathValue("name")) }
		}
		// A ticket's in-stack checks wait in the conductor's check queue.
		routes["POST /workers/{name}/checks/admit"] = func(w http.ResponseWriter, r *http.Request) {
			s.workerCheckAdmit(w, r, builds, r.PathValue("name"))
		}
		routes["POST /workers/{name}/checks/done"] = func(w http.ResponseWriter, r *http.Request) {
			s.workerCheckDone(w, r, builds, r.PathValue("name"))
		}
	}
	for pattern, h := range routes {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if name, ok := proved(r); !ok || name != r.PathValue("name") {
				writeJSON(w, http.StatusForbidden, errorResponse{Error: "a machine checks in for itself alone"})
				return
			}
			h(w, r)
		})
	}
	return mux
}

// workerPresence lists every machine's presence; none without a watch.
func (s *Server) workerPresence(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Presence == nil {
		writeJSON(w, http.StatusOK, []MachinePresence{})
		return
	}
	ps, err := s.cfg.Presence.Presence(r.Context())
	s.answer(w, ps, err)
}
