package app

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// staleT2 keeps prd v1 with T-2 carrying its clause, then v2: T-2's clause
// is no longer at the latest version.
func staleT2(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	if _, err := st.CreateIntake(ctx, store.IntakeDoc{Name: "prd", Version: "1", Epic: "Billing", Format: "markdown"},
		[]store.IntakeClause{{ID: "prd@v1#1.s1", Requirement: "1", Sentence: 1, Text: "Totals add up."}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLedger(ctx, store.LedgerEntry{Clause: "prd@v1#1.s1", Ticket: "T-2", State: store.LedgerCarried}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateIntake(ctx, store.IntakeDoc{Name: "prd", Version: "2", Epic: "Billing", Format: "markdown"}, nil); err != nil {
		t.Fatal(err)
	}
}

const staleWhy = "prd@v1#1.s1 (prd is at v2)"

func TestMakePlanLeavesOutATicketOnAnOldClause(t *testing.T) {
	t.Parallel()
	st, _ := openAppStore(t)
	staleT2(t, st)
	for _, picked := range [][]string{{"T-1", "T-2"}, nil} {
		tr := &fakeLister{set: tracker.ReadySet{Ready: []tracker.Ticket{{Key: "T-1", Project: "Billing"}, {Key: "T-2", Project: "Billing"}}}}
		o := planOpts(t, t.TempDir())
		o.Tickets = picked
		var out bytes.Buffer
		_, p, err := makePlan(context.Background(), st, o, planNames{}, tr, &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces")}}, &out)
		if err != nil {
			t.Fatalf("picked %v: %v", picked, err)
		}
		if !slices.Equal(p.Order, []string{"T-1"}) {
			t.Errorf("picked %v: planned %v, want T-1 only", picked, p.Order)
		}
		if len(p.LeftOut) != 1 || p.LeftOut[0].Key != "T-2" || !strings.Contains(p.LeftOut[0].Reason, staleWhy) {
			t.Errorf("picked %v: left out %+v, want T-2 naming its old clause", picked, p.LeftOut)
		}
		if !strings.Contains(out.String(), staleWhy) {
			t.Errorf("picked %v: plan does not say why T-2 is left out:\n%s", picked, out.String())
		}
	}
}

func TestMakePlanRefusesAPickedTicketOnAnOldClause(t *testing.T) {
	t.Parallel()
	st, _ := openAppStore(t)
	staleT2(t, st)
	tr := &fakeLister{set: tracker.ReadySet{Ready: []tracker.Ticket{{Key: "T-2", Project: "Billing"}}}}
	o := planOpts(t, t.TempDir())
	o.Tickets = []string{"T-2"}
	_, _, err := makePlan(context.Background(), st, o, planNames{}, tr, mustNotRun{t}, &bytes.Buffer{})
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "T-2: ") || !strings.Contains(err.Error(), staleWhy) {
		t.Fatalf("err = %v, want a refusal naming T-2's old clause", err)
	}
}
