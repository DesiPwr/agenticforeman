package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/drafts"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/filetracker"
)

const (
	shopV10 = "# Shop\n\nVersion: 1.0\n\n### 1 Cart\n\nA cart holds items.\n\n### 2 Pay\n\nPayment takes cards.\n"
	// v1.1 rewords both requirements.
	shopV11 = "# Shop\n\nVersion: 1.1\n\n### 1 Cart\n\nA cart holds items and coupons.\n\n### 2 Pay\n\nPayment takes cards and wallets.\n"
	// shopEpic is the epic's key, the file tracker's prefix.
	shopEpic = "SHOP-100"
)

// shopWrites are review with no questions, and drafting that carries each
// requirement by its own ticket.
func shopWrites(questions string) map[string]map[string]string {
	return map[string]map[string]string{
		intake.RoleReview: {intake.QuestionsFile: questions},
		intake.RoleDraft: {
			intake.DraftsFile: `{"tickets": [
				{"id": "T1", "title": "Cart", "kind": "consumer", "repo": "shop", "size": "S", "criteria": ["A cart holds items."], "clauses": ["shop@v1.0#1.s1"]},
				{"id": "T2", "title": "Pay", "kind": "consumer", "repo": "shop", "size": "S", "criteria": ["Payment takes cards."], "clauses": ["shop@v1.0#2.s1"]}]}`,
			intake.LedgerFile: `{"clauses": [{"clause": "shop@v1.0#1.s1", "status": "carried", "tickets": ["T1"]},
				{"clause": "shop@v1.0#2.s1", "status": "carried", "tickets": ["T2"]}]}`,
		},
	}
}

const noQuestions = `{"answered": [], "questions": []}`

type epicFixture struct {
	// trackerDown, when set, is the error opening the tracker to create
	// tickets gives.
	trackerDown error
	b           *backend
	tr          *filetracker.Tracker
	origin      string
	path        string
	agents      *intakeAgents
}

// newEpicFixture is a server with a file tracker and fake intake agents,
// and shop v1.0 published in a repository the server has a clone of. No
// pack recipe names a repo.
func newEpicFixture(t *testing.T, questions string) *epicFixture {
	t.Helper()
	root := t.TempDir()
	origin, clone := filepath.Join(root, "product"), filepath.Join(root, "clone")
	gitIn(t, root, "init", "-q", "-b", "main", origin)
	publishDoc(t, origin, shopV10)
	gitIn(t, root, "clone", "-q", origin, clone)
	st := seededStore(t, filepath.Join(root, "afm.db"))
	tr, err := filetracker.New(t.TempDir(), filetracker.Config{Prefix: "SHOP",
		Statuses: []string{"Todo", "In Progress", "Done", "QA Passed"}, Done: []string{"Done"}})
	if err != nil {
		t.Fatal(err)
	}
	p := pack.Default()
	p.Statuses.Ready, p.Statuses.Done = "Todo", "Done"
	f := &epicFixture{tr: tr, origin: origin, path: filepath.Join(clone, "docs", "shop.md"),
		agents: &intakeAgents{writes: shopWrites(questions)}}
	f.b = newBackend(st, backendConfig{StorePath: filepath.Join(root, "afm.db"), Pack: p,
		IntakeRuntime: func(pack.Pack) (intake.Runner, error) { return f.agents, nil },
		Creator:       func(pack.Pack) (drafts.Tracker, error) { return tr, f.trackerDown },
		Editor:        func() (ticketEditor, error) { return tr, nil },
		Ready:         func(pack.Pack) (readyLister, error) { return tr, nil }})
	// Pages wait for the tracker's read, however loaded the machine.
	f.b.statuses.wait = waitLimit
	t.Cleanup(f.b.Close)
	return f
}

