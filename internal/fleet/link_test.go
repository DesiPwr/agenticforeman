package fleet_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/linktest"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

const token = "tok"

// clock is the conductor's and the worker's time, moved on by hand, so
// the timeout passes without waiting for it; the network faults are the
// proxy's, real. It also times out the worker's calls (Timeout), so a
// call ends only when the clock passes its deadline, never because a
// loaded machine was slow in real time.
type clock struct {
	mu     sync.Mutex
	armed  *sync.Cond
	t      time.Time
	timers map[*timer]struct{}
}

// timer is one call's deadline on the clock.
type timer struct {
	at     time.Time
	cancel context.CancelCauseFunc
}

func newClock(t time.Time) *clock {
	c := &clock{t: t, timers: map[*timer]struct{}{}}
	c.armed = sync.NewCond(&c.mu)
	return c
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// Add moves the clock on, ending every call whose deadline it passes.
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
	for tm := range c.timers {
		if !tm.at.After(c.t) {
			tm.cancel(context.DeadlineExceeded)
			delete(c.timers, tm)
		}
	}
}

// Timeout is a context that ends once the clock passes d from now.
func (c *clock) Timeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	cctx, cancel := context.WithCancelCause(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	tm := &timer{at: c.t.Add(d), cancel: cancel}
	c.timers[tm] = struct{}{}
	c.armed.Broadcast()
	return cctx, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.timers, tm)
		cancel(context.Canceled)
	}
}

// waitArmed waits until a call is waiting on the clock.
func (c *clock) waitArmed() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.timers) == 0 {
		c.armed.Wait()
	}
}

// signed adds the conductor's token to each request, as a worker's signed
// client does.
type signed struct{}

func (signed) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+token)
	return http.DefaultTransport.RoundTrip(r) //nolint:wrapcheck // a test transport
}

// signedBy is the machine a request's credential proves, as the link's key
// proves one: the token is ann-mbp's.
func signedBy(r *http.Request) (string, bool) {
	return "ann-mbp", r.Header.Get("Authorization") == "Bearer "+token
}

// deskBuilds is the conductor's desk as the worker link serves it
// (api.WorkerBuildBackend), as the server's backend serves it.
type deskBuilds struct{ d *conductor.Desk }

var _ api.WorkerBuildBackend = deskBuilds{}

func (b deskBuilds) WorkerWork(ctx context.Context, name string, r *workerproto.WorkRequest) (*workerproto.WorkGrant, error) {
	return b.d.Work(ctx, name, r) //nolint:wrapcheck // a test double
}

func (b deskBuilds) WorkerEvent(ctx context.Context, name string, e *workerproto.EventReport) error {
	return b.d.Event(ctx, name, e) //nolint:wrapcheck // a test double
}

func (b deskBuilds) WorkerResult(ctx context.Context, name string, r *workerproto.Result) error {
	return b.d.Result(ctx, name, r) //nolint:wrapcheck // a test double
}

func (b deskBuilds) WorkerHub(ctx context.Context, name string, c *workerproto.HubCall) ([]byte, error) {
	return b.d.Hub(ctx, name, c) //nolint:wrapcheck // a test double
}

func (b deskBuilds) WorkerHook(ctx context.Context, name string, c *workerproto.HookCall) ([]byte, error) {
	return b.d.Hook(ctx, name, c) //nolint:wrapcheck // a test double
}

func (b deskBuilds) WorkerPush(ctx context.Context, name string, p *workerproto.PushRequest) error {
	return b.d.Push(ctx, name, p) //nolint:wrapcheck // a test double
}

func (b deskBuilds) WorkerLeaseEvents(context.Context, string, string, int64) ([]api.Event, error) {
	return nil, nil
}

// world is a conductor (its API, record and watch) and one worker,
// ann-mbp, checking in through a fault proxy.
type world struct {
	t       *testing.T
	ctx     context.Context
	st      *store.Store
	clock   *clock
	watch   *fleet.Watcher
	desk    *conductor.Desk
	client  *fleet.Client
	proxy   *linktest.Proxy
	worker  *fleet.CheckIns
	run     int64
	ann     store.Machine
	mu      sync.Mutex
	dropped []string
	leases  []string
}

