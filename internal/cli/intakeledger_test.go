package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/intake"
)

func (b *apiBackend) IntakeDrafts(_ context.Context, id int64) ([]api.Draft, error) {
	return []api.Draft{{ID: "T1", Summary: "Totals", Kind: "consumer", Repo: "web", Size: "M",
		Criteria: []string{"Sums lines"}, Clauses: []string{"prd@v1#1.s1"}}}, b.record("intake drafts %d", id)
}

func (b *apiBackend) IntakeLedger(_ context.Context, id int64) (api.IntakeLedger, error) {
	if b.empty {
		return api.IntakeLedger{ID: id, Rows: []api.LedgerRow{
			{Clause: api.Clause{ID: "prd@v1#1.s1", Text: "Totals add up."}, Status: "carried", Drafts: []string{"T1"}},
		}}, b.record("intake ledger %d", id)
	}
	return api.IntakeLedger{ID: id, Rows: []api.LedgerRow{
		{Clause: api.Clause{ID: "prd@v1#1.s1", Text: "Totals add up."}, Status: "carried", Drafts: []string{"T1"}, Tickets: []string{"BILL-12"},
			Flags: []intake.Flag{{Draft: "T1", Criterion: "Totals stay unchanged", Clause: "prd@v1#1.s1",
				Why: `the criterion keeps "Totals" as it is, where the clause changes it`}}},
		{Clause: api.Clause{ID: "prd@v1#1.s2", Label: "Scope", Text: "All tenants."}, Status: "deferred", Reason: "phase 2"},
		{Clause: api.Clause{ID: "prd@v1#2.s1", Text: "Exports."}, Status: "nothing", Reason: "built"},
		{Clause: api.Clause{ID: "prd@v1#3.s1", Text: "Emails."}, Status: "uncarried"},
	}, Uncarried: []string{"prd@v1#3.s1"}, Flagged: []string{"prd@v1#1.s1"}}, b.record("intake ledger %d", id)
}

func TestIntakeLedgerCommands(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		empty    bool
		wantCall string
		wantOut  []string
	}{
		{name: "ledger", args: []string{"intake", "show", "3", "--ledger"}, wantCall: "intake ledger 3", wantOut: []string{
			"prd@v1#1.s1  carried by T1, BILL-12\n    Totals add up.\n    flagged: T1 \"Totals stay unchanged\": the criterion keeps \"Totals\" as it is, where the clause changes it\n",
			"prd@v1#1.s2  deferred: phase 2\n    Scope: All tenants.\n",
			"prd@v1#2.s1  nothing to build: built\n",
			"prd@v1#3.s1  uncarried\n",
			"Ledger: 1 carried, 1 nothing to build, 1 deferred, 1 uncarried, 1 flagged.",
			"Intake 3 cannot move on while 1 clause is uncarried: prd@v1#3.s1",
		}},
		{name: "ledger flag first", args: []string{"intake", "show", "--ledger", "3"}, empty: true, wantCall: "intake ledger 3",
			wantOut: []string{"Ledger: 1 carried, 0 nothing to build, 0 deferred, 0 uncarried, 0 flagged.\nEvery clause is carried"}},
		{name: "defer", args: []string{"intake", "mark", "prd@v1#3.s1", "deferred", "--reason", "phase 2"},
			wantCall: "ledger prd@v1#3.s1  deferred", wantOut: []string{"prd@v1#3.s1 is deferred: phase 2."}},
		{name: "nothing", args: []string{"intake", "mark", "--reason", "built", "prd@v1#3.s1", "nothing"},
			wantCall: "ledger prd@v1#3.s1  nothing", wantOut: []string{"prd@v1#3.s1 is nothing to build: built."}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &apiBackend{empty: tt.empty}
			a, stdout, stderr := apiApp(t, b)
			if code := a.Run(context.Background(), tt.args); code != exitOK {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			if got := b.lastCall(); got != tt.wantCall {
				t.Errorf("call = %q, want %q", got, tt.wantCall)
			}
			for _, want := range tt.wantOut {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("output lacks %q:\n%s", want, stdout)
				}
			}
		})
	}
}

func TestIntakeMarkUsage(t *testing.T) {
	for _, args := range [][]string{
		{"intake", "mark", "prd@v1#3.s1", "deferred"},
		{"intake", "mark", "prd@v1#3.s1", "deferred", "--reason", " "},
		{"intake", "mark", "prd@v1#3.s1", "carried", "--reason", "x"},
		{"intake", "mark", "prd@v1#3.s1", "--reason", "x"},
		{"intake", "show", "3", "--ledger", "extra"},
	} {
		b := &apiBackend{}
		a, _, stderr := apiApp(t, b)
		if code := a.Run(context.Background(), args); code != exitUsage {
			t.Errorf("%v: exit %d, want usage: %s", args, code, stderr)
		}
		if b.lastCall() != "" {
			t.Errorf("%v: called %q", args, b.lastCall())
		}
	}
}