// publishDoc commits text as docs/shop.md in repo.
func publishDoc(t *testing.T, repo, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(repo, "docs"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "docs", "shop.md"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", "docs/shop.md")
	gitIn(t, repo, "commit", "-q", "-m", "shop")
}

func (f *epicFixture) start(t *testing.T) api.Epic {
	t.Helper()
	if _, err := f.b.StartEpic(context.Background(), api.EpicRequest{Epic: shopEpic, Path: f.path, By: "ann"}); err != nil {
		t.Fatal(err)
	}
	f.b.wg.Wait()
	return f.epic(t)
}

func (f *epicFixture) epic(t *testing.T) api.Epic {
	t.Helper()
	e, err := f.b.Epic(context.Background(), shopEpic)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (f *epicFixture) approveAll(t *testing.T) api.EpicApproval {
	t.Helper()
	a, err := f.b.ApproveEpic(context.Background(), shopEpic, "ann")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (f *epicFixture) move(t *testing.T, key, status string) {
	t.Helper()
	if err := f.tr.MoveTo(context.Background(), key, status); err != nil {
		t.Fatal(err)
	}
}

func draftStates(ds []api.EpicDraft) []string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = d.ID + ":" + d.State
	}
	return out
}

// Starting with an epic and a path, and nothing else, reads the version
// from the document, names it from the path, and runs review and drafting
// through to drafts waiting for approval.
func TestStartingAnEpicReachesDrafts(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	e := f.start(t)
	if e.Stage != api.EpicDraftsReady || e.Name != "shop" || e.Latest != "1.0" || e.Path != f.path || e.Intake == 0 {
		t.Errorf("epic = %+v; want shop v1.0 with its drafts ready", e.EpicRow)
	}
	if got := draftStates(e.Drafts); !slices.Equal(got, []string{"T1:draft", "T2:draft"}) || e.Drafts[0].Version != "1.0" {
		t.Errorf("drafts = %q; want T1 and T2 waiting, of v1.0", got)
	}
	if e.Drafts[0].Intake != e.Intake || e.Open != 0 || e.Waiting != 2 {
		t.Errorf("epic = %+v; want both drafts counted against intake %d", e.EpicRow, e.Intake)
	}
	if !slices.Equal(e.Repos, []string{"shop"}) || len(e.Versions) != 1 {
		t.Errorf("repos = %q, versions %+v; want the drafts' repo and one version", e.Repos, e.Versions)
	}
	rows, err := f.b.Epics(context.Background())
	if err != nil || len(rows) != 1 || rows[0].Epic != shopEpic || rows[0].Stage != api.EpicDraftsReady || rows[0].Latest != "1.0" {
		t.Errorf("Epics = %+v, %v; want one row for %s", rows, err, shopEpic)
	}
	if _, err := f.b.StartEpic(context.Background(), api.EpicRequest{Epic: shopEpic, Path: f.path}); err == nil {
		t.Error("starting the epic twice was allowed")
	}
}

// Approve all approves and creates every draft, and reads them back.
func TestApproveAllCreatesEveryDraft(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.start(t)
	a := f.approveAll(t)
	if a.Approved != 2 || !slices.Equal(a.Created, []string{"SHOP-1", "SHOP-2"}) || len(a.Problems) != 0 {
		t.Fatalf("approval = %+v; want both created", a)
	}
	for _, key := range a.Created {
		tk, err := f.tr.Get(context.Background(), key)
		if err != nil || tk.Status != "Todo" {
			t.Errorf("%s = %+v, %v; want it in Todo", key, tk, err)
		}
	}
	e := f.epic(t)
	if e.Stage != api.EpicReadyToBuild || e.Created != 2 || e.Built != 0 || e.Waiting != 0 {
		t.Errorf("epic = %+v; want ready to build, two created, none built", e.EpicRow)
	}
}

// A new version proposes an edit to the ticket not started and a new
// ticket for the built one; approving all rewrites the first and creates
// the second.
func TestANewVersionEditsAnUnstartedTicketAndAddsOneForABuiltOne(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.start(t)
	f.approveAll(t)
	f.move(t, "SHOP-2", "Done")
	publishDoc(t, f.origin, shopV11)
	checkNow(t, f.b)

	e := f.epic(t)
	if e.Latest != "1.1" || e.Stage != api.EpicDraftsReady || len(e.Changes) != 2 {
		t.Fatalf("epic = %+v, changes %+v; want v1.1 with two changes", e.EpicRow, e.Changes)
	}
	got := map[string]string{}
	for _, c := range e.Changes {
		got[c.Ticket] = c.Action
	}
	if got["SHOP-1"] != api.ChangeEdit || got["SHOP-2"] != api.ChangeNewTicket {
		t.Errorf("changes = %v; want an edit of SHOP-1 and a new ticket for SHOP-2", got)
	}

	a := f.approveAll(t)
	// The file tracker has no epic ticket, so the new one is reported unassigned.
	if a.Approved != 2 || !slices.Equal(a.Created, []string{"SHOP-3"}) || len(a.Problems) != 1 || !strings.Contains(a.Problems[0], "unassigned") {
		t.Fatalf("approval = %+v; want the follow-up created as SHOP-3", a)
	}
	ctx := context.Background()
	one, err := f.tr.Get(ctx, "SHOP-1")
	if err != nil || !slices.Contains(tracker.CriteriaItems(one.Description), "A cart holds items and coupons.") {
		t.Errorf("SHOP-1 = %q, %v; want its criterion rewritten", one.Description, err)
	}
	three, err := f.tr.Get(ctx, "SHOP-3")
	if err != nil || !strings.Contains(three.Description, "Payment takes cards and wallets.") {
		t.Errorf("SHOP-3 = %q, %v; want the changed clause", three.Description, err)
	}
	if e = f.epic(t); e.Stage != api.EpicReadyToBuild || len(e.Changes) != 0 || e.Created != 3 {
		t.Errorf("after approval %+v, changes %+v; want ready to build, three created", e.EpicRow, e.Changes)
	}
}

// With "Apply PRD changes without asking" on, a new version's edits and new
// tickets go straight to the tracker, and the epic lists what afm did.
func TestAutoApplyAppliesANewVersion(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.start(t)
	f.approveAll(t)
	f.move(t, "SHOP-2", "Done")
	e, err := f.b.SetEpicSettings(context.Background(), shopEpic, api.EpicSettings{AutoApply: true, By: "ann"})
	if err != nil || !e.AutoApply {
		t.Fatalf("settings = %+v, %v; want auto apply on", e, err)
	}
	publishDoc(t, f.origin, shopV11)
	checkNow(t, f.b)

	e = f.epic(t)
	if len(e.Changes) != 0 || e.Created != 3 || e.Stage != api.EpicReadyToBuild {
		t.Errorf("epic = %+v, changes %+v; want everything applied", e.EpicRow, e.Changes)
	}
	text := strings.Join(e.Applied, "\n")
	textHas(t, text, "SHOP-1", "SHOP-3", "1.1")
}

// The stage reads built once every ticket is done or passed QA, following
// stops by itself and the page says why, and a restart follows the
// document again.
func TestFollowingStopsWhenTheEpicIsBuilt(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.start(t)
	f.approveAll(t)
	f.move(t, "SHOP-1", "Done")
	checkNow(t, f.b)
	if e := f.epic(t); e.Stage == api.EpicBuilt || e.StoppedAt != nil || e.Built != 1 {
		t.Fatalf("one ticket done: %+v; want not built, still followed, one built", e.EpicRow)
	}
	f.move(t, "SHOP-2", "QA Passed")
	checkNow(t, f.b)
	e := f.epic(t)
	if e.Stage != api.EpicBuilt || e.StoppedAt == nil || !strings.Contains(e.StopReason, "2") || e.Built != 2 {
		t.Fatalf("all done: %+v (%s); want built and no longer followed, saying why", e.EpicRow, e.StopReason)
	}

	publishDoc(t, f.origin, shopV11)
	checkNow(t, f.b)
	if e = f.epic(t); e.Latest != "1.0" {
		t.Errorf("a stopped epic took in v%s", e.Latest)
	}
	e, err := f.b.RestartEpic(context.Background(), shopEpic, "ann")
	if err != nil {
		t.Fatal(err)
	}
	f.b.wg.Wait()
	if e = f.epic(t); e.StoppedAt != nil || e.Latest != "1.1" || e.Stage != api.EpicDraftsReady {
		t.Errorf("after restart %+v; want v1.1 taken in and its changes waiting", e.EpicRow)
	}
}

// Answering the last of review's questions resumes drafting with no other
// click.
func TestAnsweringTheLastQuestionResumesDrafting(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, `{"answered": [], "questions": [{"id": "Q1", "question": "Do carts expire?", "owner": "product",
		"options": ["yes", "no"], "recommended": 1, "clauses": ["shop@v1.0#1.s1"]}]}`)
	e := f.start(t)
	if e.Stage != api.EpicWaiting || e.Open != 1 || len(e.Questions) != 1 || len(e.Drafts) != 0 {
		t.Fatalf("epic = %+v, questions %+v; want waiting on one question", e.EpicRow, e.Questions)
	}
	if _, err := f.b.AnswerDecision(context.Background(), e.Questions[0].ID, api.AnswerOptions{Option: "no", By: "ann"}); err != nil {
		t.Fatal(err)
	}
	f.b.wg.Wait()
	if e = f.epic(t); e.Stage != api.EpicDraftsReady || len(e.Drafts) != 2 {
		t.Errorf("after the answer %+v; want drafting done and two drafts", e.EpicRow)
	}
}