func newWorld(t *testing.T, test func(context.Context) []workerproto.Check) *world {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-104", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	ann, err := st.CreateMachine(ctx, store.Machine{Name: "ann-mbp", State: store.MachineApproved, SlotsAllowed: 1})
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, ctx: ctx, st: st, clock: newClock(time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)), run: run.ID, ann: ann}
	w.desk = conductor.New(st, conductor.Config{Now: w.clock.Now, Poll: 10 * time.Millisecond})
	w.watch = fleet.New(fleet.Config{Store: st, Reclaim: w.desk, Now: w.clock.Now})
	// The worker link's handler, as serve gives it the watch and the desk.
	ts := httptest.NewServer(api.MachineHandler(fleet.API{W: w.watch}, deskBuilds{w.desk}, signedBy, nil))
	t.Cleanup(ts.Close)
	pctx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	w.proxy, err = linktest.Start(pctx, strings.TrimPrefix(ts.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.proxy.Close() })
	client := &fleet.Client{Base: "http://" + w.proxy.Addr(), Machine: "ann-mbp",
		HTTP: &http.Client{Transport: signed{}}}
	w.client = client
	w.worker = fleet.NewCheckIns(fleet.CheckInsConfig{
		Machine: "ann-mbp", Conductor: client, Every: callLimit, Now: w.clock.Now, Timeout: w.clock.Timeout, Test: test,
		Leases: w.held, Drop: func(_ context.Context, l workerproto.LeaseRevoked) { w.drop(l.Lease) },
	})
	return w
}

func (w *world) held() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.leases)
}

func (w *world) drop(lease string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.dropped = append(w.dropped, lease)
	w.leases = slices.DeleteFunc(w.leases, func(l string) bool { return l == lease })
}

func (w *world) droppedLeases() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.dropped)
}

// grant leases ticket to ann-mbp, which then holds it.
func (w *world) grant(ticket string) store.MachineLease {
	w.t.Helper()
	l, err := w.st.GrantMachineLease(w.ctx, store.MachineLease{RunID: w.run, Ticket: ticket, MachineID: w.ann.ID})
	if err != nil {
		w.t.Fatal(err)
	}
	w.mu.Lock()
	w.leases = append(w.leases, l.ID)
	w.mu.Unlock()
	return l
}

// callLimit is how long, on the clock, the worker gives each call. The
// clock does not move during a call the test expects to reach the
// conductor, so only a call through a partition is ever timed out.
const callLimit = time.Second

// checkIn checks in over a working link, wanting it to reach the
// conductor.
func (w *world) checkIn() {
	w.t.Helper()
	if err := w.worker.Once(w.ctx); err != nil {
		w.t.Fatalf("a check-in over a working link failed: %v", err)
	}
}

// checkInThrough checks in through a partition while the clock moves on
// by d, which times the check-in out.
func (w *world) checkInThrough(d time.Duration) {
	w.t.Helper()
	errc := make(chan error, 1)
	go func() { errc <- w.worker.Once(w.ctx) }()
	w.clock.waitArmed()
	w.clock.Add(d)
	if err := <-errc; err == nil {
		w.t.Fatal("a check-in reached the conductor through a partition")
	}
}

// partitionFor partitions the link while d passes on the clock, the worker
// trying to check in all along, then restores it.
func (w *world) partitionFor(d time.Duration) {
	w.t.Helper()
	w.proxy.Partition()
	for step := fleet.DefaultCheckIn; d > 0; d -= step {
		if d <= 3*step {
			w.checkInThrough(min(step, d))
		} else {
			w.clock.Add(min(step, d))
		}
		w.sweep()
	}
	w.proxy.Restore()
}

func (w *world) sweep() {
	w.t.Helper()
	if err := w.watch.Sweep(w.ctx); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) machine() store.Machine {
	w.t.Helper()
	m, err := w.st.GetMachine(w.ctx, w.ann.ID)
	if err != nil {
		w.t.Fatal(err)
	}
	return m
}

func (w *world) notices() []fleet.Notice {
	w.t.Helper()
	ns, err := w.watch.Notices(w.ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	return ns
}

func (w *world) live(lease string) bool {
	w.t.Helper()
	l, err := w.st.GetMachineLease(w.ctx, lease)
	if err != nil {
		w.t.Fatal(err)
	}
	return l.RevokedAt.IsZero()
}

// A 30-second partition changes nothing; one past the timeout marks the
// worker offline, raises one notice and takes its ticket back; when the
// link returns the worker is told to drop it and is online again.
func TestAPartitionPastTheTimeoutMarksTheWorkerOfflineAndTakesItsTicketBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t, nil)
	l := w.grant("DEV-1")
	w.checkIn()
	w.partitionFor(30 * time.Second)
	w.checkIn()
	if m := w.machine(); m.State != store.MachineOnline || len(w.notices()) != 0 || !w.live(l.ID) {
		t.Fatalf("after a 30s partition: %s, notices %+v, lease live %v; want nothing changed", m.State, w.notices(), w.live(l.ID))
	}
	w.partitionFor(fleet.DefaultTimeout + 10*time.Second)
	if m := w.machine(); m.State != store.MachineOffline || w.live(l.ID) {
		t.Fatalf("after a partition past the timeout: %s, lease live %v; want offline and the lease taken back", m.State, w.live(l.ID))
	}
	if ns := w.notices(); len(ns) != 1 || ns[0].Kind != fleet.NoticeOffline || !slices.Equal(ns[0].Tickets, []string{"DEV-1"}) {
		t.Fatalf("notices = %+v; want one offline notice naming DEV-1", ns)
	}
	w.checkIn()
	if got := w.droppedLeases(); !slices.Equal(got, []string{l.ID}) {
		t.Errorf("the returning worker dropped %v; want %s", got, l.ID)
	}
	if m := w.machine(); m.State != store.MachineOnline || len(w.notices()) != 0 {
		t.Errorf("back: %s, notices %+v; want online and none", m.State, w.notices())
	}
}

