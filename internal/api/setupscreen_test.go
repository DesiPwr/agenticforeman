package api

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// setupScreenBackend answers the Setup screen's calls from what
// it holds: its switches, its connections' states and its capacity.
type setupScreenBackend struct {
	*feedBackend
	mu       sync.Mutex
	switches map[string]bool
	conns    []Connection
	checks   int
	inspect  RepoInspection
	asked    string
}

func newSetupScreenBackend() *setupScreenBackend {
	return &setupScreenBackend{feedBackend: &feedBackend{fakeBackend: &fakeBackend{}}, switches: map[string]bool{}}
}

func (b *setupScreenBackend) Switches(context.Context) ([]Switch, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Switch, 0, len(SwitchDefs))
	for _, d := range SwitchDefs {
		on, set := b.switches[d.Name]
		out = append(out, d.Switch(on, set, "", nil))
	}
	return out, nil
}

func (b *setupScreenBackend) SetSwitch(_ context.Context, name string, on bool, by string) (Switch, error) {
	d, err := SwitchDefOf(name)
	if err != nil {
		return Switch{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.switches[name] = on
	return d.Switch(on, true, by, nil), nil
}

func (b *setupScreenBackend) Connections(context.Context) ([]Connection, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.checks++
	return slices.Clone(b.conns), nil
}

func (b *setupScreenBackend) setConns(cs ...Connection) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.conns = cs
}

func (b *setupScreenBackend) InspectRepo(_ context.Context, address string) (RepoInspection, error) {
	if strings.TrimSpace(address) == "" {
		return RepoInspection{}, &FieldError{Field: "address", Reason: "a repository address is required"}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.asked = address
	return b.inspect, nil
}

func (b *setupScreenBackend) Capacity(context.Context) (Capacity, error) {
	return Capacity{Machine: MachineRoom{CPUs: 8, Room: true}, Projects: []ProjectLimits{{Name: "widgets", Builders: 4}}}, nil
}

// Every switch is listed with its one line, at its default until set, and
// setting one through the API keeps it. None approves or starts a plan.
func TestSwitchesAreListedAndFlippedThroughTheAPI(t *testing.T) {
	t.Parallel()
	c := newFeedServer(t, newSetupScreenBackend(), ServerConfig{})
	got, err := c.Switches(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range got {
		names = append(names, s.Name)
		checkUnsetSwitch(t, s)
	}
	want := []string{SwitchMerge, SwitchRerun, SwitchReask, SwitchAway}
	if !slices.Equal(names, want) {
		t.Fatalf("switches = %v, want %v", names, want)
	}
	sw, err := c.SetSwitch(t.Context(), SwitchMerge, true, "naresh")
	if err != nil || !sw.On || sw.By != "naresh" {
		t.Fatalf("set merge_ready = %+v, %v; want on, by naresh", sw, err)
	}
	got, _ = c.Switches(t.Context())
	if !got[0].On {
		t.Errorf("after setting it, merge_ready = %+v; want on", got[0])
	}
	if _, err := c.SetSwitch(t.Context(), "approve_plans", true, "naresh"); !errors.Is(err, ErrNotFound) {
		t.Errorf("setting an unknown switch: %v; want not found", err)
	}
}

// checkUnsetSwitch checks a switch nobody has set: it has a label and one
// line on what it means, is at its default, and approves or starts no plan.
func checkUnsetSwitch(t *testing.T, s Switch) {
	t.Helper()
	if s.Label == "" || s.Means == "" || strings.Contains(s.Means, "\n") {
		t.Errorf("switch %s = %+v; want a label and one line on what it means", s.Name, s)
	}
	if s.On != s.Default {
		t.Errorf("switch %s is %v before it is set; want its default %v", s.Name, s.On, s.Default)
	}
	for _, w := range []string{"plan", "approve"} {
		if strings.Contains(s.Name, w) {
			t.Errorf("switch %s names %q: no switch approves or starts a plan", s.Name, w)
		}
	}
}

// A connection that is down raises a v1 connection item, saying what to
// do; once it answers, the Setup screen's fresh check clears the item.
func TestADownConnectionIsANeedsYouItemUntilItAnswers(t *testing.T) {
	t.Parallel()
	b := newSetupScreenBackend()
	b.setConns(Connection{Name: "github", Kind: ConnCodeHost, Label: "GitHub", State: ConnUp},
		Connection{Name: "mcp:jira", Kind: ConnMCP, Label: "MCP server jira", State: ConnDown, Detail: "not connected", Fix: "Turn your VPN on."})
	c := newFeedServer(t, b, ServerConfig{})
	f, err := c.Feed(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Items) != 1 {
		t.Fatalf("feed = %+v; want the down connection alone", f.Items)
	}
	it := f.Items[0]
	if it.ID != "connection:mcp:jira" || it.Kind != FeedConnection || !strings.Contains(it.Details, "Turn your VPN on.") ||
		len(it.Options) != 0 {
		t.Fatalf("item = %+v; want the jira connection saying what to do, with no options", it)
	}
	b.setConns(Connection{Name: "mcp:jira", Kind: ConnMCP, Label: "MCP server jira", State: ConnUp})
	conns, err := c.Connections(t.Context(), true)
	if err != nil || len(conns) != 1 || conns[0].State != ConnUp {
		t.Fatalf("connections checked again = %+v, %v; want jira up", conns, err)
	}
	if f, _ = c.Feed(t.Context(), true); len(f.Items) != 0 {
		t.Errorf("after it answers, feed = %+v; want nothing", f.Items)
	}
}

// A connection still down at the next check is the same item, since it went
// down, so a session waiting on the feed (afm inbox --wait) is not woken,
// and does not tell the operator again, each time it is checked.
func TestAConnectionStillDownIsTheSameItemAtEachCheck(t *testing.T) {
	t.Parallel()
	b := newSetupScreenBackend()
	jira := func() Connection {
		return Connection{Name: "mcp:jira", Kind: ConnMCP, Label: "MCP server jira", State: ConnDown, Detail: "not connected",
			Fix: "Turn your VPN on.", CheckedAt: time.Now()}
	}
	b.setConns(jira())
	c := newFeedServer(t, b, ServerConfig{})
	first, err := c.Feed(t.Context(), true)
	if err != nil || len(first.Items) != 1 {
		t.Fatalf("feed = %+v, %v; want the down connection", first.Items, err)
	}
	time.Sleep(5 * time.Millisecond)
	b.setConns(jira())
	if _, err := c.Connections(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	again, err := c.Feed(t.Context(), true)
	if err != nil || len(again.Items) != 1 {
		t.Fatalf("feed checked again = %+v, %v; want the down connection", again.Items, err)
	}
	if a, b := *first.Items[0].Since, *again.Items[0].Since; !a.Equal(b) {
		t.Errorf("since = %v, then %v at the next check; want when it went down, both times", a, b)
	}
}

// Connections are checked at most once a minute unless fresh is asked for.
func TestConnectionsAreCheckedAgainOnlyWhenStaleOrAsked(t *testing.T) {
	t.Parallel()
	b := newSetupScreenBackend()
	b.setConns(Connection{Name: "tracker", State: ConnUp})
	c := newFeedServer(t, b, ServerConfig{})
	for range 3 {
		if _, err := c.Connections(t.Context(), false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Connections(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.checks != 2 {
		t.Errorf("connections were checked %d times; want twice, once cached and once fresh", b.checks)
	}
}

// Adding a repo starts from its address: the backend reads its base,
// checks and test setup for the operator to confirm.
func TestInspectRepoReadsTheAddress(t *testing.T) {
	t.Parallel()
	b := newSetupScreenBackend()
	b.inspect = RepoInspection{Name: "gadgets", GitHubRepo: "acme/gadgets", Base: "trunk", Checks: []string{"make test"}}
	c := newFeedServer(t, b, ServerConfig{})
	got, err := c.InspectRepo(t.Context(), "git@github.com:acme/gadgets.git")
	if err != nil || got.Base != "trunk" || !slices.Equal(got.Checks, []string{"make test"}) {
		t.Fatalf("inspect = %+v, %v; want trunk and make test", got, err)
	}
	if b.asked != "git@github.com:acme/gadgets.git" {
		t.Errorf("backend asked about %q", b.asked)
	}
	var fe *FieldError
	if _, err := c.InspectRepo(t.Context(), " "); !errors.As(err, &fe) && !errors.Is(err, ErrInvalid) {
		t.Errorf("inspect with no address: %v; want refused", err)
	}
}

// Capacity holds the machine, each project's limits and every server's
// version and state, this one's first and a down one said so.
// Each server's switches are read together, this server's first, so the
// operator's Claude session knows, server by server, whether it merges
// without asking and whether it reaches the operator when away. A server
// that does not answer says why instead.
func TestEveryServersSwitchesAreReadTogether(t *testing.T) {
	t.Parallel()
	teamBackend := newSetupScreenBackend()
	peer := newFeedServer(t, teamBackend, ServerConfig{Server: "team"})
	if _, err := peer.SetSwitch(t.Context(), SwitchMerge, true, "ann"); err != nil {
		t.Fatal(err)
	}
	c := newFeedServer(t, newSetupScreenBackend(), ServerConfig{Server: "own", Peers: func(context.Context) []FeedPeer {
		return []FeedPeer{{Name: "team", Client: peer}, {Name: "gone", Err: errors.New("no token file")}}
	}})
	if _, err := c.SetSwitch(t.Context(), SwitchAway, true, "ann"); err != nil {
		t.Fatal(err)
	}
	got, err := c.ServerSwitches(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("server switches = %+v; want own, team and gone", got)
	}
	on := func(s ServerSwitches, name string) bool {
		i := slices.IndexFunc(s.Switches, func(sw Switch) bool { return sw.Name == name })
		return i >= 0 && s.Switches[i].On
	}
	if g := got[0]; g.Server != "" || !g.This || !on(g, SwitchAway) || on(g, SwitchMerge) {
		t.Errorf("own = %+v; want this server, unnamed as in the feed, away on and merging off", g)
	}
	if g := got[1]; g.Server != "team" || !on(g, SwitchMerge) || on(g, SwitchAway) {
		t.Errorf("team = %+v; want merging on and away off", g)
	}
	if g := got[2]; g.Server != "gone" || g.Error == "" || len(g.Switches) != 0 {
		t.Errorf("gone = %+v; want no switches and why", g)
	}
}

func TestCapacityListsServersWithVersionAndState(t *testing.T) {
	t.Parallel()
	peer := newFeedServer(t, newSetupScreenBackend(), ServerConfig{Server: "team", Version: "v0.9.0"})
	c := newFeedServer(t, newSetupScreenBackend(), ServerConfig{Server: "own", Version: "v1.0.0", Peers: func(context.Context) []FeedPeer {
		return []FeedPeer{{Name: "team", Client: peer}, {Name: "gone", Err: errors.New("no token file")}}
	}})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	got, err := c.Capacity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Machine.CPUs != 8 || len(got.Projects) != 1 {
		t.Errorf("capacity = %+v; want the backend's machine and projects", got)
	}
	want := []ServerState{{Name: "own", This: true, State: ConnUp, Version: "v1.0.0"}, {Name: "team", State: ConnUp, Version: "v0.9.0"}}
	if len(got.Servers) != 3 || got.Servers[0] != want[0] || got.Servers[1] != want[1] || got.Servers[2].State != ConnDown || got.Servers[2].Detail == "" {
		t.Errorf("servers = %+v; want own, team up with versions, then gone down with why", got.Servers)
	}
}
