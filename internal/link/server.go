package link

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// ReportPath is the link route a worker reports its addresses, route and
// versions to, and learns the conductor's.
const ReportPath = "/link/report"

// What a machine's history says about its link.
const (
	HistoryRoute  = "route chosen"
	HistoryUpdate = "update needed"
)

// Machines is what the link reads and writes of the conductor's record.
type Machines interface {
	ListMachines(ctx context.Context) ([]store.Machine, error)
	MachineByName(ctx context.Context, name string) (store.Machine, error)
	SetMachineLink(ctx context.Context, id int64, addresses []string, route, afm, pack string, seen time.Time) error
	ListMachineHistory(ctx context.Context, machine int64) ([]store.MachineHistory, error)
	AddMachineHistory(ctx context.Context, h store.MachineHistory) (store.MachineHistory, error)
	UpdateMachineHistory(ctx context.Context, h store.MachineHistory) error
}

// Report is a worker telling the conductor every address it has, the
// conductor's address it uses and why, the versions it runs, and how
// many tickets it holds.
type Report struct {
	Machine   string   `json:"machine"`
	Addresses []string `json:"addresses"`
	Route     string   `json:"route"`
	Why       string   `json:"why"`
	Versions  Versions `json:"versions"`
	Busy      int      `json:"busy"`
}

// Answer is the conductor's reply to a report: the versions it runs, its
// addresses, and whether the worker may take work, saying why not.
type Answer struct {
	Conductor Versions `json:"conductor"`
	Addresses []string `json:"addresses"`
	Work      bool     `json:"work"`
	Why       string   `json:"why"`
}

// ServerOptions are a conductor's link server's: its key, its record of
// machines, the versions it runs and the addresses it listens on (asked
// at each report, so a release or a moved address shows at once), the
// handler for every other route a worker calls (nil has none), where the
// workers' resources reports go (nil takes none), and its log.
type ServerOptions struct {
	Identity  *Identity
	Machines  Machines
	Versions  func() Versions
	Addresses func() []string
	Next      http.Handler
	Resources KeepResources
	Log       *slog.Logger
}

// Server is the conductor's end of the link.
type Server struct {
	o ServerOptions
}

// NewServer is a link server with o.
func NewServer(o ServerOptions) *Server {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	return &Server{o: o}
}

// connectable are the states whose machines may connect.
var connectable = []string{store.MachineApproved, store.MachineOnline, store.MachineOffline, store.MachinePaused, store.MachineDraining}

// machineFor is the machine that may connect with the key fingerprint.
func (s *Server) machineFor(ctx context.Context, fingerprint string) (store.Machine, error) {
	ms, err := s.o.Machines.ListMachines(ctx)
	if err != nil {
		return store.Machine{}, fmt.Errorf("read the machines: %w", err)
	}
	for _, m := range ms {
		if m.Fingerprint != fingerprint {
			continue
		}
		if !slices.Contains(connectable, m.State) {
			return store.Machine{}, fmt.Errorf("machine %s is %s, so it may not connect", m.Name, m.State)
		}
		return m, nil
	}
	return store.Machine{}, errors.New("no approved machine joined with this key")
}

// TLSConfig lets in only a key an approved machine joined with.
func (s *Server) TLSConfig() *tls.Config {
	return s.o.Identity.ServerTLS(func(fp string) error {
		_, err := s.machineFor(context.Background(), fp)
		return err
	})
}

// Serve serves the link on ln until ctx ends.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 30 * time.Second, ErrorLog: slog.NewLogLogger(s.o.Log.Handler(), slog.LevelDebug)}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	err := srv.Serve(tls.NewListener(ln, s.TLSConfig()))
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return fmt.Errorf("serve the link: %w", err)
}

type machineKey struct{}

// MachineFrom is the machine a link request came from, as its key proved.
func MachineFrom(ctx context.Context) (store.Machine, bool) {
	m, ok := ctx.Value(machineKey{}).(store.Machine)
	return m, ok
}

// Handler serves the link's routes to a machine its key proved, and hands
// every other route to Next with the machine in the request's context.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+PingPath, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("POST "+ReportPath, s.report)
	if s.o.Resources != nil {
		mux.HandleFunc("POST "+ResourcesPath, s.resources)
	}
	if s.o.Next != nil {
		mux.Handle("/", s.o.Next)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
			http.Error(w, "the link needs a machine's key", http.StatusUnauthorized)
			return
		}
		fp, err := peerFingerprint(r.TLS.PeerCertificates)
		if err == nil {
			var m store.Machine
			if m, err = s.machineFor(r.Context(), fp); err == nil {
				mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), machineKey{}, m)))
				return
			}
		}
		http.Error(w, err.Error(), http.StatusForbidden)
	})
}

