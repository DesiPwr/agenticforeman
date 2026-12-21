package app

import (
	"cmp"
	"encoding/json"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// reuseStep is a check the review gate counted from an earlier result
// instead of running it: who ran it, on which commit and, for an in-stack
// check, in which stack, so a reuse across a recreated stack shows.
func reuseStep(e store.Event) (api.TimelineStep, bool) {
	if e.Kind != checkrun.EventReused {
		return api.TimelineStep{}, false
	}
	var u checkrun.Reused
	// A body that does not read still shows as a reuse.
	_ = json.Unmarshal([]byte(e.Body), &u)
	where := "on " + cmp.Or(short(u.Head), "the same commit")
	if u.Stack != "" {
		where += " in stack " + u.Stack
	}
	return step("review", "Reused "+cmp.Or(u.Name, "a check"),
		fmt.Sprintf("Passed when the %s ran it %s; not run again.", cmp.Or(u.Ran, "afm"), where)), true
}
