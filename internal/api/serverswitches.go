package api

import (
	"context"
	"net/http"
	"sync"
)

// ServerSwitches are one server's switches for what afm does without
// asking. Server is "" for this server, as the feed names its
// own items; Error says why a server named in servers.toml could not be
// read, and then Switches is empty.
type ServerSwitches struct {
	Server   string   `json:"server"`
	This     bool     `json:"this,omitempty"`
	Switches []Switch `json:"switches"`
	Error    string   `json:"error,omitempty"`
}

// serverSwitches answers GET /switches/servers: this server's switches,
// then each named server's. The operator's Claude session reads them with
// the feed, so for each server's items it knows whether it merges without
// asking and whether it reaches the operator when away
// (docs/operator-session.md).
func (s *Server) serverSwitches(w http.ResponseWriter, r *http.Request) {
	sb, err := s.setupBackend()
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	own, err := sb.Switches(r.Context())
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	out := []ServerSwitches{{This: true, Switches: orEmpty(own)}}
	if s.cfg.Peers != nil {
		out = append(out, peerSwitches(r.Context(), s.cfg.Peers(r.Context()))...)
	}
	s.answer(w, out, nil)
}

// peerSwitches reads each peer's switches at once, each within the peer
// timeout, so one server down holds up none of the rest.
func peerSwitches(ctx context.Context, peers []FeedPeer) []ServerSwitches {
	out := make([]ServerSwitches, len(peers))
	var wg sync.WaitGroup
	for i, p := range peers {
		wg.Go(func() { out[i] = onePeerSwitches(ctx, p) })
	}
	wg.Wait()
	return out
}

func onePeerSwitches(ctx context.Context, p FeedPeer) ServerSwitches {
	out := ServerSwitches{Server: p.Name, Switches: []Switch{}}
	err := p.Err
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, peerTimeout)
		defer cancel()
		var sw []Switch
		if sw, err = p.Client.Switches(ctx); err == nil {
			out.Switches = orEmpty(sw)
			return out
		}
	}
	out.Error = err.Error()
	return out
}

// ServerSwitches reads every server's switches, this server's first.
func (c *Client) ServerSwitches(ctx context.Context) ([]ServerSwitches, error) {
	var out []ServerSwitches
	return out, c.do(ctx, http.MethodGet, "/switches/servers", nil, nil, &out)
}
