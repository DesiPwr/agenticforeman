package app

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/drafts"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// ticketFiles is every ticket of the file tracker, by file name, as it is on
// disk: its status, text and comments, and which tickets there are.
func (f *epicFixture) ticketFiles(t *testing.T) map[string]string {
	t.Helper()
	one, err := f.tr.Get(context.Background(), "SHOP-1")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(one.URL)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(data)
	}
	return out
}

// builtShop is the shop epic with both tickets created, and SHOP-2 built,
// merged and done.
func builtShop(t *testing.T) *epicFixture {
	t.Helper()
	f := newEpicFixture(t, noQuestions)
	f.start(t)
	f.approveAll(t)
	runWith(t, f.b.st, store.RunFinished, store.Ticket{Key: "SHOP-2", State: scheduler.StateDone, Branch: "afm/shop-2", PR: 7})
	f.move(t, "SHOP-2", "Done")
	f.b.cfg.Queue = func() (ticketQueue, error) { return f.tr, nil }
	return f
}

func (f *epicFixture) newVersion(t *testing.T, text string) api.IntakeDelta {
	t.Helper()
	publishDoc(t, f.origin, text)
	checkNow(t, f.b)
	d, err := f.b.IntakeDelta(context.Background(), f.epic(t).Intake)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// notResumed fails if anything would set a builder on key again.
func (f *epicFixture) notResumed(t *testing.T, key string) {
	t.Helper()
	if rs, err := f.b.st.ListResumes(context.Background(), key); err != nil || len(rs) != 0 {
		t.Errorf("resumes of %s = %+v, %v; want none", key, rs, err)
	}
}

// decide approves or dismisses every open change of the epic.
func (f *epicFixture) decide(t *testing.T, how string) {
	t.Helper()
	if how == "approve" {
		f.approveAll(t)
		return
	}
	if _, err := f.b.DismissEpicChanges(context.Background(), shopEpic, "ann", "not now"); err != nil {
		t.Fatal(err)
	}
}

// Taking in a new version moves, edits, comments on and creates nothing,
// not even for the merged ticket whose clause changed.
func TestANewVersionChangesNothingInTheTracker(t *testing.T) {
	t.Parallel()
	f := builtShop(t)
	before := f.ticketFiles(t)
	f.newVersion(t, shopV11)
	if after := f.ticketFiles(t); !maps.Equal(before, after) {
		t.Errorf("tracker changed by taking the version in:\nbefore %q\nafter  %q", before, after)
	}
	f.notResumed(t, "SHOP-2")
}

// A pack that files review questions as tickets holds a new version's until
// the person has decided on the version.
func TestANewVersionsQuestionsAreFiledOnlyOnceItIsDecided(t *testing.T) {
	t.Parallel()
	f := builtShop(t)
	tr := &questionTracker{}
	f.b.cfg.Pack.Intake.Questions = pack.QuestionsTracker
	f.b.cfg.Questions = func(pack.Pack) (decision.Filer, error) { return tr, nil }
	f.agents.writes[intake.RoleReview] = map[string]string{intake.QuestionsFile: `{"answered": [], "questions": [
		{"id": "Q1", "question": "Which wallets?", "owner": "product", "options": ["All", "One"], "recommended": 1,
		 "clauses": ["shop@v1.1#2.s1"]}]}`}
	f.newVersion(t, shopV11)
	if err := f.b.fileIntakeQuestions(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(tr.filed) != 0 {
		t.Fatalf("filed %d tickets before anyone decided, want none", len(tr.filed))
	}
	f.approveAll(t)
	if err := f.b.fileIntakeQuestions(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(tr.filed) != 1 {
		t.Errorf("filed %d after the decision, want the question", len(tr.filed))
	}
}

func reportLine(r api.ClauseReport) string {
	c := r.New
	if c == nil {
		c = r.Old
	}
	return c.Requirement + " " + r.Recommendation + " " + strings.Join(r.Tickets, ",")
}

func reportLines(d api.IntakeDelta) []string {
	out := []string{}
	for _, r := range d.Report {
		out = append(out, reportLine(r))
	}
	return out
}

// The person gets one item for the version, listing each changed clause with
// its old and new text, who carries it and what afm recommends.
func TestANewVersionIsOneDecisionWithAReport(t *testing.T) {
	t.Parallel()
	f := builtShop(t)
	d := f.newVersion(t, shopV11)
	if got, want := reportLines(d), []string{"1 no work SHOP-1", "2 new ticket SHOP-2"}; !slices.Equal(got, want) {
		t.Errorf("report = %q, want %q", got, want)
	}
	items := documentItems(t, f.b)
	if len(items) != 1 {
		t.Fatalf("inbox = %+v, want one item for the version", items)
	}
	for _, want := range []string{"A cart holds items.", "A cart holds items and coupons.", "Payment takes cards.",
		"Payment takes cards and wallets.", "SHOP-1", "SHOP-2", "no work", "new ticket"} {
		if !strings.Contains(items[0].Text, want) {
			t.Errorf("item lacks %q:\n%s", want, items[0].Text)
		}
	}
	feed, err := f.b.Feed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(feed.Items, func(i api.FeedItem) bool { return i.Kind == api.InboxDocument })
	if i < 0 || len(feed.Items[i].Options) != 2 {
		t.Fatalf("feed = %+v, want the version with approve and dismiss", feed.Items)
	}
	if _, err := f.b.TakeFeedOption(context.Background(), feed.Items[i], "approve", "", "ann"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tr.Get(context.Background(), "SHOP-3"); err != nil {
		t.Errorf("approving the version created no ticket: %v", err)
	}
	if items = documentItems(t, f.b); len(items) != 0 {
		t.Errorf("inbox after the decision = %+v, want nothing", items)
	}
}

// A clause changed only in wording, or one another ticket already carries,
// is reported as no work and drafts no ticket. The item stays until the
// person has seen it.
func TestNoWorkDraftsNoTicket(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, v11 string
		want      []string
	}{
		{"wording only", "# Shop\n\nVersion: 1.1\n\n### 1 Cart\n\nA cart holds items.\n\n### 2 Pay\n\nPayment takes  Cards!\n",
			[]string{"2 no work SHOP-2"}},
		{"carried already", shopV10Next + "\n### 3 Checkout\n\nPayment takes cards.\n", []string{"3 no work SHOP-2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := builtShop(t)
			before := f.ticketFiles(t)
			d := f.newVersion(t, tt.v11)
			if got := reportLines(d); !slices.Equal(got, tt.want) {
				t.Errorf("report = %q, want %q", got, tt.want)
			}
			if n := len(documentItems(t, f.b)); n != 1 || len(d.Proposals) != 0 {
				t.Errorf("%d inbox items, proposals %+v; want the report alone", n, d.Proposals)
			}
			f.approveAll(t)
			if e := f.epic(t); len(e.Drafts) != 2 {
				t.Errorf("drafts = %+v, want only the first version's two", e.Drafts)
			}
			if after := f.ticketFiles(t); !maps.Equal(before, after) {
				t.Errorf("tracker changed: %q", after)
			}
		})
	}
}

// A version with nothing to approve leaves the inbox however the person
// decides on it, and on an epic that applies changes without asking.
func TestEveryDecisionClearsAVersionWithNothingToDo(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"approve", "dismiss", "auto apply"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			f := builtShop(t)
			if how == "auto apply" {
				if _, err := f.b.SetEpicSettings(context.Background(), shopEpic, api.EpicSettings{AutoApply: true, By: "ann"}); err != nil {
					t.Fatal(err)
				}
			}
			f.newVersion(t, shopV10Next+"\n### 3 Checkout\n\nPayment takes cards.\n")
			if how != "auto apply" {
				f.decide(t, how)
			}
			if items := documentItems(t, f.b); len(items) != 0 {
				t.Errorf("inbox = %+v, want the version gone", items)
			}
		})
	}
}

