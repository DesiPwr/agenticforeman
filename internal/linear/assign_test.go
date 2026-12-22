package linear

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// questionUnder is a Linear that files DEV-1 under the epic DEV-9, whose
// IssueOwner reply is owner, and keeps who DEV-1 is assigned to.
func questionUnder(owner string) map[string]responder {
	var mu sync.Mutex
	assignee, linked := "null", false
	return map[string]responder{
		"CreateLookup": ok(lookupBody),
		"IssueID":      ok(`{"data":{"issue":{"id":"uuid-9"}}}`),
		"CreateIssue":  ok(`{"data":{"issueCreate":{"success":true,"issue":{"identifier":"DEV-1"}}}}`),
		"IssueOwner":   ok(owner),
		"IssueGet": func(map[string]any) (int, string) {
			mu.Lock()
			defer mu.Unlock()
			return http.StatusOK, `{"data":{"issue":{"id":"uuid-1","identifier":"DEV-1","title":"Q: Which currency?","url":"u",
				"description":"d","priority":0,"state":{"name":"Todo"},"project":null,"parent":{"identifier":"DEV-9"},
				"assignee":` + assignee + `,"labels":{"nodes":[{"name":"question"}]}}}}`
		},
		"AssignIssue": func(vars map[string]any) (int, string) {
			mu.Lock()
			defer mu.Unlock()
			id, _ := vars["assignee"].(string)
			assignee = `{"id":"` + id + `","name":"` + strings.TrimPrefix(id, "u-") + `"}`
			return http.StatusOK, `{"data":{"issueUpdate":{"success":true}}}`
		},
		"LinkIDs": ok(linkIDsBody),
		"IssueRelations": func(vars map[string]any) (int, string) {
			mu.Lock()
			defer mu.Unlock()
			if !linked {
				return relations(``)(vars)
			}
			return relations(`{"type":"blocks","relatedIssue":{"identifier":"DEV-2"}}`)(vars)
		},
		"CreateRelation": func(map[string]any) (int, string) {
			mu.Lock()
			defer mu.Unlock()
			linked = true
			return http.StatusOK, `{"data":{"issueRelationCreate":{"success":true}}}`
		},
	}
}

func childQuestion() tracker.Question {
	return tracker.Question{Team: "DEV", Summary: "Q: Which currency?", Context: "Unsaid.",
		Options: []string{"Euro"}, Source: "https://x", Blocks: "DEV-2", Parent: "DEV-9"}
}

const (
	ownedByBoth    = `{"data":{"issue":{"assignee":{"id":"u-ann","name":"ann"},"creator":{"id":"u-bo","name":"bo"}}}}`
	ownedByCreator = `{"data":{"issue":{"assignee":null,"creator":{"id":"u-bo","name":"bo"}}}}`
	ownedByNobody  = `{"data":{"issue":{"assignee":null,"creator":null}}}`
)

// A question goes to its epic's owner: who the epic is assigned to, else
// who created it. An epic with neither leaves it unassigned, and filed.
func TestFileQuestionAssignsTheEpicsOwner(t *testing.T) {
	tests := []struct{ name, owner, want string }{
		{"assignee", ownedByBoth, "ann"},
		{"creator of an unassigned epic", ownedByCreator, "bo"},
		{"nobody", ownedByNobody, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, f := newFake(t, questionUnder(tt.owner))
			got, err := c.FileQuestion(context.Background(), childQuestion())
			if err != nil {
				t.Fatalf("FileQuestion: %v", err)
			}
			if got.Key != "DEV-1" || got.Parent != "DEV-9" || got.Assignee != tt.want || got.Unassigned != (tt.want == "") {
				t.Errorf("FileQuestion = %+v, want DEV-1 under DEV-9 assigned to %q", got, tt.want)
			}
			if assigned := slices.Contains(f.ops(), "AssignIssue"); assigned != (tt.want != "") {
				t.Errorf("operations = %v, want an assignment only with an owner", f.ops())
			}
		})
	}
}

// Assigning comes after the ticket is made, so a failure keeps its key and
// link, and the question is made once.
func TestFileQuestionKeepsATicketItCannotAssign(t *testing.T) {
	refused := ok(`{"data":null,"errors":[{"message":"user is suspended"}]}`)
	tests := []struct {
		name, op string
		reply    responder
		wantErr  string
	}{
		{"owner cannot be read", "IssueOwner", refused, "suspended"},
		{"epic gone", "IssueOwner", ok(`{"data":{"issue":null}}`), "not found"},
		{"assignment refused", "AssignIssue", refused, "suspended"},
		{"no success", "AssignIssue", ok(`{"data":{"issueUpdate":{"success":false}}}`), "no success"},
		{"assignment did not land", "AssignIssue", ok(`{"data":{"issueUpdate":{"success":true}}}`), "read back"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := questionUnder(ownedByBoth)
			r[tt.op] = tt.reply
			c, f := newFake(t, r)
			got, err := c.FileQuestion(context.Background(), childQuestion())
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want it to contain %q", err, tt.wantErr)
			}
			if got.Key != "DEV-1" || !got.Unassigned {
				t.Errorf("FileQuestion = %+v, want DEV-1 kept, unassigned", got)
			}
			checkMadeOnce(t, f.ops())
		})
	}
}

// TestAssignAs gives a ticket the assignee of another, and only the
// assignee: whoever created an unassigned ticket does not own it.
func TestAssignAs(t *testing.T) {
	cases := map[string]struct {
		from, want string
		err        error
	}{
		"its assignee":   {from: `{"id":"u-ann","name":"ann"}`, want: "ann"},
		"a creator only": {from: `null`, err: tracker.ErrNoAssignee},
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			r := questionUnder(ownedByNobody)
			ticket := r["IssueGet"]
			r["IssueGet"] = func(vars map[string]any) (int, string) {
				if vars["id"] == "DEV-9" {
					return http.StatusOK, `{"data":{"issue":{"id":"uuid-9","identifier":"DEV-9","title":"Epic","url":"u",
						"description":"d","priority":0,"state":{"name":"Todo"},"project":null,"parent":null,
						"assignee":` + tt.from + `,"labels":{"nodes":[]}}}}`
				}
				return ticket(vars)
			}
			c, _ := newFake(t, r)
			got, err := c.AssignAs(context.Background(), "DEV-1", "DEV-9")
			if !errors.Is(err, tt.err) || got.Assignee != tt.want {
				t.Fatalf("AssignAs = %q, %v; want %q, %v", got.Assignee, err, tt.want, tt.err)
			}
		})
	}
}

func checkMadeOnce(t *testing.T, ops []string) {
	t.Helper()
	made := 0
	for _, op := range ops {
		if op == "CreateIssue" {
			made++
		}
	}
	if made != 1 || !slices.Contains(ops, "CreateRelation") {
		t.Errorf("operations = %v, want one ticket made and linked", ops)
	}
}
