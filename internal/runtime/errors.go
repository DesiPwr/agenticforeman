package runtime

import "errors"

// Errors a runtime returns that the conductor acts on. A runtime wraps its
// own cause in one of these, so the conductor need not know which runtime ran
// the turn. Their text is what the Claude CLI runtime, the first, has always
// said, so stall reasons and events read as before.
var (
	// ErrAuth means the runtime is not logged in, or lost its login. Nothing
	// else can succeed, so the run stops.
	ErrAuth = errors.New("claude CLI authentication failed")
	// ErrTimeCap means a turn ran past its time cap and was killed. The
	// session id is still returned so the agent can be resumed.
	ErrTimeCap = errors.New("agent turn hit its time cap")
	// ErrUsageCap means plan usage is over the threshold, or the plan refused
	// the turn. New agents are not started until the usage window resets.
	ErrUsageCap = errors.New("usage over threshold")
	// ErrInterrupted means a turn ended without a result: its process died
	// or its caller stopped it. Nothing about the ticket's work caused it,
	// so building again is the answer.
	ErrInterrupted = errors.New("agent turn ended without a result")
)

// Interrupted marks err as ErrInterrupted, keeping its text, so stall
// reasons read as before.
func Interrupted(err error) error { return interrupted{err} }

type interrupted struct{ error }

func (e interrupted) Unwrap() error { return e.error }

func (interrupted) Is(target error) bool { return target == ErrInterrupted }
