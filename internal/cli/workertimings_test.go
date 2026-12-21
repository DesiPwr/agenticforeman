package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// timingsFleet answers the timings of a ticket built on box and one on
// the conductor; the rest of the fleet is not asked.
type timingsFleet struct {
	api.WorkerFleet
	asked []string
}

func (f *timingsFleet) WorkerTimings(_ context.Context, machine string) (api.WorkerTimings, error) {
	f.asked = append(f.asked, machine)
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	step := func(name string, secs float64) api.StepTime {
		end := at.Add(time.Duration(secs) * time.Second)
		st := api.StepTime{Step: name, StartedAt: at, EndedAt: &end, Seconds: secs, Outcome: "next"}
		at = end
		return st
	}
	t := api.WorkerTimings{Machine: machine, Tickets: []api.TicketTiming{
		{Run: 3, Ticket: "DEV-1", Repo: "acme/widgets", Machine: "box", Done: true, Seconds: 600, Steps: []api.StepTime{
			step("start", 30), step("stack", 90), step("build", 300), step("checks", 60), step("review", 90), step("pr", 30)}},
		{Run: 3, Ticket: "DEV-2", Repo: "acme/widgets", Machine: "conductor", Seconds: 120, Steps: []api.StepTime{step("start", 120)}},
	}}
	if machine == "box" {
		t.Speed = []api.RepoSpeed{{Repo: "acme/widgets", Tickets: 1, Minutes: 10, ConductorTickets: 1, ConductorMinutes: 20,
			Says: "acme/widgets: 10 min a ticket on box over 1, 20 min on the conductor over 1: 2.0x as fast as the conductor"}}
	}
	return t, nil
}

func timingsApp(t *testing.T, f api.WorkerFleet) (App, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	s, err := api.NewServer(&apiBackend{}, api.ServerConfig{Token: cliToken, Poll: 5 * time.Millisecond, WorkerFleet: f})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	var stdout, stderr bytes.Buffer
	return App{Version: "v9", Stdout: &stdout, Stderr: &stderr,
		Connect: func(string) (*api.Client, error) { return api.NewClient(ts.URL, cliToken, nil) }}, &stdout, &stderr
}

// afm worker timings exports each ticket's step times, per machine, so
// the operator can compare one built on the conductor with one built on a
// worker: as a table, one machine's with its speed, or as JSON.
func TestWorkerTimingsExportsEachTicketsSteps(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := &timingsFleet{}
	a, out, errOut := timingsApp(t, f)
	if code := a.Run(ctx, []string{"worker", "timings"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	text := out.String()
	for _, want := range []string{"TICKET", "MACHINE", "STACK", "REVIEW", "DEV-1", "box", "acme/widgets", "1m30s", "10m0s", "done",
		"DEV-2", "conductor", "stopped"} {
		if !strings.Contains(text, want) {
			t.Errorf("table lacks %q:\n%s", want, text)
		}
	}
	out.Reset()
	if code := a.Run(ctx, []string{"worker", "timings", "box"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.Contains(out.String(), "2.0x as fast as the conductor") {
		t.Errorf("box's timings lack its speed:\n%s", out)
	}
	out.Reset()
	if code := a.Run(ctx, []string{"worker", "timings", "box", "--json"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	var got api.WorkerTimings
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || len(got.Tickets) != 2 || got.Tickets[0].Steps[2].Seconds != 300 {
		t.Errorf("JSON = %s, %v; want both tickets with their steps", out, err)
	}
	if want := []string{"", "box", "box"}; strings.Join(f.asked, ",") != strings.Join(want, ",") {
		t.Errorf("asked for %q; want %q", f.asked, want)
	}
	if code := a.Run(ctx, []string{"worker", "timings", "a", "b"}); code != exitUsage {
		t.Errorf("two machines: exit %d; want usage", code)
	}
}
