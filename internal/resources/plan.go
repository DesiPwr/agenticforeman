package resources

import (
	"strings"
	"time"
)

// ModelAll is the model of a window that covers every model.
const ModelAll = "all models"

// ReportedWindow is a plan usage window as the CLI last reported it: its
// name, such as seven_day or seven_day_fable, and its use from 0 to 1.
type ReportedWindow struct {
	Name     string
	Used     float64
	ResetsAt time.Time
}

// PlanWindow is one plan usage window on a sample. Used is nil when afm has
// no figure for it: the window has reset since the CLI last reported it, and
// the CLI only reports during a turn.
type PlanWindow struct {
	Name     string    `json:"name"`
	Model    string    `json:"model"`
	Used     *float64  `json:"used"`
	ResetsAt time.Time `json:"resets_at"`
}

// windowsAt is the reported windows as they stand at now. It is empty,
// never null, when none was reported.
func windowsAt(now time.Time, reported []ReportedWindow) []PlanWindow {
	out := make([]PlanWindow, 0, len(reported))
	for _, r := range reported {
		w := PlanWindow{Name: r.Name, Model: modelOf(r.Name), ResetsAt: r.ResetsAt}
		if r.ResetsAt.After(now) {
			w.Used = &r.Used
		}
		out = append(out, w)
	}
	return out
}

// modelOf is the model a window covers, read from its name. The CLI names a
// window by its span, and one for a single model adds the model's name after
// it: seven_day_fable.
func modelOf(name string) string {
	for _, span := range []string{"five_hour", "seven_day"} {
		model, ok := strings.CutPrefix(name, span+"_")
		if !ok {
			continue
		}
		var words []string
		for w := range strings.SplitSeq(model, "_") {
			if w != "" {
				words = append(words, strings.ToUpper(w[:1])+w[1:])
			}
		}
		if len(words) > 0 {
			return strings.Join(words, " ")
		}
	}
	return ModelAll
}
