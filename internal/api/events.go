package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// events streams a run's events as server-sent events until the caller
// hangs up. The store is shared with runs in other processes, so new events
// are found by looking again every Poll rather than by being told. A caller
// resumes with ?after=<id> or the Last-Event-ID header its reconnect sends.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	after, err := lastSeen(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: err.Error()})
		return
	}
	run, err := ParseRunRef(r.URL.Query().Get("run"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: err.Error()})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "streaming is not supported"})
		return
	}
	// The run is resolved once: a stream opened on the latest run stays on
	// it when a newer run starts. A run that does not exist is a 404, not an
	// empty stream, except the latest on a server with no runs yet: that
	// stream waits for the first run, as every screen follows it.
	s.follow(w, r, flusher, after, s.runEvents(run))
}

// runEvents lists run's events, resolving run on the first look that finds
// it. Until the latest run exists it lists nothing.
func (s *Server) runEvents(run RunRef) func(ctx context.Context, after int64) ([]Event, error) {
	resolved := false
	return func(ctx context.Context, after int64) ([]Event, error) {
		if !resolved {
			id, err := s.b.ResolveRun(ctx, run)
			if run == Latest && errors.Is(err, ErrNotFound) {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			run, resolved = id, true
		}
		return s.b.Events(ctx, run, after)
	}
}

// intakeEvents streams an intake's own events, its stages and its agents'
// progress, as events does a run's.
func (s *Server) intakeEvents(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: fmt.Sprintf("intake %q is not an id", r.PathValue("id"))})
		return
	}
	after, err := lastSeen(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: err.Error()})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "streaming is not supported"})
		return
	}
	s.follow(w, r, flusher, after, func(ctx context.Context, after int64) ([]Event, error) { return s.b.IntakeEvents(ctx, id, after) })
}

// follow sends what list finds after the last event sent, looking again
// every Poll, until the caller hangs up. A first look that fails is
// answered as an error, so an unknown run or intake is a 404.
func (s *Server) follow(w http.ResponseWriter, r *http.Request, flusher http.Flusher, after int64,
	list func(ctx context.Context, after int64) ([]Event, error)) {
	ctx := r.Context()
	evs, err := list(ctx, after)
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	st := stream{w: w, flusher: flusher, keepAlive: s.cfg.KeepAlive, quiet: time.Now(), after: after}
	poll := time.NewTicker(s.cfg.Poll)
	defer poll.Stop()
	for {
		if err := st.send(evs); err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
		}
		if evs, err = list(ctx, st.after); err != nil {
			s.cfg.Log.Error("event stream ended", "err", err)
			return
		}
	}
}

// stream is one open event stream: where it has got to, and when it last
// sent anything.
type stream struct {
	w         http.ResponseWriter
	flusher   http.Flusher
	keepAlive time.Duration
	quiet     time.Time
	after     int64
}

// send writes evs, or a keep-alive if the stream has been quiet too long,
// and flushes them to the caller.
func (st *stream) send(evs []Event) error {
	for _, e := range evs {
		if err := writeEvent(st.w, e); err != nil {
			return err
		}
		st.after, st.quiet = e.ID, time.Now()
	}
	if time.Since(st.quiet) >= st.keepAlive {
		// A comment line keeps proxies and idle timeouts from closing a
		// quiet stream.
		if _, err := fmt.Fprint(st.w, ": keep-alive\n\n"); err != nil {
			return fmt.Errorf("write keep-alive: %w", err)
		}
		st.quiet = time.Now()
	}
	st.flusher.Flush()
	return nil
}

func lastSeen(r *http.Request) (int64, error) {
	v := r.URL.Query().Get("after")
	if v == "" {
		v = r.Header.Get("Last-Event-ID")
	}
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("after %q is not an event ID", v)
	}
	return n, nil
}

func writeEvent(w http.ResponseWriter, e Event) error {
	b, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("encode event %d: %w", e.ID, err)
	}
	if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", e.ID, e.Kind, b); err != nil {
		return fmt.Errorf("write event %d: %w", e.ID, err)
	}
	return nil
}
