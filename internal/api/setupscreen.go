package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// The switches for what afm does without asking. None approves
// or starts a plan: those always wait on a person.
const (
	SwitchMerge = "merge_ready"
	SwitchRerun = "rerun_failed_check"
	SwitchReask = "reask_reviewers"
	SwitchAway  = "reach_when_away"
)

// SwitchDef is a switch as afm defines it: its words, and whether it is on
// before anyone sets it.
type SwitchDef struct {
	Name    string
	Label   string
	Means   string
	Default bool
}

// SwitchDefs are every switch, in the order the Setup screen shows them.
// A switch's default is afm's behaviour before the switch existed.
var SwitchDefs = []SwitchDef{
	{Name: SwitchMerge, Label: "Merge green, approved, mergeable pull requests",
		Means: "Your Claude session merges a pull request whose checks are green, that is approved and mergeable, " +
			"instead of putting it to you; afm itself never merges."},
	{Name: SwitchRerun, Label: "Re-run a failed check once before asking", Default: true,
		Means: "A check that fails where the branch's changes cannot have caused it is re-run once " +
			"before a builder is sent to fix it or you are asked."},
	{Name: SwitchReask, Label: "Ask reviewers again on a schedule",
		Means: "A pull request still waiting on review has its reviewers asked again each time the review wait passes, " +
			"not only the first time."},
	{Name: SwitchAway, Label: "Reach me through my Claude session when I am away",
		Means: "Your Claude session watching afm also sends each new thing that needs you to your phone, " +
			"so you hear of it away from this page."},
}

// SwitchDefOf is the switch named name; an unknown one wraps ErrNotFound.
func SwitchDefOf(name string) (SwitchDef, error) {
	i := slices.IndexFunc(SwitchDefs, func(d SwitchDef) bool { return d.Name == name })
	if i < 0 {
		return SwitchDef{}, fmt.Errorf("no switch is named %q: %w", name, ErrNotFound)
	}
	return SwitchDefs[i], nil
}

// Switch is d as it stands: on when set so, else at its default.
func (d SwitchDef) Switch(on, set bool, by string, at *time.Time) Switch {
	if !set {
		on, by, at = d.Default, "", nil
	}
	return Switch{Name: d.Name, Label: d.Label, Means: d.Means, On: on, Default: d.Default, By: by, At: at}
}

// Switch is one switch for what afm does without asking, and who last set
// it when; By and At are empty while it is at its default.
type Switch struct {
	Name    string     `json:"name"`
	Label   string     `json:"label"`
	Means   string     `json:"means"`
	On      bool       `json:"on"`
	Default bool       `json:"default"`
	By      string     `json:"by,omitempty"`
	At      *time.Time `json:"at,omitempty"`
}

// SetSwitchRequest turns a switch on or off.
type SetSwitchRequest struct {
	On *bool  `json:"on"`
	By string `json:"by,omitempty"`
}

// What a connection is to, and how it stands.
const (
	ConnTracker  = "tracker"
	ConnCodeHost = "code_host"
	ConnMCP      = "mcp"
	ConnClaude   = "claude"
	ConnServer   = "server"
	ConnUp       = "up"
	ConnDown     = "down"
)