// Approving one change for a new clause no ticket carries drafts a ticket
// to carry it, as approve all does, rather than being refused.
func TestApprovingOneChangeForANewClause(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.start(t)
	f.approveAll(t)
	publishDoc(t, f.origin, strings.Replace(shopV10, "Version: 1.0", "Version: 1.1", 1)+"\n### 3 Ship\n\nOrders ship in a day.\n")
	checkNow(t, f.b)
	e := f.epic(t)
	if len(e.Changes) != 1 || e.Changes[0].Kind != intake.ProposeTicket || e.Changes[0].Action != api.ChangeNewTicket {
		t.Fatalf("changes = %+v; want one new ticket for the new clause", e.Changes)
	}
	ctx := context.Background()
	if _, err := f.b.ApproveEpicChange(ctx, "NOPE-1", e.Changes[0].ID, "ann"); err == nil {
		t.Error("a change was approved under an unknown epic")
	}
	id := e.Changes[0].ID
	a, err := f.b.ApproveEpicChange(ctx, shopEpic, id, "ann")
	if err != nil || a.Approved != 1 || len(a.Problems) != 1 || !strings.Contains(a.Problems[0], "unassigned") {
		t.Fatalf("ApproveEpicChange = %+v, %v; want it approved", a, err)
	}
	e = f.epic(t)
	var created []string
	for _, d := range e.Drafts {
		if d.Ticket == "SHOP-3" {
			created = append(created, d.Summary)
		}
	}
	if len(e.Changes) != 0 || !slices.Equal(a.Created, []string{"SHOP-3"}) || len(created) != 1 || !strings.Contains(created[0], "#3.s1") {
		t.Errorf("after approval %+v, changes %+v, created %q; want a ticket carrying the new clause", a, e.Changes, created)
	}
	if _, err := f.b.ApproveEpicChange(ctx, shopEpic, id, "ann"); err == nil {
		t.Error("approving a change that is not waiting was allowed")
	}
}

