package plan

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The architect records which other planned tickets a ticket builds on, and
// the plan makes it wait for them to merge rather than calling it ready.
func TestPlannerRecordsWhatATicketBuildsOn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	rt := &fakeRunner{replies: []string{
		`{"surfaces": [], "reason": "no shared code"}`,
		`{"choices": {"size": "M"}, "reason": "adds the intake store"}`,
		`{"choices": {"size": "S"}, "builds_on": ["DEV-154"], "reason": "reads the intake store DEV-154 adds"}`,
	}}
	tickets := []Ticket{{Key: "DEV-154", Title: "Intake store"}, {Key: "DEV-155", Title: "Intake review"}}

	p, err := newPlanner(t, st, r.ID, rt, t.TempDir()).Plan(ctx, tickets)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	a, _ := p.Ticket("DEV-154")
	b, _ := p.Ticket("DEV-155")
	if !a.Ready() || len(a.BuildsOn) != 0 {
		t.Errorf("DEV-154 = %+v, want ready, building on nothing", a)
	}
	if b.Ready() || !slices.Equal(b.BuildsOn, []string{"DEV-154"}) || !slices.Equal(b.WaitsForTickets, []string{"DEV-154"}) {
		t.Errorf("DEV-155 = %+v, want waiting on DEV-154, which it builds on", b)
	}
	if !slices.Equal(p.Order, []string{"DEV-154", "DEV-155"}) {
		t.Errorf("order = %v, want DEV-154 first", p.Order)
	}
	prompt := rt.reqs[2].Prompt
	for _, want := range []string{"builds_on", "DEV-154: Intake store", "needs code"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("classification prompt lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(rt.reqs[2].Prompt, "- DEV-155: Intake review") {
		t.Errorf("DEV-155 is offered as building on itself:\n%s", prompt)
	}
	ds, _ := st.ListDecisions(ctx, r.ID)
	if got := ds[len(ds)-1].Answer; got != "size=S, builds_on=DEV-154" {
		t.Errorf("recorded answer = %q", got)
	}
	if text := Format(store.Run{ID: r.ID}, p, store.Plan{}, nil); !strings.Contains(text, "Waits for DEV-154 to merge: it builds on DEV-154's code (a blocker)") {
		t.Errorf("plan text does not say DEV-155 waits for DEV-154 to merge:\n%s", text)
	}
}

// A ticket whose tracker blocker was closed without its work done
// comes out of planning ready, and the plan text says the blocker was
// resolved without merging.
func TestPlannerKeepsABlockerClosedWithoutWork(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	rt := &fakeRunner{replies: []string{
		`{"surfaces": [], "reason": "no shared code"}`,
		`{"choices": {"size": "S"}, "reason": "a page"}`,
	}}
	p, err := newPlanner(t, st, r.ID, rt, t.TempDir()).Plan(ctx, []Ticket{{Key: "DEV-160", Title: "Invoice page", ClosedBlockers: []string{"DEV-159"}}})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	e, _ := p.Ticket("DEV-160")
	if !e.Ready() || !slices.Equal(e.ClosedBlockers, []string{"DEV-159"}) {
		t.Errorf("DEV-160 = %+v, want ready, its closed blocker DEV-159 recorded", e)
	}
	text := Format(store.Run{ID: r.ID}, p, store.Plan{}, nil)
	if !strings.Contains(text, "Does not wait for DEV-159") || !strings.Contains(text, "resolved without merging") || !strings.Contains(text, "DEV-160  independent  S  ready") {
		t.Errorf("plan text does not show DEV-160 ready with DEV-159 resolved without merging:\n%s", text)
	}
}

func TestCheckChoicesBuildsOn(t *testing.T) {
	t.Parallel()
	q := Question{Choices: []Choice{{Name: "size", Options: []string{"S", "M"}}}, BuildsOnFrom: []string{"DEV-1", "DEV-2"}}
	for name, tc := range map[string]struct {
		reply string
		want  []string
		ok    bool
	}{
		"none":         {`{"choices": {"size": "S"}, "reason": "r"}`, nil, true},
		"empty":        {`{"choices": {"size": "S"}, "builds_on": [], "reason": "r"}`, []string{}, true},
		"one":          {`{"choices": {"size": "S"}, "builds_on": ["DEV-2"], "reason": "r"}`, []string{"DEV-2"}, true},
		"not offered":  {`{"choices": {"size": "S"}, "builds_on": ["DEV-9"], "reason": "r"}`, nil, false},
		"twice":        {`{"choices": {"size": "S"}, "builds_on": ["DEV-1", "DEV-1"], "reason": "r"}`, nil, false},
		"never asked":  {`{"choices": {"size": "S"}, "builds_on": ["DEV-1"], "reason": "r"}`, nil, false},
		"empty answer": {`{"choices": {"size": "S"}, "builds_on": [""], "reason": "r"}`, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			q := q
			if name == "never asked" {
				q.BuildsOnFrom = nil
			}
			got, err := checkChoices(q, tc.reply)
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v, want ok %v", err, tc.ok)
			}
			if tc.ok && !slices.Equal(got.BuildsOn, tc.want) {
				t.Errorf("builds_on = %v, want %v", got.BuildsOn, tc.want)
			}
		})
	}
}

// What a ticket builds on and its tracker blockers are one wait: for each
// to merge. WaitsFor names only those in the plan.
func TestDeriveBuildsOnAndBlockersWaitForTheMerge(t *testing.T) {
	t.Parallel()
	p := Derive(nil, []Ticket{
		{Key: "DEV-1"},
		{Key: "DEV-2", BuildsOn: []string{"DEV-1"}},
		{Key: "DEV-3", DependsOn: []string{"DEV-1", "DEV-99"}, BuildsOn: []string{"DEV-2", "DEV-1"}},
	}, nil)
	e, _ := p.Ticket("DEV-3")
	if !slices.Equal(e.WaitsForTickets, []string{"DEV-1", "DEV-2", "DEV-99"}) {
		t.Errorf("DEV-3 waits for %v", e.WaitsForTickets)
	}
	for key, want := range map[string][]string{"DEV-1": nil, "DEV-2": {"DEV-1"}, "DEV-3": {"DEV-1", "DEV-2"}, "DEV-7": nil} {
		if got := p.WaitsFor(key); !slices.Equal(got, want) {
			t.Errorf("WaitsFor(%s) = %v, want %v", key, got, want)
		}
	}
	if !slices.Equal(p.Order, []string{"DEV-1", "DEV-2", "DEV-3"}) {
		t.Errorf("order = %v, want what others build on first", p.Order)
	}
}
