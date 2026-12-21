package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

func (b *apiBackend) IntakeStatus(_ context.Context, id int64) (api.IntakeStatus, error) {
	if b.intake != nil {
		return *b.intake, b.record("intake status %d", id)
	}
	return api.IntakeStatus{ID: id, Name: "prd-billing", Version: "1.3", Epic: "DEV-10", Stage: api.IntakeWaiting, Open: 1,
		Questions: []api.PersonDecision{
			{ID: 4, Question: "Are totals net or gross?", Options: []string{"Net", "Gross"}, Recommended: 2, State: "open",
				IntakeID: id, Owner: "product", Clauses: []string{"prd-billing@v1.3#4.2.1.s1"}, TrackerKey: "J-7"},
			{ID: 5, Question: "Which currency?", Options: []string{"EUR", "USD"}, Recommended: 1, State: "answered", Answer: 1,
				AnsweredBy: "bo", IntakeID: id, Owner: "engineering"},
		}}, b.record("intake status %d", id)
}

func TestIntakeStatusCommand(t *testing.T) {
	b := &apiBackend{}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"intake", "status", "3"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if b.lastCall() != "intake status 3" {
		t.Errorf("call = %q", b.lastCall())
	}
	out := stdout.String()
	for _, want := range []string{"prd-billing v1.3", "DEV-10", "waits for 1 answer", "decision 4", "product", "Are totals net or gross?",
		"prd-billing@v1.3#4.2.1.s1", "J-7", "afm decide 4", "decision 5", "answered by bo: EUR"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, args := range [][]string{{"intake", "status"}, {"intake", "status", "x"}, {"intake", "status", "3", "4"}} {
		b := &apiBackend{}
		a, _, _ := apiApp(t, b)
		if code := a.Run(context.Background(), args); code != exitUsage || b.lastCall() != "" {
			t.Errorf("%v: exit %d, call %q; want usage", args, code, b.lastCall())
		}
	}
}

func TestIntakeStatusText(t *testing.T) {
	for _, tt := range []struct {
		st   api.IntakeStatus
		want string
	}{
		{api.IntakeStatus{ID: 2, Stage: api.IntakeIndexed}, "not reviewed yet"},
		{api.IntakeStatus{ID: 2, Stage: api.IntakeReady}, "afm intake draft 2 --repo <dir>."},
		{api.IntakeStatus{ID: 2, Stage: api.IntakeReady, Repo: "/src/web"}, "draft it with afm intake draft 2 (in /src/web)."},
		{api.IntakeStatus{ID: 2, Stage: api.IntakeIndexed, Repo: "/src/web"}, "review it with afm intake draft 2 (in /src/web)."},
		{api.IntakeStatus{ID: 2, Stage: api.IntakeUncarried, Uncarried: []string{"p@v1#3.s1", "p@v1#4.s1"}},
			"cannot move on while 2 clauses are uncarried: p@v1#3.s1, p@v1#4.s1; see afm intake show 2 --ledger"},
		{api.IntakeStatus{ID: 2, Stage: api.IntakeDrafted}, "drafted, and every clause is carried, nothing to build or deferred"},
		{api.IntakeStatus{ID: 2, Stage: api.IntakeWaiting, Questions: []api.PersonDecision{{ID: 5, State: "open", Options: []string{"Net", "Gross"},
			TrackerKey: "XY-4037", TrackerURL: "https://jira.example/browse/XY-4037", TrackerAnswer: "it depends", TrackerAnswerBy: "Pat"}}},
			"also asked in XY-4037 (https://jira.example/browse/XY-4037)\n    Pat answered there: \"it depends\", which names none of the options; pick the one it means"},
	} {
		if got := intakeStatusText(tt.st); !strings.Contains(got, tt.want) {
			t.Errorf("%s: %q lacks %q", tt.st.Stage, got, tt.want)
		}
	}
}

// A draft that waits says so and names who owns each open question,
// rather than showing an empty draft.
func TestDraftTextWaiting(t *testing.T) {
	got := draftText(api.IntakeDraft{ID: 3, Waiting: true, Decisions: []api.PersonDecision{
		{ID: 4, Question: "Are totals net or gross?", State: "open", Owner: "product"},
		{ID: 5, Question: "Which currency?", State: "answered", AnsweredBy: "bo", Owner: "engineering"},
	}})
	for _, want := range []string{"waits for 1 answer", "decision 4", "product", "afm intake status 3"} {
		if !strings.Contains(got, want) {
			t.Errorf("draft text lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Ledger") {
		t.Errorf("a waiting draft shows a ledger:\n%s", got)
	}
}