// A ticket carrying a statement that became one another ticket already
// carries is not moved onto it: its own statement is gone, so dropping it is
// proposed, and until then the ticket is held.
func TestAStatementReplacedByAnotherTicketsIsProposedForItsOwnTicket(t *testing.T) {
	t.Parallel()
	f := builtShop(t)
	d := f.newVersion(t, "# Shop\n\nVersion: 1.1\n\n### 1 Cart\n\nPayment takes cards.\n\n### 2 Pay\n\nPayment takes cards.\n")
	if got, want := reportLines(d), []string{"1 no work SHOP-1,SHOP-2"}; !slices.Equal(got, want) {
		t.Errorf("report = %q, want %q", got, want)
	}
	if len(d.Proposals) != 1 || d.Proposals[0].Kind != "remove" || d.Proposals[0].Ticket != "SHOP-1" {
		t.Fatalf("proposals = %+v, want SHOP-1's old statement removed", d.Proposals)
	}
	if !strings.Contains(d.Report[0].Why, "SHOP-1") {
		t.Errorf("why = %q, want it to say what happens to SHOP-1", d.Report[0].Why)
	}
	held, err := staleHeld(context.Background(), f.b.st, []string{"SHOP-1", "SHOP-2"})
	if err != nil || len(held) != 1 || held["SHOP-1"] == "" {
		t.Errorf("held = %v, %v; want SHOP-1 only", held, err)
	}
}

