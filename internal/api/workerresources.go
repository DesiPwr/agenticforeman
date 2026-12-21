package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// The inbox kinds of worker resources: a worker's figure under its limit, and a
// suggestion to change a worker's approved slots.
const (
	InboxMachineAlert = "machine_alert"
	InboxMachineSlots = "machine_slots"
)

// DefaultHistoryHours is how far back a machine's panel reads by default.
const DefaultHistoryHours = 24

// WorkerResources is a worker machine's row: its state and
// servers, the slots the operator approved, what it can afford now, the
// lower of the two it is handed, why the usual checks hold it ("" when
// they pass), its open alerts, and its latest report, nil before the
// first.
type WorkerResources struct {
	Name       string                 `json:"name"`
	State      string                 `json:"state"`
	Servers    []string               `json:"servers"`
	Approved   int                    `json:"approved"`
	Affordable int                    `json:"affordable"`
	Slots      int                    `json:"slots"`
	Held       string                 `json:"held"`
	Alerts     []capacity.Alert       `json:"alerts"`
	Latest     *workerproto.Resources `json:"latest"`
}

// MachineFigures are one reading of a machine's figure history.
type MachineFigures struct {
	At           time.Time `json:"at"`
	SlotsBusy    int       `json:"slots_busy"`
	Load         float64   `json:"load"`
	MemoryFreeMB int       `json:"memory_free_mb"`
	DiskFreeMB   int       `json:"disk_free_mb"`
	Usage        float64   `json:"usage"`
	RoundTripMS  int       `json:"round_trip_ms"`
}

// WorkerHistory is a machine's panel: its figure history and, at the same
// times, the reports with the figures the history lacks, oldest first.
type WorkerHistory struct {
	Name     string                  `json:"name"`
	Approved int                     `json:"approved"`
	Figures  []MachineFigures        `json:"figures"`
	Extras   []workerproto.Resources `json:"extras"`
}

// WorkerResourceBackend is a Backend that keeps worker machines' resources.
type WorkerResourceBackend interface {
	ReportResources(ctx context.Context, name string, r *workerproto.Resources) error
	WorkerResources(ctx context.Context) ([]WorkerResources, error)
	WorkerHistory(ctx context.Context, name string, since time.Duration) (WorkerHistory, error)
}

func (s *Server) workerResourceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /workers/{name}/resources", s.reportResources)
	mux.HandleFunc("GET /workers/resources", s.workerResources)
	mux.HandleFunc("GET /workers/{name}/resources", s.workerHistory)
	// How long the figures these keep stay at full detail.
	s.figuresWindowRoutes(mux)
}

func (s *Server) resourceBackend() (WorkerResourceBackend, error) {
	b, ok := s.b.(WorkerResourceBackend)
	if !ok {
		return nil, fmt.Errorf("this server keeps no worker machines: %w", ErrNotFound)
	}
	return b, nil
}

func (s *Server) reportResources(w http.ResponseWriter, r *http.Request) {
	b, err := s.resourceBackend()
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	res, err := decodeResources(r.Body, r.PathValue("name"))
	if err == nil {
		err = b.ReportResources(r.Context(), r.PathValue("name"), res)
	}
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// decodeResources reads a resources report for machine, refusing any
// other kind, field or machine.
func decodeResources(body io.Reader, machine string) (*workerproto.Resources, error) {
	raw, err := io.ReadAll(io.LimitReader(body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read the report: %w", err)
	}
	m, err := workerproto.Decode(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	res, ok := m.(*workerproto.Resources)
	if !ok {
		return nil, fmt.Errorf("%w: a %s message is not a resources report", ErrInvalid, m.Kind())
	}
	if res.Machine != machine {
		return nil, fmt.Errorf("%w: the report names machine %q, not %q", ErrInvalid, res.Machine, machine)
	}
	return res, nil
}

func (s *Server) workerResources(w http.ResponseWriter, r *http.Request) {
	b, err := s.resourceBackend()
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	list, err := b.WorkerResources(r.Context())
	for i := range list {
		list[i].Servers, list[i].Alerts = orEmpty(list[i].Servers), orEmpty(list[i].Alerts)
	}
	s.answer(w, orEmpty(list), err)
}

func (s *Server) workerHistory(w http.ResponseWriter, r *http.Request) {
	b, err := s.resourceBackend()
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	hours := DefaultHistoryHours
	if v := r.URL.Query().Get("hours"); v != "" {
		if hours, err = strconv.Atoi(v); err != nil || hours <= 0 {
			s.answer(w, nil, fmt.Errorf("%w: hours must be a whole number over 0, not %q", ErrInvalid, v))
			return
		}
	}
	h, err := b.WorkerHistory(r.Context(), r.PathValue("name"), time.Duration(hours)*time.Hour)
	h.Figures, h.Extras = orEmpty(h.Figures), orEmpty(h.Extras)
	s.answer(w, h, err)
}

// ReportResources sends a worker's report to the conductor this client
// calls.
func (c *Client) ReportResources(ctx context.Context, r *workerproto.Resources) error {
	raw, err := workerproto.Encode(r)
	if err != nil {
		return err //nolint:wrapcheck // Encode says what failed
	}
	resp, err := c.send(ctx, http.MethodPost, "/workers/"+url.PathEscape(r.Machine)+"/resources", nil, bytes.NewReader(raw))
	// The conductor answers 204, which send counts as not 200.
	var se *statusError
	if errors.As(err, &se) && se.code == http.StatusNoContent {
		return nil
	}
	if err != nil {
		return err
	}
	return resp.Body.Close() //nolint:wrapcheck // closing a read body
}
