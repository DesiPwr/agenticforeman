//go:build integration

package linear

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// These tests run against the real DEV team. They create two throwaway
// tickets in the project, one blocking the other, and delete them at the end.
// Run with LINEAR_API_KEY set: go test -tags integration ./internal/linear/

const (
	itTeam    = "DEV"
	itProject = "AgenticForeman 0.1"
	itTodo    = "Todo"
	itDone    = "Done"
)

func liveClient(t *testing.T) *Client {
	t.Helper()
	key := os.Getenv("LINEAR_API_KEY")
	if key == "" {
		t.Skip("not run: LINEAR_API_KEY is not set")
	}
	return New(Endpoint, key, nil)
}

func TestLiveReadyAndMove(t *testing.T) {
	ctx := context.Background()
	c := liveClient(t)
	ids := lookupIDs(t, c)
	stamp := time.Now().UTC().Format("20060102T150405")

	blocker := createIssue(t, c, ids, "afm integration blocker "+stamp, "No criteria here.", 1)
	blocked := createIssue(t, c, ids, "afm integration blocked "+stamp,
		"Throwaway ticket from afm's integration test.\n\n## Acceptance criteria\n\n* It is listed as ready once its blocker is done", 1)
	link(t, c, blocker.id, blocked.id)

	q := tracker.Query{Team: itTeam, Project: itProject, State: itTodo}
	set, err := c.ListReady(ctx, q)
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if !isHeld(set, blocker.key) {
		t.Errorf("%s has no criteria but is not held: %+v", blocker.key, set)
	}
	if by, ok := blockedBy(set, blocked.key); !ok || len(by) != 1 || by[0] != blocker.key {
		t.Errorf("%s should be blocked by %s, got by=%v listed=%v", blocked.key, blocker.key, by, ok)
	}
	if isReady(set, blocked.key) {
		t.Errorf("%s is ready while its blocker is open", blocked.key)
	}

	if err := c.MoveTo(ctx, blocker.key, itDone); err != nil {
		t.Fatalf("MoveTo %s: %v", itDone, err)
	}
	set, err = c.ListReady(ctx, q)
	if err != nil {
		t.Fatalf("ListReady after move: %v", err)
	}
	if !isReady(set, blocked.key) {
		t.Errorf("%s is not ready after its blocker moved to %s: %+v", blocked.key, itDone, set)
	}

	if err := c.Comment(ctx, blocked.key, "afm integration test comment"); err != nil {
		t.Errorf("Comment: %v", err)
	}
	if err := c.MoveTo(ctx, blocked.key, "No Such State"); err == nil {
		t.Error("MoveTo an unknown state succeeded, want an error")
	}
}

