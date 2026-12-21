package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// StartRequest is + Start work: ticket keys, an epic key, or a
// requirements document with the key of the epic it is for. A key that is
// no epic's is planned as a ticket. By is who asks.
type StartRequest struct {
	Tickets []string `json:"tickets,omitempty"`
	Epic    string   `json:"epic,omitempty"`
	Path    string   `json:"path,omitempty"`
	By      string   `json:"by,omitempty"`
}

// StartResult is the work afm started: the server it picked, by its name
// (this server's own, "" for one started without --server), the epic it
// started or read, and what it did, in words.
type StartResult struct {
	Server string `json:"server"`
	Epic   string `json:"epic,omitempty"`
	Result string `json:"result"`
}

// Start asks the server to start work on whichever server keeps it.
func (c *Client) Start(ctx context.Context, r StartRequest) (StartResult, error) {
	var out StartResult
	return out, c.do(ctx, http.MethodPost, "/start", nil, r, &out)
}

// starter is what starting work needs of a server: this one's backend, or
// another's client, which take the same calls.
type starter interface {
	Projects(ctx context.Context) ([]Project, error)
	Plan(ctx context.Context, o PlanOptions) (PlanResult, error)
	Epic(ctx context.Context, epic string) (Epic, error)
	BuildEpic(ctx context.Context, epic string, o EpicBuildOptions) (Epic, error)
	StartEpic(ctx context.Context, r EpicRequest) (Epic, error)
}

// picked is the server work starts on, and its kept project that tracks
// the work's team, if any.
type picked struct {
	name    string
	on      starter
	project *Project
}

func (s *Server) startRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /start", s.start)
}

// start picks the server that keeps a project tracking the keys' team,
// this one first, then each other named server, and starts the work there
// as POST /plans, /epics or /epics/{epic}/build would. Work no server keeps
// starts here.
func (s *Server) start(w http.ResponseWriter, r *http.Request) {
	var o StartRequest
	if !decode(w, r, &o) {
		return
	}
	o.By = who(r, o.By)
	keys, err := checkStart(&o)
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	p, err := s.pick(r.Context(), teamOf(keys[0]))
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	res, err := startOn(r.Context(), p, o)
	res.Server = p.name
	s.answer(w, res, err)
}

var startKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*-[0-9]+$`)

// checkStart refuses a request that names nothing, a document with no
// epic, or a key of no ticket's shape, and gives the keys upper-cased.
func checkStart(o *StartRequest) ([]string, error) {
	o.Epic, o.Path = strings.ToUpper(strings.TrimSpace(o.Epic)), strings.TrimSpace(o.Path)
	if o.Path != "" && o.Epic == "" {
		// A document always comes with its epic's key: afm makes no epic in
		// the tracker.
		return nil, fmt.Errorf("a document link needs the key of the epic it is for: add the epic key, such as DEV-1 /docs/prd.md: %w", ErrInvalid)
	}
	keys := append([]string{}, o.Tickets...)
	if o.Epic != "" {
		keys = append(keys, o.Epic)
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("give ticket keys, an epic key or a requirements document link: %w", ErrInvalid)
	}
	for i, k := range keys {
		k = strings.ToUpper(strings.TrimSpace(k))
		if !startKey.MatchString(k) {
			return nil, fmt.Errorf("%q is not a ticket key, such as DEV-1: %w", keys[i], ErrInvalid)
		}
		keys[i] = k
	}
	o.Tickets = keys[:len(o.Tickets)]
	return keys, nil
}

func teamOf(key string) string {
	team, _, _ := strings.Cut(key, "-")
	return team
}

// pick is the server whose kept project tracks team: this one's first,
// then each other named server's that answers in time. None keeping it
// picks this one, with its first kept project.
func (s *Server) pick(ctx context.Context, team string) (picked, error) {
	here := picked{name: s.cfg.Server, on: localStarter{s}}
	own, err := s.b.Projects(ctx)
	if err != nil {
		return picked{}, fmt.Errorf("read this server's projects: %w", err)
	}
	if p := tracking(own, team); p != nil {
		here.project = p
		return here, nil
	}
	if s.cfg.Peers != nil {
		for _, peer := range s.cfg.Peers(ctx) {
			if p := peerTracking(ctx, peer, team); p != nil {
				return picked{name: peer.Name, on: peer.Client, project: p}, nil
			}
		}
	}
	if len(own) > 0 {
		here.project = &own[0]
	}
	return here, nil
}

// peerTracking is peer's kept project that tracks team, nil when it has
// none or does not answer in time: it is then passed over.
func peerTracking(ctx context.Context, peer FeedPeer, team string) *Project {
	if peer.Client == nil || peer.Err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, peerTimeout)
	defer cancel()
	ps, err := peer.Client.Projects(ctx)
	if err != nil {
		return nil
	}
	return tracking(ps, team)
}

func tracking(ps []Project, team string) *Project {
	for i := range ps {
		if strings.EqualFold(ps[i].Options.Team, team) {
			return &ps[i]
		}
	}
	return nil
}

// startOn starts o on p: a document followed as its epic, a known epic's
// tickets planned, or the keys planned on p's project. Every plan then
// waits for a person's approval.
func startOn(ctx context.Context, p picked, o StartRequest) (StartResult, error) {
	if o.Path != "" {
		if _, err := p.on.StartEpic(ctx, EpicRequest{Epic: o.Epic, Path: o.Path, By: o.By}); err != nil {
			return StartResult{}, fmt.Errorf("follow %s as %s: %w", o.Path, o.Epic, err)
		}
		return StartResult{Epic: o.Epic, Result: fmt.Sprintf("Following %s as %s: afm reads it, and its drafts wait on you here.", o.Path, o.Epic)}, nil
	}
	if o.Epic != "" && len(o.Tickets) == 0 {
		res, isEpic, err := buildEpic(ctx, p, o)
		if err != nil || isEpic {
			return res, err
		}
		o.Tickets = []string{o.Epic}
	}
	return planKeys(ctx, p, o)
}

// buildEpic plans a known epic's tickets, or says why it cannot build yet;
// isEpic is false for a key that is no epic's.
func buildEpic(ctx context.Context, p picked, o StartRequest) (StartResult, bool, error) {
	e, err := p.on.Epic(ctx, o.Epic)
	if errors.Is(err, ErrNotFound) {
		return StartResult{}, false, nil
	}
	if err != nil {
		return StartResult{}, true, fmt.Errorf("read epic %s: %w", o.Epic, err)
	}
	// An epic builds only once every draft is created and nothing of it
	// plans or builds; asking before then would only be refused.
	if !e.CanBuild {
		return StartResult{Epic: o.Epic, Result: fmt.Sprintf("%s cannot build yet: it is %s. Its page says what it waits on.", o.Epic, e.Stage)}, true, nil
	}
	if _, err := p.on.BuildEpic(ctx, o.Epic, EpicBuildOptions{By: o.By}); err != nil {
		return StartResult{}, true, fmt.Errorf("build epic %s: %w", o.Epic, err)
	}
	return StartResult{Epic: o.Epic, Result: fmt.Sprintf("Planning %s's tickets: the plan waits on you here.", o.Epic)}, true, nil
}

// planKeys plans the keys on p's project; the planner then puts each
// ticket in its own repo.
func planKeys(ctx context.Context, p picked, o StartRequest) (StartResult, error) {
	if p.project == nil {
		return StartResult{}, fmt.Errorf("no kept project to plan on yet: add one under Projects: %w", ErrConflict)
	}
	name := p.project.Name
	plan := PlanOptions{Mode: "make", ProjectName: name, Tickets: o.Tickets, Run: &RunOptions{ProjectName: name}, By: o.By}
	if _, err := p.on.Plan(ctx, plan); err != nil {
		return StartResult{}, fmt.Errorf("plan %s: %w", strings.Join(o.Tickets, ", "), err)
	}
	return StartResult{Result: fmt.Sprintf("Planned %s: the plan waits on you here.", strings.Join(o.Tickets, ", "))}, nil
}

// localStarter starts work on this server through the same steps as its
// own routes: a plan's project and defaults filled in, a document's path
// checked.
type localStarter struct{ s *Server }

func (l localStarter) Projects(ctx context.Context) ([]Project, error) {
	return l.s.b.Projects(ctx) //nolint:wrapcheck // the backend says what failed
}

func (l localStarter) Epic(ctx context.Context, epic string) (Epic, error) {
	return l.s.b.Epic(ctx, epic) //nolint:wrapcheck // as above
}

func (l localStarter) BuildEpic(ctx context.Context, epic string, o EpicBuildOptions) (Epic, error) {
	return l.s.b.BuildEpic(ctx, epic, o) //nolint:wrapcheck // as above
}

func (l localStarter) StartEpic(ctx context.Context, r EpicRequest) (Epic, error) {
	if err := checkEpic(r); err != nil {
		return Epic{}, fmt.Errorf("%w: %w", err, ErrInvalid)
	}
	return l.s.b.StartEpic(ctx, r) //nolint:wrapcheck // as above
}

// Plan is POST /plans's steps for a plan made here.
func (l localStarter) Plan(ctx context.Context, o PlanOptions) (PlanResult, error) {
	if o.ProjectName != "" {
		p, err := l.s.b.Project(ctx, o.ProjectName)
		if err != nil {
			return PlanResult{}, err //nolint:wrapcheck // as above
		}
		o = o.WithProject(p)
	}
	o = o.WithDefaults()
	if err := CheckBuilderAllow(o.BuilderAllow); err != nil {
		return PlanResult{}, fmt.Errorf("plan option --builder-allow %w: %w", err, ErrInvalid)
	}
	var err error
	if o.Tickets, err = CleanTickets(o.Tickets); err != nil {
		return PlanResult{}, fmt.Errorf("plan option %w", err)
	}
	return l.s.b.Plan(ctx, o) //nolint:wrapcheck // as above
}
