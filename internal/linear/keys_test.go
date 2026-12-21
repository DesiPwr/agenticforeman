package linear

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var pickedNodes = map[string]string{
	"DEV-1": `{"id":"u1","identifier":"DEV-1","title":"Picked","url":"https://l/DEV-1",
		"description":"## Acceptance criteria\n* a","priority":2,"prioritySortOrder":0,"number":1,
		"state":{"name":"Todo"},"project":{"name":"AgenticForeman 0.1"},
		"inverseRelations":{"nodes":[],"pageInfo":{"hasNextPage":false}}}`,
	"OPS-4": `{"id":"u4","identifier":"OPS-4","title":"Elsewhere","url":"https://l/OPS-4",
		"description":"## Acceptance criteria\n* a","priority":0,"prioritySortOrder":0,"number":4,
		"state":{"name":"Todo"},"project":{"name":"Ops"},
		"inverseRelations":{"nodes":[{"type":"blocks","issue":{"identifier":"OPS-1","state":{"type":"started"}}}],
		"pageInfo":{"hasNextPage":false}}}`,
	"DEV-2": `{"id":"u2","identifier":"DEV-2","title":"Building","url":"https://l/DEV-2",
		"description":"## Acceptance criteria\n* a","priority":2,"prioritySortOrder":0,"number":2,
		"state":{"name":"In Progress"},"project":null,
		"inverseRelations":{"nodes":[],"pageInfo":{"hasNextPage":false}}}`,
}

// pickedFake answers the batched read with every node of nodes its teams
// and numbers match, in pages of pageSize, and a single read with the node
// keyed by its id.
func pickedFake(t *testing.T, nodes map[string]string) map[string]responder {
	t.Helper()
	return map[string]responder{
		"PickedIssues": func(vars map[string]any) (int, string) {
			var match []string
			for _, key := range slices.Sorted(maps.Keys(nodes)) {
				team, num, _ := strings.Cut(key, "-")
				if slices.Contains(anyStrings(vars["teams"]), team) && slices.Contains(anyStrings(vars["numbers"]), num) {
					match = append(match, nodes[key])
				}
			}
			start := 0
			if after, ok := vars["after"].(string); ok {
				_, _ = fmt.Sscan(after, &start)
			}
			end := min(start+pageSize, len(match))
			more := end < len(match)
			return http.StatusOK, fmt.Sprintf(`{"data":{"issues":{"nodes":[%s],"pageInfo":{"hasNextPage":%t,"endCursor":"%d"}}}}`,
				strings.Join(match[start:end], ","), more, end)
		},
		"PickedIssue": func(vars map[string]any) (int, string) {
			body, found := nodes[vars["id"].(string)]
			if !found {
				return http.StatusOK, `{"data":{"issue":null},"errors":[{"message":"Entity not found: Issue"}]}`
			}
			return http.StatusOK, `{"data":{"issue":` + body + `}}`
		},
	}
}

// anyStrings is a JSON list of strings or numbers as strings.
func anyStrings(v any) []string {
	list, _ := v.([]any)
	out := make([]string, len(list))
	for i, x := range list {
		out[i] = fmt.Sprint(x)
	}
	return out
}

func TestListReadyByKeys(t *testing.T) {
	c, f := newFake(t, pickedFake(t, pickedNodes))
	q := tracker.Query{Team: "DEV", Project: "AgenticForeman 0.1", State: "Todo", Keys: []string{"DEV-1", "OPS-4", "DEV-2", "DEV-404"}}
	got, err := c.ListReady(context.Background(), q)
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if len(got.Ready) != 1 || got.Ready[0].Key != "DEV-1" || got.Ready[0].Project != "AgenticForeman 0.1" {
		t.Errorf("Ready = %+v, want DEV-1 in AgenticForeman 0.1", got.Ready)
	}
	if len(got.Blocked) != 1 || got.Blocked[0].Key != "OPS-4" || got.Blocked[0].Project != "Ops" || !slices.Equal(got.Blocked[0].By, []string{"OPS-1"}) {
		t.Errorf("Blocked = %+v, want OPS-4 in Ops, blocked by OPS-1", got.Blocked)
	}
	var left []string
	for _, h := range got.LeftOut {
		left = append(left, h.Key+": "+h.Reason)
	}
	want := []string{`DEV-2: it is in "In Progress", not "Todo"`, "DEV-404: " + tracker.ReasonUnreadable}
	if !slices.Equal(left, want) {
		t.Errorf("LeftOut = %v, want %v", left, want)
	}
	// One batched read, and a single read only for the key it did not
	// find, which may have moved team.
	if ops := f.ops(); !slices.Equal(ops, []string{"PickedIssues", "PickedIssue"}) {
		t.Errorf("operations = %v, want one batched read and one for DEV-404", ops)
	}
}