// TestLiveWrites goes through the tracker interface only: it creates a
// ticket, files a question blocking it, and checks the question holds it
// until answered. Every write it makes is read back by the adapter itself.
func TestLiveWrites(t *testing.T) {
	ctx := context.Background()
	c := liveClient(t)
	stamp := time.Now().UTC().Format("20060102T150405")

	story, err := c.Create(ctx, tracker.NewTicket{
		Team: itTeam, Project: itProject, Status: itTodo, Priority: 1,
		Title:       "afm integration story " + stamp,
		Description: "Throwaway ticket from afm's integration test.\n\n## Acceptance criteria\n\n* It waits for its question",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { deleteIssue(t, c, liveIssue{id: story.ID, key: story.Key}) })

	q, err := c.FileQuestion(ctx, tracker.Question{
		Team: itTeam, Project: itProject, Status: itTodo,
		Summary: "Q: Does afm's integration test file questions " + stamp + "?",
		Context: "Throwaway question from afm's integration test.",
		Options: []string{"Yes", "No"}, Source: "internal/linear/integration_test.go", Blocks: story.Key,
	})
	if err != nil {
		t.Fatalf("FileQuestion: %v", err)
	}
	t.Cleanup(func() { deleteIssue(t, c, liveIssue{id: q.ID, key: q.Key}) })
	if !slices.Contains(q.Labels, tracker.LabelQuestion) {
		t.Errorf("question labels = %v, want %q", q.Labels, tracker.LabelQuestion)
	}

	got, err := c.Get(ctx, story.Key)
	if err != nil || got.Status != itTodo || tracker.Criteria(got.Description) == "" {
		t.Errorf("Get %s = %+v, %v; want it in %s with criteria", story.Key, got, err, itTodo)
	}
	if err := c.Link(ctx, q.Key, story.Key, tracker.LinkBlocks); err != nil {
		t.Errorf("Link again, already there: %v", err)
	}
	if err := c.Comment(ctx, story.Key, "afm integration test comment\n\n* read back"); err != nil {
		t.Errorf("Comment: %v", err)
	}

	set, err := c.ListReady(ctx, tracker.Query{Team: itTeam, Project: itProject, State: itTodo})
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if !isHeld(set, q.Key) {
		t.Errorf("question %s has no criteria but is not held", q.Key)
	}
	if by, ok := blockedBy(set, story.Key); !ok || !slices.Equal(by, []string{q.Key}) {
		t.Errorf("%s should be blocked by %s, got by=%v listed=%v", story.Key, q.Key, by, ok)
	}
}

func TestLiveMissingTicket(t *testing.T) {
	c := liveClient(t)
	err := c.MoveTo(context.Background(), "DEV-999999", itDone)
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

type liveIDs struct{ team, project, todo string }

func lookupIDs(t *testing.T, c *Client) liveIDs {
	t.Helper()
	var out struct {
		Teams struct {
			Nodes []struct {
				ID     string `json:"id"`
				States struct {
					Nodes []stateNode `json:"nodes"`
				} `json:"states"`
			} `json:"nodes"`
		} `json:"teams"`
		Projects struct {
			Nodes []struct {
				ID string `json:"id"`
			} `json:"nodes"`
		} `json:"projects"`
	}
	err := c.do(context.Background(), `query ItIDs($team: String!, $project: String!) {
	  teams(filter: {key: {eq: $team}}) { nodes { id states { nodes { id name } } } }
	  projects(filter: {name: {eq: $project}}) { nodes { id } }
	}`, map[string]any{"team": itTeam, "project": itProject}, &out)
	if err != nil {
		t.Fatalf("look up team and project: %v", err)
	}
	if len(out.Teams.Nodes) != 1 || len(out.Projects.Nodes) != 1 {
		t.Fatalf("want one %s team and one %q project, got %d and %d",
			itTeam, itProject, len(out.Teams.Nodes), len(out.Projects.Nodes))
	}
	todo, err := findState(out.Teams.Nodes[0].States.Nodes, itTeam, itTodo)
	if err != nil {
		t.Fatal(err)
	}
	return liveIDs{team: out.Teams.Nodes[0].ID, project: out.Projects.Nodes[0].ID, todo: todo}
}

type liveIssue struct{ id, key string }

// createIssue makes a throwaway ticket and deletes it (to Linear's trash)
// when the test ends, pass or fail.
func createIssue(t *testing.T, c *Client, ids liveIDs, title, desc string, priority int) liveIssue {
	t.Helper()
	var out struct {
		IssueCreate struct {
			Success bool `json:"success"`
			Issue   struct {
				ID         string `json:"id"`
				Identifier string `json:"identifier"`
			} `json:"issue"`
		} `json:"issueCreate"`
	}
	err := c.do(context.Background(), `mutation ItCreate($input: IssueCreateInput!) {
	  issueCreate(input: $input) { success issue { id identifier } }
	}`, map[string]any{"input": map[string]any{
		"teamId": ids.team, "projectId": ids.project, "stateId": ids.todo,
		"title": title, "description": desc, "priority": priority,
	}}, &out)
	if err != nil || !out.IssueCreate.Success {
		t.Fatalf("create %q: success=%v err=%v", title, out.IssueCreate.Success, err)
	}
	issue := liveIssue{id: out.IssueCreate.Issue.ID, key: out.IssueCreate.Issue.Identifier}
	t.Logf("created %s", issue.key)
	t.Cleanup(func() { deleteIssue(t, c, issue) })
	return issue
}

func deleteIssue(t *testing.T, c *Client, issue liveIssue) {
	var out struct {
		IssueDelete struct {
			Success bool `json:"success"`
		} `json:"issueDelete"`
	}
	err := c.do(context.Background(), `mutation ItDelete($id: String!) { issueDelete(id: $id) { success } }`,
		map[string]any{"id": issue.id}, &out)
	if err != nil || !out.IssueDelete.Success {
		t.Errorf("delete %s: success=%v err=%v (delete it by hand)", issue.key, out.IssueDelete.Success, err)
		return
	}
	t.Logf("deleted %s", issue.key)
}

func link(t *testing.T, c *Client, blockerID, blockedID string) {
	t.Helper()
	var out struct {
		IssueRelationCreate struct {
			Success bool `json:"success"`
		} `json:"issueRelationCreate"`
	}
	err := c.do(context.Background(), `mutation ItLink($input: IssueRelationCreateInput!) {
	  issueRelationCreate(input: $input) { success }
	}`, map[string]any{"input": map[string]any{
		"issueId": blockerID, "relatedIssueId": blockedID, "type": "blocks",
	}}, &out)
	if err != nil || !out.IssueRelationCreate.Success {
		t.Fatalf("link: success=%v err=%v", out.IssueRelationCreate.Success, err)
	}
}

func isReady(set tracker.ReadySet, key string) bool {
	for _, tk := range set.Ready {
		if tk.Key == key {
			return true
		}
	}
	return false
}

func isHeld(set tracker.ReadySet, key string) bool {
	for _, h := range set.Held {
		if h.Key == key {
			return h.Reason == tracker.ReasonNoCriteria
		}
	}
	return false
}

func blockedBy(set tracker.ReadySet, key string) ([]string, bool) {
	for _, b := range set.Blocked {
		if b.Key == key {
			return b.By, true
		}
	}
	return nil, false
}

// TestLiveBatchedKeys reads existing tickets by key in one batched read and
// checks each matches its single read. It writes nothing.
func TestLiveBatchedKeys(t *testing.T) {
	ctx := context.Background()
	c := liveClient(t)
	keys := []string{"DEV-1", "DEV-9", "DEV-23", "DEV-345"}
	found, err := c.readPicked(ctx, keys)
	if err != nil {
		t.Fatalf("readPicked: %v", err)
	}
	for _, key := range keys {
		one, ok, err := c.readOne(ctx, key)
		if err != nil {
			t.Fatalf("readOne %s: %v", key, err)
		}
		got, inBatch := found[key]
		if ok != inBatch {
			t.Errorf("%s: single read found=%t, batch found=%t", key, ok, inBatch)
			continue
		}
		if ok && (got.ID != one.ID || got.State.Name != one.State.Name) {
			t.Errorf("%s: batch read %s in %q, single read %s in %q", key, got.ID, got.State.Name, one.ID, one.State.Name)
		}
	}
	if len(found) == 0 {
		t.Error("the batch found none of the keys")
	}
}
