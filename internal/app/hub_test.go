package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// newHubStore makes a store with two runs and returns its path and the runs.
func newHubStore(t *testing.T) (path string, st *store.Store, run, other store.Run) {
	t.Helper()
	ctx := context.Background()
	path = filepath.Join(t.TempDir(), "afm.db")
	st = seededStore(t, path)
	for _, r := range []*store.Run{&run, &other} {
		var err error
		if *r, err = st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "naresh", State: "running"}); err != nil {
			t.Fatal(err)
		}
	}
	return path, st, run, other
}

func TestHubServesTheTokensAgent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path, st, run, _ := newHubStore(t)
	token, err := st.IssueHubToken(ctx, store.HubToken{RunID: run.ID, Role: "builder", Agent: "builder-DEV-1", Ticket: "DEV-1"})
	if err != nil {
		t.Fatal(err)
	}

	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"inbox"}}` + "\n")
	var out bytes.Buffer
	if err := Hub(ctx, cli.HubOptions{Store: path, RunID: run.ID, Token: token}, in, &out); err != nil {
		t.Fatalf("Hub: %v", err)
	}
	if !strings.Contains(out.String(), `"id":1`) || strings.Contains(out.String(), "isError") {
		t.Errorf("Hub wrote %q, want a successful inbox result", out.String())
	}

	ev, err := st.ListEvents(ctx, run.ID, 0)
	if err != nil || len(ev) != 1 || ev[0].Subject != "inbox" {
		t.Fatalf("events = %+v, %v; want the inbox call logged", ev, err)
	}
	var rec hub.CallRecord
	if err := json.Unmarshal([]byte(ev[0].Body), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Role != "builder" || rec.Agent != "builder-DEV-1" || rec.Ticket != "DEV-1" {
		t.Errorf("call logged as %+v, want the token's role, agent and ticket", rec)
	}
}

func TestHubRefusesABadToken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path, st, run, other := newHubStore(t)
	grant := store.HubToken{RunID: run.ID, Role: "builder", Agent: "builder-DEV-1", Ticket: "DEV-1"}
	good, err := st.IssueHubToken(ctx, grant)
	if err != nil {
		t.Fatal(err)
	}
	revoked, err := st.IssueHubToken(ctx, grant)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RevokeHubToken(ctx, run.ID, revoked); err != nil {
		t.Fatal(err)
	}
	// A token for an unknown role cannot reach the hub, because it is never issued.
	if _, err := st.IssueHubToken(ctx, store.HubToken{RunID: run.ID, Role: "intern", Agent: "x"}); err == nil {
		t.Error("IssueHubToken for an unknown role succeeded, want an error")
	}

	tests := []struct {
		name  string
		runID int64
		token string
		want  string
	}{
		{"missing token", run.ID, "", "no hub token"},
		{"unknown token", run.ID, "made-up", "not found"},
		{"revoked token", run.ID, revoked, "revoked"},
		{"another run's token", other.ID, good, "not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// A request for the tool list must get no answer at all.
			in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n")
			var out bytes.Buffer
			err := Hub(ctx, cli.HubOptions{Store: path, RunID: tt.runID, Token: tt.token}, in, &out)
			if err == nil || !strings.Contains(err.Error(), "refused") || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Hub = %v, want a refusal mentioning %q", err, tt.want)
			}
			if out.Len() != 0 {
				t.Errorf("Hub wrote %q, want no tools served", out.String())
			}
			checkRefusalLogged(t, st, tt.runID, tt.token, tt.want)
		})
	}
}

// checkRefusalLogged fails t unless the run's last event is a refusal that
// mentions want and does not contain the token.
func checkRefusalLogged(t *testing.T, st *store.Store, runID int64, token, want string) {
	t.Helper()
	ev, err := st.ListEvents(context.Background(), runID, 0)
	if err != nil || len(ev) == 0 {
		t.Fatalf("events = %+v, %v; want the refusal logged", ev, err)
	}
	last := ev[len(ev)-1]
	if last.Kind != EventHubRefused || !strings.Contains(last.Body, want) {
		t.Errorf("last event = %+v, want a %s mentioning %q", last, EventHubRefused, want)
	}
	if token != "" && strings.Contains(last.Body, token) {
		t.Errorf("refusal %q logs the token itself", last.Body)
	}
}

func TestHubNeedsAStoreAndRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path, _, run, _ := newHubStore(t)
	missing := filepath.Join(t.TempDir(), "missing.db")
	tests := []struct {
		name string
		o    cli.HubOptions
		want string
	}{
		{"no store", cli.HubOptions{Store: missing, RunID: 1, Token: "x"}, "no store"},
		{"no such run", cli.HubOptions{Store: path, RunID: run.ID + 10, Token: "x"}, "not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Hub(ctx, tt.o, strings.NewReader(""), &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Hub = %v, want an error mentioning %q", err, tt.want)
			}
		})
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("Hub created a store that did not exist")
	}
}

// The conductor's MCP config starts a hub that serves the token's role, and
// the token never appears on the hub's command line.
func TestHubMCPConfigStartsTheTokensHub(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path, st, run, _ := newHubStore(t)
	token, err := st.IssueHubToken(ctx, store.HubToken{RunID: run.ID, Role: "reviewer", Agent: "reviewer-DEV-1", Ticket: "DEV-1"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := HubMCPConfig("/usr/local/bin/afm", path, run.ID, token)
	if err != nil {
		t.Fatalf("HubMCPConfig: %v", err)
	}
	var cfg struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	srv, ok := cfg.MCPServers["afm"]
	if !ok || srv.Command != "/usr/local/bin/afm" || len(srv.Args) == 0 || srv.Args[0] != "hub" {
		t.Fatalf("config %s, want an afm server running afm hub", b)
	}
	if strings.Contains(strings.Join(srv.Args, " "), token) {
		t.Errorf("args %q carry the token", srv.Args)
	}

	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n")
	var out, stderr bytes.Buffer
	a := cli.App{Stdin: in, Stdout: &out, Stderr: &stderr, HubFn: Hub, Getenv: func(k string) string { return srv.Env[k] }}
	if code := a.Run(ctx, srv.Args); code != 0 {
		t.Fatalf("afm %v exit %d, stderr %q", srv.Args, code, stderr.String())
	}
	if !strings.Contains(out.String(), `"report"`) {
		t.Errorf("tools/list = %q, want the reviewer's tools", out.String())
	}
	if strings.Contains(out.String(), `"decide"`) || strings.Contains(out.String(), `"contract_freeze"`) {
		t.Errorf("tools/list = %q, want no architect tools", out.String())
	}
}
