package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

func (b *apiBackend) Intake(_ context.Context, r api.IntakeRequest) (api.IntakeDoc, error) {
	if r.DeltaFrom != "" {
		return deltaDoc(r), b.record("intake %s %s from=%s", r.Name, r.Epic, r.DeltaFrom)
	}
	return api.IntakeDoc{ID: 3, Name: r.Name, Epic: r.Epic, Format: r.Format, Version: "1.3", Clauses: 42},
		b.record("intake %s %s %s v=%s text=%q", r.Name, r.Epic, r.Format, r.Version, r.Text)
}

func (b *apiBackend) IntakeDocs(context.Context) ([]api.IntakeDoc, error) {
	return []api.IntakeDoc{{ID: 3, Name: "prd-billing", Epic: "DEV-10", Version: "1.3", Clauses: 42, Created: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}},
		b.record("intake docs")
}

func (b *apiBackend) IntakeClauses(_ context.Context, id int64) ([]api.Clause, error) {
	if b.empty {
		return nil, b.record("intake clauses %d", id)
	}
	return []api.Clause{
		{ID: "prd-billing@v1.3#4.2.1.s1", Requirement: "4.2.1", Sentence: 1, Text: "Totals add up.", Ledger: []api.LedgerEntry{
			{Ticket: "BILL-12", State: "carried"}, {State: "deferred", Reason: "phase 2"}}},
		{ID: "prd-billing@v1.3#4.2.1.s2", Requirement: "4.2.1", Sentence: 2, Label: "Scope", Text: "All tenants."},
	}, b.record("intake clauses %d", id)
}

func (b *apiBackend) lastCall() string {
	calls := b.seen()
	if len(calls) == 0 {
		return ""
	}
	return calls[len(calls)-1]
}

func writeDoc(t *testing.T, name, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestIntakeCommands(t *testing.T) {
	doc := writeDoc(t, "PRD Billing.md", "# x")
	tests := []struct {
		name     string
		args     []string
		empty    bool
		wantCall string
		wantOut  []string
	}{
		{name: "take in, name and format from the file", args: []string{"intake", doc, "--epic", "DEV-10"},
			wantCall: `intake prd-billing DEV-10 markdown v= text="# x"`,
			wantOut:  []string{"Took in prd-billing v1.3 for DEV-10 as intake 3: 42 clauses.", "afm intake show 3"}},
		{name: "flags before the file, all given", args: []string{"intake", "--epic", "DEV-10", "--version", "v2", "--name", "billing", "--format", "markdown", doc},
			wantCall: `intake billing DEV-10 markdown v=v2 text="# x"`},
		{name: "show", args: []string{"intake", "show", "3"}, wantCall: "intake clauses 3",
			wantOut: []string{"prd-billing@v1.3#4.2.1.s1  Totals add up.  [BILL-12; deferred: phase 2]\n", "prd-billing@v1.3#4.2.1.s2  Scope: All tenants.\n"}},
		{name: "show none", args: []string{"intake", "show", "3"}, empty: true, wantCall: "intake clauses 3", wantOut: []string{"No clauses."}},
		{name: "list", args: []string{"intake", "list"}, wantCall: "intake docs",
			wantOut: []string{"3", "prd-billing", "1.3", "DEV-10", "42"}},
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

func TestIntakeUsage(t *testing.T) {
	doc := writeDoc(t, "prd.md", "# x")
	for _, args := range [][]string{
		{"intake"},
		{"intake", doc},
		{"intake", "--epic", "DEV-1"},
		{"intake", "--epic", "DEV-1", doc, "extra"},
		{"intake", "show"},
		{"intake", "show", "x"},
		{"intake", "show", "0"},
		{"intake", "--epic", "DEV-1", writeDoc(t, "README", "x")},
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

func TestIntakeFailures(t *testing.T) {
	b := &apiBackend{err: fmt.Errorf("prd v1.3 is already taken in as intake 2: %w", api.ErrConflict)}
	a, _, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"intake", writeDoc(t, "prd.md", "x"), "--epic", "DEV-1"}); code != exitFailed ||
		!strings.Contains(stderr.String(), "already taken in as intake 2") {
		t.Errorf("a repeated version: exit %d, %s", code, stderr)
	}
	a, _, stderr = apiApp(t, &apiBackend{})
	if code := a.Run(context.Background(), []string{"intake", filepath.Join(t.TempDir(), "gone.md"), "--epic", "DEV-1"}); code != exitFailed ||
		!strings.Contains(stderr.String(), "gone.md") {
		t.Errorf("a missing file: exit %d, %s", code, stderr)
	}
}
