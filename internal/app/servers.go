package app

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/servers"
)

// probeTimeout is how long asking a named server whether it is up may take:
// it is on this machine, so one that has not answered by then is not there.
const probeTimeout = 700 * time.Millisecond

// named fills the options afm serve --server was not given from that
// server's entry in servers.toml, and returns its environment file. With no
// server named the options are unchanged.
func named(o cli.ServeOptions, home string) (cli.ServeOptions, string, error) {
	if o.Server == "" {
		return o, "", nil
	}
	list, err := servers.Load(servers.Path(home), home)
	if err != nil {
		return o, "", err //nolint:wrapcheck // the error names the file
	}
	s, err := list.Find(o.Server)
	if err != nil {
		return o, "", err //nolint:wrapcheck // the error lists the known servers
	}
	o.Addr = cmp.Or(o.Addr, s.Addr)
	o.Store = cmp.Or(o.Store, s.Store)
	o.TokenFile = cmp.Or(o.TokenFile, s.TokenFile)
	o.Pack = cmp.Or(o.Pack, s.Pack)
	o.Name = cmp.Or(o.Name, s.Name)
	o.FollowEvery = cmp.Or(o.FollowEvery, s.FollowEvery)
	o.PlanAge = cmp.Or(o.PlanAge, s.PlanAge)
	return o, s.EnvFile, nil
}

// loadEnv sets each key in a named server's environment file. The file is
// that server's, so its values win over the shell's: a team server needs
// the team's tracker key even when started from a personal shell.
func loadEnv(path string, setenv func(k, v string) error) error {
	pairs, err := servers.ReadEnvFile(path)
	if err != nil {
		return err //nolint:wrapcheck // the error names the file
	}
	for _, p := range pairs {
		if err := setenv(p[0], p[1]); err != nil {
			return fmt.Errorf("set %s from %s: %w", p[0], path, err)
		}
	}
	return nil
}

// up reports whether something answers HTTP at addr. Without a token an afm
// server answers 401, which is still an answer.
func up(ctx context.Context, hc *http.Client, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/server", nil)
	if err != nil {
		return fmt.Errorf("ask %s: %w", addr, err)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("no answer at %s: %w", addr, err)
	}
	_ = resp.Body.Close()
	return nil
}

// otherServers returns what lists, for the UI's header, the named servers
// other than the one at self that are up. servers.toml is read on each
// call, so a server named after this one started still shows. A file that
// cannot be read lists none: the header is no place for its error.
func otherServers(home, self string, hc *http.Client) func(ctx context.Context) []api.ServerLink {
	hc = cmp.Or(hc, http.DefaultClient)
	return func(ctx context.Context) []api.ServerLink {
		list, err := servers.Load(servers.Path(home), home)
		if err != nil {
			return nil
		}
		live := make([]bool, len(list))
		var wg sync.WaitGroup
		for i, s := range list {
			if s.Addr == self {
				continue
			}
			wg.Go(func() { live[i] = up(ctx, hc, s.Addr) == nil })
		}
		wg.Wait()
		var links []api.ServerLink
		for i, s := range list {
			if live[i] {
				links = append(links, api.ServerLink{Name: s.Name, UI: "http://" + s.Addr + "/"})
			}
		}
		return links
	}
}

// feedPeers returns what lists, for the operator feed, every named server
// but the one at self, each with a client of its API, or why it has none.
// They are not probed: reading each one's feed is the probe, and one that
// does not answer is an item of the feed. servers.toml is read on each
// call; one that cannot be read lists none.
func feedPeers(home, self string) func(ctx context.Context) []api.FeedPeer {
	return func(context.Context) []api.FeedPeer {
		list, err := servers.Load(servers.Path(home), home)
		if err != nil {
			return nil
		}
		var out []api.FeedPeer
		for _, s := range list {
			if s.Addr == self {
				continue
			}
			p := api.FeedPeer{Name: s.Name}
			if p.Err = loopback(s.Addr); p.Err == nil {
				p.Client, p.Err = peerClient(s)
			}
			out = append(out, p)
		}
		return out
	}
}

func peerClient(s servers.Server) (*api.Client, error) {
	tok, err := api.ReadToken(s.TokenFile)
	if err != nil {
		return nil, err //nolint:wrapcheck // token errors name the file
	}
	return api.NewClient("http://"+s.Addr, tok, nil) //nolint:wrapcheck // as above
}

// Servers does afm servers with the operator's ~/.afm/servers.toml.
func Servers(ctx context.Context) ([]cli.ServerState, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find home directory: %w", err)
	}
	return serverStates(ctx, home)
}

// serverStates asks each named server whether it is up and, with its
// token, which version it runs.
func serverStates(ctx context.Context, home string) ([]cli.ServerState, error) {
	list, err := servers.Load(servers.Path(home), home)
	if err != nil {
		return nil, err //nolint:wrapcheck // the error names the file
	}
	states := make([]cli.ServerState, len(list))
	var wg sync.WaitGroup
	for i, s := range list {
		wg.Go(func() { states[i] = serverState(ctx, s, home) })
	}
	wg.Wait()
	return states, nil
}

func serverState(ctx context.Context, s servers.Server, home string) cli.ServerState {
	st := cli.ServerState{Name: s.Name, Addr: s.Addr, Channel: s.ChannelName()}
	if err := up(ctx, http.DefaultClient, s.Addr); err != nil {
		st.Why = err.Error()
		// What it would run when started, so a proven server's place
		// behind the latest ones shows while it is down too.
		st.Version = binVersion(ctx, s.Binary(home))
		return st
	}
	st.Up = true
	info, err := version(ctx, s)
	if err != nil {
		st.Why = err.Error()
		return st
	}
	st.Version = info.Version
	return st
}

func version(ctx context.Context, s servers.Server) (api.ServerInfo, error) {
	tok, err := api.ReadToken(s.TokenFile)
	if err != nil {
		return api.ServerInfo{}, err //nolint:wrapcheck // token errors name the file
	}
	c, err := api.NewClient("http://"+s.Addr, tok, nil)
	if err != nil {
		return api.ServerInfo{}, err //nolint:wrapcheck // as above
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	return c.Server(ctx) //nolint:wrapcheck // the client's errors name the call
}
