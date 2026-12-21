package plan

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

func newDB(t *testing.T, st *store.Store, runID int64, rt Runner) *DB {
	t.Helper()
	d, err := NewDB(rt, st, DBConfig{RunID: runID, Dir: "/repo", Args: []string{"--x"}})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// migrationClaim is a builder's claim on the DB agent's migrations surface.
func migrationClaim(t *testing.T, st *store.Store, runID int64, ticket string) Claim {
	t.Helper()
	l, err := st.RequestLease(context.Background(), store.Lease{RunID: runID, Surface: "migrations", TicketKey: ticket, Reason: "add an invoices table"})
	if err != nil {
		t.Fatal(err)
	}
	return Claim{Lease: l, Ticket: Ticket{Key: ticket, Title: "Title " + ticket, Description: "Store invoices."}}
}

func dbEvents(t *testing.T, st *store.Store, runID int64, ticket string) []store.Event {
	t.Helper()
	evs, err := st.ListSubjectEvents(context.Background(), runID, ticket, DBEventKinds...)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func kinds(evs []store.Event) string {
	ks := make([]string, len(evs))
	for i, e := range evs {
		ks[i] = e.Kind
	}
	return strings.Join(ks, ",")
}

// The DB agent is shown each migration id with the request it is open
// under in this run, and where a carried one came from, so a refusal names
// a grant the run has rather than the last run's.
func TestDBAgentSeesTheRequestsItsMigrationIDsAreOpenUnder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, a := brokerStore(t)
	old := migrationClaim(t, st, a, "DEV-127").Lease
	if err := st.GrantMigration(ctx, a, old.ID, "22", "next free id"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTicket(ctx, store.Ticket{RunID: a, Key: "DEV-127", State: "held"}); err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateRun(ctx, store.Run{Epic: "P", StartedBy: "naresh", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSurface(ctx, store.Surface{RunID: b.ID, Name: "migrations", Paths: []string{"db/**"}, Owner: hub.RoleDB}); err != nil {
		t.Fatal(err)
	}
	carried, err := st.GrantProducedLeases(ctx, b.ID, "DEV-127")
	if err != nil || len(carried) != 1 {
		t.Fatalf("GrantProducedLeases = %+v, %v, want the lease carried", carried, err)
	}
	c := migrationClaim(t, st, b.ID, "DEV-60")
	rt := &hubRunner{st: st, run: b.ID, act: func(int) ([][2]string, string) {
		return [][2]string{{"grant", fmt.Sprintf(`{"request":%d,"yes":true,"reason":"free","migration":"23"}`, c.Lease.ID)}}, "Reason: free."
	}}
	if _, err := newDB(t, st, b.ID, rt).DecideClaim(ctx, c); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("- 22: DEV-127, request %d, carried from run %d's request %d", carried[0].ID, a, old.ID)
	for _, w := range []string{want, "Name only these requests"} {
		if !strings.Contains(rt.reqs[0].Prompt, w) {
			t.Errorf("prompt lacks %q:\n%s", w, rt.reqs[0].Prompt)
		}
	}
}

func TestDBAgentGrantsAClaimWithAMigrationID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := brokerStore(t)
	c := migrationClaim(t, st, runID, "DEV-60")
	rt := &hubRunner{st: st, run: runID, act: func(int) ([][2]string, string) {
		return [][2]string{{"grant", `{"request":1,"yes":true,"reason":"nobody else migrates","migration":"20261127_0001"}`}},
			"Reason: nobody else migrates."
	}}
	ru, err := newDB(t, st, runID, rt).DecideClaim(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if ru.Decision != RulingGranted || ru.Migration != "20261127_0001" || ru.Reason != "nobody else migrates" || ru.ByConductor {
		t.Errorf("ruling = %+v, want granted with migration 20261127_0001 and the agent's reason", ru)
	}
	if len(rt.reqs) != 1 {
		t.Fatalf("%d turns, want one", len(rt.reqs))
	}
	req := rt.reqs[0]
	if req.Agent != (runtime.Agent{Role: hub.RoleDB, Name: hub.RoleDB}) || req.SessionID != "" || req.Dir != "/repo" || !strings.Contains(req.Brief, "DB agent") {
		t.Errorf("request = %+v, want a fresh DB agent turn in the repo", req)
	}
	for _, want := range []string{"DEV-60: Title DEV-60", "Store invoices.", "add an invoices table", "db/**", "grant(request 1", "(none yet)"} {
		if !strings.Contains(req.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, req.Prompt)
		}
	}
	if got := inboxOf(t, st, runID, hub.BuilderName("DEV-60")); !strings.Contains(got, "granted") || !strings.Contains(got, "20261127_0001") {
		t.Errorf("builder's inbox = %q, want the grant and its migration id", got)
	}
	evs := dbEvents(t, st, runID, "DEV-60")
	if got := kinds(evs); got != EventDBClaimAsked+","+EventDBClaimGranted {
		t.Errorf("events = %s, want asked then granted", got)
	}
	if state, why, m := DBState(evs); state != DBGranted || why != "nobody else migrates" || m != "20261127_0001" {
		t.Errorf("DBState = %q, %q, %q; want granted with its reason and id", state, why, m)
	}
	checkOneDecision(t, st, runID, store.DecisionLease)
}

// checkOneDecision: the run recorded one decision, of kind.
func checkOneDecision(t *testing.T, st *store.Store, runID int64, kind string) {
	t.Helper()
	if ds, _ := st.ListDecisions(context.Background(), runID); len(ds) != 1 || ds[0].Kind != kind {
		t.Errorf("decisions = %+v, want one %s decision", ds, kind)
	}
}

func TestDBAgentRefusesAClaimWithAReason(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := brokerStore(t)
	c := migrationClaim(t, st, runID, "DEV-60")
	rt := &hubRunner{st: st, run: runID, act: func(int) ([][2]string, string) {
		return [][2]string{{"grant", `{"request":1,"yes":false,"reason":"DEV-12 rewrites that table; wait for it"}`}}, "Reason: wait."
	}}
	ru, err := newDB(t, st, runID, rt).DecideClaim(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if ru.Decision != RulingRefused || ru.Reason != "DEV-12 rewrites that table; wait for it" || ru.Migration != "" {
		t.Errorf("ruling = %+v, want refused with the agent's reason", ru)
	}
	leases, _ := st.ListLeases(ctx, runID)
	if leases[0].State != store.LeaseRefused {
		t.Errorf("lease = %+v, want refused", leases[0])
	}
	if got := inboxOf(t, st, runID, hub.BuilderName("DEV-60")); !strings.Contains(got, "refused") || !strings.Contains(got, "DEV-12 rewrites") {
		t.Errorf("builder's inbox = %q, want the refusal and its reason", got)
	}
	if state, why, _ := DBState(dbEvents(t, st, runID, "DEV-60")); state != DBRefused || !strings.Contains(why, "DEV-12") {
		t.Errorf("DBState = %q, %q; want refused with its reason", state, why)
	}
}

func TestTwoTicketsAskingForMigrationIDsGetDifferentOnes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := brokerStore(t)
	if err := st.SaveSurface(ctx, store.Surface{RunID: runID, Name: "migrations", Paths: []string{"db/**"}, Owner: hub.RoleDB, Additive: true}); err != nil {
		t.Fatal(err)
	}
	first, second := migrationClaim(t, st, runID, "DEV-60"), migrationClaim(t, st, runID, "DEV-61")
	// The second claim's first turn picks the id the first ticket has, as a
	// turn that misread the repo would; the hub refuses it, and the retry
	// takes the next one.
	rt := &hubRunner{st: st, run: runID, act: func(turn int) ([][2]string, string) {
		switch turn {
		case 1:
			return [][2]string{{"grant", `{"request":1,"yes":true,"reason":"free","migration":"0042"}`}}, "Reason: free."
		case 2:
			return [][2]string{{"grant", `{"request":2,"yes":true,"reason":"free","migration":"0042"}`}}, "Reason: free."
		}
		return [][2]string{{"grant", `{"request":2,"yes":true,"reason":"next free","migration":"0043"}`}}, "Reason: next free."
	}}
	d := newDB(t, st, runID, rt)
	a, err := d.DecideClaim(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	b, err := d.DecideClaim(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	if a.Migration != "0042" || b.Migration != "0043" {
		t.Errorf("migrations = %q and %q, want 0042 and 0043", a.Migration, b.Migration)
	}
	if p := rt.reqs[1].Prompt; !strings.Contains(p, "0042") || !strings.Contains(p, "DEV-60") {
		t.Errorf("second claim's prompt does not list 0042 as given to DEV-60:\n%s", p)
	}
	if p := rt.reqs[2].Prompt; !strings.Contains(p, "pick the next free id") {
		t.Errorf("retry's prompt does not say why the last turn failed:\n%s", p)
	}
	ms, _ := st.ListMigrations(ctx, runID)
	if len(ms) != 2 || ms[0].ID == ms[1].ID {
		t.Errorf("migrations = %+v, want two different ids", ms)
	}
}

func TestDBAgentThatDecidesNothingIsRefusedByTheConductor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := brokerStore(t)
	c := migrationClaim(t, st, runID, "DEV-60")
	rt := &hubRunner{st: st, run: runID}
	ru, err := newDB(t, st, runID, rt).DecideClaim(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(rt.reqs) != 2 || ru.Decision != RulingRefused || !ru.ByConductor {
		t.Errorf("%d turns, ruling %+v; want two turns then the conductor's refusal", len(rt.reqs), ru)
	}
	leases, _ := st.ListLeases(ctx, runID)
	if leases[0].State != store.LeaseRefused {
		t.Errorf("lease = %+v, want refused", leases[0])
	}
}

func reviewReply(approve bool, reason string) string {
	b, _ := json.Marshal(map[string]any{"approve": approve, "reason": reason})
	return string(b)
}

var tableChange = SchemaChange{
	Ticket: Ticket{Key: "DEV-60", Title: "Title DEV-60"},
	Files:  []string{"db/0043_drop_total.sql"},
	Diff:   "+ALTER TABLE invoices DROP COLUMN total;",
}

func TestDBAgentReviewsATableChange(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, reply, want, state string
	}{
		{"approved", reviewReply(true, "the column is unused"), RulingApproved, DBApproved},
		{"refused", reviewReply(false, "DEV-12 still reads total; keep it"), RulingRefused, DBChangeRefused},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			st, runID := brokerStore(t)
			rt := &fakeRunner{replies: []string{c.reply}}
			ru, err := newDB(t, st, runID, rt).ReviewChange(ctx, tableChange)
			if err != nil {
				t.Fatal(err)
			}
			if ru.Decision != c.want || ru.Reason == "" || ru.ByConductor {
				t.Errorf("ruling = %+v, want %s with the agent's reason", ru, c.want)
			}
			checkReviewTurn(t, rt.reqs[0])
			evs := dbEvents(t, st, runID, "DEV-60")
			if state, why, _ := DBState(evs); state != c.state || why != ru.Reason {
				t.Errorf("DBState = %q, %q; want %s with the reason", state, why, c.state)
			}
			if got := kinds(evs); !strings.HasPrefix(got, EventDBReviewAsked+",") {
				t.Errorf("events = %s, want the review asked first", got)
			}
			checkOneDecision(t, st, runID, store.DecisionSchema)
		})
	}
}

// checkReviewTurn checks a review is a fresh DB agent turn shown the change.
func checkReviewTurn(t *testing.T, req runtime.Request) {
	t.Helper()
	if req.Agent.Role != hub.RoleDB || req.SessionID != "" {
		t.Errorf("request agent = %+v, want a fresh DB agent turn", req.Agent)
	}
	for _, want := range []string{"db/0043_drop_total.sql", "DROP COLUMN total", "DEV-60", `"approve"`} {
		if !strings.Contains(req.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, req.Prompt)
		}
	}
}

func TestDBReviewWithNoUsableReplyIsRefusedByTheConductor(t *testing.T) {
	t.Parallel()
	st, runID := brokerStore(t)
	rt := &fakeRunner{replies: []string{"looks fine", `{"approve": true}`}}
	ru, err := newDB(t, st, runID, rt).ReviewChange(context.Background(), tableChange)
	if err != nil {
		t.Fatal(err)
	}
	if len(rt.reqs) != 2 || ru.Decision != RulingRefused || !ru.ByConductor {
		t.Errorf("%d turns, ruling %+v; want two turns then the conductor's refusal", len(rt.reqs), ru)
	}
	if !strings.Contains(rt.reqs[1].Prompt, "could not be used") {
		t.Errorf("second prompt does not say why the first reply failed:\n%s", rt.reqs[1].Prompt)
	}
}

func TestDBStateOfATicketTheDBAgentNeverSaw(t *testing.T) {
	t.Parallel()
	if state, why, m := DBState(nil); state != "" || why != "" || m != "" {
		t.Errorf("DBState(nil) = %q, %q, %q; want empty", state, why, m)
	}
}
