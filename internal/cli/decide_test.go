package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

func (b *apiBackend) OpenDecisions(_ context.Context) ([]api.PersonDecision, error) {
	return []api.PersonDecision{{ID: 7, Question: "Add actor fields?", Options: []string{"v3", "keep v2"}, Recommended: 1}}, b.record("open decisions")
}

func (b *apiBackend) AnswerDecision(_ context.Context, id int64, o api.AnswerOptions) (api.PersonDecision, error) {
	err := b.record("answer %d %s %s %s", id, o.Option, o.Note, o.By)
	if id == intakeDecision {
		return api.PersonDecision{ID: id, Asker: "intake-review", Question: "Net or gross?", Options: []string{"Net", "Gross"},
			State: "answered", Answer: 1, AnsweredBy: o.By, IntakeID: 2, TrackerKey: "XY-4037", TrackerURL: "https://jira.example/browse/XY-4037",
			Applies: "Every question of intake 2 is answered; draft it with afm intake draft 2 --repo <dir>."}, err
	}
	return api.PersonDecision{ID: id, Question: "Add actor fields?", Options: []string{"v3", "keep v2"}, State: "answered",
		Answer: 2, AnsweredBy: o.By, Note: o.Note, Applies: "Run 49 has ended, so the next run in o/r applies it."}, err
}

// intakeDecision is the decision the fake answers as an intake question.
const intakeDecision = 9

// An intake question's answer says whether drafting may start, not that
// held tickets can.
func TestDecideAnIntakeQuestion(t *testing.T) {
	b := &apiBackend{}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"decide", "9", "1"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if out := stdout.String(); !strings.Contains(out, "option 1, Net") || !strings.Contains(out, "afm intake draft 2") || strings.Contains(out, "held") ||
		!strings.Contains(out, "XY-4037 (https://jira.example/browse/XY-4037)") {
		t.Errorf("output = %q, want the answer, drafting and the linked ticket", out)
	}
}

func (b *apiBackend) Decision(_ context.Context, id int64) (api.PersonDecision, error) {
	return api.PersonDecision{ID: id}, b.record("decision %d", id)
}

func (b *apiBackend) TicketDecisions(_ context.Context, key string) ([]api.PersonDecision, error) {
	return nil, b.record("ticket decisions %s", key)
}

func TestDecide(t *testing.T) {
	tests := []struct {
		args     []string
		wantCall string
	}{
		{[]string{"decide", "7", "2"}, "answer 7 2  operator"},
		{[]string{"decide", "7", "2", "not", "worth", "a", "new", "version"}, "answer 7 2 not worth a new version operator"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			b := &apiBackend{}
			a, stdout, stderr := apiApp(t, b)
			if code := a.Run(context.Background(), tt.args); code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			if len(b.seen()) != 1 || b.seen()[0] != tt.wantCall {
				t.Fatalf("API calls = %q, want [%q]", b.seen(), tt.wantCall)
			}
			for _, want := range []string{"Decision 7 answered: option 2, keep v2.", "Run 49 has ended, so the next run in o/r applies it."} {
				if !strings.Contains(stdout.String(), want) {
					t.Fatalf("stdout %q does not contain %q", stdout.String(), want)
				}
			}
		})
	}
}

func TestDecideUsage(t *testing.T) {
	for _, args := range [][]string{{"decide"}, {"decide", "7"}, {"decide", "x", "1"}, {"decide", "0", "1"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			b := &apiBackend{}
			a, _, stderr := apiApp(t, b)
			if code := a.Run(context.Background(), args); code != exitUsage {
				t.Fatalf("exit %d, want %d (stderr %q)", code, exitUsage, stderr.String())
			}
			if len(b.seen()) != 0 {
				t.Fatalf("API was called: %q", b.seen())
			}
		})
	}
}