func (s *Server) report(w http.ResponseWriter, r *http.Request) {
	m, _ := MachineFrom(r.Context())
	var rep Report
	if err := strictJSON(r.Body, &rep); err != nil {
		http.Error(w, "read the report: "+err.Error(), http.StatusBadRequest)
		return
	}
	if rep.Machine != m.Name {
		http.Error(w, fmt.Sprintf("this key is machine %s's, so it may not report for %s", m.Name, rep.Machine), http.StatusForbidden)
		return
	}
	ans, err := s.record(r.Context(), m, rep)
	if err != nil {
		s.o.Log.Error("record a worker's link report", "machine", m.Name, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(ans)
}

// record keeps a report on the machine's record and history, and answers
// it.
func (s *Server) record(ctx context.Context, m store.Machine, rep Report) (Answer, error) {
	conductor := s.o.Versions()
	// Only the link's own fields are written: the state is the watch over
	// workers', which may have changed it since m was read.
	if err := s.o.Machines.SetMachineLink(ctx, m.ID, rep.Addresses, rep.Route, rep.Versions.AFM, rep.Versions.Pack, time.Now()); err != nil {
		return Answer{}, fmt.Errorf("record machine %s's link: %w", m.Name, err)
	}
	hist, err := s.o.Machines.ListMachineHistory(ctx, m.ID)
	if err != nil {
		return Answer{}, fmt.Errorf("read machine %s's history: %w", m.Name, err)
	}
	if err := s.noteRoute(ctx, m, hist, rep); err != nil {
		return Answer{}, err
	}
	ok, why := Gate(conductor, rep.Versions)
	if !ok {
		if err := s.noteUpdate(ctx, m, hist, why); err != nil {
			return Answer{}, err
		}
	}
	var addrs []string
	if s.o.Addresses != nil {
		addrs = s.o.Addresses()
	}
	return Answer{Conductor: conductor, Addresses: addrs, Work: ok, Why: why}, nil
}

// noteRoute keeps why the worker uses its route: a new entry when the
// route changed, else the latest one brought up to date.
func (s *Server) noteRoute(ctx context.Context, m store.Machine, hist []store.MachineHistory, rep Report) error {
	if rep.Route == "" {
		return nil
	}
	detail := rep.Route + "\n" + rep.Why
	if last, ok := latest(hist, HistoryRoute); ok && routeOf(last.Detail) == rep.Route {
		if last.Detail == detail {
			return nil
		}
		last.Detail = detail
		if err := s.o.Machines.UpdateMachineHistory(ctx, last); err != nil {
			return fmt.Errorf("record machine %s's route: %w", m.Name, err)
		}
		return nil
	}
	if _, err := s.o.Machines.AddMachineHistory(ctx, store.MachineHistory{MachineID: m.ID, By: m.Name, What: HistoryRoute, Detail: detail}); err != nil {
		return fmt.Errorf("record machine %s's route: %w", m.Name, err)
	}
	return nil
}

// noteUpdate tells the machine's owner, once, what to update.
func (s *Server) noteUpdate(ctx context.Context, m store.Machine, hist []store.MachineHistory, why string) error {
	if last, ok := latest(hist, HistoryUpdate); ok && last.Detail == why {
		return nil
	}
	if _, err := s.o.Machines.AddMachineHistory(ctx, store.MachineHistory{MachineID: m.ID, By: "conductor", What: HistoryUpdate, Detail: why}); err != nil {
		return fmt.Errorf("tell machine %s's owner to update: %w", m.Name, err)
	}
	s.o.Log.Warn("a worker takes no work until it updates", "machine", m.Name, "owner", m.Owner, "why", why)
	return nil
}

// latest is the newest history entry saying what.
func latest(hist []store.MachineHistory, what string) (store.MachineHistory, bool) {
	for i := len(hist) - 1; i >= 0; i-- {
		if hist[i].What == what {
			return hist[i], true
		}
	}
	return store.MachineHistory{}, false
}

// routeOf is the route a route entry names, its first line.
func routeOf(detail string) string {
	route, _, _ := strings.Cut(detail, "\n")
	return route
}

// strictJSON decodes one JSON value into v, refusing a field it does not
// know, as the conductor protocol does.
func strictJSON(r io.Reader, v any) error {
	dec := json.NewDecoder(io.LimitReader(r, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	return nil
}
