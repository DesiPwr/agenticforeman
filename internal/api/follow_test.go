package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func (f *fakeBackend) Follow(_ context.Context, r FollowRequest) (Followed, error) {
	return Followed{ID: 2, Path: r.Path, Name: r.Name, Epic: r.Epic, Repo: r.Repo, By: r.By, Latest: "1.9"},
		f.record("follow %s epic=%s name=%s repo=%s by=%s", r.Path, r.Epic, r.Name, r.Repo, r.By)
}

func (f *fakeBackend) Following(context.Context) ([]Followed, error) {
	if f.empty {
		return nil, f.record("following")
	}
	return []Followed{{ID: 2, Name: "lookup", Error: "fetch: no route to host"}}, f.record("following")
}

func TestFollowRoutes(t *testing.T) {
	b := &fakeBackend{}
	a := call(t, newTestServer(t, b), "POST", "/intake/follow", `{"path":"/src/p/lookup.md","epic":"DEV-1","repo":"/src/app","by":"ann"}`)
	if a.code != http.StatusOK || !strings.Contains(a.body, `"latest":"1.9"`) {
		t.Errorf("follow = %d %s", a.code, a.body)
	}
	if b.lastCall() != "follow /src/p/lookup.md epic=DEV-1 name= repo=/src/app by=ann" {
		t.Errorf("backend call = %q", b.lastCall())
	}
	for _, body := range []string{`{"epic":"DEV-1","repo":"/r"}`, `{"path":"/a.md","repo":"/r"}`, `{"path":"/a.md","epic":"DEV-1"}`,
		`{"path":"a.md","epic":"DEV-1","repo":"/r"}`, `{"path":"/a.md","epic":"DEV-1","repo":"/r","name":"Bad Name"}`, `{`} {
		b := &fakeBackend{}
		if a := call(t, newTestServer(t, b), "POST", "/intake/follow", body); a.code != http.StatusBadRequest || b.lastCall() != "" {
			t.Errorf("POST /intake/follow %s = %d, call %q; want refused before the backend", body, a.code, b.lastCall())
		}
	}
	a = call(t, newTestServer(t, b), "GET", "/intake/following", "")
	if a.code != http.StatusOK || !strings.Contains(a.body, `"error":"fetch: no route to host"`) {
		t.Errorf("following = %d %s", a.code, a.body)
	}
	if a := call(t, newTestServer(t, &fakeBackend{empty: true}), "GET", "/intake/following", ""); strings.TrimSpace(a.body) != "[]" {
		t.Errorf("following none = %q, want an empty list", a.body)
	}
}

func TestClientFollow(t *testing.T) {
	b := &fakeBackend{}
	c := newTestClient(t, b, testToken)
	f, err := c.Follow(context.Background(), FollowRequest{Path: "/p/lookup.md", Epic: "DEV-1", Repo: "/r"})
	if err != nil || f.ID != 2 || f.Latest != "1.9" {
		t.Errorf("Follow = %+v, %v", f, err)
	}
	fs, err := c.Following(context.Background())
	if err != nil || len(fs) != 1 || fs[0].Error == "" {
		t.Errorf("Following = %+v, %v", fs, err)
	}
}
