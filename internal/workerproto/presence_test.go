package workerproto

import "testing"

// The presence messages, each with every field set.
var presenceEvery = []Message{
	&CheckInAnswer{Machine: "ann-mbp", Drop: []LeaseRevoked{{Lease: "L1", Ticket: "DEV-1", Why: "handed to the conductor"}},
		Paused: "Docker does not answer", SelfTest: true},
	&GoingAway{Machine: "ann-mbp", At: at, Why: "the lid is closing"},
	&SelfTest{Machine: "ann-mbp", At: at, Checks: []Check{{Name: "docker", OK: true, Detail: "27.1"}}},
	&Publish{Machine: "ann-mbp", Lease: "L1", What: PublishBranch},
	// a worker's in-stack check asking the conductor's check
	// queue for room, the answer, and the check's end with what it used.
	&CheckAdmit{Machine: "ann-mbp", Lease: "L1", ID: "c1", Repo: "acme/web", Check: "in-stack: make test"},
	&CheckAdmitAnswer{Admitted: false, Why: "waits for room on ann-mbp to run in-stack: make test"},
	&CheckDone{Machine: "ann-mbp", Lease: "L1", ID: "c1", Cores: 2.5, CoresPeak: 4, MemoryPeak: 3 << 30},
}

// A self-test passes only when it ran checks and every one passed.
func TestSelfTestPassed(t *testing.T) {
	t.Parallel()
	ok, bad := Check{Name: "docker", OK: true}, Check{Name: "disk", Detail: "1 GB free"}
	for _, c := range []struct {
		checks []Check
		want   bool
	}{{nil, false}, {[]Check{ok}, true}, {[]Check{ok, bad}, false}} {
		if got := (&SelfTest{Checks: c.checks}).Passed(); got != c.want {
			t.Errorf("Passed(%+v) = %v; want %v", c.checks, got, c.want)
		}
	}
}
