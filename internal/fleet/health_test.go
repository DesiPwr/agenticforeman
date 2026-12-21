package fleet

import (
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// failHere fails ticket on ann-mbp and passes it on the conductor.
func (r *rig) failHere(ticket string) {
	r.t.Helper()
	if err := r.w.BuildFailed(r.ctx, "ann-mbp", ticket); err != nil {
		r.t.Fatal(err)
	}
	if err := r.w.BuildPassed(r.ctx, "conductor", ticket); err != nil {
		r.t.Fatal(err)
	}
}

// selfTest reports ann-mbp's self-test with checks.
func (r *rig) selfTest(checks ...workerproto.Check) {
	r.t.Helper()
	if err := r.w.SelfTest(r.ctx, workerproto.SelfTest{Machine: "ann-mbp", Checks: checks}); err != nil {
		r.t.Fatal(err)
	}
}

var (
	dockerDown = workerproto.Check{Name: CheckDocker, Detail: "Cannot connect to the Docker daemon"}
	dockerUp   = workerproto.Check{Name: CheckDocker, OK: true, Detail: "27.1"}
	stackUp    = workerproto.Check{Name: CheckStack, OK: true}
)

// Builds that fail on a machine where the same tickets pass elsewhere
// pause it and take its work back; one such ticket does not.
func TestBuildsFailingHereThatPassElsewherePauseTheMachine(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	l := r.grant("DEV-7")
	r.checkIn(l.ID)
	r.failHere("DEV-1")
	if r.state() != store.MachineOnline {
		t.Fatalf("after one failure that passed elsewhere: %s; want still online", r.state())
	}
	if err := r.w.BuildFailed(r.ctx, "ann-mbp", "DEV-2"); err != nil {
		t.Fatal(err)
	}
	if r.state() != store.MachineOnline {
		t.Fatalf("after a failure that passed nowhere: %s; want still online", r.state())
	}
	if err := r.w.BuildPassed(r.ctx, "bob-mini", "DEV-2"); err != nil {
		t.Fatal(err)
	}
	if r.state() != store.MachinePaused || !slices.Equal(r.rec.Taken(), []string{l.ID}) {
		t.Fatalf("after two: %s, taken %v; want paused and %s taken back", r.state(), r.rec.Taken(), l.ID)
	}
	ans := r.checkIn()
	if !ans.SelfTest || ans.Paused == "" {
		t.Errorf("a paused machine's answer = %+v; want it told why and to test itself", ans)
	}
	if ns := r.notices(); len(ns) != 0 {
		t.Errorf("notices before the self-test = %+v; want none until it finds the cause", ns)
	}
}

// The self-test's cause is told once, however often it fails the same way,
// and the machine resumes on its own once it passes.
func TestASelfTestNamesTheCauseOnceAndResumesTheMachineWhenItPasses(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.checkIn()
	r.failHere("DEV-1")
	r.failHere("DEV-2")
	r.selfTest(dockerDown, stackUp)
	r.selfTest(dockerDown, stackUp)
	ns := r.notices()
	if len(ns) != 1 || ns[0].Kind != NoticePaused || !strings.Contains(ns[0].Why, "Docker") {
		t.Fatalf("notices = %+v; want one paused notice naming Docker", ns)
	}
	if r.history(HistoryCause) != 1 {
		t.Errorf("the cause was recorded %d times; want once", r.history(HistoryCause))
	}
	if ans := r.checkIn(); !strings.Contains(ans.Paused, "Docker") {
		t.Errorf("paused answer = %q; want it to name Docker", ans.Paused)
	}
	r.selfTest(dockerUp, stackUp)
	if r.state() != store.MachineOnline || len(r.notices()) != 0 {
		t.Errorf("after a passing self-test: %s, notices %+v; want online and none", r.state(), r.notices())
	}
	if ans := r.checkIn(); ans.SelfTest || ans.Paused != "" {
		t.Errorf("answer after resuming = %+v; want no pause", ans)
	}
}

// After a resume the count starts again: one more failure does not pause.
func TestAResumedMachineCountsFailuresAfresh(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.checkIn()
	r.failHere("DEV-1")
	r.failHere("DEV-2")
	r.selfTest(dockerUp, stackUp)
	r.failHere("DEV-3")
	if r.state() != store.MachineOnline {
		t.Errorf("one failure after resuming: %s; want online", r.state())
	}
}

// A machine an owner paused is not resumed by a self-test, nor asked for
// one.
func TestASelfTestDoesNotResumeAMachinePausedForAnotherReason(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.checkIn()
	if _, err := r.st.SwapMachineState(r.ctx, r.ann.ID, []string{store.MachineOnline}, store.MachinePaused); err != nil {
		t.Fatal(err)
	}
	if ans := r.checkIn(); ans.SelfTest {
		t.Errorf("an owner's pause asked for a self-test: %+v", ans)
	}
	r.selfTest(dockerUp, stackUp)
	if r.state() != store.MachinePaused {
		t.Errorf("state %s; want still paused", r.state())
	}
}

// A ticket failing and passing on the same machine says nothing of it.
func TestPassingOnTheSameMachineIsNotElsewhere(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.checkIn()
	for _, k := range []string{"DEV-1", "DEV-2"} {
		if err := r.w.BuildFailed(r.ctx, "ann-mbp", k); err != nil {
			t.Fatal(err)
		}
		if err := r.w.BuildPassed(r.ctx, "ann-mbp", k); err != nil {
			t.Fatal(err)
		}
	}
	if r.state() != store.MachineOnline {
		t.Errorf("state %s; want online", r.state())
	}
}