// Connection is one thing afm's work reaches: the tracker, the code host,
// an MCP server the pack names, or the operator's Claude session. Fix
// says what to do while it is down.
type Connection struct {
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	Label     string    `json:"label"`
	State     string    `json:"state"`
	Detail    string    `json:"detail,omitempty"`
	Fix       string    `json:"fix,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

// InspectRepoRequest names a repository by its address: a URL, an
// scp-style git address, owner/name on GitHub, or a path on this machine.
type InspectRepoRequest struct {
	Address string `json:"address"`
}

// RepoInspection is what afm read from a repository for a new project,
// for the operator to confirm: the clone it keeps, its default branch,
// the checks its Makefile offers and its test setup. Notes say what could
// not be read.
type RepoInspection struct {
	Address     string   `json:"address"`
	Name        string   `json:"name"`
	GitHubRepo  string   `json:"github_repo"`
	Clone       string   `json:"clone"`
	Base        string   `json:"base"`
	Checks      []string `json:"checks"`
	TestCommand string   `json:"test_command,omitempty"`
	Compose     []string `json:"compose"`
	Recipe      string   `json:"recipe,omitempty"`
	Notes       []string `json:"notes"`
}

// Capacity is how much work this machine takes: the machine now, each
// project's builder limits, and every server's version and state.
type Capacity struct {
	Machine  MachineRoom     `json:"machine"`
	Projects []ProjectLimits `json:"projects"`
	Servers  []ServerState   `json:"servers"`
}

// MachineRoom is the machine as afm reads it, the limits a new agent must
// stay within, and whether one more would start now, with why not.
type MachineRoom struct {
	CPUs          int     `json:"cpus"`
	FreeMemoryMB  int64   `json:"free_memory_mb"`
	Load          float64 `json:"load"`
	LoadCap       float64 `json:"load_cap"`
	MemoryFloorMB int64   `json:"memory_floor_mb"`
	// CPUIdle is the percent of CPU idle, -1 when it cannot be read;
	// CPUIdleFloor the floor new agents are held under in place of LoadCap,
	// 0 for none, and CPUIdleFloorDefault whether that is the default.
	CPUIdle             float64 `json:"cpu_idle"`
	CPUIdleFloor        float64 `json:"cpu_idle_floor"`
	CPUIdleFloorDefault bool    `json:"cpu_idle_floor_default"`
	Room                bool    `json:"room"`
	Why                 string  `json:"why,omitempty"`
}

// ProjectLimits are the most agents of each role a project's runs start.
type ProjectLimits struct {
	Name      string `json:"name"`
	Builders  int    `json:"builders"`
	QA        int    `json:"qa"`
	Reviewers int    `json:"reviewers"`
	MaxAgents int    `json:"max_agents"`
	// The CPU idle floor the project's runs hold to, 0 for none, and
	// whether that is the default.
	CPUIdleFloor        float64 `json:"cpu_idle_floor"`
	CPUIdleFloorDefault bool    `json:"cpu_idle_floor_default"`
}

// ServerState is one of the operator's servers: this one, or another
// named in servers.toml, with its version when it answers.
type ServerState struct {
	Name    string `json:"name"`
	This    bool   `json:"this,omitempty"`
	State   string `json:"state"`
	Version string `json:"version,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// SetupBackend is a Backend that answers the Setup screen: the switches,
// the connections, a repo read for a new project, and capacity. The
// server keeps the last connection check and adds the servers.
type SetupBackend interface {
	Switches(ctx context.Context) ([]Switch, error)
	// SetSwitch keeps a switch; an unknown name wraps ErrNotFound.
	SetSwitch(ctx context.Context, name string, on bool, by string) (Switch, error)
	Connections(ctx context.Context) ([]Connection, error)
	InspectRepo(ctx context.Context, address string) (RepoInspection, error)
	Capacity(ctx context.Context) (Capacity, error)
}

// connEvery is how long a connection check stands before the next read
// checks again.
const connEvery = time.Minute

// connWatch keeps the last connection check, so the feed and the screen
// do not reach every service on each read.
type connWatch struct {
	mu      sync.Mutex
	conns   []Connection
	at      time.Time
	running chan struct{} // closed when the feed's check under way ends; nil when none is
	// down is when each down connection was first seen down. A check is
	// stamped anew each time, so its item says this instead: an item that
	// changed at every check would wake afm inbox --wait each minute.
	down map[string]time.Time
}

// keep holds a check's connections, minding when each down one went down.
// The caller holds c.mu.
func (c *connWatch) keep(conns []Connection) {
	down := map[string]time.Time{}
	for _, cn := range conns {
		if cn.State != ConnDown {
			continue
		}
		since, ok := c.down[cn.Name]
		if !ok {
			since = cn.CheckedAt
		}
		down[cn.Name] = since
	}
	c.conns, c.at, c.down = conns, time.Now(), down
}

// downSince is when the down connection name went down. The caller holds c.mu.
func (c *connWatch) downSince(name string) time.Time {
	return c.down[name]
}

func (s *Server) setupRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /switches", s.switches)
	mux.HandleFunc("GET /switches/servers", s.serverSwitches)
	mux.HandleFunc("PUT /switches/{name}", s.setSwitch)
	mux.HandleFunc("GET /connections", s.connections)
	mux.HandleFunc("POST /repos/inspect", s.inspectRepo)
	mux.HandleFunc("GET /capacity", s.capacity)
}

