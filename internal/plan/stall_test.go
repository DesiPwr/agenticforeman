package plan

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

var stalled = Stall{
	Ticket:  Ticket{Key: "DEV-50", Title: "Status shows frozen contracts", Description: "Needs the frozen version."},
	Reason:  "builder reported blocked: the store has no frozen-version query",
	Ref:     "refs/afm/recovery/dev-50/1",
	Changed: " internal/status.go | 12 ++++++\n 1 file changed",
}

func TestStallDecisions(t *testing.T) {
	t.Parallel()
	split := `{"summary":"Add a frozen-version query to the store","blocks":["DEV-50"]}`
	tests := []struct {
		name   string
		act    func(turn int) ([][2]string, string)
		want   string
		by     bool
		turns  int
		parts  int
		reason string
	}{
		{name: "retry", turns: 1, want: StallRetry, reason: "a fresh builder can add the query",
			act: func(int) ([][2]string, string) {
				return nil, `{"decision": "retry", "reason": "a fresh builder can add the query"}`
			}},
		{name: "split through ticket_request", turns: 1, want: StallSplit, parts: 1, reason: "the query is its own ticket",
			act: func(int) ([][2]string, string) {
				return [][2]string{{"ticket_request", split}}, `{"decision": "split", "reason": "the query is its own ticket"}`
			}},
		{name: "hold", turns: 1, want: StallHold, reason: "the criteria contradict each other",
			act: func(int) ([][2]string, string) {
				return nil, `{"decision": "hold", "reason": "the criteria contradict each other"}`
			}},
		{name: "elsewhere names the repo it belongs in", turns: 1, want: StallElsewhere, reason: "a web page",
			act: func(int) ([][2]string, string) {
				return nil, `{"decision": "elsewhere", "repo": "acme/web", "reason": "a web page, not this API's"}`
			}},
		{name: "elsewhere with no repo is asked again", turns: 2, want: StallElsewhere, reason: "named now",
			act: func(turn int) ([][2]string, string) {
				if turn == 1 {
					return nil, `{"decision": "elsewhere", "reason": "a web page"}`
				}
				return nil, `{"decision": "elsewhere", "repo": "acme/web", "reason": "named now"}`
			}},
		{name: "a split that files nothing is asked again", turns: 2, want: StallSplit, parts: 1, reason: "filed now",
			act: splitOnSecondTurn(split)},
		{name: "two unusable replies hold it", turns: 2, want: StallHold, by: true, reason: "the architect did not decide",
			act: func(int) ([][2]string, string) { return nil, "I am not sure." }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			st, runID := brokerStore(t)
			rt := &hubRunner{st: st, run: runID, act: tt.act}
			ru, err := newArchitect(t, st, runID, rt).DecideStall(ctx, stalled)
			if err != nil {
				t.Fatal(err)
			}
			if ru.Decision != tt.want || ru.ByConductor != tt.by || !strings.Contains(ru.Reason, tt.reason) {
				t.Errorf("ruling = %+v, want %s (by conductor %v) with reason %q", ru, tt.want, tt.by, tt.reason)
			}
			if len(rt.reqs) != tt.turns {
				t.Fatalf("%d turns, want %d", len(rt.reqs), tt.turns)
			}
			assertStallTurn(t, rt.reqs[0])
			assertStallRecords(t, st, runID, tt.want, tt.parts)
		})
	}
}

// assertStallRecords checks the parts filed and the one decision recorded.
func assertStallRecords(t *testing.T, st *store.Store, runID int64, want string, parts int) {
	t.Helper()
	ctx := context.Background()
	evs, _ := st.ListSubjectEvents(ctx, runID, hub.RoleArchitect, hub.EventTicketRequest)
	if len(evs) != parts {
		t.Errorf("%d ticket requests filed, want %d", len(evs), parts)
	}
	ds, _ := st.ListDecisions(ctx, runID)
	if len(ds) != 1 || ds[0].Kind != store.DecisionStall || !strings.HasPrefix(ds[0].Answer, want) || !slices.Equal(ds[0].Tickets, []string{"DEV-50"}) {
		t.Errorf("decisions = %+v, want %s recorded for DEV-50", ds, want)
	}
}

// splitOnSecondTurn is an architect that says split without filing a part,
// then files one and says split again.
func splitOnSecondTurn(part string) func(turn int) ([][2]string, string) {
	return func(turn int) ([][2]string, string) {
		if turn == 1 {
			return nil, `{"decision": "split", "reason": "too big"}`
		}
		return [][2]string{{"ticket_request", part}}, `{"decision": "split", "reason": "filed now"}`
	}
}

// assertStallTurn checks a stall's turn is a fresh one with the hub's tools,
// told the stall's reason, recovery ref and changes, and the choices.
func assertStallTurn(t *testing.T, req runtime.Request) {
	t.Helper()
	if req.Agent.Name != hub.RoleArchitect || req.SessionID != "" || !strings.Contains(req.Brief, "ticket_request") {
		t.Errorf("request = %+v, want a fresh architect turn with the hub's tools", req)
	}
	for _, want := range []string{stalled.Reason, stalled.Ref, "internal/status.go | 12", "DEV-50: Status shows frozen contracts",
		"Needs the frozen version.", "retry", "split", "hold", "ticket_request"} {
		if !strings.Contains(req.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, req.Prompt)
		}
	}
}

func TestStallDecisionStopsOnAnAuthFailure(t *testing.T) {
	t.Parallel()
	st, runID := brokerStore(t)
	rt := &hubRunner{st: st, run: runID, err: []error{claudecli.ErrAuth}}
	_, err := newArchitect(t, st, runID, rt).DecideStall(context.Background(), stalled)
	if !errors.Is(err, claudecli.ErrAuth) || len(rt.reqs) != 1 {
		t.Errorf("err = %v after %d turns, want the auth failure at once", err, len(rt.reqs))
	}
}

// The architect deciding a stall is told the merged state GitHub gives the
// ticket's blockers in other repos, so it does not hold a ticket for a
// producer it cannot see merged on the host.
func TestAStallTurnIsToldItsBlockersStateOnGitHub(t *testing.T) {
	t.Parallel()
	st, runID := brokerStore(t)
	rt := &hubRunner{st: st, run: runID, act: func(int) ([][2]string, string) {
		return nil, `{"decision": "retry", "reason": "the producer has merged"}`
	}}
	s := stalled
	s.Blockers = "Blockers in other repos, as GitHub has them now:\n- XY-4745 (acme/orbit): pull request #12 merged as 528faeeb"
	if _, err := newArchitect(t, st, runID, rt).DecideStall(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rt.reqs[0].Prompt, s.Blockers) {
		t.Errorf("prompt lacks the blockers' state:\n%s", rt.reqs[0].Prompt)
	}
}
