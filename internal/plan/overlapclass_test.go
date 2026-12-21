package plan

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// screenPlan is a case where XY-4077 and XY-4080 both produce the agent
// desk screen, which allows one holder, so the rule cannot class them.
func screenPlan() Plan {
	return Derive([]Surface{{Name: "desk.screen", Paths: []string{"web/desk/**"}, Design: true}}, []Ticket{
		{Key: "XY-4077", Title: "Add note, Escalate, Open ticket forms", Produces: []string{"desk.screen"}},
		{Key: "XY-4080", Title: "Chargeback form", Produces: []string{"desk.screen"}},
	}, nil)
}

func TestAnOperatorClassMakesAHeldPairAdditive(t *testing.T) {
	t.Parallel()
	p := screenPlan()
	if _, ok := p.Shared("XY-4077", "XY-4080"); !ok {
		t.Fatal("the pair is not held apart before it is classed")
	}
	got, err := p.WithOverlap(Overlap{Surface: "desk.screen", Tickets: []string{"XY-4080", "XY-4077"},
		Class: OverlapAdditive, Why: "each only adds a dialog", Source: OverlapByOperator, By: "ana"})
	if err != nil {
		t.Fatalf("WithOverlap: %v", err)
	}
	if !got.Additive("XY-4080", "XY-4077", "desk.screen") {
		t.Errorf("overlaps = %+v, want the pair additive", got.Overlaps)
	}
	if s, ok := got.Shared("XY-4077", "XY-4080"); ok {
		t.Errorf("an additive pair is still kept apart on %s", s)
	}
	if p.Additive("XY-4077", "XY-4080", "desk.screen") {
		t.Error("classing changed the plan it was made from")
	}
	if !got.ReclassedAdditive("XY-4077", "XY-4080", "desk.screen") {
		t.Error("an operator's additive class is not reported reclassed")
	}
	rule := Derive([]Surface{routes}, []Ticket{{Key: "XY-1", Produces: []string{"web.routes"}}, {Key: "XY-2", Produces: []string{"web.routes"}}}, nil)
	if rule.ReclassedAdditive("XY-1", "XY-2", "web.routes") {
		t.Error("a pair the rule classed additive is reported reclassed")
	}
	text := OverlapsText(got)
	for _, want := range []string{"XY-4077 and XY-4080 on desk.screen: additive", "classed by the operator ana", "each only adds a dialog"} {
		if !strings.Contains(text, want) {
			t.Errorf("overlaps text lacks %q:\n%s", want, text)
		}
	}
	for _, w := range got.Waits("XY-4077") {
		if strings.Contains(w, "conflict set") {
			t.Errorf("waits still says %q", w)
		}
	}
}

func TestAnOperatorClassDefiningNamesTheFirstTicketItsDefiner(t *testing.T) {
	t.Parallel()
	got, err := screenPlan().WithOverlap(Overlap{Surface: "desk.screen", Tickets: []string{"XY-4080", "XY-4077"},
		Class: OverlapDefining, Why: "the form sets the layout", Source: OverlapByOperator})
	if err != nil {
		t.Fatalf("WithOverlap: %v", err)
	}
	o := got.Overlaps[0]
	if o.Class != OverlapDefining || o.Definer != "XY-4080" || o.Tickets[0] != "XY-4077" {
		t.Errorf("overlap = %+v, want defining with XY-4080 its definer, tickets in key order", o)
	}
	if _, ok := got.Shared("XY-4077", "XY-4080"); !ok {
		t.Error("a defining pair of two producers is no longer kept apart")
	}
}

func TestAnOperatorClassIsRefusedWhenItCannotApply(t *testing.T) {
	t.Parallel()
	ok := Overlap{Surface: "desk.screen", Tickets: []string{"XY-4077", "XY-4080"}, Class: OverlapAdditive, Why: "w"}
	cases := []struct {
		name string
		edit func(o *Overlap)
	}{
		{"no such pair", func(o *Overlap) { o.Tickets = []string{"XY-4077", "XY-1"} }},
		{"no such surface", func(o *Overlap) { o.Surface = "api" }},
		{"unknown class", func(o *Overlap) { o.Class = "maybe" }},
		{"no why", func(o *Overlap) { o.Why = " " }},
		{"one ticket", func(o *Overlap) { o.Tickets = []string{"XY-4077"} }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			o := ok
			o.Tickets = append([]string{}, ok.Tickets...)
			c.edit(&o)
			if _, err := screenPlan().WithOverlap(o); err == nil {
				t.Errorf("WithOverlap(%+v) = nil error, want refused", o)
			}
		})
	}
}

