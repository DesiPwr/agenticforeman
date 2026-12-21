package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// existingTicket puts a ticket in the epic's project, as a team that drafted
// its own tickets would have, and returns its key.
func (f *epicFixture) existingTicket(t *testing.T, project, title, desc string) string {
	t.Helper()
	tk, err := f.tr.Create(context.Background(), tracker.NewTicket{Team: "SHOP", Project: project, Status: "Todo",
		Title: title, Description: desc})
	if err != nil {
		t.Fatal(err)
	}
	return tk.Key
}

func (f *epicFixture) startExisting(t *testing.T) api.Epic {
	t.Helper()
	if _, err := f.b.StartEpic(context.Background(), api.EpicRequest{Epic: shopEpic, Path: f.path, Existing: true, By: "ann"}); err != nil {
		t.Fatal(err)
	}
	f.b.wg.Wait()
	return f.epic(t)
}

func epicDraft(e api.Epic, key string) (api.EpicDraft, bool) {
	for _, d := range e.Drafts {
		if d.Ticket == key {
			return d, true
		}
	}
	return api.EpicDraft{}, false
}

// Starting an epic whose tickets exist takes the PRD in as its baseline
// without review or drafting, creates nothing, links each ticket to the
// clauses its description names, and is ready to build at once.
func TestStartingAnEpicWithExistingTicketsCreatesAndDraftsNothing(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	cart := f.existingTicket(t, shopEpic, "Cart", "## Acceptance criteria\n\n* A cart holds items.\n\n## Requirements\n\n* shop@v1.0#1.s1\n")
	pay := f.existingTicket(t, shopEpic, "Pay", "Covers Requirement 2.\n\n* Cards are taken.\n")
	f.existingTicket(t, "OTHER", "Elsewhere", "## Requirements\n\n* shop@v1.0#2.s1\n")

	e := f.startExisting(t)
	if len(f.agents.reqs) != 0 {
		t.Errorf("agents started %d times; want no review, drafting or mapping", len(f.agents.reqs))
	}
	if keys := trackerKeys(t, f); len(keys) != 3 {
		t.Errorf("tracker holds %q; want only the three tickets there before", keys)
	}
	if e.Stage != api.EpicReadyToBuild || !e.Existing || e.Created != 2 || e.Waiting != 0 || e.Latest != "1.0" {
		t.Errorf("epic = %+v; want ready to build with two existing tickets and nothing waiting", e.EpicRow)
	}
	if !slices.Equal(e.ToBuild, []string{cart, pay}) {
		t.Errorf("to build = %q; want %s and %s", e.ToBuild, cart, pay)
	}
	c, ok := epicDraft(e, cart)
	if !ok || c.CriteriaSource != api.CriteriaFound || !slices.Equal(c.Clauses, []string{"shop@v1.0#1.s1"}) || c.Summary != "Cart" {
		t.Errorf("%s = %+v; want its criteria found and clause 1 linked", cart, c)
	}
	p, ok := epicDraft(e, pay)
	if !ok || p.CriteriaSource != api.CriteriaRecovered || !slices.Equal(p.Criteria, []string{"Cards are taken."}) ||
		!slices.Equal(p.Clauses, []string{"shop@v1.0#2.s1"}) {
		t.Errorf("%s = %+v; want its criteria recovered and requirement 2 linked", pay, p)
	}
	if len(e.Uncarried) != 0 {
		t.Errorf("uncarried = %q; want every clause carried", e.Uncarried)
	}
}

// A clause no existing ticket carries is listed for the person, not drafted.
func TestAnUncarriedClauseIsListedNotDrafted(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.existingTicket(t, shopEpic, "Cart", "## Requirements\n\n* shop@v1.0#1.s1\n")

	e := f.startExisting(t)
	if !slices.Equal(e.Uncarried, []string{"shop@v1.0#2.s1"}) || len(f.agents.reqs) != 0 {
		t.Errorf("uncarried = %q, agents %d; want clause 2 listed and nothing drafted", e.Uncarried, len(f.agents.reqs))
	}
	d, _ := epicDraft(e, "SHOP-1")
	if d.CriteriaSource != api.CriteriaMissing || e.Stage != api.EpicReadyToBuild {
		t.Errorf("SHOP-1 = %+v, stage %q; want its criteria missing and the epic ready to build", d, e.Stage)
	}
}

