package app

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

const (
	totalsS1 = "prd-billing@v1.3#4.2.1.s1"
	scopeS2  = "prd-billing@v1.3#4.2.1.s2"
)

// leftOutWrites drafts one ticket carrying the first clause, with a
// criterion keeping the total unchanged, and a ledger that leaves the
// second clause out.
func leftOutWrites() map[string]map[string]string {
	return map[string]map[string]string{
		intake.RoleReview: {intake.QuestionsFile: `{"answered": [], "questions": []}`},
		intake.RoleDraft: {
			intake.DraftsFile: `{"tickets": [{"id": "T1", "title": "Totals", "kind": "consumer", "repo": "web", "size": "L",
				"criteria": ["Sums lines", "The total stays unchanged"], "clauses": ["` + totalsS1 + `"], "depends_on": []}]}`,
			intake.LedgerFile: `{"clauses": [{"clause": "` + totalsS1 + `", "status": "carried", "tickets": ["T1"]}]}`,
		},
	}
}

func draftedBackend(t *testing.T, writes map[string]map[string]string) (*backend, int64, api.IntakeDraft) {
	t.Helper()
	b, id := draftBackend(t, &intakeAgents{writes: writes}, pack.Pack{})
	d, err := draftNow(context.Background(), b, id, api.IntakeDraftRequest{Repo: t.TempDir()})
	if err != nil {
		t.Fatalf("IntakeDraft: %v", err)
	}
	return b, id, d
}

func TestIntakeDraftsAreStored(t *testing.T) {
	t.Parallel()
	b, id, _ := draftedBackend(t, leftOutWrites())
	ds, err := b.IntakeDrafts(context.Background(), id)
	if err != nil || len(ds) != 1 {
		t.Fatalf("IntakeDrafts = %+v, %v", ds, err)
	}
	d := ds[0]
	if d.ID != "T1" || d.Summary != "Totals" || d.Repo != "web" || d.Size != "L" || d.Kind != "consumer" ||
		len(d.Criteria) != 2 || !slices.Equal(d.Clauses, []string{totalsS1}) || d.DependsOn == nil {
		t.Errorf("draft = %+v", d)
	}
	if _, err := b.IntakeDrafts(context.Background(), id+3); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("unknown intake: %v, want ErrNotFound", err)
	}
}

// An uncarried clause blocks the intake and is listed; deferring it with a
// reason clears it; deferring it without one is refused.
func TestIntakeUncarriedClauseBlocksUntilDeferredWithAReason(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b, id, d := draftedBackend(t, leftOutWrites())
	if !slices.Equal(d.Uncarried, []string{scopeS2}) {
		t.Errorf("draft's uncarried = %v, want [%s]", d.Uncarried, scopeS2)
	}
	st, err := b.IntakeStatus(ctx, id)
	if err != nil || st.Stage != api.IntakeUncarried || !slices.Equal(st.Uncarried, []string{scopeS2}) {
		t.Fatalf("status = %+v, %v; want uncarried listing %s", st, err, scopeS2)
	}
	l, err := b.IntakeLedger(ctx, id)
	if err != nil || len(l.Rows) != 2 || !slices.Equal(l.Uncarried, []string{scopeS2}) {
		t.Fatalf("ledger = %+v, %v", l, err)
	}
	if r := l.Rows[0]; r.Status != "carried" || !slices.Equal(r.Drafts, []string{"T1"}) || r.Clause.ID != totalsS1 || r.Clause.Text == "" {
		t.Errorf("row 0 = %+v, want carried by T1 with its text", r)
	}
	if r := l.Rows[1]; r.Status != intake.NotCarried {
		t.Errorf("row 1 = %+v, want uncarried", r)
	}

	err = b.SetLedger(ctx, api.LedgerEntry{Clause: scopeS2, State: "deferred"})
	if !errors.Is(err, api.ErrInvalid) {
		t.Errorf("deferred without a reason: %v, want ErrInvalid", err)
	}
	if st, _ := b.IntakeStatus(ctx, id); st.Stage != api.IntakeUncarried {
		t.Errorf("stage after a refused mark = %s, want still uncarried", st.Stage)
	}

	if err := b.SetLedger(ctx, api.LedgerEntry{Clause: scopeS2, State: "deferred", Reason: "tenants come in phase 2"}); err != nil {
		t.Fatalf("defer with a reason: %v", err)
	}
	st, err = b.IntakeStatus(ctx, id)
	if err != nil || st.Stage != api.IntakeDrafted || len(st.Uncarried) != 0 {
		t.Errorf("status after deferring = %+v, %v; want drafted", st, err)
	}
	l, _ = b.IntakeLedger(ctx, id)
	if r := l.Rows[1]; r.Status != "deferred" || r.Reason != "tenants come in phase 2" {
		t.Errorf("row 1 after deferring = %+v", r)
	}
}

func TestIntakeLedgerFlagsUnchangedCriteria(t *testing.T) {
	t.Parallel()
	b, id, _ := draftedBackend(t, leftOutWrites())
	l, err := b.IntakeLedger(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(l.Flagged, []string{totalsS1}) || len(l.Rows[0].Flags) != 1 || l.Rows[0].Flags[0].Draft != "T1" {
		t.Errorf("flagged = %v, row 0 flags = %+v; want T1 flagged on %s", l.Flagged, l.Rows[0].Flags, totalsS1)
	}
}

// Drafting's own marks are kept: nothing to build reads back as nothing.
func TestIntakeLedgerKeepsDraftingsMarks(t *testing.T) {
	t.Parallel()
	b, id, d := draftedBackend(t, draftWrites(totalsS1))
	if len(d.Uncarried) != 0 {
		t.Errorf("uncarried = %v, want none", d.Uncarried)
	}
	l, err := b.IntakeLedger(context.Background(), id)
	if err != nil || l.Rows[1].Status != "nothing" || l.Rows[1].Reason != "already true" {
		t.Fatalf("ledger = %+v, %v", l, err)
	}
	if st, _ := b.IntakeStatus(context.Background(), id); st.Stage != api.IntakeDrafted {
		t.Errorf("stage = %s, want drafted", st.Stage)
	}
}

func TestIntakeLedgerBeforeDrafting(t *testing.T) {
	t.Parallel()
	b, id := draftBackend(t, &intakeAgents{}, pack.Pack{})
	l, err := b.IntakeLedger(context.Background(), id)
	if err != nil || len(l.Rows) != 2 || len(l.Uncarried) != 2 {
		t.Errorf("ledger = %+v, %v; want both clauses uncarried", l, err)
	}
	if _, err := b.IntakeLedger(context.Background(), id+4); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("unknown intake: %v, want ErrNotFound", err)
	}
}
