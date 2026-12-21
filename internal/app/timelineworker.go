package app

import (
	"cmp"
	"encoding/json"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// workerBody holds the fields of the desk's events. It is read apart from
// eventBody, whose why is a map where the desk's is a sentence.
type workerBody struct {
	Machine string `json:"machine"`
	Task    string `json:"task"`
	What    string `json:"what"`
	Why     string `json:"why"`
	Branch  string `json:"branch"`
	Head    string `json:"head"`
	Turn    int    `json:"turn"`
	Outcome string `json:"outcome"`
	Number  int    `json:"number"`
	URL     string `json:"url"`
}

// workerStep is a step of a ticket built on a worker machine, each naming
// the machine and why, as the conductor recorded it. They are
// build steps: the timeline's kinds stay as they are.
func workerStep(e store.Event) (api.TimelineStep, bool) {
	if e.Kind == scheduler.EventUsageMoved {
		return usageMovedStep(e), true
	}
	var b workerBody
	switch e.Kind {
	case conductor.EventGranted, conductor.EventPushed, conductor.EventReviewPlaced,
		conductor.EventRefused, conductor.EventResult, conductor.EventPROpened:
		// A body that is not the desk's still shows, with what it holds.
		_ = json.Unmarshal([]byte(e.Body), &b)
	default:
		return api.TimelineStep{}, false
	}
	switch e.Kind {
	case conductor.EventGranted:
		return step("build", fmt.Sprintf("Granted to %s to %s", b.Machine, b.Task), b.Why), true
	case conductor.EventPushed:
		return step("build", fmt.Sprintf("%s pushed %s", b.Machine, b.Branch), fmt.Sprintf("Builder turn %d pushed %s.", b.Turn, short(b.Head))), true
	case conductor.EventReviewPlaced:
		return step("build", "Review placed on "+b.Machine, b.Why), true
	case conductor.EventRefused:
		return step("build", fmt.Sprintf("Refused %s's %s", b.Machine, b.What), b.Why), true
	case conductor.EventResult:
		return step("build", fmt.Sprintf("%s reported %s", b.Machine, b.Outcome), b.Why), true
	}
	return step("build", fmt.Sprintf("%s's build opened pull request #%d", b.Machine, b.Number), b.URL), true
}

// usageMovedStep is a ticket's next turn moved off a machine over the plan
// usage limit, with both machines' figures.
func usageMovedStep(e store.Event) api.TimelineStep {
	var mv scheduler.UsageMoved
	// A body that does not read still shows as a move.
	_ = json.Unmarshal([]byte(e.Body), &mv)
	return step("build", fmt.Sprintf("%s moved to %s for plan usage", cmp.Or(mv.Turn, "Its next turn"), cmp.Or(mv.To, "another machine")), mv.Why)
}

// short is a commit's short form.
func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