// A ticket moved to another team keeps answering to its old key, which
// only a single read finds: the batch does not, so it is read on its own.
func TestListReadyByKeysReadsAKeyTheBatchMissedOnItsOwn(t *testing.T) {
	responders := pickedFake(t, map[string]string{"OPS-4": pickedNodes["OPS-4"]})
	responders["PickedIssue"] = func(vars map[string]any) (int, string) {
		if vars["id"] != "DEV-77" {
			t.Errorf("single read of %v, want DEV-77", vars["id"])
		}
		return http.StatusOK, `{"data":{"issue":` + pickedNodes["OPS-4"] + `}}`
	}
	c, f := newFake(t, responders)
	if _, err := c.ListReady(context.Background(), tracker.Query{State: "Todo", Keys: []string{"DEV-77"}}); err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if ops := f.ops(); !slices.Equal(ops, []string{"PickedIssues", "PickedIssue"}) {
		t.Errorf("operations = %v, want the batch, then DEV-77 on its own", ops)
	}
}

// A poll of a large run reads its picked tickets in batches, not one call
// each.
func TestListReadyByKeysBatchesALargeRun(t *testing.T) {
	nodes := map[string]string{}
	var keys []string
	for n := 1; n <= pageSize; n++ {
		key := fmt.Sprintf("DEV-%d", n)
		keys = append(keys, key)
		nodes[key] = fmt.Sprintf(`{"id":"u%d","identifier":"%s","title":"T","url":"u","description":"## Acceptance criteria\n* a",
			"priority":2,"prioritySortOrder":0,"number":%d,"state":{"name":"Todo"},"project":{"name":"P"},
			"inverseRelations":{"nodes":[],"pageInfo":{"hasNextPage":false}}}`, n, key, n)
	}
	c, f := newFake(t, pickedFake(t, nodes))
	got, err := c.ListReady(context.Background(), tracker.Query{State: "Todo", Keys: keys})
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if len(got.Ready) != pageSize {
		t.Errorf("Ready = %d tickets, want %d", len(got.Ready), pageSize)
	}
	if ops := f.ops(); !slices.Equal(ops, []string{"PickedIssues"}) {
		t.Errorf("operations = %v, want one batched read for %d tickets", ops, pageSize)
	}

	more := slices.Clone(keys)
	for n := pageSize + 1; n <= 2*pageSize+1; n++ {
		key := fmt.Sprintf("DEV-%d", n)
		more = append(more, key)
		nodes[key] = strings.Replace(nodes["DEV-1"], `"DEV-1"`, `"`+key+`"`, 1)
	}
	c, f = newFake(t, pickedFake(t, nodes))
	if _, err := c.ListReady(context.Background(), tracker.Query{State: "Todo", Keys: more}); err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if ops := f.ops(); !slices.Equal(ops, []string{"PickedIssues", "PickedIssues", "PickedIssues"}) {
		t.Errorf("operations = %v, want three pages for %d tickets", ops, len(more))
	}
}

func TestListReadyByKeysFailsOnOtherErrors(t *testing.T) {
	for _, op := range []string{"PickedIssues", "PickedIssue"} {
		t.Run(op, func(t *testing.T) {
			responders := pickedFake(t, nil)
			responders[op] = ok(`{"errors":[{"message":"internal error"}]}`)
			c, _ := newFake(t, responders)
			// Only a missing ticket is left out; any other failure could hide a blocker.
			if _, err := c.ListReady(context.Background(), tracker.Query{State: "Todo", Keys: []string{"DEV-1"}}); err == nil {
				t.Error("ListReady over a failing request succeeded, want an error")
			}
		})
	}
}

func TestPickedKeys(t *testing.T) {
	teams, numbers := pickedKeys([]string{"DEV-1", "ops-4", "DEV-2", "DEV-1", "junk", "DEV-x"})
	if !slices.Equal(teams, []string{"DEV", "OPS"}) || !slices.Equal(numbers, []int{1, 4, 2}) {
		t.Errorf("pickedKeys = %v, %v, want DEV and OPS, 1, 4 and 2", teams, numbers)
	}
}
