package scheduler

import (
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A ticket request may file a person's step: work with no code to write,
// such as running the source's new command against staging once it merges
// join the run that filed it, nor any run that later lists it.

// personStepLine opens the description of a ticket filed as a person's
// step, so every run reading the ticket knows not to build it.
const personStepLine = "Person's step: no code to build. afm never builds this ticket; a person does it and moves it to done."

// personStepWhy says why a person's step does not join a run.
const personStepWhy = "it is a person's step with no code to build, so afm files it for a person and never builds it"

// isPersonStep reports whether t was filed as a person's step.
func isPersonStep(t tracker.Ticket) bool {
	return strings.Contains(t.Description, personStepLine)
}
