package review

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// recorded is one finding set the gate recorded.
type recorded struct {
	key, kind string
	body      Recorded
}

// findings is a Record that gives add each QA or review round's findings,
// leaving out the gate's check events.
func findings(t *testing.T, add func(recorded)) func(ctx context.Context, key, kind, body string) {
	t.Helper()
	return func(_ context.Context, key, kind, body string) {
		if kind != EventQAFindings && kind != EventReviewFindings {
			return
		}
		var r Recorded
		if err := json.Unmarshal([]byte(body), &r); err != nil {
			t.Errorf("body %s: %v", body, err)
		}
		add(recorded{key, kind, r})
	}
}

func TestGateRecordsEachRoundsFindings(t *testing.T) {
	agents := &fakeAgents{t: t, qas: []string{qaMissed}, reviews: []string{mustFix, clean}}
	var got []recorded
	g, err := New(agents, Config{Checks: passing(), MaxRounds: 2, CheckTimeout: 10 * time.Second,
		Record: findings(t, func(r recorded) { got = append(got, r) })})
	if err != nil {
		t.Fatal(err)
	}
	out, err := g.Run(context.Background(), in(t))
	if err != nil || !out.Passed {
		t.Fatalf("Run = %+v, %v; want a pass", out, err)
	}
	// Round 0: QA misses a criterion. Round 1: QA passes, the review finds a
	// must-fix. Round 2: both pass.
	want := []struct {
		kind  string
		round int
		n     int
	}{
		{EventQAFindings, 0, 1}, {EventQAFindings, 1, 0}, {EventReviewFindings, 1, 1}, {EventQAFindings, 2, 0}, {EventReviewFindings, 2, 0},
	}
	if len(got) != len(want) {
		t.Fatalf("recorded %d finding sets, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.key != "DEV-26" || g.kind != w.kind || g.body.Round != w.round || len(g.body.Findings) != w.n {
			t.Errorf("record %d = %+v, want %s in round %d with %d findings", i, g, w.kind, w.round, w.n)
		}
	}
	if f := got[2].body.Findings[0]; f.Severity != MustFix || f.File != "a.go" || f.Line != 3 || f.Summary != "nil map write" {
		t.Errorf("review finding = %+v", f)
	}
	if got[1].body.Findings == nil {
		t.Errorf("a round with no findings records an empty list, not null: %+v", got[1])
	}
}

func TestGateStampsEachRunSoRoundsFromTwoRunsDoNotMix(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{mustFix, clean, clean}}
	var got []Recorded
	g, err := New(agents, Config{Checks: passing(), MaxRounds: 2, CheckTimeout: 10 * time.Second,
		Record: findings(t, func(r recorded) { got = append(got, r.body) })})
	if err != nil {
		t.Fatal(err)
	}
	dir := in(t)
	for range 2 {
		if out, err := g.Run(context.Background(), dir); err != nil || !out.Passed {
			t.Fatalf("Run = %+v, %v", out, err)
		}
	}
	// First run: QA 0, review 0, QA 1, review 1. Second run: QA 0, review 0.
	if len(got) != 6 {
		t.Fatalf("recorded %d rounds, want 6: %+v", len(got), got)
	}
	first, second := got[0].Started, got[4].Started
	if first.IsZero() || !second.After(first) {
		t.Fatalf("runs started %v and %v; want two times, the second later", first, second)
	}
	for i, r := range got {
		want := first
		if i >= 4 {
			want = second
		}
		if !r.Started.Equal(want) {
			t.Errorf("record %d started %v, want %v", i, r.Started, want)
		}
	}
}

func TestGateWithoutRecordStillRuns(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	if out, err := gate(t, agents, passing()).Run(context.Background(), in(t)); err != nil || !out.Passed {
		t.Fatalf("Run = %+v, %v", out, err)
	}
}
