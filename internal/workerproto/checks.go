package workerproto

// The check messages: a worker never decides on its own when an in-stack
// check may start. It asks the conductor's check queue, polling with the
// same ID until the answer admits it, and says when the check ended with
// what it was measured to use, which the conductor keeps beside the stack
// peaks.
const (
	KindCheckAdmit       Kind = "check_admit"
	KindCheckAdmitAnswer Kind = "check_admit_answer"
	KindCheckDone        Kind = "check_done"
)

// CheckAdmit is a worker asking to run one in-stack check of a leased
// ticket: ID names the ask across its polls, Repo is the ticket's repo and
// Check the check's name.
type CheckAdmit struct {
	Machine string `json:"machine"`
	Lease   string `json:"lease"`
	ID      string `json:"id"`
	Repo    string `json:"repo"`
	Check   string `json:"check"`
}

// Kind is check_admit.
func (*CheckAdmit) Kind() Kind { return KindCheckAdmit }

// CheckAdmitAnswer says whether the check may start now, and why not.
type CheckAdmitAnswer struct {
	Admitted bool   `json:"admitted"`
	Why      string `json:"why"`
}

// Kind is check_admit_answer.
func (*CheckAdmitAnswer) Kind() Kind { return KindCheckAdmitAnswer }

// CheckDone is an admitted check ending: the cores its container kept busy
// on average and at peak and its memory peak in bytes, all zero when none
// could be read.
type CheckDone struct {
	Machine    string  `json:"machine"`
	Lease      string  `json:"lease"`
	ID         string  `json:"id"`
	Cores      float64 `json:"cores"`
	CoresPeak  float64 `json:"cores_peak"`
	MemoryPeak int64   `json:"memory_peak"`
}

// Kind is check_done.
func (*CheckDone) Kind() Kind { return KindCheckDone }
