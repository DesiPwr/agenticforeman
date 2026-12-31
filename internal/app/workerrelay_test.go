package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// roundTrip is a transport that answers with f.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The relay forwards a machine's routes only, and only for a caller holding
// its token.
func TestTheRelayServesThisMachinesAgentsOnly(t *testing.T) {
	ctx := context.Background()
	var forwarded []string
	base, tokenFile, stop, err := startLinkRelay(ctx, roundTrip(func(r *http.Request) (*http.Response, error) {
		forwarded = append(forwarded, r.URL.String()+" "+r.Header.Get("Authorization"))
		return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody, Header: http.Header{}}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	token, err := os.ReadFile(tokenFile) //nolint:gosec // the relay's own file
	if err != nil {
		t.Fatal(err)
	}
	good := "Bearer " + strings.TrimSpace(string(token))
	for _, c := range []struct {
		path, auth string
		want       int
	}{
		{"/workers/cat/hub", good, http.StatusNoContent},
		{"/workers/cat/hub", "Bearer no", http.StatusForbidden},
		{"/runs", good, http.StatusForbidden},
	} {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+c.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", c.auth)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != c.want {
			t.Errorf("%s as %q = %d; want %d", c.path, c.auth, res.StatusCode, c.want)
		}
	}
	if len(forwarded) != 1 || forwarded[0] != "https://conductor/workers/cat/hub " {
		t.Errorf("forwarded %q; want the one hub call, its token left behind", forwarded)
	}
}

// A connected worker's in-stack checks wait in the conductor's check queue,
// so the link serves the queue's routes.
func TestTheLinkServesTheCheckQueue(t *testing.T) {
	b := newBackend(nil, backendConfig{})
	h := api.MachineHandler(nil, b, func(*http.Request) (string, bool) { return "cat", true }, nil)
	for _, path := range []string{"/workers/cat/checks/admit", "/workers/cat/checks/done"} {
		body, err := workerproto.Encode(&workerproto.PushRequest{Lease: "L1", Ticket: "DEV-7", Branch: "b"})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodPost, path, strings.NewReader(string(body))))
		// The wrong kind of message is refused: the route is there.
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s; want it served", path, w.Code, w.Body)
		}
	}
}
