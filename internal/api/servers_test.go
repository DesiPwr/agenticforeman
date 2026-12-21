package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestServerInfoNamesTheOtherServersThatAreUp(t *testing.T) {
	others := func(context.Context) []ServerLink {
		return []ServerLink{{Name: "team", UI: "http://127.0.0.1:7766/"}}
	}
	ts := newUIServer(t, ServerConfig{UI: testUI(), Name: "me", Server: "me", Version: "v1", Servers: others})
	got := call(t, ts, http.MethodGet, "/server", "")
	var info ServerInfo
	if err := json.Unmarshal([]byte(got.body), &info); err != nil {
		t.Fatalf("GET /server = %s: %v", got.body, err)
	}
	want := ServerLink{Name: "team", UI: "http://127.0.0.1:7766/"}
	if info.Name != "me" || info.Server != "me" || len(info.Servers) != 1 || info.Servers[0] != want {
		t.Fatalf("GET /server = %+v, want name me and servers [%+v]", info, want)
	}
	c, err := NewClient(ts.URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ci, err := c.Server(t.Context()); err != nil || ci.Name != "me" || ci.Version != "v1" {
		t.Fatalf("Client.Server = %+v, %v", ci, err)
	}
}

func TestServerInfoWithNoOtherServersIsAnEmptyList(t *testing.T) {
	ts := newUIServer(t, ServerConfig{UI: testUI(), Name: "h"})
	if got := call(t, ts, http.MethodGet, "/server", ""); !strings.Contains(got.body, `"servers":[]`) {
		t.Fatalf("GET /server = %s, want an empty servers list", got.body)
	}
}

// A latest server says how its release has done, so a proven server on
// the host can tell whether to take it.
func TestServerInfoSaysHowItsReleaseHasDone(t *testing.T) {
	since := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	trial := func(context.Context) (*ReleaseTrial, error) {
		return &ReleaseTrial{Since: since, Finished: 2, Failed: 1}, nil
	}
	ts := newUIServer(t, ServerConfig{UI: testUI(), Name: "me", Version: "v0.1.114", Release: trial})
	c, err := NewClient(ts.URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	info, err := c.Server(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := ReleaseTrial{Since: since, Finished: 2, Failed: 1}
	if info.Release == nil || *info.Release != want {
		t.Fatalf("GET /server release = %+v, want %+v", info.Release, want)
	}
}

func TestServerInfoWithoutAReleaseTrialLeavesItOut(t *testing.T) {
	ts := newUIServer(t, ServerConfig{UI: testUI(), Name: "h"})
	if got := call(t, ts, http.MethodGet, "/server", ""); strings.Contains(got.body, `"release"`) {
		t.Fatalf("GET /server = %s, want no release", got.body)
	}
}

// A person following the header's link to another server lands signed
// out there; the page says the command that signs them in to that one.
func TestThePageOfANamedServerSaysItsName(t *testing.T) {
	ts := newUIServer(t, ServerConfig{UI: testUI(), Server: "team"})
	if _, body := (browserReq{path: "/"}).do(t, ts); !strings.Contains(body, "afm ui team") {
		t.Fatalf("GET / signed out = %q, want it to say afm ui team", body)
	}
}
