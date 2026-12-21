package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// WorkerCheckBackend is a WorkerBuildBackend whose worker machines' in-stack
// checks wait in the conductor's check queue: a worker asks for
// room under one ID until the queue admits the check, and says when the
// check ended with what it used.
type WorkerCheckBackend interface {
	WorkerCheckAdmit(ctx context.Context, name string, a *workerproto.CheckAdmit) (*workerproto.CheckAdmitAnswer, error)
	WorkerCheckDone(ctx context.Context, name string, d *workerproto.CheckDone) error
}

func (s *Server) workerCheckRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /workers/{name}/checks/admit", s.machine(s.workerCheckAdmit))
	mux.HandleFunc("POST /workers/{name}/checks/done", s.machine(s.workerCheckDone))
}

// checks is the backend's check queue for workers, or why it has none.
func checks(b WorkerBuildBackend) (WorkerCheckBackend, error) {
	c, ok := b.(WorkerCheckBackend)
	if !ok {
		return nil, fmt.Errorf("this server keeps no check queue for worker machines: %w", ErrNotFound)
	}
	return c, nil
}

func (s *Server) workerCheckAdmit(w http.ResponseWriter, r *http.Request, b WorkerBuildBackend, name string) {
	c, err := checks(b)
	var a *workerproto.CheckAdmit
	if err == nil {
		a, err = readMessage[*workerproto.CheckAdmit](r)
	}
	if err == nil && a.Machine != name {
		err = fmt.Errorf("%w: the ask names machine %q, not %q", ErrInvalid, a.Machine, name)
	}
	var ans *workerproto.CheckAdmitAnswer
	if err == nil {
		ans, err = c.WorkerCheckAdmit(r.Context(), name, a)
	}
	var out []byte
	if err == nil {
		out, err = workerproto.Encode(ans)
	}
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	writeRaw(w, out)
}

func (s *Server) workerCheckDone(w http.ResponseWriter, r *http.Request, b WorkerBuildBackend, name string) {
	c, err := checks(b)
	var d *workerproto.CheckDone
	if err == nil {
		d, err = readMessage[*workerproto.CheckDone](r)
	}
	if err == nil && d.Machine != name {
		err = fmt.Errorf("%w: the end names machine %q, not %q", ErrInvalid, d.Machine, name)
	}
	if err == nil {
		err = c.WorkerCheckDone(r.Context(), name, d)
	}
	s.noContent(w, err)
}
