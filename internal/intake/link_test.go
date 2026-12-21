package intake

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

func billingClauses() []IndexedClause {
	return []IndexedClause{
		{ID: "prd-billing@v1.3#4.2.1.s1", Requirement: "4.2.1", Sentence: 1},
		{ID: "prd-billing@v1.3#4.2.1.s2", Requirement: "4.2.1", Sentence: 2},
		{ID: "prd-billing@v1.3#4.2.2.s1", Requirement: "4.2.2", Sentence: 1},
		{ID: "prd-billing@v1.3#5.s1", Requirement: "5", Sentence: 1},
	}
}

func TestReferenced(t *testing.T) {
	tests := []struct {
		name, desc string
		want       []string
	}{
		{name: "clause ids under Requirements", desc: "## Requirements\n\n* prd-billing@v1.3#4.2.1.s2\n",
			want: []string{"prd-billing@v1.3#4.2.1.s2"}},
		{name: "a clause id of an older version", desc: "Carries prd-billing@v1.1#4.2.2.s1.",
			want: []string{"prd-billing@v1.3#4.2.2.s1"}},
		{name: "another document's clause", desc: "Carries prd-login@v1.3#4.2.2.s1.", want: nil},
		{name: "requirement numbers under Requirements", desc: "## Requirements\n\n- 4.2.1\n- 5\n",
			want: []string{"prd-billing@v1.3#4.2.1.s1", "prd-billing@v1.3#4.2.1.s2", "prd-billing@v1.3#5.s1"}},
		{name: "a requirement named in prose", desc: "Builds Req 4.2.2 and requirement 4.2.1.s1.",
			want: []string{"prd-billing@v1.3#4.2.1.s1", "prd-billing@v1.3#4.2.2.s1"}},
		{name: "a bare number in prose", desc: "Takes 5 minutes.", want: nil},
		{name: "a number not in the document", desc: "## Requirements\n\n* 9.9\n", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Referenced("prd-billing", tt.desc, billingClauses()); !slices.Equal(got, tt.want) {
				t.Errorf("Referenced() = %q, want %q", got, tt.want)
			}
		})
	}
}

// mapper writes the mapping it is given into the intake directory its
// prompt names, and keeps the request.
type mapper struct {
	write string
	req   runtime.Request
	err   error
}

func (m *mapper) Start(_ context.Context, req runtime.Request) (runtime.Result, error) {
	m.req = req
	_, rest, _ := strings.Cut(req.Prompt, "The intake directory is ")
	dir, _, _ := strings.Cut(rest, ". ")
	if m.write != "" {
		if err := os.WriteFile(filepath.Join(dir, MappingFile), []byte(m.write), 0o600); err != nil {
			return runtime.Result{}, fmt.Errorf("write the mapping: %w", err)
		}
	}
	return runtime.Result{}, m.err
}

func TestMapTicketsKeepsOnlyKnownTicketsAndClauses(t *testing.T) {
	dir := t.TempDir()
	m := &mapper{write: `{"tickets": [
		{"ticket": "BILL-1", "clauses": ["prd-billing@v1.3#5.s1", "prd-billing@v9#1.s1"]},
		{"ticket": "BILL-9", "clauses": ["prd-billing@v1.3#5.s1"]}]}`}
	j := Job{Dir: dir, Repo: t.TempDir(), Name: "prd-billing", Version: "1.3", Epic: "BILL", Text: "# Billing", Clauses: billingClauses()}
	got, err := MapTickets(context.Background(), m, j, []TicketText{{Key: "BILL-1", Title: "Totals", Description: "Sums lines"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !slices.Equal(got["BILL-1"], []string{"prd-billing@v1.3#5.s1"}) {
		t.Errorf("mapping = %v; want BILL-1 to clause 5 only", got)
	}
	if m.req.Agent.Role != RoleMap || !strings.Contains(m.req.Brief, "Write nothing else") {
		t.Errorf("request = %+v; want the mapping role and its read-only brief", m.req.Agent)
	}
	if b, err := os.ReadFile(filepath.Join(dir, TicketsFile)); err != nil || !strings.Contains(string(b), "Sums lines") {
		t.Errorf("tickets file = %q, %v; want the tickets written for the agent", b, err)
	}
}

func TestMapTicketsFails(t *testing.T) {
	j := Job{Dir: t.TempDir(), Repo: t.TempDir(), Name: "prd-billing", Version: "1.3", Clauses: billingClauses()}
	one := []TicketText{{Key: "BILL-1"}}
	if _, err := MapTickets(context.Background(), &mapper{}, j, one); err == nil {
		t.Error("no mapping written: want an error")
	}
	if _, err := MapTickets(context.Background(), &mapper{write: "{"}, j, one); !errors.Is(err, ErrMalformed) {
		t.Errorf("bad JSON = %v; want ErrMalformed", err)
	}
	if _, err := MapTickets(context.Background(), &mapper{err: errors.New("usage")}, j, one); err == nil {
		t.Error("a failed turn: want an error")
	}
}