// A flapping link, up and down ten times, raises nothing and takes
// nothing back while each drop is within the timeout.
func TestAFlappingLinkRaisesNothingWithinTheTimeout(t *testing.T) {
	t.Parallel()
	w := newWorld(t, nil)
	l := w.grant("DEV-1")
	w.checkIn()
	for range 10 {
		w.partitionFor(20 * time.Second)
		w.checkIn()
		w.proxy.Drop()
	}
	if m := w.machine(); m.State != store.MachineOnline || len(w.notices()) != 0 || !w.live(l.ID) || len(w.droppedLeases()) != 0 {
		t.Errorf("after flapping: %s, notices %+v, lease live %v, dropped %v; want nothing changed",
			m.State, w.notices(), w.live(l.ID), w.droppedLeases())
	}
}

// An announced sleep moves the work at once, before any timeout.
func TestAnAnnouncedSleepMovesTheWorkAtOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t, nil)
	l := w.grant("DEV-1")
	w.checkIn()
	if err := w.worker.Away(w.ctx, "the lid is closing"); err != nil {
		t.Fatal(err)
	}
	if m := w.machine(); m.State != store.MachineOffline || w.live(l.ID) {
		t.Fatalf("after going away: %s, lease live %v; want offline and the lease taken back", m.State, w.live(l.ID))
	}
	if ns := w.notices(); len(ns) != 1 || !strings.Contains(ns[0].Why, "the lid is closing") {
		t.Errorf("notices = %+v; want one saying the lid is closing", ns)
	}
}

// fakeDocker is a docker command that answers, or not, as its state file
// says.
func fakeDocker(t *testing.T) (bin string, set func(broken bool)) {
	t.Helper()
	dir := t.TempDir()
	state := filepath.Join(dir, "broken")
	bin = filepath.Join(dir, "docker")
	script := "#!/bin/sh\nif [ -e '" + state + "' ]; then echo 'Cannot connect to the Docker daemon' >&2; exit 1; fi\n" +
		"case \"$1\" in version) echo 27.1.1 ;; run) exit 0 ;; esac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil { //nolint:gosec // G306: an executable test fake
		t.Fatal(err)
	}
	return bin, func(broken bool) {
		if broken {
			if err := os.WriteFile(state, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return
		}
		_ = os.Remove(state)
	}
}

// A worker with a broken Docker, whose builds fail where they pass
// elsewhere, is paused with the cause named once, and resumes on its own
// once Docker answers again.
func TestABrokenDockerPausesTheWorkerUntilItsSelfTestPasses(t *testing.T) {
	t.Parallel()
	bin, set := fakeDocker(t)
	plenty := func(context.Context) (int64, error) { return 100 << 30, nil }
	tester := fleet.SelfTester{Docker: bin, Disk: func(context.Context, string) (int64, error) { return 100 << 30, nil }, Memory: plenty}
	w := newWorld(t, tester.Run)
	set(true)
	w.checkIn()
	for _, k := range []string{"DEV-1", "DEV-2"} {
		if err := w.watch.BuildFailed(w.ctx, "ann-mbp", k); err != nil {
			t.Fatal(err)
		}
		if err := w.watch.BuildPassed(w.ctx, "conductor", k); err != nil {
			t.Fatal(err)
		}
	}
	w.checkIn()
	w.clock.Add(time.Second)
	w.checkIn()
	if ok, why := w.worker.MayAsk(w.ctx); ok || !strings.Contains(why, "Docker") {
		t.Errorf("MayAsk = %v %q; want no, naming Docker", ok, why)
	}
	ns := w.notices()
	if w.machine().State != store.MachinePaused || len(ns) != 1 || ns[0].Kind != fleet.NoticePaused || !strings.Contains(ns[0].Why, "Docker does not answer") {
		t.Fatalf("with Docker broken: %s, notices %+v; want paused with one notice naming Docker", w.machine().State, ns)
	}
	set(false)
	w.clock.Add(fleet.DefaultSelfTestEvery)
	w.checkIn()
	w.checkIn()
	if m := w.machine(); m.State != store.MachineOnline || len(w.notices()) != 0 {
		t.Errorf("with Docker back: %s, notices %+v; want online and none", m.State, w.notices())
	}
	if ok, _ := w.worker.MayAsk(w.ctx); !ok {
		t.Error("the resumed worker still may not ask for work")
	}
}
