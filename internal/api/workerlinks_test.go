package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// fakeLinks is a conductor with one worker on the VPN.
type fakeLinks struct{}

var annLink = link.Link{
	Machine: "ann-mbp", State: "online", Addresses: []string{"100.70.1.2:0"}, Route: "100.64.0.9:7443", Kind: link.KindVPN,
	Why: "100.64.0.9:7443 over the VPN answered in 30ms, the only route that works", AFMVersion: "v1.2.0", PackVersion: "abc",
	Conductor: link.Versions{AFM: "v1.2.0", Pack: "abc"}, Work: true,
}

func (fakeLinks) Links(context.Context) (WorkerLinkList, error) {
	return WorkerLinkList{Listening: true, Addresses: []string{"100.64.0.9:7443"}, Fingerprint: "SHA256:c",
		Firewall: "this machine's firewall would block workers", Conductor: annLink.Conductor, Machines: []link.Link{annLink}}, nil
}

func (fakeLinks) Link(_ context.Context, name string) (link.Link, error) {
	if name != "ann-mbp" {
		return link.Link{}, fmt.Errorf("read machine %s: %w", name, store.ErrNotFound)
	}
	return annLink, nil
}

func newLinksServer(t *testing.T, l WorkerLinks) *httptest.Server {
	t.Helper()
	s, err := NewServer(&fakeBackend{}, ServerConfig{Token: testToken, Poll: 5 * time.Millisecond, WorkerLinks: l})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func TestAWorkersLinkIsShownWithItsRouteWhyAndVersions(t *testing.T) {
	t.Parallel()
	ts := newLinksServer(t, fakeLinks{})
	got := call(t, ts, "GET", "/workers/ann-mbp/link", "")
	if got.code != http.StatusOK {
		t.Fatalf("status %d: %s", got.code, got.body)
	}
	var l link.Link
	if err := json.Unmarshal([]byte(got.body), &l); err != nil {
		t.Fatal(err)
	}
	if l.Route != annLink.Route || l.Why != annLink.Why || l.Kind != link.KindVPN || l.AFMVersion != "v1.2.0" || l.PackVersion != "abc" {
		t.Errorf("link %+v, want %+v", l, annLink)
	}
	if got := call(t, ts, "GET", "/workers/ghost/link", ""); got.code != http.StatusNotFound {
		t.Errorf("an unknown machine: status %d, want 404", got.code)
	}
	list := call(t, ts, "GET", "/workers/links", "")
	var ll WorkerLinkList
	if err := json.Unmarshal([]byte(list.body), &ll); err != nil {
		t.Fatalf("%s: %v", list.body, err)
	}
	if !ll.Listening || ll.Firewall == "" || len(ll.Machines) != 1 || ll.Machines[0].Machine != "ann-mbp" {
		t.Errorf("links %+v", ll)
	}
	if refused := send(t, ts, "GET", "/workers/links", "", ""); refused.code != http.StatusUnauthorized {
		t.Errorf("without the token: status %d, want 401", refused.code)
	}
}

// failingLinks cannot read the machines.
type failingLinks struct{}

func (failingLinks) Links(context.Context) (WorkerLinkList, error) {
	return WorkerLinkList{}, errors.New("the store is gone")
}

func (failingLinks) Link(context.Context, string) (link.Link, error) {
	return link.Link{}, errors.New("the store is gone")
}

func TestWorkerLinksSayWhenTheyCannotBeRead(t *testing.T) {
	t.Parallel()
	ts := newLinksServer(t, failingLinks{})
	for _, path := range []string{"/workers/links", "/workers/ann-mbp/link"} {
		if got := call(t, ts, "GET", path, ""); got.code != http.StatusInternalServerError {
			t.Errorf("%s: status %d, want 500", path, got.code)
		}
	}
	none := newLinksServer(t, nil)
	if got := call(t, none, "GET", "/workers/links", ""); got.code != http.StatusOK || got.body == "" {
		t.Errorf("a server with no links: %d %s", got.code, got.body)
	}
}
