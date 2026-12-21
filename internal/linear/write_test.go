package linear

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var _ tracker.Tracker = (*Client)(nil)

const getBody = `{"data":{"issue":{"id":"uuid-23","identifier":"DEV-23","title":"Build it","url":"https://l/DEV-23",
	"description":"## Acceptance criteria\n* a","priority":2,"state":{"name":"Todo"},"project":{"name":"P"},
	"labels":{"nodes":[{"name":"kernel"}]}}}}`

func TestGet(t *testing.T) {
	c, _ := newFake(t, map[string]responder{"IssueGet": ok(getBody)})
	got, err := c.Get(context.Background(), "DEV-23")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := tracker.Ticket{
		ID: "uuid-23", Key: "DEV-23", Title: "Build it", URL: "https://l/DEV-23",
		Description: "## Acceptance criteria\n* a", Priority: 2, Status: "Todo", Labels: []string{"kernel"},
		Unassigned: true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Get() =\n%+v\nwant\n%+v", got, want)
	}
}

func TestGetMissing(t *testing.T) {
	for name, body := range map[string]string{"null issue": `{"data":{"issue":null}}`, "entity not found": entityNotFound} {
		t.Run(name, func(t *testing.T) {
			c, _ := newFake(t, map[string]responder{"IssueGet": ok(body)})
			if _, err := c.Get(context.Background(), "DEV-404"); !errors.Is(err, tracker.ErrNotFound) {
				t.Errorf("err = %v, want ErrNotFound", err)
			}
		})
	}
}

const lookupBody = `{"data":{
	"teams":{"nodes":[{"id":"team-1","states":{"nodes":[{"id":"s-todo","name":"Todo"},{"id":"s-done","name":"Done"}]}}]},
	"projects":{"nodes":[{"id":"proj-1"}]},
	"issueLabels":{"nodes":[
		{"id":"l-other","name":"kernel","team":{"key":"OTHER"}},
		{"id":"l-kernel","name":"kernel","team":{"key":"DEV"}},
		{"id":"l-q","name":"question","team":null}
	]}}}`

func newTicket() tracker.NewTicket {
	return tracker.NewTicket{
		Team: "DEV", Project: "P", Status: "Todo", Title: "Build it",
		Description: "## Acceptance criteria\n* a", Priority: 2, Labels: []string{"kernel"},
	}
}

func TestCreate(t *testing.T) {
	c, f := newFake(t, map[string]responder{
		"CreateLookup": func(vars map[string]any) (int, string) {
			if vars["team"] != "DEV" || vars["project"] != "P" {
				t.Errorf("CreateLookup vars = %v", vars)
			}
			return http.StatusOK, lookupBody
		},
		"CreateIssue": func(vars map[string]any) (int, string) {
			in, _ := vars["input"].(map[string]any)
			want := map[string]any{
				"teamId": "team-1", "projectId": "proj-1", "stateId": "s-todo", "title": "Build it",
				"description": "## Acceptance criteria\n* a", "priority": float64(2), "labelIds": []any{"l-kernel"},
			}
			if !reflect.DeepEqual(in, want) {
				t.Errorf("CreateIssue input =\n%v\nwant\n%v", in, want)
			}
			return http.StatusOK, `{"data":{"issueCreate":{"success":true,"issue":{"identifier":"DEV-23"}}}}`
		},
		"IssueGet": ok(getBody),
	})
	got, err := c.Create(context.Background(), newTicket())
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got.Key != "DEV-23" || got.Status != "Todo" {
		t.Errorf("Create() = %+v, want DEV-23 as read back", got)
	}
	if ops := f.ops(); !slices.Equal(ops, []string{"CreateLookup", "CreateIssue", "IssueGet"}) {
		t.Errorf("operations = %v, want look up, create, read back", ops)
	}
}

