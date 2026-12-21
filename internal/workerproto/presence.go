package workerproto

import "time"

// The presence messages: a worker's check-in is the Heartbeat; these are the
// conductor's answer to it, a worker saying it is about to go away, and the
// self-test a paused worker runs on itself.

// CheckInAnswer is the conductor's answer to a heartbeat: the leases the
// machine must drop because they were taken back, each saying why, so it
// stops their work and neither pushes nor opens anything for them; and,
// while the machine is paused, why, and whether it should test itself to
// resume.
type CheckInAnswer struct {
	Machine  string         `json:"machine"`
	Drop     []LeaseRevoked `json:"drop"`
	Paused   string         `json:"paused"`
	SelfTest bool           `json:"self_test"`
}

// Kind is check_in_answer.
func (*CheckInAnswer) Kind() Kind { return KindCheckInAnswer }

// GoingAway is a worker saying, when it can, that it is about to sleep, have
// its lid closed or stop, so the conductor takes its work back at once
// rather than after the check-in timeout.
type GoingAway struct {
	Machine string    `json:"machine"`
	At      time.Time `json:"at"`
	Why     string    `json:"why"`
}

// Kind is going_away.
func (*GoingAway) Kind() Kind { return KindGoingAway }

// SelfTest is what a paused worker found testing itself: whether Docker
// answers, a stack starts, and it has the disk and memory to build, each a
// Check. The conductor resumes the machine when every check passed.
type SelfTest struct {
	Machine string    `json:"machine"`
	At      time.Time `json:"at"`
	Checks  []Check   `json:"checks"`
}

// Kind is self_test.
func (*SelfTest) Kind() Kind { return KindSelfTest }

// What a worker asks to publish: its ticket's branch, pushed to the
// remote, or the ticket's pull request.
const (
	PublishBranch      = "branch"
	PublishPullRequest = "pull_request"
)

// Publish is a worker asking, before it pushes a ticket's branch or opens
// its pull request, whether it still holds the ticket's lease. The
// conductor refuses a lease it took back or another machine holds, so a
// worker that returns after its work moved publishes nothing for it.
type Publish struct {
	Machine string `json:"machine"`
	Lease   string `json:"lease"`
	What    string `json:"what"`
}

// Kind is publish.
func (*Publish) Kind() Kind { return KindPublish }

// Passed is whether every check passed; a self-test with none did not.
func (s *SelfTest) Passed() bool {
	if len(s.Checks) == 0 {
		return false
	}
	for _, c := range s.Checks {
		if !c.OK {
			return false
		}
	}
	return true
}
