package plan

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// accessSurface is a case where XY-4850 waited about 40 minutes
// behind XY-4847 for lib/shell/access.ts, which XY-4847 never touched.
var accessSurface = Surface{Name: "shell.access", Paths: []string{"lib/shell/"}, Design: true}

// A ticket the planner only guesses changes a surface holds nobody back
// there: the pair builds at once, the second to merge brought up to date
// with the base.
func TestAGuessedChangeHoldsNobodyBack(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		guessed map[string]bool
		held    bool
	}{
		{"both shown", nil, true},
		{"one guessed", map[string]bool{"XY-4847": true}, false},
		{"both guessed", map[string]bool{"XY-4847": true, "XY-4850": true}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			checkGuessedPair(t, c.guessed, c.held)
		})
	}
}

// checkGuessedPair plans XY-4847 and XY-4850 both producing shell.access,
// those in guessed only guessed to, and checks whether they are held apart.
func checkGuessedPair(t *testing.T, guessed map[string]bool, held bool) {
	t.Helper()
	tickets := []Ticket{{Key: "XY-4847", Produces: []string{"shell.access"}}, {Key: "XY-4850", Produces: []string{"shell.access"}}}
	for i := range tickets {
		if guessed[tickets[i].Key] {
			tickets[i].Guessed = []string{"shell.access"}
		}
	}
	p := Derive([]Surface{accessSurface}, tickets, nil)
	if got := p.Conflicts("XY-4847", "XY-4850"); got != held {
		t.Errorf("held apart = %v, want %v; overlaps %+v", got, held, p.Overlaps)
	}
	if held {
		return
	}
	if !p.ReclassedAdditive("XY-4847", "XY-4850", "shell.access") {
		t.Errorf("overlaps = %+v, want the pair additive by the planner, so both hold the surface at once", p.Overlaps)
	}
	if why := p.Overlaps[0].Why; !strings.Contains(why, "not shown to change shell.access") || !strings.Contains(why, "brought up to date with the base") {
		t.Errorf("why = %q, want it to say the change is not shown and the second is brought up to date", why)
	}
}

// A consumer does not wait for the contract of a producer only guessed to
// change the surface: it builds on the base beside it.
func TestAConsumerDoesNotWaitOnAGuessedProducer(t *testing.T) {
	t.Parallel()
	p := Derive([]Surface{accessSurface}, []Ticket{
		{Key: "XY-4847", Produces: []string{"shell.access"}, Guessed: []string{"shell.access"}},
		{Key: "XY-4850", Consumes: []string{"shell.access"}},
	}, nil)
	e, _ := p.Ticket("XY-4850")
	if len(e.WaitsForContracts) != 0 || !slices.Contains(e.BuildsOnBase, "shell.access") {
		t.Errorf("XY-4850 = %+v, want it to build on the base, waiting for no contract", e)
	}
	if !p.Additive("XY-4847", "XY-4850", "shell.access") {
		t.Errorf("overlaps = %+v, want the pair additive", p.Overlaps)
	}
}

// The planner counts a ticket as changing a surface only from a file under
// the surface's paths: named in its criteria, or named by the architect
// from reading the repo. Anything else is a guess.
func TestThePlannerRecordsAChangeItCannotShowAsGuessed(t *testing.T) {
	t.Parallel()
	st, r := openStore(t)
	files := func(fs string) string {
		return `{"choices": {"surface:billing.invoice-api": "produces", "size": "S"}, "files": {"surface:billing.invoice-api": [` + fs + `]}, "reason": "r"}`
	}
	guess := `{"choices": {"surface:billing.invoice-api": "produces", "size": "S"}, "reason": "most likely"}`
	rt := &fakeRunner{replies: []string{invoiceFiles, guess, files(`"api/routes.go"`), files(`"web/page.ts"`), guess}}
	tickets := []Ticket{
		{Key: "B-1", Description: "Acceptance criteria\n- `api/invoice.go` returns totals."},
		{Key: "B-2", Description: "Add a route."},
		{Key: "B-3", Description: "Add a page."},
		{Key: "B-4", Description: "Most likely touches the invoice API."},
	}
	p, err := newPlanner(t, st, r.ID, rt, t.TempDir()).Plan(context.Background(), tickets)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	want := map[string]bool{"B-1": false, "B-2": false, "B-3": true, "B-4": true}
	for k, guessed := range want {
		e, _ := p.Ticket(k)
		if got := slices.Contains(e.Guessed, "billing.invoice-api"); got != guessed {
			t.Errorf("%s guessed = %v, want %v (entry %+v)", k, got, guessed, e.Ticket)
		}
	}
	if !p.Conflicts("B-1", "B-2") || p.Conflicts("B-1", "B-3") || p.Conflicts("B-3", "B-4") {
		t.Errorf("overlaps = %+v, want only the two shown changes held apart", p.Overlaps)
	}
	if !strings.Contains(rt.reqs[1].Prompt, "files") {
		t.Errorf("the classify prompt does not ask for the files:\n%s", rt.reqs[1].Prompt)
	}
}

