package hub

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/checkrun"
)

// A builder whose tool call passed its time limit asks for the check again.
// The repeat waits on the check still running: it does not run again, and the
// call given up on gets no answer.
func TestACheckAskedForAgainAfterACancelledCallRunsOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	release := filepath.Join(t.TempDir(), "release")
	f.checks(t, checkrun.Check{Name: "make test", Command: "until [ -e " + release + " ]; do sleep 0.05; done; echo PASS"})
	f.conductor(t)
	s := f.builder(t)
	waiting := make(chan int64, 4)
	s.checkWaiting = func(id int64) { waiting <- id }

	in, send := io.Pipe()
	got, out := io.Pipe()
	served := make(chan error, 1)
	go func() {
		served <- s.Serve(context.Background(), in, out)
		_ = out.Close()
	}()
	write := func(line string) {
		t.Helper()
		if _, err := io.WriteString(send, line+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(id string) string {
		return `{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"run_check","arguments":{"check":"make test"}}}`
	}
	write(ask("1"))
	first := <-waiting
	awaitState(t, "the check to start", func() bool {
		_, ok, err := checkrun.StartedOf(context.Background(), f.st, f.run.ID, "DEV-1", first)
		return err == nil && ok
	})
	write(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1,"reason":"Request timed out"}}`)
	write(ask("2"))
	if again := <-waiting; again != first {
		t.Errorf("the repeat waits on request %d; want the one still running, %d", again, first)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var resp struct {
		ID     int    `json:"id"`
		Result Result `json:"result"`
	}
	dec := json.NewDecoder(got)
	if err := dec.Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if resp.ID != 2 || !checkResult(t, resp.Result).Passed {
		t.Errorf("first answer = %+v; want the repeat's, passed", resp)
	}
	_ = send.Close()
	if err := <-served; err != nil {
		t.Errorf("Serve = %v", err)
	}
	evs, err := f.st.ListSubjectEvents(context.Background(), f.run.ID, "DEV-1", checkrun.EventRequested)
	if err != nil || len(evs) != 1 {
		t.Errorf("%d requests, %v; want the check asked for once", len(evs), err)
	}
}

// On a worker, a cancelled call ends the request to the conductor and lets
// the next one through, and one cancelled before its turn is never sent.
func TestForwardEndsACancelledCall(t *testing.T) {
	t.Parallel()
	in, send := io.Pipe()
	started := make(chan string, 4)
	var out strings.Builder
	served := make(chan error, 1)
	go func() {
		served <- Forward(context.Background(), in, &out, func(ctx context.Context, line []byte) ([]byte, error) {
			started <- string(line)
			if strings.Contains(string(line), `"id":1`) {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return []byte(`{"id":3}`), nil
		})
	}()
	lines := []string{
		`{"id":1,"method":"tools/call"}`, `{"id":2,"method":"tools/call"}`, `{"id":3,"method":"tools/call"}`,
		`{"method":"notifications/cancelled","params":{"requestId":2}}`,
		`{"method":"notifications/cancelled","params":{"requestId":1}}`,
	}
	for i, l := range lines {
		if _, err := io.WriteString(send, l+"\n"); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			<-started
		}
	}
	_ = send.Close()
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	if next := <-started; !strings.Contains(next, `"id":3`) {
		t.Errorf("sent next = %s; want request 3, as 2 was cancelled", next)
	}
	if out.String() != `{"id":3}`+"\n" {
		t.Errorf("answers = %q; want only request 3's", out.String())
	}
}
