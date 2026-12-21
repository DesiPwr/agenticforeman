package app

import (
	"bytes"
	"context"
	"net/http/httptest"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
)

// runAfm runs `afm <args>` through the in-process CLI against b behind a
// real api.Server, as the operator's terminal reaches afm serve, and
// returns its exit code, stdout and stderr. Given the real backend on a
// real SQLite store it tests a command whole, where the CLI's own tests,
// on a fake backend, cannot fail on what the store holds.
func runAfm(t *testing.T, b api.Backend, args ...string) (int, string, string) {
	t.Helper()
	s, err := api.NewServer(b, api.ServerConfig{Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	var out, errOut bytes.Buffer
	a := cli.App{Version: "v9", Stdout: &out, Stderr: &errOut,
		Connect: func(string) (*api.Client, error) { return api.NewClient(ts.URL, "tok", nil) }}
	code := a.Run(context.Background(), args)
	return code, out.String(), errOut.String()
}