// A ticket naming no clause is linked by the drafting agent, which only
// reads, and writes nothing but its mapping.
func TestTheDraftingAgentMapsTicketsThatNameNoClause(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.existingTicket(t, shopEpic, "Cart", "## Acceptance criteria\n\n* A cart holds items.\n")
	f.agents.writes[intake.RoleMap] = map[string]string{
		intake.MappingFile: `{"tickets": [{"ticket": "SHOP-1", "clauses": ["shop@v1.0#1.s1", "shop@v9#7.s1"]}]}`,
	}

	e := f.startExisting(t)
	if len(f.agents.reqs) != 1 || f.agents.reqs[0].Agent.Role != intake.RoleMap {
		t.Fatalf("agents = %+v; want one mapping turn", f.agents.reqs)
	}
	if args := strings.Join(f.agents.reqs[0].Args, " "); strings.Contains(args, "Bash(git push") || !strings.Contains(args, "dontAsk") {
		t.Errorf("mapping args = %q; want read-only tools", args)
	}
	d, _ := epicDraft(e, "SHOP-1")
	if !slices.Equal(d.Clauses, []string{"shop@v1.0#1.s1"}) {
		t.Errorf("SHOP-1 clauses = %q; want clause 1, an unknown clause left out", d.Clauses)
	}
	if !slices.Equal(e.Uncarried, []string{"shop@v1.0#2.s1"}) || e.Stage != api.EpicReadyToBuild {
		t.Errorf("uncarried = %q, stage %q; want clause 2 uncarried, ready to build", e.Uncarried, e.Stage)
	}
}

// From the next version on the PRD is followed as for any epic: a changed
// clause an existing ticket carries proposes an edit to it, and a changed
// clause none carries proposes a new ticket.
func TestTheNextVersionProposesEditsToLinkedTicketsAndNewOnesForTheRest(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	cart := f.existingTicket(t, shopEpic, "Cart", "## Acceptance criteria\n\n* A cart holds items.\n\n## Requirements\n\n* shop@v1.0#1.s1\n")
	f.startExisting(t)
	publishDoc(t, f.origin, shopV11)
	checkNow(t, f.b)

	e := f.epic(t)
	if e.Latest != "1.1" || e.Stage != api.EpicDraftsReady || len(e.Changes) != 2 {
		t.Fatalf("epic = %+v, changes %+v; want v1.1 with two changes", e.EpicRow, e.Changes)
	}
	var edit, add api.EpicChange
	for _, c := range e.Changes {
		switch c.Kind {
		case intake.ProposeEdit:
			edit = c
		case intake.ProposeTicket:
			add = c
		}
	}
	if edit.Ticket != cart || edit.Action != api.ChangeEdit || edit.OldClause != "shop@v1.0#1.s1" {
		t.Errorf("edit = %+v; want an edit of %s for clause 1", edit, cart)
	}
	if add.Ticket != "" || add.Action != api.ChangeNewTicket || add.OldClause != "shop@v1.0#2.s1" {
		t.Errorf("new = %+v; want a new ticket for clause 2", add)
	}
	for _, r := range f.agents.reqs {
		if r.Agent.Role == intake.RoleDraft {
			t.Error("the new version was drafted whole")
		}
	}
}

// Existing tickets the agent could link to no clause still stop the next
// version from being drafted whole, which would duplicate them: it is a
// delta proposing a new ticket for each changed clause.
func TestTheNextVersionIsNeverDraftedWholeOverExistingTickets(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.existingTicket(t, shopEpic, "Misc", "Tidy things up.")
	f.agents.writes[intake.RoleMap] = map[string]string{intake.MappingFile: `{"tickets": []}`}
	f.startExisting(t)
	publishDoc(t, f.origin, shopV11)
	checkNow(t, f.b)

	e := f.epic(t)
	if len(e.Versions) != 2 || e.Versions[1].DeltaFrom != "1.0" || len(e.Changes) != 2 {
		t.Fatalf("versions = %+v, changes %+v; want v1.1 a delta with two new tickets", e.Versions, e.Changes)
	}
	for _, r := range f.agents.reqs {
		if r.Agent.Role == intake.RoleDraft {
			t.Error("the new version was drafted whole")
		}
	}
}

// Tickets added to the epic in the tracker later are picked up at the next
// read, linked like the first ones.
func TestTicketsAddedLaterArePickedUp(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.existingTicket(t, shopEpic, "Cart", "## Requirements\n\n* shop@v1.0#1.s1\n")
	f.startExisting(t)
	pay := f.existingTicket(t, shopEpic, "Pay", "## Acceptance criteria\n\n* Cards.\n\n## Requirements\n\n* 2\n")
	checkNow(t, f.b)

	e := f.epic(t)
	d, ok := epicDraft(e, pay)
	if !ok || !slices.Equal(d.Clauses, []string{"shop@v1.0#2.s1"}) || e.Created != 2 || len(e.Uncarried) != 0 {
		t.Errorf("epic = %+v, %s = %+v; want it picked up carrying clause 2", e.EpicRow, pay, d)
	}
	checkNow(t, f.b)
	if again := f.epic(t); again.Created != 2 {
		t.Errorf("created = %d after a second read; want each ticket once", again.Created)
	}
}

