package scheduler

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// fakeDB is the DB agent, writing to the real store as its grant tool
// would: it grants each claim with the next migration id, and answers each
// review from a script (approved once the script runs out).
type fakeDB struct {
	mu      sync.Mutex
	st      *store.Store
	run     int64
	claims  []plan.Claim
	reviews []plan.SchemaChange
	verdict []plan.Ruling
}

func (f *fakeDB) DecideClaim(ctx context.Context, c plan.Claim) (plan.Ruling, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.claims = append(f.claims, c)
	id := fmt.Sprintf("%04d", len(f.claims))
	return plan.Ruling{Decision: plan.RulingGranted, Reason: "free", Migration: id}, f.st.GrantMigration(ctx, f.run, c.Lease.ID, id, "free")
}

func (f *fakeDB) ReviewChange(_ context.Context, ch plan.SchemaChange) (plan.Ruling, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reviews = append(f.reviews, ch)
	if len(f.verdict) == 0 {
		return plan.Ruling{Decision: plan.RulingApproved, Reason: "safe"}, nil
	}
	ru := f.verdict[0]
	f.verdict = f.verdict[1:]
	return ru, nil
}

func (f *fakeDB) seen() ([]plan.Claim, []plan.SchemaChange) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]plan.Claim(nil), f.claims...), append([]plan.SchemaChange(nil), f.reviews...)
}

// fakeSchema is what each ticket's branch changes inside DB-owned surfaces.
type fakeSchema struct {
	files map[string][]string // by ticket key
}

func (f *fakeSchema) SchemaChange(_ context.Context, _, dir, _ string) ([]string, string, error) {
	files := f.files[keyOf(dir)]
	if len(files) == 0 {
		return nil, "", nil
	}
	return files, "+ALTER TABLE invoices DROP COLUMN total;", nil
}

// withDB gives the scheduler a DB agent and a schema reader, and the run a
// db surface the DB agent owns when owned is set.
func (r *rig) withDB(t *testing.T, s *Scheduler, owned bool, changes map[string][]string) *fakeDB {
	t.Helper()
	owner := ""
	if owned {
		owner = hub.RoleDB
	}
	if err := r.store.SaveSurface(context.Background(), store.Surface{RunID: r.runID, Name: "db", Paths: []string{"db/"}, Owner: owner, Additive: true}); err != nil {
		t.Fatal(err)
	}
	db := &fakeDB{st: r.store, run: r.runID}
	s.d.DB, s.d.Schema = db, &fakeSchema{files: changes}
	return db
}

func TestClaimOnADBOwnedSurfaceGoesToTheDBAgent(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-49")
	decided := r.claimOnStart(t)
	a := &fakeArchitect{}
	s := r.brokered(t, 1, a)
	db := r.withDB(t, s, true, nil)
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if l := <-decided; l.State != store.LeaseGranted {
		t.Errorf("claim = %s (%s), want granted by the DB agent", l.State, l.Reason)
	}
	if _, claims := a.seen(); len(claims) != 0 {
		t.Errorf("the architect was asked %+v, want the DB agent to decide", claims)
	}
	claims, _ := db.seen()
	if len(claims) != 1 || claims[0].Ticket.Title != "Title DEV-49" {
		t.Errorf("DB agent's claims = %+v, want DEV-49's", claims)
	}
	ms, _ := r.store.ListMigrations(context.Background(), r.runID)
	if len(ms) != 1 || ms[0].TicketKey != "DEV-49" {
		t.Errorf("migrations = %+v, want one for DEV-49", ms)
	}
}

func TestWithNoDBOwnedSurfaceNoDBAgentStarts(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-49")
	decided := r.claimOnStart(t)
	a := &fakeArchitect{}
	s := r.brokered(t, 1, a)
	db := r.withDB(t, s, false, map[string][]string{"DEV-49": nil})
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	<-decided
	if claims, reviews := db.seen(); len(claims) != 0 || len(reviews) != 0 {
		t.Errorf("the DB agent saw claims %+v and reviews %+v, want none", claims, reviews)
	}
	if _, claims := a.seen(); len(claims) != 1 {
		t.Errorf("the architect saw %d claims, want the one on its own surface", len(claims))
	}
}

func TestRefusedTableChangeGoesBackToTheBuilderWithTheReason(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	db := r.withDB(t, s, true, map[string][]string{"DEV-1": {"db/0043_drop_total.sql"}})
	db.verdict = []plan.Ruling{{Decision: plan.RulingRefused, Reason: "DEV-12 still reads total; keep it"}}
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	_, reviews := db.seen()
	if len(reviews) != 2 || reviews[0].Ticket.Key != "DEV-1" || reviews[0].Files[0] != "db/0043_drop_total.sql" || !strings.Contains(reviews[0].Diff, "DROP COLUMN") {
		t.Fatalf("reviews = %+v, want DEV-1's change reviewed before each push attempt", reviews)
	}
	if len(r.builder.resumes) != 1 || !strings.Contains(r.builder.resumes[0].Prompt, "DEV-12 still reads total; keep it") {
		t.Errorf("resumes = %+v, want the builder sent back once with the DB agent's reason", r.builder.resumes)
	}
	if got := r.gate.runs["DEV-1"]; got != 2 {
		t.Errorf("review gate ran %d times, want again after the fix", got)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("DEV-1 = %q, want pushed once the DB agent approved", got)
	}
}

func TestTableChangeTheDBAgentKeepsRefusingStalls(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		verdict []plan.Ruling
		resumes int
	}{
		{"refused every round", []plan.Ruling{
			{Decision: plan.RulingRefused, Reason: "no"}, {Decision: plan.RulingRefused, Reason: "no"}, {Decision: plan.RulingRefused, Reason: "still no"},
		}, dbRounds},
		{"undecided", []plan.Ruling{{Decision: plan.RulingRefused, Reason: "the DB agent did not decide", ByConductor: true}}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, "DEV-1")
			s := r.scheduler(t, 1)
			db := r.withDB(t, s, true, map[string][]string{"DEV-1": {"db/0043_drop_total.sql"}})
			db.verdict = c.verdict
			if err := finish(t, runAsync(context.Background(), s)); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got := r.ticket(t, "DEV-1").State; got != StateStalled {
				t.Errorf("DEV-1 = %q, want stalled", got)
			}
			if len(r.builder.resumes) != c.resumes {
				t.Errorf("%d resumes, want %d", len(r.builder.resumes), c.resumes)
			}
			if r.shipper.publishes["DEV-1"] != 0 {
				t.Error("a refused change was pushed")
			}
		})
	}
}
