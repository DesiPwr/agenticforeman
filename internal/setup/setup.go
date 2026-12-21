// Package setup walks what a server needs before it can run: afm's own
// needs and the steps its pack declares. Each need is checked, may be put
// right by a command the person agrees to, and ends as one line of a
// report. Nothing here reads or prints a credential: commands' output is
// never kept, and the words shown come from afm or the pack, never from
// the environment.
package setup

import (
	"context"
	"errors"
	"sync"
)

// State is where one need stands.
type State string

// The states a need can end in. A to-do is a step afm cannot check, which
// only the person can say is done, so it never counts as missing. Checking
// is a need whose check has not ended, only ever in a report still being
// made.
const (
	Done     State = "done"
	Missing  State = "missing"
	Fixed    State = "fixed"
	Todo     State = "todo"
	Checking State = "checking"
)

// Item is one line of the report. Fix is the exact command or instruction
// that puts it right, empty once done.
type Item struct {
	Name  string `json:"name"`
	State State  `json:"state"`
	Fix   string `json:"fix,omitempty"`
}

// Report is the setup of one server: its name, empty for the default
// server, the pack it runs with, empty for none, and every need.
type Report struct {
	Server string `json:"server"`
	Pack   string `json:"pack"`
	Items  []Item `json:"items"`
}

// Missing counts the needs still missing.
func (r Report) Missing() int {
	n := 0
	for _, it := range r.Items {
		if it.State == Missing {
			n++
		}
	}
	return n
}

// Runner runs a shell command, keeping none of its output, and reports
// whether it succeeded.
type Runner interface {
	Run(ctx context.Context, command string) error
}

// Check says whether a need is done: nil when it is.
type Check func(ctx context.Context, run Runner) error

// Command is a check that is done when command succeeds.
func Command(command string) Check {
	return func(ctx context.Context, run Runner) error {
		return run.Run(ctx, command) //nolint:wrapcheck // the error only decides the state
	}
}

// Need is one thing to check. Fix is the instruction shown when it is
// missing, and FixCommand a command afm may offer to run. A need with no
// Check is a to-do showing Fix.
type Need struct {
	Name       string
	Check      Check
	Fix        string
	FixCommand string
}

// hint is a failed check that says how to put it right.
type hint string

func (h hint) Error() string { return string(h) }

// Hint is a check's failure that says how to put it right, shown in place
// of the need's own Fix.
func Hint(fix string) error { return hint(fix) }

// Confirm asks the person whether to run command to put the need called
// name right.
type Confirm func(name, command string) bool

// Walk checks each need in turn. A missing one with a fix command is
// fixed when confirm agrees, and checked again; a nil confirm fixes
// nothing.
func Walk(ctx context.Context, needs []Need, run Runner, confirm Confirm) []Item {
	items := make([]Item, 0, len(needs))
	for _, n := range needs {
		items = append(items, walk(ctx, n, run, confirm))
	}
	return items
}

// CheckAll checks every need at once, fixing nothing, so the slowest check
// sets how long it takes rather than the sum of them all. each, when not
// nil, is told a need's index and item as its check ends, one call at a
// time.
func CheckAll(ctx context.Context, needs []Need, run Runner, each func(i int, it Item)) []Item {
	items := make([]Item, len(needs))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i, n := range needs {
		wg.Go(func() {
			it := walk(ctx, n, run, nil)
			mu.Lock()
			defer mu.Unlock()
			items[i] = it
			if each != nil {
				each(i, it)
			}
		})
	}
	wg.Wait()
	return items
}

// Pending is each need as a row still checking.
func Pending(needs []Need) []Item {
	items := make([]Item, len(needs))
	for i, n := range needs {
		items[i] = Item{Name: n.Name, State: Checking}
	}
	return items
}

func walk(ctx context.Context, n Need, run Runner, confirm Confirm) Item {
	if n.Check == nil {
		return Item{Name: n.Name, State: Todo, Fix: n.Fix}
	}
	err := n.Check(ctx, run)
	if err == nil {
		return Item{Name: n.Name, State: Done}
	}
	if n.FixCommand != "" && confirm != nil && confirm(n.Name, n.FixCommand) &&
		run.Run(ctx, n.FixCommand) == nil {
		if err = n.Check(ctx, run); err == nil {
			return Item{Name: n.Name, State: Fixed}
		}
	}
	return Item{Name: n.Name, State: Missing, Fix: fixOf(n, err)}
}

// fixOf says how to put n right: the check's own hint, else the need's
// instruction and fix command.
func fixOf(n Need, err error) string {
	var h hint
	if errors.As(err, &h) {
		return string(h)
	}
	switch {
	case n.FixCommand == "":
		return n.Fix
	case n.Fix == "":
		return "run: " + n.FixCommand
	}
	return n.Fix + " Or run: " + n.FixCommand
}