func (f *epicFixture) mapsCartToClause1() {
	f.agents.writes[intake.RoleMap] = map[string]string{
		intake.MappingFile: `{"tickets": [{"ticket": "SHOP-2", "clauses": ["shop@v1.0#2.s1"]}]}`,
	}
}

func mapTurns(f *epicFixture) int {
	n := 0
	for _, r := range f.agents.reqs {
		if r.Agent.Role == intake.RoleMap {
			n++
		}
	}
	return n
}

// A ticket picked up while its version is busy is not lost: the read does
// not fail, and the next read links it.
func TestATicketPickedUpWhileTheVersionIsBusyIsLinkedLater(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.existingTicket(t, shopEpic, "Cart", "## Requirements\n\n* shop@v1.0#1.s1\n")
	e := f.startExisting(t)
	f.existingTicket(t, shopEpic, "Pay", "Takes cards.")
	f.mapsCartToClause1()
	ctx := context.Background()
	if _, err := f.b.startIntake(ctx, e.Intake, api.IntakeReviewing); err != nil {
		t.Fatal(err)
	}
	f.b.checkFollows(ctx)
	if got := f.epic(t); got.Error != "" || mapTurns(f) != 0 {
		t.Errorf("error %q, %d mapping turns; want the read clean and no turn while busy", got.Error, mapTurns(f))
	}
	if err := f.b.finishIntake(ctx, e.Intake, "", ""); err != nil {
		t.Fatal(err)
	}
	checkNow(t, f.b)
	d, _ := epicDraft(f.epic(t), "SHOP-2")
	if !slices.Equal(d.Clauses, []string{"shop@v1.0#2.s1"}) {
		t.Errorf("SHOP-2 clauses = %q; want clause 2 linked at the next read", d.Clauses)
	}
}

// A failed linking turn is tried again at the next read.
func TestAFailedLinkIsTriedAgain(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.existingTicket(t, shopEpic, "Cart", "## Requirements\n\n* shop@v1.0#1.s1\n")
	f.existingTicket(t, shopEpic, "Pay", "Takes cards.")
	f.mapsCartToClause1()
	f.agents.failOnce = map[string]error{intake.RoleMap: errors.New("usage limit")}
	f.startExisting(t)
	checkNow(t, f.b)

	e := f.epic(t)
	d, _ := epicDraft(e, "SHOP-2")
	if !slices.Equal(d.Clauses, []string{"shop@v1.0#2.s1"}) || mapTurns(f) != 2 || e.Stage != api.EpicReadyToBuild {
		t.Errorf("SHOP-2 clauses = %q after %d turns, stage %q; want clause 2 linked on the second, ready to build", d.Clauses, mapTurns(f), e.Stage)
	}
}

// A ticket the agent links to no clause is not asked about again.
func TestATicketTheAgentLinksToNothingIsNotAskedAgain(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.existingTicket(t, shopEpic, "Misc", "Tidy things up.")
	f.agents.writes[intake.RoleMap] = map[string]string{intake.MappingFile: `{"tickets": []}`}
	f.startExisting(t)
	checkNow(t, f.b)
	if n := mapTurns(f); n != 1 {
		t.Errorf("%d mapping turns over two reads; want one", n)
	}
}

// trackerKeys are every ticket the file tracker holds.
func trackerKeys(t *testing.T, f *epicFixture) []string {
	t.Helper()
	var out []string
	for _, p := range []string{shopEpic, "OTHER", ""} {
		for _, s := range []string{"Todo", "In Progress", "Done", "QA Passed"} {
			set, err := f.tr.ListReady(context.Background(), tracker.Query{Project: p, State: s})
			if err != nil {
				t.Fatal(err)
			}
			for _, tk := range append(set.Ready, heldTickets(set)...) {
				if !slices.Contains(out, tk.Key) {
					out = append(out, tk.Key)
				}
			}
		}
	}
	return out
}

func heldTickets(set tracker.ReadySet) []tracker.Ticket {
	var out []tracker.Ticket
	for _, h := range set.Held {
		out = append(out, h.Ticket)
	}
	for _, b := range set.Blocked {
		out = append(out, b.Ticket)
	}
	return out
}