// oldScreenPlan is screenPlan as an older afm saved it, classed on
// continue: the pair is left unclassed.
func oldScreenPlan() Plan {
	p := screenPlan()
	p.Overlaps, p.OverlapsClassed = nil, false
	p.ClassOverlaps()
	return p
}

// answers is a planner that answers each ticket's choice from a map, and
// counts what it was asked.
type answers struct {
	how   map[string]string
	asked []Question
	err   error
}

func (a *answers) Decide(_ context.Context, q Question) (Answer, error) {
	a.asked = append(a.asked, q)
	if a.err != nil {
		return Answer{}, a.err
	}
	got := map[string]string{}
	for _, c := range q.Choices {
		got[c.Name] = a.how[c.Name]
	}
	return Answer{Choices: got, Reason: "each only adds a dialog to the screen"}, nil
}

func TestAnOldPlanWithPlannerAnswersYieldsAnAdditivePair(t *testing.T) {
	t.Parallel()
	p := oldScreenPlan()
	d := &answers{how: map[string]string{"XY-4077": TouchAddsTo, "XY-4080": TouchAddsTo}}
	changed, err := p.AskOverlaps(context.Background(), d, func(k string) bool { return k == "XY-4077" })
	if err != nil || !changed {
		t.Fatalf("AskOverlaps = %v, %v; want changed", changed, err)
	}
	if len(d.asked) != 1 || len(d.asked[0].Choices) != 2 {
		t.Fatalf("asked %+v, want one question about both tickets", d.asked)
	}
	if !p.Additive("XY-4077", "XY-4080", "desk.screen") {
		t.Errorf("overlaps = %+v, want the pair additive", p.Overlaps)
	}
	if o := p.Overlaps[0]; o.Source != OverlapByPlanner || !strings.Contains(o.Why, "each only adds a dialog") {
		t.Errorf("overlap = %+v, want the planner its source and its reason in why", o)
	}
	if !p.OverlapsAsked {
		t.Error("the plan is not marked asked")
	}
	if _, err := p.AskOverlaps(context.Background(), d, nil); err != nil || len(d.asked) != 1 {
		t.Errorf("a plan already asked was asked again (%d questions, %v)", len(d.asked), err)
	}
}

func TestAnUndecidedPairStaysHeld(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		how  map[string]string
	}{
		{"both define it", map[string]string{"XY-4077": TouchDefines, "XY-4080": TouchDefines}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := oldScreenPlan()
			if _, err := p.AskOverlaps(context.Background(), &answers{how: c.how}, nil); err != nil {
				t.Fatal(err)
			}
			if p.Additive("XY-4077", "XY-4080", "desk.screen") {
				t.Errorf("overlaps = %+v, want the pair held", p.Overlaps)
			}
			if _, ok := p.Shared("XY-4077", "XY-4080"); !ok {
				t.Error("an undecided pair is no longer kept apart")
			}
		})
	}
}

func TestAPlannerThatAddsBesideADefinerClassesThePairDefining(t *testing.T) {
	t.Parallel()
	p := oldScreenPlan()
	d := &answers{how: map[string]string{"XY-4077": TouchDefines, "XY-4080": TouchAddsTo}}
	if _, err := p.AskOverlaps(context.Background(), d, nil); err != nil {
		t.Fatal(err)
	}
	if o := p.Overlaps[0]; o.Class != OverlapDefining || o.Definer != "XY-4077" {
		t.Errorf("overlap = %+v, want defining with XY-4077 its definer", o)
	}
}

func TestPairsWhoseTicketsAllStartedAreNotAsked(t *testing.T) {
	t.Parallel()
	p := oldScreenPlan()
	d := &answers{}
	changed, err := p.AskOverlaps(context.Background(), d, func(string) bool { return true })
	if err != nil || changed || len(d.asked) != 0 {
		t.Errorf("AskOverlaps = %v, %v with %d questions; want nothing asked", changed, err, len(d.asked))
	}
}

func TestAPlannerThatFailsLeavesThePlanToAskAgain(t *testing.T) {
	t.Parallel()
	p := oldScreenPlan()
	if _, err := p.AskOverlaps(context.Background(), &answers{err: errors.New("usage cap")}, nil); err == nil {
		t.Fatal("AskOverlaps = nil error, want the planner's")
	}
	if p.OverlapsAsked || p.Overlaps[0].Class != "" {
		t.Errorf("a failed ask changed the plan: asked %v, %+v", p.OverlapsAsked, p.Overlaps)
	}
}