func TestCreateFailures(t *testing.T) {
	created := ok(`{"data":{"issueCreate":{"success":true,"issue":{"identifier":"DEV-23"}}}}`)
	readBack := func(from, to string) responder { return ok(strings.Replace(getBody, from, to, 1)) }
	tests := []struct {
		name       string
		change     func(*tracker.NewTicket)
		responders map[string]responder
		wantErr    string
	}{
		{
			name:       "unknown team",
			responders: map[string]responder{"CreateLookup": ok(`{"data":{"teams":{"nodes":[]},"projects":{"nodes":[]},"issueLabels":{"nodes":[]}}}`)},
			wantErr:    `no team "DEV"`,
		},
		{
			name:       "unknown project",
			responders: map[string]responder{"CreateLookup": ok(strings.Replace(lookupBody, `{"id":"proj-1"}`, ``, 1))},
			wantErr:    `no project "P"`,
		},
		{
			name:       "unknown status",
			change:     func(nt *tracker.NewTicket) { nt.Status = "Ready for QA" },
			responders: map[string]responder{"CreateLookup": ok(lookupBody)},
			wantErr:    `no state "Ready for QA"`,
		},
		{
			name:       "unknown label",
			change:     func(nt *tracker.NewTicket) { nt.Labels = []string{"nope"} },
			responders: map[string]responder{"CreateLookup": ok(lookupBody)},
			wantErr:    `no label "nope" in team DEV`,
		},
		{
			name:       "create reports no success",
			responders: map[string]responder{"CreateLookup": ok(lookupBody), "CreateIssue": ok(`{"data":{"issueCreate":{"success":false}}}`)},
			wantErr:    "linear reported no success",
		},
		{
			name:       "read back title differs",
			responders: map[string]responder{"CreateLookup": ok(lookupBody), "CreateIssue": created, "IssueGet": readBack(`"Build it"`, `"Other"`)},
			wantErr:    "read back does not match",
		},
		{
			name:       "read back status differs",
			responders: map[string]responder{"CreateLookup": ok(lookupBody), "CreateIssue": created, "IssueGet": readBack(`"Todo"`, `"Done"`)},
			wantErr:    "read back does not match",
		},
		{
			name:       "read back project differs",
			responders: map[string]responder{"CreateLookup": ok(lookupBody), "CreateIssue": created, "IssueGet": readBack(`"P"`, `"Q"`)},
			wantErr:    "read back does not match",
		},
		{
			name:       "read back lost a label",
			responders: map[string]responder{"CreateLookup": ok(lookupBody), "CreateIssue": created, "IssueGet": readBack(`{"name":"kernel"}`, ``)},
			wantErr:    "read back does not match",
		},
		{
			name:       "read back lost the criteria",
			responders: map[string]responder{"CreateLookup": ok(lookupBody), "CreateIssue": created, "IssueGet": readBack(`## Acceptance criteria\n* a`, `gone`)},
			wantErr:    "read back does not match",
		},
		{
			name:       "read back fails",
			responders: map[string]responder{"CreateLookup": ok(lookupBody), "CreateIssue": created, "IssueGet": ok(`{"data":{"issue":null}}`)},
			wantErr:    "not found",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nt := newTicket()
			if tt.change != nil {
				tt.change(&nt)
			}
			c, _ := newFake(t, tt.responders)
			_, err := c.Create(context.Background(), nt)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestCreateWithoutProjectOrStatus(t *testing.T) {
	c, _ := newFake(t, map[string]responder{
		"CreateLookup": ok(lookupBody),
		"CreateIssue": func(vars map[string]any) (int, string) {
			in, _ := vars["input"].(map[string]any)
			if _, has := in["projectId"]; has {
				t.Errorf("projectId sent with no project: %v", in)
			}
			if _, has := in["stateId"]; has {
				t.Errorf("stateId sent with no status: %v", in)
			}
			return http.StatusOK, `{"data":{"issueCreate":{"success":true,"issue":{"identifier":"DEV-23"}}}}`
		},
		"IssueGet": ok(getBody),
	})
	nt := newTicket()
	nt.Project, nt.Status, nt.Labels = "", "", nil
	if _, err := c.Create(context.Background(), nt); err != nil {
		t.Fatalf("Create: %v", err)
	}
}

const linkIDsBody = `{"data":{"from":{"id":"uuid-1"},"to":{"id":"uuid-2"}}}`

func relations(nodes string) responder {
	return ok(`{"data":{"issue":{"relations":{"nodes":[` + nodes + `],"pageInfo":{"hasNextPage":false}}}}}`)
}

func TestLink(t *testing.T) {
	checks := 0
	c, f := newFake(t, map[string]responder{
		"LinkIDs": ok(linkIDsBody),
		"IssueRelations": func(vars map[string]any) (int, string) {
			if vars["id"] != "uuid-1" {
				t.Errorf("IssueRelations vars = %v", vars)
			}
			checks++
			if checks == 1 {
				return relations(`{"type":"related","relatedIssue":{"identifier":"DEV-2"}}`)(vars)
			}
			return relations(`{"type":"blocks","relatedIssue":{"identifier":"DEV-2"}}`)(vars)
		},
		"CreateRelation": func(vars map[string]any) (int, string) {
			want := map[string]any{"issueId": "uuid-1", "relatedIssueId": "uuid-2", "type": "blocks"}
			if !reflect.DeepEqual(vars["input"], want) {
				t.Errorf("CreateRelation input = %v, want %v", vars["input"], want)
			}
			return http.StatusOK, `{"data":{"issueRelationCreate":{"success":true}}}`
		},
	})
	if err := c.Link(context.Background(), "DEV-1", "DEV-2", tracker.LinkBlocks); err != nil {
		t.Fatalf("Link: %v", err)
	}
	want := []string{"LinkIDs", "IssueRelations", "CreateRelation", "IssueRelations"}
	if ops := f.ops(); !slices.Equal(ops, want) {
		t.Errorf("operations = %v, want %v", ops, want)
	}
}

func TestLinkAlreadyThere(t *testing.T) {
	c, f := newFake(t, map[string]responder{
		"LinkIDs":        ok(linkIDsBody),
		"IssueRelations": relations(`{"type":"blocks","relatedIssue":{"identifier":"DEV-2"}}`),
	})
	if err := c.Link(context.Background(), "DEV-1", "DEV-2", tracker.LinkBlocks); err != nil {
		t.Fatalf("Link: %v", err)
	}
	if ops := f.ops(); !slices.Equal(ops, []string{"LinkIDs", "IssueRelations"}) {
		t.Errorf("operations = %v, want no new relation", ops)
	}
}

// A related link Linear holds on the other ticket shows up on this one as an
// inverse relation; it is the same link, so none is added.
func TestLinkRelatedFromTheOtherSide(t *testing.T) {
	c, f := newFake(t, map[string]responder{
		"LinkIDs": ok(linkIDsBody),
		"IssueRelations": ok(`{"data":{"issue":{
			"relations":{"nodes":[],"pageInfo":{"hasNextPage":false}},
			"inverseRelations":{"nodes":[{"type":"related","issue":{"identifier":"DEV-2"}}],"pageInfo":{"hasNextPage":false}}}}}`),
	})
	if err := c.Link(context.Background(), "DEV-1", "DEV-2", tracker.LinkRelates); err != nil {
		t.Fatalf("Link: %v", err)
	}
	if ops := f.ops(); !slices.Equal(ops, []string{"LinkIDs", "IssueRelations"}) {
		t.Errorf("operations = %v, want no new relation", ops)
	}
}

// "DEV-2 blocks DEV-1" is not "DEV-1 blocks DEV-2", so it does not stop the link.
func TestLinkBlocksIsOneSided(t *testing.T) {
	checks := 0
	c, f := newFake(t, map[string]responder{
		"LinkIDs": ok(linkIDsBody),
		"IssueRelations": func(vars map[string]any) (int, string) {
			checks++
			if checks == 1 {
				return ok(`{"data":{"issue":{
					"relations":{"nodes":[],"pageInfo":{"hasNextPage":false}},
					"inverseRelations":{"nodes":[{"type":"blocks","issue":{"identifier":"DEV-2"}}],"pageInfo":{"hasNextPage":false}}}}}`)(vars)
			}
			return relations(`{"type":"blocks","relatedIssue":{"identifier":"DEV-2"}}`)(vars)
		},
		"CreateRelation": ok(`{"data":{"issueRelationCreate":{"success":true}}}`),
	})
	if err := c.Link(context.Background(), "DEV-1", "DEV-2", tracker.LinkBlocks); err != nil {
		t.Fatalf("Link: %v", err)
	}
	want := []string{"LinkIDs", "IssueRelations", "CreateRelation", "IssueRelations"}
	if ops := f.ops(); !slices.Equal(ops, want) {
		t.Errorf("operations = %v, want %v", ops, want)
	}
}

func TestLinkFailures(t *testing.T) {
	tests := []struct {
		name       string
		responders map[string]responder
		wantErr    string
	}{
		{
			name:       "a ticket does not exist",
			responders: map[string]responder{"LinkIDs": ok(`{"data":{"from":{"id":"uuid-1"},"to":null}}`)},
			wantErr:    "not found",
		},
		{
			name: "too many relations to check",
			responders: map[string]responder{
				"LinkIDs":        ok(linkIDsBody),
				"IssueRelations": ok(`{"data":{"issue":{"relations":{"nodes":[],"pageInfo":{"hasNextPage":true}}}}}`),
			},
			wantErr: "more relations",
		},
		{
			name: "too many inverse relations to check",
			responders: map[string]responder{
				"LinkIDs": ok(linkIDsBody),
				"IssueRelations": ok(`{"data":{"issue":{"relations":{"nodes":[],"pageInfo":{"hasNextPage":false}},
					"inverseRelations":{"nodes":[],"pageInfo":{"hasNextPage":true}}}}}`),
			},
			wantErr: "more relations",
		},
		{
			name: "create reports no success",
			responders: map[string]responder{
				"LinkIDs":        ok(linkIDsBody),
				"IssueRelations": relations(``),
				"CreateRelation": ok(`{"data":{"issueRelationCreate":{"success":false}}}`),
			},
			wantErr: "linear reported no success",
		},
		{
			name: "read back finds no relation",
			responders: map[string]responder{
				"LinkIDs":        ok(linkIDsBody),
				"IssueRelations": relations(``),
				"CreateRelation": ok(`{"data":{"issueRelationCreate":{"success":true}}}`),
			},
			wantErr: "read back does not match",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newFake(t, tt.responders)
			err := c.Link(context.Background(), "DEV-1", "DEV-2", tracker.LinkBlocks)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestFileQuestion(t *testing.T) {
	q := tracker.Question{
		Team: "DEV", Summary: "Q: Which currency?", Context: "Unsaid.",
		Options: []string{"Euro"}, Source: "https://x", Blocks: "DEV-2",
	}
	qBody := `{"data":{"issue":{"id":"uuid-1","identifier":"DEV-1","title":"Q: Which currency?","url":"u",
		"description":"d","priority":0,"state":{"name":"Todo"},"project":null,"labels":{"nodes":[{"name":"question"}]}}}}`
	checks := 0
	c, f := newFake(t, map[string]responder{
		"CreateLookup": ok(lookupBody),
		"CreateIssue": func(vars map[string]any) (int, string) {
			in, _ := vars["input"].(map[string]any)
			if !reflect.DeepEqual(in["labelIds"], []any{"l-q"}) {
				t.Errorf("labelIds = %v, want the question label", in["labelIds"])
			}
			return http.StatusOK, `{"data":{"issueCreate":{"success":true,"issue":{"identifier":"DEV-1"}}}}`
		},
		"IssueGet": ok(qBody),
		"LinkIDs":  ok(linkIDsBody),
		"IssueRelations": func(vars map[string]any) (int, string) {
			checks++
			if checks == 1 {
				return relations(``)(vars)
			}
			return relations(`{"type":"blocks","relatedIssue":{"identifier":"DEV-2"}}`)(vars)
		},
		"CreateRelation": ok(`{"data":{"issueRelationCreate":{"success":true}}}`),
	})
	got, err := c.FileQuestion(context.Background(), q)
	if err != nil {
		t.Fatalf("FileQuestion: %v", err)
	}
	if got.Key != "DEV-1" {
		t.Errorf("key = %q, want DEV-1", got.Key)
	}
	if ops := f.ops(); !slices.Contains(ops, "CreateRelation") {
		t.Errorf("operations = %v, want the question linked", ops)
	}
}
