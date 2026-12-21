package app

import (
	"bytes"
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// hubCalls are one agent's hub calls, each a line of MCP: the same table
// is run over stdio and over the network.
var hubCalls = []struct{ name, line string }{
	{"initialize", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`},
	{"notification", `{"jsonrpc":"2.0","method":"notifications/initialized"}`},
	{"the tool list", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`},
	{"a message to the operator", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"send","arguments":{"to":"operator","kind":"info","body":"Started."}}}`},
	{"an empty inbox", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"inbox","arguments":{}}}`},
	{"a refused call", `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"run_check","arguments":{}}}`},
	{"an unknown tool", `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"no_such_tool","arguments":{}}}`},
	{"an unknown method", `{"jsonrpc":"2.0","id":7,"method":"no/such"}`},
}

// hubStore is a conductor's store with run 1 building DEV-7 and machine
// ann holding its lease.
func hubStore(ctx context.Context, t *testing.T) (*store.Store, string, store.Run, store.MachineLease) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "afm.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "naresh", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.CreateMachine(ctx, store.Machine{Name: "ann", State: store.MachineOnline})
	if err != nil {
		t.Fatal(err)
	}
	l, err := st.GrantMachineLease(ctx, store.MachineLease{RunID: run.ID, Ticket: "DEV-7", MachineID: m.ID})
	if err != nil {
		t.Fatal(err)
	}
	return st, path, run, l
}

// The hub's tools answer an agent on a worker, through the conductor,
// exactly as they answer one on the conductor over stdio: the same tool
// set, the same answers and the same refusals.
func TestHubToolsAnswerAlikeOverStdioAndTheNetwork(t *testing.T) {
	ctx := context.Background()
	var in strings.Builder
	for _, c := range hubCalls {
		in.WriteString(c.line + "\n")
	}

	st, path, run, _ := hubStore(ctx, t)
	token, err := st.IssueHubToken(ctx, store.HubToken{RunID: run.ID, Role: "builder", Agent: "builder-DEV-7", Ticket: "DEV-7"})
	if err != nil {
		t.Fatal(err)
	}
	var stdio bytes.Buffer
	if err := Hub(ctx, cli.HubOptions{Store: path, RunID: run.ID, Token: token}, strings.NewReader(in.String()), &stdio); err != nil {
		t.Fatalf("stdio hub: %v", err)
	}

	nst, _, _, lease := hubStore(ctx, t)
	b := newBackend(nst, backendConfig{})
	s, err := api.NewServer(b, api.ServerConfig{Token: conductorToken, MachineAuth: b.machineAuth})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	var network bytes.Buffer
	o := cli.HubOptions{Conductor: ts.URL, Machine: "ann", Lease: lease.ID, Role: "builder", Credential: bearer(conductorToken)}
	if err := Hub(ctx, o, strings.NewReader(in.String()), &network); err != nil {
		t.Fatalf("network hub: %v", err)
	}

	got, want := lines(network.String()), lines(stdio.String())
	if len(want) != len(hubCalls)-1 {
		t.Fatalf("stdio answered %d lines; want one per call but the notification:\n%s", len(want), stdio.String())
	}
	if len(got) != len(want) {
		t.Fatalf("the network answered %d lines, stdio %d:\n%s", len(got), len(want), network.String())
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("answer %d differs:\nnetwork: %s\nstdio:   %s", i, got[i], want[i])
		}
	}
	for _, refusal := range []string{`"id":5`, `"id":6`, `"id":7`} {
		if !strings.Contains(strings.Join(want, "\n"), refusal) {
			t.Errorf("no answer carries %s", refusal)
		}
	}
}

// A hub call under a lease the conductor took back is refused with a
// JSON-RPC error, not answered.
func TestHubOverTheNetworkRefusesALeaseTakenBack(t *testing.T) {
	ctx := context.Background()
	st, _, _, lease := hubStore(ctx, t)
	if err := st.RevokeMachineLease(ctx, lease.ID, "reassigned"); err != nil {
		t.Fatal(err)
	}
	b := newBackend(st, backendConfig{})
	s, err := api.NewServer(b, api.ServerConfig{Token: conductorToken, MachineAuth: b.machineAuth})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	var out bytes.Buffer
	o := cli.HubOptions{Conductor: ts.URL, Machine: "ann", Lease: lease.ID, Role: "builder", Credential: bearer(conductorToken)}
	if err := Hub(ctx, o, strings.NewReader(hubCalls[2].line+"\n"), &out); err != nil {
		t.Fatalf("network hub: %v", err)
	}
	if !strings.Contains(out.String(), `"error"`) || !strings.Contains(out.String(), `"id":2`) || strings.Contains(out.String(), `"tools"`) {
		t.Errorf("answer %s; want a JSON-RPC error for call 2 and no tools", out.String())
	}
}

func lines(s string) []string {
	return strings.Split(strings.TrimSpace(s), "\n")
}
