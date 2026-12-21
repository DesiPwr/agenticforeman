package claudecli

import (
	"context"
	"testing"
	"time"
)

// The windows list is every window the CLI reported, by name, so the
// resources view can show each one. afm's own guess after a refused turn is
// not a window the CLI reported, so it is left out.
func TestUsageWindowsListsWhatTheCLIReported(t *testing.T) {
	reset := time.Unix(1795957200, 0)
	u := usageWindows{
		"seven_day_fable": {used: 0.4, resetsAt: reset},
		"seven_day":       {used: 0.69, resetsAt: reset},
	}
	u.reject(reset.Add(-time.Hour))
	got := u.list()
	want := []UsageWindow{{Name: "seven_day", Used: 0.69, ResetsAt: reset}, {Name: "seven_day_fable", Used: 0.4, ResetsAt: reset}}
	if len(got) != len(want) {
		t.Fatalf("windows = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("window %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if got := (usageWindows{}).list(); got == nil || len(got) != 0 {
		t.Errorf("no windows = %#v, want an empty list", got)
	}
}

func TestRunnerUsageWindowsAreTheTurnsReports(t *testing.T) {
	r, _ := testRunner(t, 10*time.Second)
	if got := r.UsageWindows(); len(got) != 0 {
		t.Errorf("windows before any turn = %+v, want none", got)
	}
	if _, err := r.Start(context.Background(), Request{Dir: t.TempDir(), Prompt: "fivehour busy"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	got := r.UsageWindows()
	if len(got) != 2 || got[0].Name != "five_hour" || got[0].Used != 0.6 || got[1].Name != "seven_day" || got[1].Used != 0.2 {
		t.Errorf("windows = %+v, want five_hour at 0.6 and seven_day at 0.2", got)
	}
}