// A plan saved with a contract surface marked guessed, as older afm made
// them, still has its users wait on the contract and its definers held
// apart.
func TestAnOldGuessOnAContractHoldsAsAContract(t *testing.T) {
	t.Parallel()
	api := Surface{Name: "billing.invoice-api", Paths: []string{"api/**"}, Contract: "docs/contracts/invoice.md"}
	p := Derive([]Surface{api}, []Ticket{
		{Key: "B-1", Produces: []string{api.Name}, Guessed: []string{api.Name}},
		{Key: "B-2", Produces: []string{api.Name}, Guessed: []string{api.Name}},
		{Key: "B-3", Consumes: []string{api.Name}},
	}, nil)
	if e, _ := p.Ticket("B-3"); !slices.Contains(e.WaitsForContracts, api.Name) {
		t.Errorf("B-3 waits %q, want a contract wait on %s", e.WaitsForContracts, api.Name)
	}
	if !p.Conflicts("B-1", "B-2") {
		t.Errorf("overlaps = %+v, want the two definers held apart", p.Overlaps)
	}
}

// invoiceFiles maps the invoice API as files with no contract, so a
// produced change there with no file shown is a guess.
const invoiceFiles = `{"surfaces": [{"name": "billing.invoice-api", "paths": ["api/**"], "design": true}], "reason": "the invoice API's files"}`

// A contract one ticket defines and another uses is a real dependency,
// whether or not any file is named for it: the user waits on the definer,
// and two that define each other's contracts are a cycle.
func TestAContractSurfaceIsNeverAGuess(t *testing.T) {
	t.Parallel()
	st, r := openStore(t)
	surfaces := `{"surfaces": [{"name": "billing.invoice-api", "paths": ["api/**"], "contract": "docs/contracts/invoice.md"}, ` +
		`{"name": "billing.events", "paths": ["events/**"], "contract": "docs/contracts/events.md"}], "reason": "two contracts"}`
	reply := func(invoice, events string) string {
		return `{"choices": {"surface:billing.invoice-api": "` + invoice + `", "surface:billing.events": "` + events + `", "size": "S"}, "reason": "most likely"}`
	}
	rt := &fakeRunner{replies: []string{surfaces, reply("produces", "consumes"), reply("consumes", "produces"), reply("consumes", "neither")}}
	tickets := []Ticket{{Key: "B-1", Description: "Add the invoice API."}, {Key: "B-2", Description: "Add invoice events."}, {Key: "B-3", Description: "Add a page."}}
	p, err := newPlanner(t, st, r.ID, rt, t.TempDir()).Plan(context.Background(), tickets)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	for _, k := range []string{"B-1", "B-2"} {
		if e, _ := p.Ticket(k); len(e.Guessed) != 0 {
			t.Errorf("%s guessed = %q, want a contract surface never counted a guess", k, e.Guessed)
		}
	}
	if e, _ := p.Ticket("B-3"); !slices.Contains(e.WaitsForContracts, "billing.invoice-api") {
		t.Errorf("B-3 waits %q, want a contract wait on billing.invoice-api", e.WaitsForContracts)
	}
	if !slices.ContainsFunc(p.ContractCycles(), func(c string) bool { return strings.HasPrefix(c, "B-1 and B-2") }) {
		t.Errorf("contract cycles = %q, want B-1 and B-2's", p.ContractCycles())
	}
}

// A planner not sure how a ticket touches a surface lets the pair build at
// once, rather than holding it as before.
func TestAnUnsurePlannerLetsThePairBuildAtOnce(t *testing.T) {
	t.Parallel()
	p := oldScreenPlan()
	d := &answers{how: map[string]string{"XY-4077": TouchAddsTo, "XY-4080": TouchUnsure}}
	if _, err := p.AskOverlaps(context.Background(), d, nil); err != nil {
		t.Fatal(err)
	}
	if !p.ReclassedAdditive("XY-4077", "XY-4080", "desk.screen") {
		t.Errorf("overlaps = %+v, want the pair additive by the planner", p.Overlaps)
	}
	if _, ok := p.Shared("XY-4077", "XY-4080"); ok {
		t.Error("an unsure pair is still kept apart")
	}
}
