package review

import (
	"context"
	"encoding/json"
	"time"
)

// The events a gate records through Config.Record, with the ticket's key
// as their subject.
const (
	EventQAFindings     = "qa_findings"     // what QA found in a round
	EventReviewFindings = "review_findings" // what the reviewer found in a round
)

// Recorded is an EventQAFindings or EventReviewFindings body: when the
// gate run it came from started, its round in that run, from 0, and every
// finding in it. A ticket goes through the gate again after each CI fix
// round, so rounds from different runs are told apart by Started, not
// compared. Findings is empty, never null, when the round found nothing.
// CIStep is a QA round's criteria left for the CI step, which afm checks
// once the pull request's CI finishes. Marker is a review round's verdict
// line from the pack's gate skill, when the pack names one, and Incomplete
// what that skill said it could not run, empty when it ran in full.
// Skipped is what it did not run that the pack's gate_may_skip allows, so
// it did not hold the ticket. Allowed are the skipped items a person
// allowed for the ticket in an earlier round, each with its decision and
// that round's wording.
type Recorded struct {
	Started    time.Time     `json:"started"`
	Round      int           `json:"round"`
	Findings   []Finding     `json:"findings"`
	CIStep     []CIStep      `json:"ci_step,omitempty"`
	Marker     string        `json:"marker,omitempty"`
	Incomplete string        `json:"incomplete,omitempty"`
	Skipped    string        `json:"skipped,omitempty"`
	Allowed    []AllowedSkip `json:"allowed_skips,omitempty"`
	// Evidence are the not-run items the review left to the builder's
	// evidence, as it did not run them only because a gate may not edit
	// files; they did not hold the ticket.
	Evidence []string `json:"left_to_builder_evidence,omitempty"`
	// Dropped are the not-run items that did not hold the ticket as they
	// name no check, or only one the gate ran and passed on the reviewed
	// head.
	Dropped []Dropped `json:"dropped_not_run,omitempty"`
}

// record hands a round's findings to Config.Record, if there is one.
func (g *Gate) record(ctx context.Context, key, kind string, r Recorded) {
	if g.cfg.Record == nil {
		return
	}
	if r.Findings == nil {
		r.Findings = []Finding{}
	}
	// A Recorded always encodes, so the error cannot happen.
	body, _ := json.Marshal(r)
	g.cfg.Record(ctx, key, kind, string(body))
}
