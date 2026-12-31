package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/link"
	agentrt "github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/worker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// conductorRun is the flow's run with checks.
func conductorRun(f *flow, checks []workerproto.CheckSpec) conductor.Run {
	return conductor.Run{ID: f.run.ID, Repo: "acme/web", Remote: f.remote, Base: "main",
		Branch: func(t tracker.Ticket) string { return "afm/" + strings.ToLower(t.Key) },
		Checks: checks, Gate: workerproto.GateSpec{MaxRounds: 1}}
}

// stubbedBuilder is a connected worker's builder of repo at remote, its
// agents played by rt, over a conductor that takes every report.
func stubbedBuilder(t *testing.T, repo, remote string, rt agentrt.Runtime) *workerBuilder {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte("[]"))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(ts.Close)
	w, err := newWorkerBuilder(t.TempDir(), []link.Repo{{Name: repo, Remote: remote}}, rt, discard())
	if err != nil {
		t.Fatal(err)
	}
	w.cfg.Machine = "cat"
	w.cfg.Client = worker.NewClient(ts.URL, "cat", linkCredential{}, nil)
	w.cfg.Hub = networkHub("afm", ts.URL, "cat", "token")
	return w
}

// noImages is a docker that has no image.
type noImages struct{}

func (noImages) Run(context.Context, string, ...string) (string, error) {
	return "", errors.New("no such image")
}

func (noImages) RunEnv(context.Context, string, []string, ...string) (string, error) {
	return "", errors.New("no such image")
}
