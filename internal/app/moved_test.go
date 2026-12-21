package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// stopOnHold makes f's ended run one that stopped with DEV-50 held, as a
// run that ran out of work records its end.
func stopOnHold(t *testing.T, f *rerunFixture) {
	t.Helper()
	ctx := context.Background()
	if err := f.st.SetRunState(ctx, f.ended.ID, store.RunStopped); err != nil {
		t.Fatal(err)
	}
	end := "stopped: 1 of 1 planned tickets not done: every remaining ticket is held (DEV-50)"
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.ended.ID, Kind: api.EventRunEnded, Subject: "run", Body: end}); err != nil {
		t.Fatal(err)
	}
}

// A held ticket of a stopped run, resumed into a new run that builds it,
// shows in the stopped run as moved to the new run: its status, its
// tickets, its report and its end summary name the new run, none says it
// is resumed, held or building there, and its end counts it as not done
// no longer. The ticket's page in the stopped run says what it does now.
func TestAResumedTicketOfAStoppedRunShowsMovedToTheNewRun(t *testing.T) {
	t.Parallel()
	f := newRerunFixture(t)
	stopOnHold(t, f)
	ctx := context.Background()
	res, err := f.b.Resume(ctx, api.RunRef(f.ended.ID), "DEV-50", api.ResumeOptions{By: "ana"})
	if err != nil || res.Rerun == 0 {
		t.Fatalf("Resume = %+v, %v; want a new run", res, err)
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: res.Rerun, Key: "DEV-50", State: scheduler.StateBuilding, Branch: "afm/dev-50"}); err != nil {
		t.Fatal(err)
	}
	old := api.RunRef(f.ended.ID)
	moved := "moved to run " + itoa(res.Rerun)

	st, err := f.b.RunStatus(ctx, old)
	if err != nil {
		t.Fatal(err)
	}
	line := statusLine(st.Text, "DEV-50")
	if !strings.Contains(line, moved) || strings.Contains(line, "resumed") || strings.Contains(line, "held") || strings.Contains(line, "building") {
		t.Errorf("status line = %q; want DEV-50 %s, and not resumed, held or building", line, moved)
	}
	if strings.Contains(st.Run.Ended, "not done") || !strings.Contains(st.Run.Ended, "DEV-50 "+moved) {
		t.Errorf("run end = %q; want DEV-50 %s, not counted as not done", st.Run.Ended, moved)
	}
	checkMovedTickets(t, f, old, res.Rerun)
	checkHomeBuilds(t, f, res.Rerun)
	l, err := leftOvers(ctx, f.st, f.ended.ID)
	if err != nil || len(l.open) != 0 {
		t.Errorf("left over = %+v, %v; want none, DEV-50 moved", l, err)
	}
}

// checkMovedTickets checks the old run's tickets, the ticket and the
// report all say DEV-50 moved to run to, and the ticket what it does there.
func checkMovedTickets(t *testing.T, f *rerunFixture, old api.RunRef, to int64) {
	t.Helper()
	ctx := context.Background()
	ts, err := f.b.Tickets(ctx, old)
	if err != nil || len(ts) != 1 || ts[0].State != scheduler.StateMoved || ts[0].MovedTo != to {
		t.Errorf("tickets = %+v, %v; want DEV-50 moved to run %d", ts, err, to)
	}
	tk, err := f.b.Ticket(ctx, old, "DEV-50")
	if err != nil || tk.State != scheduler.StateMoved || tk.MovedTo != to || tk.MovedState != scheduler.StateBuilding {
		t.Errorf("ticket = %+v, %v; want moved to run %d, building there", tk, err, to)
	}
	rep, err := f.b.Report(ctx, old)
	if err != nil || len(rep.Lines) != 1 || rep.Lines[0].State != scheduler.StateMoved || rep.Lines[0].MovedTo != to {
		t.Errorf("report lines = %+v, %v; want DEV-50 moved to run %d", rep.Lines, err, to)
	}
}

// checkHomeBuilds checks Home shows DEV-50 as the run that holds it now
// does: building in run to, with nothing held of it in the stopped run.
func checkHomeBuilds(t *testing.T, f *rerunFixture, to int64) {
	t.Helper()
	h, err := f.b.Home(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range h.Epics {
		if !slices.Contains(e.Runs, to) {
			continue
		}
		if !strings.Contains(e.Activity.Now.Text, "building 1 ticket (DEV-50)") || strings.Contains(e.Activity.Now.Text, "held") {
			t.Errorf("Home's now = %q; want DEV-50 building in run %d", e.Activity.Now.Text, to)
		}
		for _, it := range e.NeedsMe.Items {
			if it.Ticket == "DEV-50" {
				t.Errorf("Home needs %+v; want nothing of DEV-50, which run %d builds", it, to)
			}
		}
		return
	}
	t.Errorf("Home has no card with run %d: %+v", to, h.Epics)
}

// statusLine is the line of a status text that starts with key.
func statusLine(text, key string) string {
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, key+" ") {
			return l
		}
	}
	return ""
}
