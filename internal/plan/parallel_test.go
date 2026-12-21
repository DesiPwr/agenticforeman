package plan

import (
	"slices"
	"strings"
	"testing"
)

func TestParallelismShowsTheChainAndExpectedPeak(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{
		{Name: "api", Paths: []string{"api/**"}, Design: true},
		{Name: "web", Paths: []string{"web/**"}},
	}
	p := Derive(surfaces, []Ticket{
		{Key: "A-1", Produces: []string{"api"}},
		{Key: "A-2", Consumes: []string{"api"}},
		{Key: "A-3", DependsOn: []string{"A-2"}},
		{Key: "A-4", Produces: []string{"web"}},
		{Key: "A-5", Produces: []string{"web"}},
		{Key: "A-6", Produces: []string{"web"}},
	}, nil)
	got := p.Parallelism(0)
	if got.Tickets != 6 {
		t.Errorf("tickets = %d, want 6", got.Tickets)
	}
	if !slices.Equal(got.Chain, []string{"A-1", "A-2", "A-3"}) {
		t.Errorf("chain = %v, want A-1, A-2, A-3: a contract wait, then a blocker", got.Chain)
	}
	// A-1 and the three web tickets start at once: sharing web's files
	// holds nobody apart.
	if got.Peak != 4 {
		t.Errorf("peak = %d, want 4", got.Peak)
	}
	if capped := p.Parallelism(2); capped.Peak != 2 {
		t.Errorf("peak with 2 builders = %d, want 2", capped.Peak)
	}
}

func TestParallelismCountsAConflictSetAsAChain(t *testing.T) {
	t.Parallel()
	p := Derive([]Surface{{Name: "db", Paths: []string{"db/**"}, Owner: "db"}}, []Ticket{
		{Key: "D-1", Produces: []string{"db"}},
		{Key: "D-2", Produces: []string{"db"}},
		{Key: "D-3", Produces: []string{"db"}},
	}, nil)
	got := p.Parallelism(0)
	if got.Peak != 1 || len(got.Chain) != 3 {
		t.Errorf("parallelism = %+v, want a peak of 1 and a chain of all three", got)
	}
}

func TestParallelismSurvivesAContractCycle(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{{Name: "a", Paths: []string{"a/**"}, Design: true}, {Name: "b", Paths: []string{"b/**"}, Design: true}}
	p := Derive(surfaces, []Ticket{
		{Key: "C-1", Produces: []string{"a"}, Consumes: []string{"b"}},
		{Key: "C-2", Produces: []string{"b"}, Consumes: []string{"a"}},
	}, nil)
	got := p.Parallelism(0)
	if got.Tickets != 2 || got.Peak < 1 || len(got.Chain) == 0 {
		t.Errorf("parallelism = %+v, want every ticket counted despite the cycle", got)
	}
}

func TestParallelismTextSaysItInPlainWords(t *testing.T) {
	t.Parallel()
	p := Derive(nil, []Ticket{{Key: "A-1"}, {Key: "A-2", DependsOn: []string{"A-1"}}}, nil)
	out := ParallelismText(p.Parallelism(6))
	for _, want := range []string{"2 tickets", "longest chain of holds and blockers: 2 (A-1, A-2)", "expected peak of builders running: 1 of 6"} {
		if !strings.Contains(out, want) {
			t.Errorf("text lacks %q:\n%s", want, out)
		}
	}
}