const shopV10Next = "# Shop\n\nVersion: 1.1\n\n### 1 Cart\n\nA cart holds items.\n\n### 2 Pay\n\nPayment takes cards.\n"

// Whatever is decided, a done ticket is never moved, edited, commented on
// or resumed: new work goes on a new ticket.
func TestADoneTicketIsNeverTouched(t *testing.T) {
	t.Parallel()
	removed := "# Shop\n\nVersion: 1.1\n\n### 1 Cart\n\nA cart holds items.\n"
	tests := []struct {
		name, v11, decide, want string
	}{
		{"changed, approved", shopV11, "approve", "Payment takes cards and wallets."},
		{"changed, dismissed", shopV11, "dismiss", ""},
		{"removed, approved", removed, "approve", "Payment takes cards."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := builtShop(t)
			before := f.ticketFiles(t)["SHOP-2.md"]
			f.newVersion(t, tt.v11)
			f.decide(t, tt.decide)
			files := f.ticketFiles(t)
			if files["SHOP-2.md"] != before {
				t.Errorf("SHOP-2 was touched:\n%s", files["SHOP-2.md"])
			}
			if got := files["SHOP-3.md"]; tt.want == "" && got != "" || !strings.Contains(got, tt.want) {
				t.Errorf("new ticket = %q, want it to carry %q", got, tt.want)
			}
			f.notResumed(t, "SHOP-2")
		})
	}
}

// peopleTracker is a file tracker that also names people: the epic's
// assignee, and who each ticket was assigned to.
type peopleTracker struct {
	drafts.Tracker
	epicAssignee string
	assigned     map[string]string
	parents      []string
}

func (p *peopleTracker) Get(ctx context.Context, key string) (tracker.Ticket, error) {
	if key == shopEpic {
		return tracker.Ticket{Key: key, Assignee: p.epicAssignee, Unassigned: p.epicAssignee == ""}, nil
	}
	return p.Tracker.Get(ctx, key)
}

func (p *peopleTracker) Create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error) {
	p.parents = append(p.parents, nt.Parent)
	return p.Tracker.Create(ctx, nt)
}

func (p *peopleTracker) AssignAs(_ context.Context, key, _ string) (tracker.Ticket, error) {
	p.assigned[key] = p.epicAssignee
	return tracker.Ticket{Key: key, Assignee: p.epicAssignee}, nil
}

// Approved new work is created under the epic and assigned to its assignee,
// or left unassigned and reported when it has none.
func TestApprovedWorkGoesUnderTheEpicToItsAssignee(t *testing.T) {
	t.Parallel()
	for _, assignee := range []string{"ann", ""} {
		t.Run("assignee "+assignee, func(t *testing.T) {
			t.Parallel()
			f := builtShop(t)
			p := &peopleTracker{Tracker: f.tr, epicAssignee: assignee, assigned: map[string]string{}}
			f.b.cfg.Creator = func(pack.Pack) (drafts.Tracker, error) { return p, nil }
			f.newVersion(t, shopV11)
			a := f.approveAll(t)
			if !slices.Equal(a.Created, []string{"SHOP-3"}) || !slices.Equal(p.parents, []string{shopEpic}) {
				t.Fatalf("approval = %+v, parents %q; want SHOP-3 under %s", a, p.parents, shopEpic)
			}
			said := strings.Join(a.Problems, "\n")
			reported := strings.Contains(said, "SHOP-3") && strings.Contains(said, "unassigned")
			if p.assigned["SHOP-3"] != assignee || reported != (assignee == "") {
				t.Errorf("assigned %v, problems %q; want SHOP-3 to %q, reported only when nobody", p.assigned, said, assignee)
			}
		})
	}
}