func (s *Server) setupBackend() (SetupBackend, error) {
	sb, ok := s.b.(SetupBackend)
	if !ok {
		return nil, fmt.Errorf("this server has no Setup screen: %w", ErrNotFound)
	}
	return sb, nil
}

func (s *Server) switches(w http.ResponseWriter, r *http.Request) {
	sb, err := s.setupBackend()
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	out, err := sb.Switches(r.Context())
	s.answer(w, orEmpty(out), err)
}

func (s *Server) setSwitch(w http.ResponseWriter, r *http.Request) {
	sb, err := s.setupBackend()
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	var req SetSwitchRequest
	if !decode(w, r, &req) {
		return
	}
	if req.On == nil {
		s.answer(w, nil, &FieldError{Field: "on", Reason: "say whether the switch is on"})
		return
	}
	sw, err := sb.SetSwitch(r.Context(), r.PathValue("name"), *req.On, who(r, req.By))
	s.answer(w, sw, err)
}

func (s *Server) connections(w http.ResponseWriter, r *http.Request) {
	sb, err := s.setupBackend()
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	out, err := s.conns.read(r.Context(), sb, r.URL.Query().Get("fresh") == "1")
	s.answer(w, orEmpty(out), err)
}

// read is the last check, checking again now when it is stale or fresh
// asks. The Setup screen reads this way.
func (c *connWatch) read(ctx context.Context, sb SetupBackend, fresh bool) ([]Connection, error) {
	c.mu.Lock()
	if !fresh && !c.at.IsZero() && time.Since(c.at) < connEvery {
		defer c.mu.Unlock()
		return slices.Clone(c.conns), nil
	}
	c.mu.Unlock()
	conns, err := sb.Connections(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the backend says what it was doing
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.keep(conns)
	return slices.Clone(conns), nil
}

// last is the last check for the feed, a down connection stamped with when
// it went down rather than when it was checked, starting one in the background
// when it is stale and waiting for one under way for at most setupWait,
// as the feed's setup checks do: a check reaches every service, so no feed
// read pays for it in full.
func (c *connWatch) last(ctx context.Context, sb SetupBackend, log func(error)) []Connection {
	c.mu.Lock()
	if c.running == nil && (c.at.IsZero() || time.Since(c.at) >= connEvery) {
		done := make(chan struct{})
		c.running = done
		bg := context.WithoutCancel(ctx)
		go func() {
			conns, err := sb.Connections(bg)
			c.mu.Lock()
			defer c.mu.Unlock()
			if err != nil {
				log(err)
			} else {
				c.keep(conns)
			}
			c.running = nil
			close(done)
		}()
	}
	running := c.running
	c.mu.Unlock()
	if running != nil {
		select {
		case <-running:
		case <-time.After(setupWait):
		case <-ctx.Done():
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := slices.Clone(c.conns)
	for i := range out {
		if out[i].State == ConnDown {
			out[i].CheckedAt = c.downSince(out[i].Name)
		}
	}
	return out
}

// connectionItems are this server's down connections as feed items of the
// kind v1 of the feed has for a server that does not answer, with no
// options: the Setup screen's Connections section checks them again.
func (s *Server) connectionItems(ctx context.Context) []FeedItem {
	sb, ok := s.b.(SetupBackend)
	if !ok {
		return nil
	}
	conns := s.conns.last(ctx, sb, func(err error) { s.cfg.Log.Warn("check the connections", "err", err) })
	var out []FeedItem
	for _, c := range conns {
		if c.State != ConnDown {
			continue
		}
		at := c.CheckedAt // when it went down: see last
		out = append(out, FeedItem{
			ID: FeedConnection + ":" + c.Name, Kind: FeedConnection, Title: c.Label + " does not answer",
			Why:     "work that needs it stops until it answers; Setup's Connections checks it again",
			Details: joinLines(c.Detail, c.Fix), Since: &at,
		})
	}
	return out
}

// joinLines joins the lines that are not empty.
func joinLines(lines ...string) string {
	return strings.Join(slices.DeleteFunc(lines, func(l string) bool { return l == "" }), "\n")
}

func (s *Server) inspectRepo(w http.ResponseWriter, r *http.Request) {
	sb, err := s.setupBackend()
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	var req InspectRepoRequest
	if !decode(w, r, &req) {
		return
	}
	out, err := sb.InspectRepo(r.Context(), req.Address)
	out.Checks, out.Compose, out.Notes = orEmpty(out.Checks), orEmpty(out.Compose), orEmpty(out.Notes)
	s.answer(w, out, err)
}

func (s *Server) capacity(w http.ResponseWriter, r *http.Request) {
	sb, err := s.setupBackend()
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	out, err := sb.Capacity(r.Context())
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	out.Projects = orEmpty(out.Projects)
	out.Servers = s.serverStates(r.Context())
	writeJSON(w, http.StatusOK, out)
}

// serverStates are this server, then every peer in parallel, each with its
// version when it answers.
func (s *Server) serverStates(ctx context.Context) []ServerState {
	out := []ServerState{{Name: s.cfg.Server, This: true, State: ConnUp, Version: s.cfg.Version}}
	if s.cfg.Peers == nil {
		return out
	}
	peers := s.cfg.Peers(ctx)
	states := make([]ServerState, len(peers))
	var wg sync.WaitGroup
	for i, p := range peers {
		wg.Go(func() { states[i] = peerState(ctx, p) })
	}
	wg.Wait()
	return append(out, states...)
}

func peerState(ctx context.Context, p FeedPeer) ServerState {
	err := p.Err
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, peerTimeout)
		defer cancel()
		var info ServerInfo
		if info, err = p.Client.Server(ctx); err == nil {
			return ServerState{Name: p.Name, State: ConnUp, Version: info.Version}
		}
	}
	return ServerState{Name: p.Name, State: ConnDown, Detail: fmt.Sprintf("%v. Start it with afm start %s.", err, p.Name)}
}

// Switches are every switch for what afm does without asking.
func (c *Client) Switches(ctx context.Context) ([]Switch, error) {
	var out []Switch
	return out, c.do(ctx, http.MethodGet, "/switches", nil, nil, &out)
}

// SetSwitch turns a switch on or off.
func (c *Client) SetSwitch(ctx context.Context, name string, on bool, by string) (Switch, error) {
	var out Switch
	return out, c.do(ctx, http.MethodPut, "/switches/"+url.PathEscape(name), nil, SetSwitchRequest{On: &on, By: by}, &out)
}

// Connections are this server's connections, checked now when fresh.
func (c *Client) Connections(ctx context.Context, fresh bool) ([]Connection, error) {
	var q url.Values
	if fresh {
		q = url.Values{"fresh": {"1"}}
	}
	var out []Connection
	return out, c.do(ctx, http.MethodGet, "/connections", q, nil, &out)
}

// InspectRepo reads a repository for a new project.
func (c *Client) InspectRepo(ctx context.Context, address string) (RepoInspection, error) {
	var out RepoInspection
	return out, c.do(ctx, http.MethodPost, "/repos/inspect", nil, InspectRepoRequest{Address: address}, &out)
}

// Capacity is the machine, the projects' limits and the servers.
func (c *Client) Capacity(ctx context.Context) (Capacity, error) {
	var out Capacity
	return out, c.do(ctx, http.MethodGet, "/capacity", nil, nil, &out)
}
