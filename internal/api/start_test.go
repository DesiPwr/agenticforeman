package api

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
)

// startBackend keeps a project per team and knows some epics, recording
// the work it starts as "plan <keys> on <project> by <by>", "build <epic>"
// and "follow <epic> <path>".
type startBackend struct {
	*fakeBackend
	teams map[string]string // project name: the tracker team it tracks
	epics map[string]bool   // epic key: whether it can build
	mu    sync.Mutex
	did   []string
}

func newStartBackend(teams map[string]string, epics map[string]bool) *startBackend {
	return &startBackend{fakeBackend: &fakeBackend{}, teams: teams, epics: epics}
}

func (b *startBackend) project(name string) Project {
	return Project{Name: name, Options: RunOptions{Team: b.teams[name], GitHubRepo: "acme/" + name}}
}

func (b *startBackend) Projects(context.Context) ([]Project, error) {
	var out []Project
	for _, name := range slices.Sorted(maps.Keys(b.teams)) {
		out = append(out, b.project(name))
	}
	return out, nil
}

func (b *startBackend) Project(_ context.Context, name string) (Project, error) {
	if _, ok := b.teams[name]; !ok {
		return Project{}, fmt.Errorf("project %s: %w", name, ErrNotFound)
	}
	return b.project(name), nil
}

func (b *startBackend) note(s string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.did = append(b.did, s)
}

func (b *startBackend) done() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.did)
}

func (b *startBackend) Plan(_ context.Context, o PlanOptions) (PlanResult, error) {
	b.note(fmt.Sprintf("plan %s on %s by %s", strings.Join(o.Tickets, ","), o.ProjectName, o.By))
	return PlanResult{Text: "the plan"}, nil
}

func (b *startBackend) Epics(context.Context) ([]EpicRow, error) {
	var out []EpicRow
	for _, k := range slices.Sorted(maps.Keys(b.epics)) {
		out = append(out, EpicRow{Epic: k})
	}
	return out, nil
}

func (b *startBackend) Epic(_ context.Context, key string) (Epic, error) {
	can, ok := b.epics[key]
	if !ok {
		return Epic{}, fmt.Errorf("epic %s: %w", key, ErrNotFound)
	}
	return Epic{EpicRow: EpicRow{Epic: key, Stage: EpicDraftsReady}, EpicBuildState: EpicBuildState{CanBuild: can}}, nil
}

func (b *startBackend) BuildEpic(_ context.Context, key string, _ EpicBuildOptions) (Epic, error) {
	b.note("build " + key)
	return Epic{EpicRow: EpicRow{Epic: key}}, nil
}

func (b *startBackend) StartEpic(_ context.Context, r EpicRequest) (Epic, error) {
	b.note("follow " + r.Epic + " " + r.Path)
	return Epic{EpicRow: EpicRow{Epic: r.Epic}}, nil
}

// startServers are this server, "own", keeping the SHOP team, and a peer,
// "team", keeping DEV and knowing epic DEV-10 (buildable) and DEV-20 (not
// yet); "gone" is a named server that does not answer.
func startServers(t *testing.T) (*Client, *startBackend, *startBackend) {
	t.Helper()
	peer := newStartBackend(map[string]string{"widgets": "DEV"}, map[string]bool{"DEV-10": true, "DEV-20": false})
	peerClient := newFeedServer(t, peer, ServerConfig{Server: "team"})
	gone, err := NewClient("http://127.0.0.1:1", testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	own := newStartBackend(map[string]string{"shop": "SHOP"}, map[string]bool{"SHOP-1": true})
	c := newFeedServer(t, own, ServerConfig{Server: "own", Peers: func(context.Context) []FeedPeer {
		return []FeedPeer{{Name: "gone", Client: gone}, {Name: "notoken", Err: errors.New("no token file")}, {Name: "team", Client: peerClient}}
	}})
	return c, own, peer
}

// afm picks the server whose kept project tracks the keys' team, this one
// first, and starts the work there; keys no server keeps are planned here.
func TestStartPicksTheServerThatKeepsTheTeam(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		req       StartRequest
		server    string
		result    string
		own, peer []string
	}{
		{name: "keys kept here", req: StartRequest{Tickets: []string{"SHOP-3", "SHOP-4"}}, server: "own",
			result: "Planned SHOP-3, SHOP-4", own: []string{"plan SHOP-3,SHOP-4 on shop by ann"}},
		{name: "keys a peer keeps", req: StartRequest{Tickets: []string{"dev-3"}}, server: "team",
			result: "Planned DEV-3", peer: []string{"plan DEV-3 on widgets by ann"}},
		{name: "keys no server keeps", req: StartRequest{Tickets: []string{"ZED-1"}}, server: "own",
			result: "Planned ZED-1", own: []string{"plan ZED-1 on shop by ann"}},
		{name: "an epic a peer keeps", req: StartRequest{Epic: "DEV-10"}, server: "team",
			result: "Planning DEV-10's tickets", peer: []string{"build DEV-10"}},
		{name: "a key that is no epic is a ticket", req: StartRequest{Epic: "DEV-11"}, server: "team",
			result: "Planned DEV-11", peer: []string{"plan DEV-11 on widgets by ann"}},
		{name: "an epic that cannot build yet", req: StartRequest{Epic: "DEV-20"}, server: "team",
			result: "DEV-20 cannot build yet: it is drafts ready"},
		{name: "a document followed as its epic", req: StartRequest{Epic: "DEV-30", Path: "/docs/prd.md"}, server: "team",
			result: "Following /docs/prd.md as DEV-30", peer: []string{"follow DEV-30 /docs/prd.md"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, own, peer := startServers(t)
			tc.req.By = "ann"
			got, err := c.Start(t.Context(), tc.req)
			if err != nil {
				t.Fatal(err)
			}
			if got.Server != tc.server || !strings.HasPrefix(got.Result, tc.result) {
				t.Errorf("start = %+v; want it on %s saying %q", got, tc.server, tc.result)
			}
			if !slices.Equal(own.done(), tc.own) || !slices.Equal(peer.done(), tc.peer) {
				t.Errorf("own did %q, peer did %q; want %q and %q", own.done(), peer.done(), tc.own, tc.peer)
			}
		})
	}
}

func TestStartRefusesWhatItCannotStart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		req  StartRequest
		want string
	}{
		{name: "nothing", req: StartRequest{}, want: "give ticket keys, an epic key or a requirements document link"},
		{name: "a link with no epic", req: StartRequest{Path: "/docs/prd.md"}, want: "a document link needs the key of the epic it is for: add the epic key"},
		{name: "a key of no shape", req: StartRequest{Tickets: []string{"not a key"}}, want: "not a key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, own, peer := startServers(t)
			_, err := c.Start(t.Context(), tc.req)
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("start = %v; want it refused saying %q", err, tc.want)
			}
			if len(own.done())+len(peer.done()) != 0 {
				t.Errorf("own did %q, peer did %q; want nothing started", own.done(), peer.done())
			}
		})
	}
}
