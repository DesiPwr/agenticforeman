package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// serverCall makes /servers/<name>/<path> on the named server as its own
// call /<path>, with that server's token, and answers with its answer as
// it arrives, so a page signed in here reads and acts on another server's
// ticket, its event stream included. The call was let through here first:
// a browser's change carries this page's header. This server's own name
// is its own call, so a page need not know which server it is on.
func (s *Server) serverCall(own *http.ServeMux, w http.ResponseWriter, r *http.Request) {
	name, path := r.PathValue("name"), "/"+r.PathValue("path")
	if strings.HasPrefix(path, "/servers/") {
		s.answer(w, nil, fmt.Errorf("a server call names one server: %w", ErrNotFound))
		return
	}
	if !servesAPI(own, r.Method, path) {
		s.answer(w, nil, fmt.Errorf("%s %s is not an afm API call: %w", r.Method, path, ErrNotFound))
		return
	}
	if !s.remote(name) {
		local := r.Clone(r.Context())
		local.URL.Path, local.URL.RawPath = path, ""
		own.ServeHTTP(w, local)
		return
	}
	p, err := s.peer(r.Context(), name)
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	if p.Err != nil {
		writeJSON(w, http.StatusBadGateway, errorResponse{Error: fmt.Sprintf("server %s cannot be called: %v", p.Name, p.Err)})
		return
	}
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	resp, err := p.Client.forward(r.Context(), r.Method, path, r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, errorResponse{Error: err.Error()})
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	copyFlushing(w, resp.Body)
}

// servesAPI says whether the API routes serve method and path. Only those
// are sent on: the sign-in routes and the page sit in front of the API, and
// a browser signed in here must not reach them on another server with that
// server's token (minting a sign-in link there is for afm's own commands).
// The mux judges a path with ".." by where it lands, so that cannot step
// out of the API either.
func servesAPI(api *http.ServeMux, method, p string) bool {
	_, pattern := api.Handler(&http.Request{Method: method, URL: &url.URL{Path: p}})
	return pattern != ""
}

// copyFlushing copies body to w, flushing after each read, so an event
// stream arrives as it is written.
func copyFlushing(w http.ResponseWriter, body io.Reader) {
	f, _ := w.(http.Flusher)
	buf := make([]byte, 32*1024)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if f != nil {
				f.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

// forward makes one call to path, query included, with c's token, and
// returns the answer whatever its status, for a caller that passes it on.
func (c *Client) forward(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	if !strings.HasPrefix(path, "/") {
		return nil, errors.New("api: a path starts with /")
	}
	// G704: the address is the operator's own afm server, named in their
	// servers.toml; the path is one of its routes.
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body) //nolint:gosec // G704: see above
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil && body != http.NoBody {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req) //nolint:gosec // G704: the operator's own afm server, as above
	if err != nil {
		return nil, fmt.Errorf("no afm API answered at %s: %w", c.base, err)
	}
	return resp, nil
}
