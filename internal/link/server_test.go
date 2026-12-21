package link

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// conductorFixture is a conductor's link server on a real store, with
// one approved worker machine whose key is worker.
type conductorFixture struct {
	st        *store.Store
	srv       *Server
	conductor *Identity
	worker    *Identity
	machine   store.Machine
	addr      string
	stop      func()
	versions  Versions

	mu         sync.Mutex
	advertised []string
	// kept are the resources reports the conductor took, by machine, and
	// refuse, when set, is what it answers them with instead.
	kept   []keptReport
	refuse error
}

type keptReport struct {
	machine string
	r       *workerproto.Resources
}

// keep takes a resources report as the conductor's backend would.
func (f *conductorFixture) keep(_ context.Context, machine string, r *workerproto.Resources) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuse != nil {
		return f.refuse
	}
	f.kept = append(f.kept, keptReport{machine: machine, r: r})
	return nil
}

func (f *conductorFixture) reports() []keptReport {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.kept)
}

// advertise sets the addresses the conductor says it has.
func (f *conductorFixture) advertise(addrs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.advertised = addrs
}

func (f *conductorFixture) addresses() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.advertised)
}

func startConductor(t *testing.T, state string) *conductorFixture {
	t.Helper()
	ctx := context.Background()
	f := &conductorFixture{st: openStore(t), conductor: newIdentity(t), worker: newIdentity(t), versions: Versions{AFM: "v1.2.0", Pack: "abc123"}}
	m, err := f.st.CreateMachine(ctx, store.Machine{Name: "ann-mbp", Owner: "ann", Fingerprint: f.worker.Fingerprint(), KeyHash: "h", State: state})
	if err != nil {
		t.Fatal(err)
	}
	f.machine = m
	f.srv = NewServer(ServerOptions{
		Identity: f.conductor, Machines: f.st,
		Versions:  func() Versions { return f.versions },
		Addresses: f.addresses,
		Resources: f.keep,
	})
	f.addr, f.stop = f.listen(t)
	f.advertise(f.addr)
	return f
}

func (f *conductorFixture) client(t *testing.T, id *Identity) *Client {
	t.Helper()
	d := NewDialer(id, f.conductor.Fingerprint(), []string{f.addr}, DialerOptions{Timeout: time.Second})
	return NewClient(d)
}

func TestTheConductorRecordsAnApprovedWorkersAddressesRouteAndVersions(t *testing.T) {
	f := startConductor(t, store.MachineApproved)
	ctx := context.Background()
	c := f.client(t, f.worker)
	if _, err := c.d.Pick(ctx); err != nil {
		t.Fatal(err)
	}
	ans, err := c.Report(ctx, Report{
		Machine: "ann-mbp", Addresses: []string{"192.168.1.20:0", "100.70.1.2:0"},
		Versions: f.versions,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !ans.Work || ans.Conductor != f.versions || len(ans.Addresses) != 1 || ans.Addresses[0] != f.addr {
		t.Fatalf("answer %+v, want work and the conductor's versions and address", ans)
	}
	m, err := f.st.MachineByName(ctx, "ann-mbp")
	if err != nil {
		t.Fatal(err)
	}
	if m.Route != f.addr || m.AFMVersion != "v1.2.0" || m.PackVersion != "abc123" || len(m.Addresses) != 2 || m.LastSeen.IsZero() {
		t.Fatalf("machine %+v does not hold the report", m)
	}
	l, err := Links(ctx, f.st, f.versions)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 1 || l[0].Route != f.addr || !strings.Contains(l[0].Why, "only route that works") || !l[0].Work {
		t.Fatalf("links %+v, want the route and why", l)
	}
}

func TestAWorkerOnAnotherPackGetsNoWorkAndIsToldTheVersion(t *testing.T) {
	tests := []struct {
		name  string
		ours  Versions
		wants []string
	}{
		{"another pack", Versions{AFM: "v1.2.0", Pack: "old999"}, []string{"pack old999", "abc123"}},
		{"another afm", Versions{AFM: "v1.1.0", Pack: "abc123"}, []string{"afm v1.1.0", "v1.2.0", "updates itself"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkNoWork(t, tt.ours, tt.wants) })
	}
}

// checkNoWork reports ours to a conductor and checks the worker gets no
// work, is told why naming wants, its owner is told, and no ticket is
// placed on it.
func checkNoWork(t *testing.T, ours Versions, wants []string) {
	t.Helper()
	f := startConductor(t, store.MachineOnline)
	ctx := context.Background()
	ans, err := f.client(t, f.worker).Report(ctx, Report{Machine: "ann-mbp", Versions: ours})
	if err != nil {
		t.Fatal(err)
	}
	if ans.Work {
		t.Fatal("a worker on other versions may take work")
	}
	for _, w := range wants {
		if !strings.Contains(ans.Why, w) {
			t.Errorf("why %q does not name %q", ans.Why, w)
		}
	}
	hist, err := f.st.ListMachineHistory(ctx, f.machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !hasHistory(hist, HistoryUpdate, ans.Why) {
		t.Errorf("the owner was not told: history %+v", hist)
	}
	place := OnVersions{Next: fixedPlace("ann-mbp"), Machines: f.st, Versions: func() Versions { return f.versions }}
	p, err := place.Place(ctx, ticket("DEV-1"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Machine != "conductor" || !strings.Contains(p.Why, "ann-mbp") {
		t.Errorf("placed %+v, want the conductor, naming why not the worker", p)
	}
}

func TestOnlyAnApprovedMachinesKeyIsLetIn(t *testing.T) {
	for _, state := range []string{store.MachineAsked, store.MachineDeclined, store.MachineRemoved} {
		t.Run(state, func(t *testing.T) {
			f := startConductor(t, state)
			_, err := f.client(t, f.worker).Report(context.Background(), Report{Machine: "ann-mbp", Versions: f.versions})
			if !errors.Is(err, ErrNoRoute) {
				t.Fatalf("a %s machine was let in: %v", state, err)
			}
		})
	}
	f := startConductor(t, store.MachineApproved)
	if _, err := f.client(t, newIdentity(t)).Report(context.Background(), Report{Machine: "ann-mbp"}); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("a key no machine joined with was let in: %v", err)
	}
}

func TestAMachineMayNotSpeakForAnother(t *testing.T) {
	f := startConductor(t, store.MachineApproved)
	_, err := f.client(t, f.worker).Report(context.Background(), Report{Machine: "bob-mbp", Versions: f.versions})
	if err == nil || !strings.Contains(err.Error(), "ann-mbp") {
		t.Fatalf("a report for another machine was taken: %v", err)
	}
}

func hasHistory(hist []store.MachineHistory, what, detail string) bool {
	for _, h := range hist {
		if h.What == what && h.Detail == detail {
			return true
		}
	}
	return false
}