func (b *apiBackend) AskDecision(_ context.Context, id int64, o api.AskOptions) (api.PersonDecision, error) {
	return api.PersonDecision{ID: id, TrackerKey: "J-1", TrackerURL: "https://jira.example/J-1",
		Asked: "Decision 7 is asked in J-1 (https://jira.example/J-1)."}, b.record("%s", strings.TrimSpace(fmt.Sprintf("ask %d %s", id, o.Title)))
}

// afm decide ask files the decision in the tracker and says where; it
// takes the decision and, for one whose asker wrote none, its one-line
// question.
func TestDecideAsk(t *testing.T) {
	b := &apiBackend{}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"decide", "ask", "7"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if len(b.seen()) != 1 || b.seen()[0] != "ask 7" || !strings.Contains(stdout.String(), "asked in J-1 (https://jira.example/J-1)") {
		t.Errorf("calls %q, stdout %q; want one ask naming the ticket", b.seen(), stdout.String())
	}
	b = &apiBackend{}
	a, _, stderr = apiApp(t, b)
	if code := a.Run(context.Background(), []string{"decide", "ask", "7", "Prune", "the", "image", "store?"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if len(b.seen()) != 1 || b.seen()[0] != "ask 7 Prune the image store?" {
		t.Errorf("calls %q, want the one-line question passed on", b.seen())
	}
	for _, args := range [][]string{{"decide", "ask"}, {"decide", "ask", "x"}} {
		b := &apiBackend{}
		a, _, _ := apiApp(t, b)
		if code := a.Run(context.Background(), args); code != exitUsage || len(b.seen()) != 0 {
			t.Errorf("%q: exit %d, calls %q; want usage and no call", args, code, b.seen())
		}
	}
}

func (b *apiBackend) MarkDecisionApplied(_ context.Context, id int64, o api.AppliedOptions) (api.PersonDecision, error) {
	return api.PersonDecision{ID: id, AppliedBy: o.By, AppliedNote: o.Note},
		b.record("%s", strings.TrimSpace(fmt.Sprintf("applied %d %s %s", id, o.By, o.Note)))
}

// afm decide applied marks an answer a person carried out by hand, with
// who and an optional note, so afm never applies it.
func TestDecideApplied(t *testing.T) {
	tests := []struct {
		args     []string
		wantCall string
	}{
		{[]string{"decide", "applied", "7"}, "applied 7 operator"},
		{[]string{"decide", "applied", "7", "moved", "it", "in", "Jira"}, "applied 7 operator moved it in Jira"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			b := &apiBackend{}
			a, stdout, stderr := apiApp(t, b)
			if code := a.Run(context.Background(), tt.args); code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			if len(b.seen()) != 1 || b.seen()[0] != tt.wantCall {
				t.Fatalf("API calls = %q, want [%q]", b.seen(), tt.wantCall)
			}
			if want := "Decision 7 is marked applied by operator; afm will not apply it."; !strings.Contains(stdout.String(), want) {
				t.Errorf("stdout %q does not contain %q", stdout.String(), want)
			}
		})
	}
	for _, args := range [][]string{{"decide", "applied"}, {"decide", "applied", "x"}, {"decide", "applied", "0"}} {
		b := &apiBackend{}
		a, _, _ := apiApp(t, b)
		if code := a.Run(context.Background(), args); code != exitUsage || len(b.seen()) != 0 {
			t.Errorf("%q: exit %d, calls %q; want usage and no call", args, code, b.seen())
		}
	}
}

func TestDecideReportsASecondAnswerRefused(t *testing.T) {
	a, _, stderr := apiApp(t, &apiBackend{err: fmt.Errorf("decision 7 already answered: %w", api.ErrConflict)})
	if code := a.Run(context.Background(), []string{"decide", "7", "1"}); code != exitFailed {
		t.Fatalf("exit %d, want %d", code, exitFailed)
	}
	if !strings.Contains(stderr.String(), "already answered") {
		t.Errorf("stderr %q, want the refusal", stderr.String())
	}
}
