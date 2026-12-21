package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/intake"
)

func (f *fakeBackend) IntakeDraft(_ context.Context, id int64, r IntakeDraftRequest) (IntakeDraft, error) {
	return IntakeDraft{ID: id, Dir: "/afm/intake/3", Drafts: intake.Drafts{Tickets: []intake.DraftTicket{{ID: "T1", Title: "Money type"}}}},
		f.record("intake draft %d repo=%s pack=%s", id, r.Repo, r.Pack)
}

func TestIntakeDraftRoute(t *testing.T) {
	b := &fakeBackend{}
	a := call(t, newTestServer(t, b), "POST", "/intake/3/draft", `{"repo":"/src/billing","pack":"/packs/team"}`)
	if a.code != http.StatusOK || !strings.Contains(a.body, `"title":"Money type"`) || !strings.Contains(a.body, `"dir":"/afm/intake/3"`) {
		t.Errorf("draft = %d %s", a.code, a.body)
	}
	if b.lastCall() != "intake draft 3 repo=/src/billing pack=/packs/team" {
		t.Errorf("backend call = %q", b.lastCall())
	}
	// No repo is the intake's recorded one, which the backend looks up.
	b = &fakeBackend{}
	if a := call(t, newTestServer(t, b), "POST", "/intake/3/draft", `{}`); a.code != http.StatusOK || b.lastCall() != "intake draft 3 repo= pack=" {
		t.Errorf("draft with no repo = %d %s, call %q; want it passed on", a.code, a.body, b.lastCall())
	}
	for _, tt := range []struct{ path, body string }{{"/intake/x/draft", `{"repo":"/r"}`}, {"/intake/3/draft", `{`}} {
		b := &fakeBackend{}
		if a := call(t, newTestServer(t, b), "POST", tt.path, tt.body); a.code != http.StatusBadRequest || b.lastCall() != "" {
			t.Errorf("POST %s %s = %d, call %q; want refused before the backend", tt.path, tt.body, a.code, b.lastCall())
		}
	}
	b = &fakeBackend{err: fmt.Errorf("review: %w: %w", ErrInvalid, intake.ErrMalformed)}
	if a := call(t, newTestServer(t, b), "POST", "/intake/3/draft", `{"repo":"/r"}`); a.code != http.StatusBadRequest || !strings.Contains(a.body, "contract") {
		t.Errorf("a malformed output = %d %s, want a 400 saying so", a.code, a.body)
	}
}

func TestClientIntakeDraft(t *testing.T) {
	b := &fakeBackend{}
	d, err := newTestClient(t, b, testToken).IntakeDraft(context.Background(), 3, IntakeDraftRequest{Repo: "/r"})
	if err != nil || d.ID != 3 || len(d.Drafts.Tickets) != 1 {
		t.Errorf("IntakeDraft = %+v, %v", d, err)
	}
}
