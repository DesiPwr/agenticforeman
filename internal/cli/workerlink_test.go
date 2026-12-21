package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/link"
)

func linksAPI(t *testing.T) *httptest.Server {
	t.Helper()
	ann := link.Link{
		Machine: "ann-mbp", State: "online", Addresses: []string{"192.168.1.20"}, Route: "192.168.1.5:7443", Kind: link.KindLocal,
		Why: "192.168.1.5:7443 over the local network answered in 2ms, the fastest of 2 routes that work", AFMVersion: "v1.2.0", PackVersion: "abc",
		Conductor: link.Versions{AFM: "v1.2.0", Pack: "abc"}, Work: true,
	}
	bob := link.Link{Machine: "bob-mbp", State: "online", Addresses: []string{}, AFMVersion: "v1.1.0", Conductor: ann.Conductor,
		Needs: "this machine runs afm v1.1.0 and the conductor afm v1.2.0"}
	mux := http.NewServeMux()
	// afm worker link with no machine shows the join link first.
	mux.HandleFunc("GET /workers/link", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(api.JoinLinkView{State: api.LinkNone, Addresses: []string{}, Hours: 24})
	})
	mux.HandleFunc("GET /workers/links", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(api.WorkerLinkList{Listening: true, Addresses: []string{"192.168.1.5:7443"}, Fingerprint: "SHA256:cond",
			Firewall: "this machine's firewall would block workers", Conductor: ann.Conductor, Machines: []link.Link{ann, bob}})
	})
	mux.HandleFunc("GET /workers/{name}/link", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("name") != "ann-mbp" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"no machine ghost"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(ann)
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func TestAfmWorkerLinkShowsEachMachinesRouteWhyAndVersions(t *testing.T) {
	t.Parallel()
	ts := linksAPI(t)
	run := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		app := App{Stdout: &stdout, Stderr: &stderr, Connect: func(string) (*api.Client, error) { return api.NewClient(ts.URL, cliToken, nil) }}
		code := app.Run(context.Background(), append([]string{"worker", "link"}, args...))
		return code, stdout.String(), stderr.String()
	}
	code, out, errOut := run()
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{"No join link yet", "SHA256:cond", "192.168.1.5:7443", "firewall would block", "ann-mbp", "local network", "fastest of 2", "v1.2.0", "bob-mbp", "no route yet", "afm v1.1.0"} {
		if !strings.Contains(out, want) {
			t.Errorf("afm worker link does not show %q:\n%s", want, out)
		}
	}
	code, out, _ = run("ann-mbp")
	if code != exitOK || !strings.Contains(out, "fastest of 2") || strings.Contains(out, "bob-mbp") {
		t.Fatalf("afm worker link ann-mbp: exit %d\n%s", code, out)
	}
	if code, _, errOut := run("ghost"); code != exitFailed || !strings.Contains(errOut, "ghost") {
		t.Errorf("an unknown machine: exit %d, %q", code, errOut)
	}
	if code, _, _ := run("a", "b"); code != exitUsage {
		t.Errorf("two machines: exit %d, want usage", code)
	}
}

func TestAfmWorkerConnectReadsItsOptions(t *testing.T) {
	t.Parallel()
	var got WorkerConnectOptions
	app := App{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Version: "v1.2.0",
		WorkerConnectFn: func(_ context.Context, o WorkerConnectOptions) error { got = o; return nil }}
	code := app.Run(context.Background(), []string{"worker", "connect", "--name", "ann-mbp",
		"--conductor", "192.168.1.5:7443", "--conductor", "100.64.0.9:7443", "--fingerprint", "SHA256:cond",
		"--pack", "/p", "--pack-render", "bin/render-pack", "--repo", "acme/web=git@github.com:acme/web.git,stack=compose.yaml",
		"--github-repo", "o/afm", "--afm-gh-user", "ann-personal", "--every", "10s", "--check-in-every", "2s"})
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if got.Name != "ann-mbp" || len(got.Conductors) != 2 || got.Fingerprint != "SHA256:cond" || got.Version != "v1.2.0" ||
		got.Pack != "/p" || got.PackRender != "bin/render-pack" || got.GitHubRepo != "o/afm" || got.Every != 10*time.Second ||
		got.CheckInEvery != 2*time.Second || got.AFMGHUser != "ann-personal" {
		t.Fatalf("options %+v", got)
	}
	if len(got.Repos) != 1 || got.Repos[0] != (link.Repo{Name: "acme/web", Remote: "git@github.com:acme/web.git", Stack: "compose.yaml"}) {
		t.Errorf("repos %+v", got.Repos)
	}
	for _, bad := range [][]string{
		{"worker", "connect", "--conductor", "x:1", "--fingerprint", "f"},
		{"worker", "connect", "--name", "n", "--fingerprint", "f"},
		{"worker", "connect", "--name", "n", "--conductor", "x:1"},
		{"worker", "connect", "--name", "n", "--conductor", "x:1", "--fingerprint", "f", "--repo", "no-remote"},
		{"worker", "connect", "--name", "n", "--conductor", "x:1", "--fingerprint", "f", "--repo", "a=b,colour=red"},
		{"worker", "connect", "--name", "n", "--conductor", "x:1", "--fingerprint", "f", "extra"},
	} {
		if code := app.Run(context.Background(), bad); code != exitUsage {
			t.Errorf("%v: exit %d, want usage", bad, code)
		}
	}
	failing := App{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, WorkerConnectFn: func(context.Context, WorkerConnectOptions) error { return errors.New("no route") }}
	if code := failing.Run(context.Background(), []string{"worker", "connect", "--name", "n", "--conductor", "x:1", "--fingerprint", "f"}); code != exitFailed {
		t.Errorf("a failing connect: exit %d", code)
	}
}
