package linear

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var _ tracker.CriteriaWriter = (*Client)(nil)

// storedIssue answers IssueGet, IssueDescription and SetIssueDescription
// from one description, so a write is seen by the reads after it.
func storedIssue(desc string) map[string]responder {
	var mu sync.Mutex
	body := func() string {
		mu.Lock()
		defer mu.Unlock()
		b, _ := json.Marshal(desc)
		return string(b)
	}
	return map[string]responder{
		"IssueID": ok(`{"data":{"issue":{"id":"uuid-23"}}}`),
		"IssueGet": func(map[string]any) (int, string) {
			return http.StatusOK, `{"data":{"issue":{"id":"uuid-23","identifier":"DEV-23","title":"Build it","description":` + body() + `,"state":{"name":"Todo"},"labels":{"nodes":[]}}}}`
		},
		"IssueDescription": func(map[string]any) (int, string) {
			return http.StatusOK, `{"data":{"issue":{"id":"uuid-23","description":` + body() + `}}}`
		},
		"SetIssueDescription": func(vars map[string]any) (int, string) {
			mu.Lock()
			desc, _ = vars["description"].(string)
			mu.Unlock()
			return http.StatusOK, `{"data":{"issueUpdate":{"success":true}}}`
		},
	}
}

func TestEditCriteria(t *testing.T) {
	r := storedIssue("Intro.\n\n## Acceptance criteria\n\n* One\n* Two\n")
	c, _ := newFake(t, r)
	if err := c.EditCriteria(context.Background(), "DEV-23", tracker.CriteriaEdit{Remove: []string{"One"}, Add: []string{"Three"}}); err != nil {
		t.Fatalf("EditCriteria: %v", err)
	}
	got, err := c.Get(context.Background(), "DEV-23")
	if err != nil {
		t.Fatal(err)
	}
	if items := tracker.CriteriaItems(got.Description); !slices.Equal(items, []string{"Two", "Three"}) {
		t.Errorf("criteria = %q, want [Two Three]", items)
	}
	if err := c.EditCriteria(context.Background(), "DEV-23", tracker.CriteriaEdit{Remove: []string{"Nine"}}); !errors.Is(err, tracker.ErrNoCriterion) {
		t.Errorf("no match err = %v, want ErrNoCriterion", err)
	}
}

func TestGetReadsTheParent(t *testing.T) {
	body := strings.Replace(getBody, `"labels"`, `"parent":{"identifier":"DEV-1"},"labels"`, 1)
	c, _ := newFake(t, map[string]responder{"IssueGet": ok(body)})
	got, err := c.Get(context.Background(), "DEV-23")
	if err != nil || got.Parent != "DEV-1" {
		t.Errorf("Get() = %+v, %v, want parent DEV-1", got, err)
	}
}

func TestCreateUnderAParent(t *testing.T) {
	var input map[string]any
	c, _ := newFake(t, map[string]responder{
		"CreateLookup": ok(lookupBody),
		"IssueID":      ok(`{"data":{"issue":{"id":"uuid-1"}}}`),
		"CreateIssue": func(vars map[string]any) (int, string) {
			input, _ = vars["input"].(map[string]any)
			return http.StatusOK, `{"data":{"issueCreate":{"success":true,"issue":{"identifier":"DEV-23"}}}}`
		},
		"IssueGet": ok(strings.Replace(getBody, `"labels"`, `"parent":{"identifier":"DEV-1"},"labels"`, 1)),
	})
	nt := newTicket()
	nt.Parent = "DEV-1"
	got, err := c.Create(context.Background(), nt)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if input["parentId"] != "uuid-1" || got.Parent != "DEV-1" {
		t.Errorf("parentId = %v, parent read back = %q, want uuid-1 and DEV-1", input["parentId"], got.Parent)
	}
}
