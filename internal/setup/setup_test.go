package setup

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// fakeRun records the commands it runs and fails the ones in fail.
type fakeRun struct {
	fail map[string]bool
	ran  []string
}

func (f *fakeRun) Run(_ context.Context, command string) error {
	f.ran = append(f.ran, command)
	if f.fail[command] {
		return errors.New("exit status 1")
	}
	return nil
}

func TestWalkReportsEachNeed(t *testing.T) {
	tests := []struct {
		name    string
		need    Need
		fail    map[string]bool
		confirm bool
		want    Item
		ran     []string
	}{
		{
			name: "a passing check is done",
			need: Need{Name: "tool", Check: Command("tool --version"), FixCommand: "brew install tool"},
			want: Item{Name: "tool", State: Done},
			ran:  []string{"tool --version"},
		},
		{
			name: "a failing check shows its fix command when declined",
			need: Need{Name: "tool", Check: Command("tool --version"), FixCommand: "brew install tool"},
			fail: map[string]bool{"tool --version": true},
			want: Item{Name: "tool", State: Missing, Fix: "run: brew install tool"},
			ran:  []string{"tool --version"},
		},
		{
			name: "a failing check with instructions and a fix shows both",
			need: Need{Name: "tool", Check: Command("tool --version"), Fix: "Install tool.", FixCommand: "brew install tool"},
			fail: map[string]bool{"tool --version": true},
			want: Item{Name: "tool", State: Missing, Fix: "Install tool. Or run: brew install tool"},
			ran:  []string{"tool --version"},
		},
		{
			name:    "an accepted fix that does not work stays missing",
			need:    Need{Name: "tool", Check: Command("tool --version"), FixCommand: "brew install tool"},
			fail:    map[string]bool{"tool --version": true},
			confirm: true,
			want:    Item{Name: "tool", State: Missing, Fix: "run: brew install tool"},
			ran:     []string{"tool --version", "brew install tool", "tool --version"},
		},
		{
			name: "instructions alone are a to-do",
			need: Need{Name: "portal", Fix: "Ask for portal access."},
			want: Item{Name: "portal", State: Todo, Fix: "Ask for portal access."},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run := &fakeRun{fail: tt.fail}
			confirm := func(string, string) bool { return tt.confirm }
			got := Walk(t.Context(), []Need{tt.need}, run, confirm)
			if len(got) != 1 || got[0] != tt.want {
				t.Errorf("Walk = %+v, want %+v", got, tt.want)
			}
			if strings.Join(run.ran, "|") != strings.Join(tt.ran, "|") {
				t.Errorf("ran %q, want %q", run.ran, tt.ran)
			}
		})
	}
}

// fixOnce is a check that fails until its fix has run.
type fixOnce struct{ fixed bool }

func (f *fixOnce) Run(_ context.Context, command string) error {
	if command == "fix" {
		f.fixed = true
	}
	if command == "check" && !f.fixed {
		return errors.New("exit status 1")
	}
	return nil
}

func TestWalkMarksAWorkingFixFixed(t *testing.T) {
	got := Walk(t.Context(), []Need{{Name: "x", Check: Command("check"), FixCommand: "fix"}}, &fixOnce{},
		func(string, string) bool { return true })
	if want := (Item{Name: "x", State: Fixed}); len(got) != 1 || got[0] != want {
		t.Errorf("Walk = %+v, want %+v", got, want)
	}
}

func TestWalkWithNoConfirmNeverFixes(t *testing.T) {
	run := &fakeRun{fail: map[string]bool{"check": true}}
	got := Walk(t.Context(), []Need{{Name: "x", Check: Command("check"), FixCommand: "fix"}}, run, nil)
	if got[0].State != Missing || len(run.ran) != 1 {
		t.Errorf("Walk = %+v after running %q, want missing having run the check alone", got, run.ran)
	}
}

// A check may say how to put it right better than the need's fixed words,
// as when Docker runs but has too little memory.
func TestWalkUsesAHintFromTheCheck(t *testing.T) {
	need := Need{Name: "docker", Fix: "Start Docker.", Check: func(context.Context, Runner) error {
		return Hint("Raise Docker's memory to 8 GiB.")
	}}
	got := Walk(t.Context(), []Need{need}, &fakeRun{}, nil)
	if got[0].State != Missing || got[0].Fix != "Raise Docker's memory to 8 GiB." {
		t.Errorf("Walk = %+v, want missing with the check's hint", got)
	}
}

// CheckAll runs every check at once, fixes nothing, and tells each result
// by its need's index as it ends; a need with no check ends as a to-do.
func TestCheckAllTellsEachNeedAsItEnds(t *testing.T) {
	release := make(chan struct{})
	slow := func(ctx context.Context, _ Runner) error {
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	needs := []Need{
		{Name: "slow", Check: slow},
		{Name: "failing", Check: Command("false"), FixCommand: "fix it"},
		{Name: "todo", Fix: "Do it."},
	}
	run := &fakeRun{fail: map[string]bool{"false": true}}
	var told []int
	got := CheckAll(t.Context(), needs, run, func(i int, _ Item) {
		told = append(told, i)
		if len(told) == 2 {
			close(release) // the slow check ends only once the others have
		}
	})
	want := []Item{{Name: "slow", State: Done}, {Name: "failing", State: Missing, Fix: "run: fix it"}, {Name: "todo", State: Todo, Fix: "Do it."}}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("CheckAll[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	if len(told) != 3 || told[2] != 0 {
		t.Errorf("told %v, want the slow need last", told)
	}
	if len(run.ran) != 1 {
		t.Errorf("ran %v, want only the check, no fix", run.ran)
	}
	if p := Pending(needs); p[0] != (Item{Name: "slow", State: Checking}) || len(p) != 3 {
		t.Errorf("Pending = %+v, want every need checking", p)
	}
}

func TestReportCountsMissingButNotToDos(t *testing.T) {
	r := Report{Items: []Item{{State: Done}, {State: Missing}, {State: Todo}, {State: Fixed}, {State: Missing}}}
	if n := r.Missing(); n != 2 {
		t.Errorf("Missing = %d, want 2", n)
	}
}
