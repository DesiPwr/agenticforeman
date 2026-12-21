package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

type mergeBackend struct {
	*fakeBackend
	calls []string
}

func (b *mergeBackend) EpicMerges(_ context.Context, epic string) (EpicMerges, error) {
	b.calls = append(b.calls, "list "+epic)
	return EpicMerges{Epic: epic, PRs: []MergePR{{Ticket: "DEV-1", Repo: "o/r", PR: 4, Ready: true}}, Ready: 1}, nil
}

func (b *mergeBackend) MergeCheck(_ context.Context, run RunRef, key, repo string) (MergePR, error) {
	b.calls = append(b.calls, fmt.Sprintf("check %s %s %s", run, key, repo))
	return MergePR{Ticket: key, Repo: "o/r", PR: 4, Title: "Invoices", Ready: true}, nil
}

func (b *mergeBackend) MergeEpicPR(_ context.Context, epic, key string, o EpicMergeRequest) (MergeResult, error) {
	b.calls = append(b.calls, fmt.Sprintf("merge %s %s %s", epic, key, o.By))
	return MergeResult{Ticket: key, PR: 4}, nil
}

func (b *mergeBackend) MergeEpicReady(_ context.Context, epic string, o EpicMergeAllRequest) (EpicMergeAll, error) {
	b.calls = append(b.calls, fmt.Sprintf("merge all %s %v %s", epic, o.Tickets, o.By))
	return EpicMergeAll{Epic: epic, Merged: []MergeResult{{Ticket: "DEV-1"}}, Failed: "DEV-2", Reason: "CI failed"}, nil
}

func TestEpicMergesRoutes(t *testing.T) {
	b := &mergeBackend{fakeBackend: &fakeBackend{}}
	ts := newTestServer(t, b)
	c, err := NewClient(ts.URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	list, err := c.EpicMerges(ctx, "ORBIT")
	if err != nil || len(list.PRs) != 1 || list.Ready != 1 {
		t.Fatalf("EpicMerges = %+v, %v", list, err)
	}
	if pr, err := c.MergeCheck(ctx, Latest, "DEV-1", "o/r"); err != nil || pr.Title != "Invoices" {
		t.Fatalf("MergeCheck = %+v, %v", pr, err)
	}
	if _, err := c.MergeEpicPR(ctx, "ORBIT", "DEV-1", EpicMergeRequest{Confirm: true, By: "ann"}); err != nil {
		t.Fatal(err)
	}
	all, err := c.MergeEpicReady(ctx, "ORBIT", EpicMergeAllRequest{Confirm: true, Tickets: []string{"DEV-1", "DEV-2"}, By: "ann"})
	if err != nil || all.Failed != "DEV-2" || all.Reason != "CI failed" {
		t.Fatalf("MergeEpicReady = %+v, %v", all, err)
	}
	want := []string{"list ORBIT", "check latest DEV-1 o/r", "merge ORBIT DEV-1 ann", "merge all ORBIT [DEV-1 DEV-2] ann"}
	if !slices.Equal(b.calls, want) {
		t.Errorf("backend calls = %q, want %q", b.calls, want)
	}
}

// TestNothingMergesWithoutTheConfirm: a merge from the epic page, one or
// all, names the person's confirm, or the server refuses before the backend
// is asked.
func TestNothingMergesWithoutTheConfirm(t *testing.T) {
	b := &mergeBackend{fakeBackend: &fakeBackend{}}
	ts := newTestServer(t, b)
	for _, tt := range []struct{ path, body string }{
		{"/epics/ORBIT/merges/DEV-1", `{}`},
		{"/epics/ORBIT/merges/DEV-1", `{"confirm":false}`},
		{"/epics/ORBIT/merges", `{"tickets":["DEV-1"]}`},
		{"/epics/ORBIT/merges", `{"confirm":true,"tickets":[]}`},
	} {
		a := call(t, ts, "POST", tt.path, tt.body)
		if a.code != http.StatusBadRequest {
			t.Errorf("POST %s %s = %d %s, want 400", tt.path, tt.body, a.code, a.body)
		}
	}
	if len(b.calls) != 0 {
		t.Errorf("backend was asked %q without a confirm", b.calls)
	}
}

func TestEpicMergesFromAServerThatCannotMerge(t *testing.T) {
	ts := newTestServer(t, &fakeBackend{})
	a := call(t, ts, "GET", "/epics/ORBIT/merges", "")
	if a.code != http.StatusNotFound {
		t.Errorf("GET merges = %d %s, want 404", a.code, a.body)
	}
	c, _ := NewClient(ts.URL, testToken, nil)
	_, err := c.MergeEpicPR(context.Background(), "ORBIT", "DEV-1", EpicMergeRequest{Confirm: true})
	if !errors.Is(err, ErrNotFound) && !strings.Contains(fmt.Sprint(err), "cannot merge") {
		t.Errorf("MergeEpicPR = %v, want not found", err)
	}
}
