package hub

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A case: DEV-138 asks for a field DEV-137's frozen contract rules
// out, so the architect puts it to a person and holds DEV-138.
const run44 = `{"question":"Add who did each step to DEV-137's frozen timeline contract?",
	"tickets":["DEV-137","DEV-138"],"hold":["DEV-138"],
	"options":["Add actor fields as contract v3","Keep v2; DEV-138 drops who did each step"],
	"recommended":1,"reason":"DEV-138's criteria need it, and v3 breaks no consumer"}`

func TestAskPersonFilesADecision(t *testing.T) {
	f := newFixture(t)
	architect := f.server(t, RoleArchitect, "architect", "")
	got := call(t, architect, "ask_person", run44)
	var out struct {
		Decision int64 `json:"decision"`
	}
	if err := json.Unmarshal([]byte(got), &out); err != nil || out.Decision == 0 {
		t.Fatalf("ask_person = %s, want the decision's id", got)
	}
	d, err := f.st.PersonDecisionByID(context.Background(), out.Decision)
	if err != nil {
		t.Fatal(err)
	}
	if d.Asker != "architect" || d.State != store.PersonDecisionOpen || d.Recommended != 1 ||
		!slices.Equal(d.Hold, []string{"DEV-138"}) || len(d.Options) != 2 || d.RunID != f.run.ID {
		t.Fatalf("decision = %+v", d)
	}
	var filed []store.Event
	for _, e := range f.events(t) {
		if e.Kind == decision.EventFiled {
			filed = append(filed, e)
		}
	}
	if len(filed) != 1 || filed[0].Subject != decision.Subject(d.ID) || !strings.Contains(filed[0].Body, "Add actor fields as contract v3") {
		t.Fatalf("decision_filed events = %+v", filed)
	}
}

// The asker names the decision's kind; left out it is a product decision,
// and a kind afm does not know is refused.
func TestAskPersonKeepsTheKind(t *testing.T) {
	f := newFixture(t)
	architect := f.server(t, RoleArchitect, "architect", "")
	args := `{"question":"q?","tickets":["A-1"],"options":["a","b"],"recommended":1,"reason":"r"`
	for kind, want := range map[string]string{"": store.PersonDecisionProduct, `,"kind":"operator"`: store.PersonDecisionOperator} {
		var out struct {
			Decision int64 `json:"decision"`
		}
		if err := json.Unmarshal([]byte(call(t, architect, "ask_person", args+kind+"}")), &out); err != nil {
			t.Fatal(err)
		}
		if d, err := f.st.PersonDecisionByID(context.Background(), out.Decision); err != nil || d.Kind != want {
			t.Errorf("ask_person with %q filed kind %q (%v), want %q", kind, d.Kind, err, want)
		}
	}
	callFails(t, architect, "ask_person", args+`,"kind":"legal"}`, "kind")
}

// The architect's option files a fix ticket for search speed and moves
// two criteria of an existing ticket to it, given as tracker
// actions afm applies once the option is chosen. One afm could not apply
// is refused.
func TestAskPersonKeepsAnOptionsTrackerActions(t *testing.T) {
	f := newFixture(t)
	architect := f.server(t, RoleArchitect, "architect", "")
	args := `{"question":"Split search speed off XY-4082?","tickets":["XY-4082"],"hold":["XY-4082"],
		"options":["File a fix ticket for search speed, move criteria 2 and 3 to it, and XY-4082 merges","Keep them on XY-4082"],
		"recommended":1,"reason":"QA failed them twice","actions":[{"option":1,"from":"XY-4082",`
	got := call(t, architect, "ask_person", args+`"title":"Search answers in under a second","criteria":["Search is fast","Search is cached"]}]}`)
	var out struct {
		Decision int64 `json:"decision"`
	}
	if err := json.Unmarshal([]byte(got), &out); err != nil || out.Decision == 0 {
		t.Fatalf("ask_person = %s, want the decision's id", got)
	}
	d, err := f.st.PersonDecisionByID(context.Background(), out.Decision)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Actions) != 1 || d.Actions[0].From != "XY-4082" || d.Actions[0].Title != "Search answers in under a second" ||
		!slices.Equal(d.Actions[0].Criteria, []string{"Search is fast", "Search is cached"}) {
		t.Fatalf("actions = %+v, want the one given", d.Actions)
	}
	callFails(t, architect, "ask_person", args+`"criteria":["Search is fast"]}]}`, "title or to")
}

// The asker writes the one-line question a question ticket is titled with,
// and names the requirement a decision would change when only the product
// owner can decide it; one that says so without naming it is refused.
func TestAskPersonKeepsTheTitleAndRequirement(t *testing.T) {
	f := newFixture(t)
	architect := f.server(t, RoleArchitect, "architect", "")
	args := `{"question":"q?","tickets":["A-1"],"options":["a","b"],"recommended":1,"reason":"r",` +
		`"title":"Net or gross totals?","only_product_owner":true`
	var out struct {
		Decision int64 `json:"decision"`
	}
	full := args + `,"requirement_document":"Billing PRD","requirement_version":"1.3","requirement_clause":"4.2"}`
	if err := json.Unmarshal([]byte(call(t, architect, "ask_person", full)), &out); err != nil {
		t.Fatal(err)
	}
	d, err := f.st.PersonDecisionByID(context.Background(), out.Decision)
	want := store.Requirement{Document: "Billing PRD", Version: "1.3", Clause: "4.2"}
	if err != nil || d.Title != "Net or gross totals?" || !d.OnlyProductOwner || d.Requirement != want {
		t.Fatalf("decision = %+v, %v", d, err)
	}
	callFails(t, architect, "ask_person", args+`,"requirement_document":"Billing PRD"}`, "requirement")
}

func TestAskPersonIsForTheDBAgentToo(t *testing.T) {
	f := newFixture(t)
	db := f.server(t, RoleDB, "db", "")
	call(t, db, "ask_person", run44)
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	callFails(t, builder, "ask_person", run44, "refused")
}

func TestAskPersonChecksTheDecision(t *testing.T) {
	f := newFixture(t)
	architect := f.server(t, RoleArchitect, "architect", "")
	cases := map[string]struct{ args, want string }{
		"one option": {`{"question":"q?","tickets":["A-1"],"options":["only"],"recommended":1,"reason":"r"}`, "options"},
		"no reason":  {`{"question":"q?","tickets":["A-1"],"options":["a","b"],"recommended":1}`, "reason"},
		"no tickets": {`{"question":"q?","options":["a","b"],"recommended":1,"reason":"r"}`, "tickets"},
		"bad pick":   {`{"question":"q?","tickets":["A-1"],"options":["a","b"],"recommended":3,"reason":"r"}`, "recommended"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) { callFails(t, architect, "ask_person", c.args, c.want) })
	}
	open, _ := f.st.OpenPersonDecisions(context.Background())
	if len(open) != 0 {
		t.Errorf("refused calls filed %+v", open)
	}
}
