package githubtracker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// newRouter routes WEB to o/web and API to o/api, each its own fake.
func newRouter(t *testing.T) (*Router, map[string]*fakeGitHub) {
	t.Helper()
	fakes := map[string]*fakeGitHub{"o/web": newFake(), "o/api": newFake()}
	for repo, f := range fakes {
		f.repo = repo
	}
	base := testConfig()
	base.Repo, base.Prefix = "", ""
	open := func(repo string) (API, error) {
		if f, ok := fakes[repo]; ok {
			return f, nil
		}
		return nil, errors.New("no such fake")
	}
	resolve := func(_ context.Context, prefix string) (string, error) {
		switch prefix {
		case "WEB":
			return "o/web", nil
		case "API":
			return "o/api", nil
		case "GONE":
			return "o/gone", nil
		}
		return "", fmt.Errorf("no repo for %s: %w", prefix, tracker.ErrNotFound)
	}
	return NewRouter(base, open, resolve), fakes
}

func TestTheRouterSendsEachCallToItsKeysRepository(t *testing.T) {
	t.Parallel()
	r, fakes := newRouter(t)
	web, api := fakes["o/web"], fakes["o/api"]
	w := web.add(fakeIssue{title: "web", body: criteria, labels: []string{"status: Todo"}})
	w2 := web.add(fakeIssue{title: "web two", body: criteria})
	a := api.add(fakeIssue{title: "api", body: criteria, labels: []string{"status: Todo"}})
	ctx := context.Background()
	wk, w2k, ak := fmt.Sprintf("WEB-%d", w), fmt.Sprintf("WEB-%d", w2), fmt.Sprintf("API-%d", a)

	if got, err := r.Get(ctx, ak); err != nil || got.Title != "api" || got.Key != ak {
		t.Fatalf("Get(%s) = %+v, %v", ak, got, err)
	}
	set, err := r.ListReady(ctx, tracker.Query{Team: "WEB", State: "Todo"})
	if err != nil || !slices.Equal(keys(set.Ready), []string{wk}) {
		t.Fatalf("ListReady(WEB) = %v, %v", keys(set.Ready), err)
	}
	set, err = r.ListReady(ctx, tracker.Query{State: "Todo", Keys: []string{ak, wk, "NOPE-1"}})
	if err != nil || !slices.Equal(keys(set.Ready), []string{ak, wk}) || len(set.LeftOut) != 1 {
		t.Fatalf("keyed ListReady = %+v, %v", set, err)
	}
	routedWrites(t, r, wk, w2k, ak)
	if len(api.comments) != 0 || web.count("") == 0 {
		t.Errorf("a WEB call reached API's repo")
	}
}

func routedWrites(t *testing.T, r *Router, wk, w2k, ak string) {
	t.Helper()
	ctx := context.Background()
	steps := map[string]error{
		"Comment":          r.Comment(ctx, wk, "hi"),
		"MoveTo":           r.MoveTo(ctx, wk, "In Progress"),
		"SetDescription":   r.SetDescription(ctx, w2k, criteria+"\nmore"),
		"EditCriteria":     r.EditCriteria(ctx, w2k, tracker.CriteriaEdit{Add: []string{"Fast"}}),
		"EditRequirements": r.EditRequirements(ctx, w2k, tracker.RequirementsEdit{Add: []string{"r#1"}}),
		"Link":             r.Link(ctx, wk, w2k, tracker.LinkBlocks),
		"Unlink":           r.Unlink(ctx, wk, w2k, tracker.LinkBlocks),
	}
	for name, err := range steps {
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if cs, err := r.Comments(ctx, wk); err != nil || len(cs) != 1 {
		t.Errorf("Comments = %+v, %v", cs, err)
	}
	made, err := r.Create(ctx, tracker.NewTicket{Title: "child", Parent: ak})
	if err != nil || made.Key != "API-2" || made.Parent != ak {
		t.Errorf("Create under %s = %+v, %v", ak, made, err)
	}
	q, err := r.FileQuestion(ctx, question(wk, ""))
	if err != nil || prefixOf(q.Key) != "WEB" {
		t.Errorf("FileQuestion = %+v, %v; want it in WEB's repo", q, err)
	}
	if found, err := r.FindQuestion(ctx, tracker.Query{Team: "WEB"}, "afm-decision-8"); err != nil || found.Key != q.Key {
		t.Errorf("FindQuestion = %+v, %v", found, err)
	}
}

func TestTheRouterRefuses(t *testing.T) {
	t.Parallel()
	r, _ := newRouter(t)
	ctx := context.Background()
	if _, err := r.Get(ctx, "NOPE-1"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("Get of an unknown prefix = %v, want ErrNotFound", err)
	}
	if _, err := r.Get(ctx, "nokey"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("Get of no prefix = %v, want ErrNotFound", err)
	}
	if _, err := r.ListReady(ctx, tracker.Query{State: "Todo"}); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("ListReady with no team = %v, want ErrNotFound", err)
	}
	if err := r.Link(ctx, "WEB-1", "API-1", tracker.LinkBlocks); !errors.Is(err, tracker.ErrUnsupported) {
		t.Errorf("a link across repositories = %v, want ErrUnsupported", err)
	}
	if _, err := r.Get(ctx, "GONE-1"); err == nil {
		t.Error("a repository that cannot be opened answered")
	}
	errs := []error{r.Comment(ctx, "NOPE-1", "x"), r.MoveTo(ctx, "NOPE-1", "Done"), r.SetDescription(ctx, "NOPE-1", "x"),
		r.EditCriteria(ctx, "NOPE-1", tracker.CriteriaEdit{}), r.EditRequirements(ctx, "NOPE-1", tracker.RequirementsEdit{}),
		r.Unlink(ctx, "NOPE-1", "NOPE-2", tracker.LinkBlocks)}
	_, e := r.Comments(ctx, "NOPE-1")
	errs = append(errs, e)
	_, e = r.Create(ctx, tracker.NewTicket{Title: "T"})
	errs = append(errs, e)
	_, e = r.FileQuestion(ctx, question("NOPE-1", ""))
	errs = append(errs, e)
	_, e = r.FindQuestion(ctx, tracker.Query{}, "m")
	errs = append(errs, e)
	_, e = r.Statuses(ctx, "NOPE")
	errs = append(errs, e)
	for i, err := range errs {
		if !errors.Is(err, tracker.ErrNotFound) {
			t.Errorf("call %d = %v, want ErrNotFound", i, err)
		}
	}
}

func TestTheRouterListsOneWorkflow(t *testing.T) {
	t.Parallel()
	r, _ := newRouter(t)
	want := []string{"Todo", "In Progress", "In Review", "QA Failed", "Done", "Won't Do"}
	for _, team := range []string{"", "WEB"} {
		if got, err := r.Statuses(context.Background(), team); err != nil || !slices.Equal(got, want) {
			t.Errorf("Statuses(%q) = %v, %v", team, got, err)
		}
	}
}
