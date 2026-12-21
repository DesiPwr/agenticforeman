package scheduler

import "testing"

// While GitHub's allowance is low, polls read pull requests on GitHub one
// in lowEvery; otherwise, and with no way to tell, every poll does.
func TestPollsReadGitHubLessWhileItsAllowanceIsLow(t *testing.T) {
	t.Parallel()
	low := false
	for _, tt := range []struct {
		name  string
		lowFn func() bool
		low   bool
		want  int // polls of 20 that read GitHub
	}{
		{name: "not told", want: 20},
		{name: "plenty left", lowFn: func() bool { return low }, want: 20},
		{name: "low", lowFn: func() bool { return low }, low: true, want: 20 / lowEvery},
	} {
		low = tt.low
		s := &Scheduler{cfg: Config{GitHubLow: tt.lowFn}}
		l := newLoop()
		got := 0
		for range 20 {
			if s.githubDue(l) {
				got++
			}
		}
		if got != tt.want {
			t.Errorf("%s: %d of 20 polls read GitHub, want %d", tt.name, got, tt.want)
		}
	}
}