// Drafts approved one by one but not created, here because the tracker was
// down when the last approval tried, still wait: the stage stays drafts
// ready and approve all creates them.
func TestDraftsApprovedButNotCreatedStillWait(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	e := f.start(t)
	ctx := context.Background()
	f.trackerDown = errors.New("tracker down")
	for _, d := range e.Drafts {
		_, _ = f.b.DecideDraft(ctx, d.Intake, d.ID, api.DraftDecision{Action: api.DraftApprove, By: "ann"})
	}
	e = f.epic(t)
	if got := draftStates(e.Drafts); !slices.Equal(got, []string{"T1:approved", "T2:approved"}) {
		t.Fatalf("drafts = %q; want both approved, none created", got)
	}
	if e.Stage != api.EpicDraftsReady || e.Waiting != 2 || e.Created != 0 {
		t.Errorf("epic = %+v; want drafts ready with both waiting to be created", e.EpicRow)
	}
	f.trackerDown = nil
	a := f.approveAll(t)
	if a.Approved != 2 || !slices.Equal(a.Created, []string{"SHOP-1", "SHOP-2"}) || len(a.Problems) != 0 {
		t.Fatalf("approval = %+v; want both counted and created", a)
	}
	if e = f.epic(t); e.Stage != api.EpicReadyToBuild || e.Created != 2 || e.Waiting != 0 {
		t.Errorf("after approve all %+v; want ready to build with two created", e.EpicRow)
	}
}

func TestUnknownEpic(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	if _, err := f.b.Epic(context.Background(), "NOPE-1"); err == nil {
		t.Error("an unknown epic was found")
	}
}
