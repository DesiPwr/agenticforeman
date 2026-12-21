package app

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// The conductor's budget for twenty workers at their normal intervals
// : a heartbeat every fleet.DefaultCheckIn and a resources report
// every capacity.DefaultReportEvery from each.
const (
	loadWorkers = 20
	// loadRowsPerMinute is the store rows twenty workers may write a
	// minute: a heartbeat writes one (the machine seen), a report two (its
	// figures and its whole report), and thinning a few more. That is 240
	// and 80, 320 a minute; the budget leaves room for an alert.
	loadRowsPerMinute = 400
	// loadCPUBudget is the CPU the conductor may spend on one minute of
	// their traffic: a sixth of a percent of one core. Measured at about
	// 26 ms on an M-series Mac; weighing slots or sweeping the history on
	// every report took about 185 ms.
	loadCPUBudget = 100 * time.Millisecond
	// loadHistory is the history each worker already has, every 30
	// seconds, so a report that swept it each time would show.
	loadHistory = 26 * time.Hour
)

// loadRig is a conductor with twenty online workers and a count of every
// row written to its store.
type loadRig struct {
	b       *backend
	watcher *fleet.Watcher
	names   []string
	count   *sql.DB
	now     time.Time
}

// newLoadRig is a conductor's backend on a fresh store, all a report and
// a heartbeat touch, made for a test or a benchmark alike.
func newLoadRig(tb testing.TB) *loadRig {
	tb.Helper()
	ctx := context.Background()
	path := filepath.Join(tb.TempDir(), "afm.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = st.Close() })
	r := &loadRig{now: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	r.b = newBackend(st, backendConfig{StorePath: path, Now: func() time.Time { return r.now }})
	r.watcher = fleet.New(fleet.Config{Store: st, Now: func() time.Time { return r.now }})
	for i := range loadWorkers {
		name := fmt.Sprintf("w%02d", i+1)
		if _, err := st.CreateMachine(ctx, store.Machine{Name: name, Owner: "ann", State: store.MachineOnline,
			SlotsOffered: 4, SlotsAllowed: 4, Servers: []string{store.AllServers}}); err != nil {
			tb.Fatal(err)
		}
		r.names = append(r.names, name)
	}
	r.count = openSide(tb, path)
	r.seedHistory(tb)
	countWrites(tb, r.count)
	return r
}

// openSide is a second connection to the store at path, beside afm's.
func openSide(tb testing.TB, path string) *sql.DB {
	tb.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(10000)")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = db.Close() })
	return db
}

// seedHistory gives every worker loadHistory of figures and reports, one
// every 30 seconds, before the count starts.
func (r *loadRig) seedHistory(tb testing.TB) {
	tb.Helper()
	from := r.now.Add(-loadHistory).Unix()
	n := int(loadHistory / (30 * time.Second))
	for _, tbl := range []string{"machine_figures", "machine_resources"} {
		cols, vals := "machine_id, at", "m.id, strftime('%Y-%m-%dT%H:%M:%SZ', ? + 30 * k.i, 'unixepoch')"
		if tbl == "machine_resources" {
			cols, vals = cols+", body", vals+", '{}'"
		}
		q := fmt.Sprintf(`WITH RECURSIVE k(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM k WHERE i + 1 < ?)
			INSERT INTO %s (%s) SELECT %s FROM machines m, k`, tbl, cols, vals)
		if _, err := r.count.ExecContext(context.Background(), q, n, from); err != nil {
			tb.Fatal(err)
		}
	}
}

// countWrites adds a trigger to every table of db's store that counts
// each row inserted, updated or deleted, from any connection.
func countWrites(tb testing.TB, db *sql.DB) {
	tb.Helper()
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `CREATE TABLE zz_writes (n INTEGER NOT NULL); INSERT INTO zz_writes VALUES (0)`); err != nil {
		tb.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name != 'zz_writes'`)
	if err != nil {
		tb.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			tb.Fatal(err)
		}
		tables = append(tables, n)
	}
	if err := rows.Close(); err != nil {
		tb.Fatal(err)
	}
	for _, tbl := range tables {
		for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
			q := fmt.Sprintf(`CREATE TRIGGER zz_%s_%s AFTER %s ON %q BEGIN UPDATE zz_writes SET n = n + 1; END`, tbl, op, op, tbl)
			if _, err := db.ExecContext(ctx, q); err != nil {
				tb.Fatal(err)
			}
		}
	}
}

func (r *loadRig) writes(tb testing.TB) int {
	tb.Helper()
	var n int
	if err := r.count.QueryRowContext(context.Background(), `SELECT n FROM zz_writes`).Scan(&n); err != nil {
		tb.Fatal(err)
	}
	return n
}

// minute plays one minute of every worker's traffic, each heartbeat and
// report as it arrives on the conductor, its clock moving with them.
func (r *loadRig) minute(tb testing.TB) {
	tb.Helper()
	ctx := context.Background()
	start := r.now
	for at := time.Duration(0); at < time.Minute; at += fleet.DefaultCheckIn {
		r.now = start.Add(at)
		for i, name := range r.names {
			if _, err := r.watcher.CheckIn(ctx, workerproto.Heartbeat{Machine: name, At: r.now, Leases: []string{}}); err != nil {
				tb.Fatal(err)
			}
			if at%capacity.DefaultReportEvery == 0 {
				rep := calmReport(name, r.now, 4)
				rep.SlotsBusy = i % 3
				if err := r.b.ReportResources(ctx, name, rep); err != nil {
					tb.Fatal(err)
				}
			}
		}
	}
	r.now = start.Add(time.Minute)
}

func cpuTime() time.Duration {
	var u syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
		return 0
	}
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

// Heartbeats and figures from twenty workers at their normal
// intervals keep the conductor's store writes and CPU within the budget.
// Not parallel, so the CPU it reads is its own.
func TestTwentyWorkersStayWithinTheConductorsBudget(t *testing.T) {
	r := newLoadRig(t)
	r.minute(t) // the first minute sets up what later ones reuse
	const minutes = 3
	w0, c0 := r.writes(t), cpuTime()
	for range minutes {
		r.minute(t)
	}
	rows := (r.writes(t) - w0) / minutes
	cpu := (cpuTime() - c0) / minutes
	t.Logf("twenty workers a minute: %d rows written, %s CPU (budget %d rows, %s, x%d under the race detector)",
		rows, cpu, loadRowsPerMinute, loadCPUBudget, raceSlowdown)
	if rows > loadRowsPerMinute {
		t.Errorf("twenty workers write %d rows a minute; the budget is %d", rows, loadRowsPerMinute)
	}
	if budget := loadCPUBudget * raceSlowdown; cpu > budget {
		t.Errorf("a minute of twenty workers takes %s of CPU; the budget is %s", cpu, budget)
	}
}

// BenchmarkTwentyWorkersAMinute measures one minute of twenty workers'
// heartbeats and reports on the conductor, with the rows it writes.
func BenchmarkTwentyWorkersAMinute(b *testing.B) {
	r := newLoadRig(b)
	r.minute(b)
	w0, c0 := r.writes(b), cpuTime()
	b.ResetTimer()
	for b.Loop() {
		r.minute(b)
	}
	b.ReportMetric(float64(r.writes(b)-w0)/float64(b.N), "rows/minute")
	b.ReportMetric(float64(cpuTime()-c0)/float64(b.N)/float64(time.Millisecond), "cpu-ms/minute")
}
