package app

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A large store: about 70,000 events over 30 runs, each run on the Work
// board.
const (
	loadRuns          = 30
	loadEvents        = 70_000
	loadTicketsPerRun = 25
	// workScans is how many full reads of the event table GET /work may cost on
	// that store. Reading each ticket's history once per run measured about 18;
	// the per-ticket scan once used measured about 60.
	workScans = 35
)

// loadKinds are the kinds a run's events cycle through: mostly an agent's
// tools, with the steps and CI events the performance reads.
var loadKinds = []string{
	"tool_called", "tool_called", "tool_called", "tool_called", eventAgentSession,
	scheduler.EventTicketState, scheduler.EventCIPending, scheduler.EventCIFixRound,
	checkrun.EventStarted, checkrun.EventFinished, scheduler.EventPlaced,
}

// seedWorkLoad fills a fresh store with loadRuns running runs and
// loadEvents events spread across their tickets.
func seedWorkLoad(tb testing.TB) (*backend, *sql.DB) {
	tb.Helper()
	ctx := context.Background()
	path := tb.TempDir() + "/afm.db"
	seedStore(tb, path)
	st, err := store.Open(ctx, path)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = st.Close() })
	var runs []int64
	for i := range loadRuns {
		r, err := st.CreateRun(ctx, store.Run{Epic: fmt.Sprintf("E-%d", i), StartedBy: "n", State: store.RunRunning, Repo: "o/r"})
		if err != nil {
			tb.Fatal(err)
		}
		runs = append(runs, r.ID)
		for k := range loadTicketsPerRun {
			if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: loadKey(i, k), State: scheduler.StateBuilding}); err != nil {
				tb.Fatal(err)
			}
		}
	}
	side := openSide(tb, path)
	insertLoadEvents(tb, side, runs)
	return newBackend(st, backendConfig{StorePath: path}), side
}

func loadKey(run, ticket int) string { return fmt.Sprintf("L%d-%d", run, ticket) }

// insertLoadEvents writes loadEvents events in one transaction, each a
// second apart, so seeding does not dominate the test.
func insertLoadEvents(tb testing.TB, db *sql.DB, runs []int64) {
	tb.Helper()
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		tb.Fatal(err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO events (run_id, kind, subject, body, session_id, created_at) VALUES (?, ?, ?, ?, '', ?)`)
	if err != nil {
		tb.Fatal(err)
	}
	from := time.Now().Add(-24 * time.Hour).UTC()
	pad := strings.Repeat("x", 200)
	for i := range loadEvents {
		ri := i % loadRuns
		key := loadKey(ri, (i/loadRuns)%loadTicketsPerRun)
		kind := loadKinds[(i/loadRuns/loadTicketsPerRun)%len(loadKinds)]
		subject, body := key, fmt.Sprintf(`{"ticket":%q,"tool":"Read","detail":%q}`, key, pad)
		switch kind {
		case scheduler.EventTicketState:
			body = scheduler.StateBuilding
		case "tool_called", eventAgentSession:
			subject = "builder-" + key
		}
		at := from.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano)
		if _, err := stmt.ExecContext(ctx, runs[ri], kind, subject, body, at); err != nil {
			tb.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		tb.Fatal(err)
	}
}

// GET /work on that store costs at most workScans full reads of the event
// table: each ticket's history is read once per run, not by scanning every
// event per ticket. The cost is measured against a full read on the same store
// and machine, so a busy machine slows both alike and the test measures the
// code, not the machine's load.
func TestWorkAnswersWithinItsBudgetOnABigStore(t *testing.T) {
	b, side := seedWorkLoad(t)
	ctx := context.Background()
	if _, err := b.Work(ctx); err != nil { // warm the store's pages
		t.Fatal(err)
	}
	scan := fullScan(t, side)
	start := time.Now()
	w, err := b.Work(ctx)
	took := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	scan = max(scan, fullScan(t, side))
	if len(w.Runs) != loadRuns || len(w.Tickets) != loadRuns*loadTicketsPerRun {
		t.Fatalf("board has %d runs and %d tickets, want %d and %d", len(w.Runs), len(w.Tickets), loadRuns, loadRuns*loadTicketsPerRun)
	}
	if limit := scan * workScans; took > limit {
		t.Fatalf("GET /work took %v on %d events over %d runs, more than %d full reads of the events (%v each)", took, loadEvents, loadRuns, workScans, scan)
	}
	t.Logf("GET /work took %v, %.1f full reads of the events (%v each)", took, float64(took)/float64(scan), scan)
}

// fullScan is how long reading every event once takes on db.
func fullScan(tb testing.TB, db *sql.DB) time.Duration {
	tb.Helper()
	start := time.Now()
	rows, err := db.QueryContext(context.Background(), "SELECT id, run_id, kind, subject, body, created_at FROM events")
	if err != nil {
		tb.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var id, run int64
		var kind, subject, body, at string
		if err := rows.Scan(&id, &run, &kind, &subject, &body, &at); err != nil {
			tb.Fatal(err)
		}
		n++
	}
	if err := rows.Err(); err != nil {
		tb.Fatal(err)
	}
	if n < loadEvents {
		tb.Fatalf("read %d events, want at least %d", n, loadEvents)
	}
	return time.Since(start)
}

func BenchmarkWorkOnABigStore(b *testing.B) {
	bk, _ := seedWorkLoad(b)
	ctx := context.Background()
	for b.Loop() {
		if _, err := bk.Work(ctx); err != nil {
			b.Fatal(err)
		}
	}
}
