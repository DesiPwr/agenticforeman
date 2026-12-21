package review

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkrun"
)

// stackRig is a gate with a stack-preparing check and a targeted one, both
// in the ticket's stack, whose results the next round reads back as afm's
// events would give them. stack is the ticket's stack as it is now.
type stackRig struct {
	in    Input
	ev    *events
	run   *fakeStack
	stack string
}

func newStackRig(t *testing.T) *stackRig {
	t.Helper()
	return &stackRig{in: in(t), ev: &events{}, stack: "afm35-xy-4817 (up 2026-12-15T23:40:00Z)",
		run: &fakeStack{results: map[string]stackResult{"make setup": {passed: true}, "make targeted": {passed: true}}}}
}

// round runs one gate round and gives the commands it ran in the stack, in
// order.
func (r *stackRig) round(t *testing.T) []string {
	t.Helper()
	before := len(r.run.ran)
	g, err := New(&fakeAgents{t: t, reviews: []string{clean}}, Config{MaxRounds: 0, CheckTimeout: 10 * time.Second,
		// Listed after the check it prepares for, so the gate must put it first.
		StackChecks: []Check{{Name: "in-stack: make targeted", Command: "make targeted"},
			{Name: "in-stack: make setup", Command: "make setup", PreparesStack: true}},
		InStack: r.run, Record: r.ev.record,
		Stack: func(context.Context, string) string { return r.stack },
		LastResult: func(_ context.Context, _, name string) (checkrun.Result, bool) {
			var last checkrun.Result
			found := false
			for _, b := range r.ev.of(checkrun.EventFinished) {
				var res checkrun.Result
				if json.Unmarshal([]byte(b), &res) == nil && res.Name == name {
					last, found = res, true
				}
			}
			return last, found
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := g.Run(context.Background(), r.in); err != nil || !out.Passed {
		t.Fatalf("Run = %+v, %v; want a pass", out, err)
	}
	var ran []string
	for _, s := range r.run.ran[before:] {
		cmd, _, _ := strings.Cut(s[strings.LastIndex(s, ": ")+2:], " in ")
		ran = append(ran, cmd)
	}
	return ran
}

func (r *stackRig) reused(t *testing.T) []checkrun.Reused {
	t.Helper()
	var out []checkrun.Reused
	for _, b := range r.ev.of(checkrun.EventReused) {
		var u checkrun.Reused
		if err := json.Unmarshal([]byte(b), &u); err != nil {
			t.Fatal(err)
		}
		out = append(out, u)
	}
	return out
}

// A ticket's stack removed and created again between two rounds on the same
// commit has its setup run again, first, while the targeted check, which
// reads only the code, is still reused; the timeline says where each reused
// result ran.
func TestARecreatedStackRunsItsSetupAgain(t *testing.T) {
	r := newStackRig(t)
	first := r.stack
	if got, want := r.round(t), []string{"make setup", "make targeted"}; !slices.Equal(got, want) {
		t.Fatalf("first round ran %q, want %q: setup first", got, want)
	}
	if got := r.round(t); len(got) != 0 {
		t.Fatalf("a round on the same stack and commit ran %q, want both reused", got)
	}
	r.stack = "afm35-xy-4817 (up 2026-12-15T23:50:22Z)"
	if got, want := r.round(t), []string{"make setup"}; !slices.Equal(got, want) {
		t.Fatalf("a round on the recreated stack ran %q, want %q", got, want)
	}
	reused := r.reused(t)
	if len(reused) != 3 {
		t.Fatalf("reuse events = %+v, want two on the first stack and the targeted check on the new one", reused)
	}
	last := reused[2]
	if last.Name != "in-stack: make targeted" || last.Stack != first {
		t.Errorf("reuse on the new stack = %+v, want the targeted check, saying it last ran on %q", last, first)
	}
	if reused[0].Stack != first || reused[1].Stack != first {
		t.Errorf("reuse events = %+v, want each to name the stack it ran on", reused)
	}
}

// A stack-preparing check is never reused when afm cannot tell which stack
// the ticket has, or which stack its last result ran on.
func TestAStackPreparingCheckIsNotReusedOnAnUnknownStack(t *testing.T) {
	r := newStackRig(t)
	r.stack = ""
	r.round(t)
	got := r.round(t)
	if !slices.Contains(got, "make setup") {
		t.Errorf("second round on an unknown stack ran %q, want setup again", got)
	}
	if slices.Contains(got, "make targeted") {
		t.Errorf("second round ran %q, want the targeted check reused", got)
	}
}
