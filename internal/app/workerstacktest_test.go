package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/worker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// hubConductor answers hub calls with an inbox, and keeps every message
// by path.
type hubConductor struct {
	mu  sync.Mutex
	got map[string][]workerproto.Message
}

func (c *hubConductor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	m, err := workerproto.Decode(body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	c.got[r.URL.Path] = append(c.got[r.URL.Path], m)
	c.mu.Unlock()
	if h, ok := m.(*workerproto.HubCall); ok {
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal([]byte(h.Line), &req)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"content":[{"type":"text","text":"from the conductor"}]}}`))
		return
	}
	if _, ok := m.(*workerproto.CheckAdmit); ok { // the check queue has room
		out, _ := workerproto.Encode(&workerproto.CheckAdmitAnswer{Admitted: true})
		_, _ = w.Write(out)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *hubConductor) sent(path string) []workerproto.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.got[path]
}

// checkDocker runs every in-stack test, passing, and keeps its calls.
type checkDocker struct {
	mu    sync.Mutex
	calls []string
}

func (d *checkDocker) Run(_ context.Context, _ string, args ...string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, strings.Join(args, " "))
	return "ok  acme/web/store", nil
}

func (d *checkDocker) RunEnv(ctx context.Context, dir string, _ []string, args ...string) (string, error) {
	return d.Run(ctx, dir, args...)
}

// On a worker whose ticket has a stack, the agent's hub answers
// stack_test itself, in that stack on the worker, and records the run on
// the conductor; every other call goes to the conductor. A role that may
// not call stack_test has it sent on, for the conductor to refuse.
func TestAWorkersHubRunsStackTestInTheStackOnTheWorker(t *testing.T) {
	c := &hubConductor{got: map[string][]workerproto.Message{}}
	srv := httptest.NewServer(c)
	defer srv.Close()
	file := stackFile(t)
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"stack_test","arguments":{"test":"TestSave","package":"./store"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"inbox","arguments":{}}}`,
	}, "\n") + "\n"
	d := &checkDocker{}
	var out bytes.Buffer
	o := cli.HubOptions{Conductor: srv.URL, Machine: "ann", Lease: "LEASE1234567", Role: "builder", Credential: bearer("t"), StackFile: file}
	if err := forwardHubOn(context.Background(), o, strings.NewReader(in), &out, d); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("answers = %q; want two", lines)
	}
	checkStackTestRan(t, lines[0])
	if !slices.ContainsFunc(d.calls, func(c string) bool { return strings.Contains(c, "wlease123-dev-7") }) {
		t.Errorf("docker calls %v; want the test run in the worker's stack", d.calls)
	}
	if !strings.Contains(lines[1], "from the conductor") {
		t.Errorf("inbox answer = %s; want the conductor's", lines[1])
	}
	calls := c.sent("/workers/ann/hub")
	if len(calls) != 1 || !strings.Contains(calls[0].(*workerproto.HubCall).Line, `"inbox"`) {
		t.Errorf("hub calls sent on = %v; want only the inbox call", calls)
	}
	evs := c.sent("/workers/ann/events")
	if len(evs) != 1 || evs[0].(*workerproto.EventReport).Event != sandbox.EventStackCheck || evs[0].(*workerproto.EventReport).Ticket != "DEV-7" {
		t.Errorf("events = %v; want the test's run recorded on DEV-7", evs)
	}
	// The test waited in the conductor's check queue for room on this
	// worker, under the ticket's lease, and the queue heard it end.
	asks, ends := c.sent("/workers/ann/checks/admit"), c.sent("/workers/ann/checks/done")
	if len(asks) != 1 || asks[0].(*workerproto.CheckAdmit).Lease != "LEASE1234567" || asks[0].(*workerproto.CheckAdmit).Check != "test TestSave" ||
		len(ends) != 1 {
		t.Errorf("check queue asks = %v, ends = %v; want the one test admitted under the lease, then ended", asks, ends)
	}

	// The architect may not call stack_test: the conductor answers it.
	o.Role = "architect"
	out.Reset()
	if err := forwardHubOn(context.Background(), o, strings.NewReader(in), &out, d); err != nil {
		t.Fatal(err)
	}
	if n := len(c.sent("/workers/ann/hub")); n != 3 {
		t.Errorf("%d hub calls sent on; want the architect's stack_test sent on too", n)
	}
}

// stackFile writes DEV-7's stack record, up with a check runner, and
// returns its path.
func stackFile(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "stack.json")
	b, err := json.Marshal(worker.StackFile{Ticket: "DEV-7", Stack: sandbox.StackStatus{Project: "wlease123-dev-7", Health: sandbox.HealthHealthy,
		Dir: "/home/ann/work/dev-7", InStack: true, TestCommand: "go test -run {test} {package}"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// checkStackTestRan checks line answers stack_test with TestSave run and
// passed, by the builder.
func checkStackTestRan(t *testing.T, line string) {
	t.Helper()
	var answer struct {
		Result hub.Result `json:"result"`
	}
	if err := json.Unmarshal([]byte(line), &answer); err != nil || answer.Result.IsError {
		t.Fatalf("stack_test answer = %s, %v; want its run", line, err)
	}
	var rc sandbox.CheckRun
	if err := json.Unmarshal([]byte(answer.Result.Text()), &rc); err != nil || !rc.Passed || rc.By != "builder" ||
		!strings.Contains(rc.Command, "go test -run 'TestSave' ./store") {
		t.Errorf("stack_test ran %+v, %v; want the test passed, by the builder", rc, err)
	}
}

// With no stack file, stack_test goes to the conductor, as every call.
func TestAWorkersHubWithNoStackSendsStackTestOn(t *testing.T) {
	c := &hubConductor{got: map[string][]workerproto.Message{}}
	srv := httptest.NewServer(c)
	defer srv.Close()
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"stack_test","arguments":{"test":"T","package":"./p"}}}` + "\n"
	var out bytes.Buffer
	o := cli.HubOptions{Conductor: srv.URL, Machine: "ann", Lease: "L1", Role: "builder", Credential: bearer("t")}
	if err := forwardHubOn(context.Background(), o, strings.NewReader(in), &out, &checkDocker{}); err != nil {
		t.Fatal(err)
	}
	if len(c.sent("/workers/ann/hub")) != 1 {
		t.Error("stack_test with no stack here was not sent to the conductor")
	}
	if !strings.Contains(out.String(), "from the conductor") {
		t.Errorf("answer = %s; want the conductor's", out.String())
	}
}
