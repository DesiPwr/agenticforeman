package decision

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// How the architect reads a ticket request: a follow-up or a
// cleanup ticket, a criterion moved between tickets, or something it
// cannot place.
const (
	JudgedFollowUp = "follow-up"
	JudgedCleanup  = "cleanup"
	JudgedMove     = "move"
	JudgedOther    = "other"
)

// JudgedKinds are the kinds a judgement may name.
var JudgedKinds = []string{JudgedFollowUp, JudgedCleanup, JudgedMove, JudgedOther}

// Judgement is the architect's reading of a ticket request: what kind it
// is, whether it changes a requirement clause, and the option it would
// recommend to a person, with why.
type Judgement struct {
	Kind               string `json:"kind"`
	ChangesRequirement bool   `json:"changes_requirement"`
	Recommended        int    `json:"recommended"`
	Reason             string `json:"reason"`
}

// CheckJudgement refuses a judgement afm cannot act on: an unknown kind,
// a recommendation that is not one of a request's options, or no reason.
func CheckJudgement(j Judgement) error {
	switch {
	case !slices.Contains(JudgedKinds, j.Kind):
		return fmt.Errorf("kind %q is not one of %s", j.Kind, strings.Join(JudgedKinds, ", "))
	case j.Recommended < RequestApply || j.Recommended > RequestAsk:
		return fmt.Errorf("recommended %d is not an option of 1 to %d", j.Recommended, RequestAsk)
	case strings.TrimSpace(j.Reason) == "":
		return errors.New("the judgement gives no reason")
	}
	return nil
}

// AppliesItself reports whether afm applies r without asking a person, as
// the architect judged it, and why. Only a request that changes no
// requirement clause qualifies: a follow-up or cleanup ticket that moves
// no criterion, or a criterion moved, or split off, between tickets of one
// epic. sameEpic says whether every ticket the criterion moves to sits in
// the asking ticket's epic. The shape is checked here, in code, so a reply
// that names the wrong kind cannot apply a request on its own.
func AppliesItself(r Request, j Judgement, sameEpic bool) (bool, string) {
	switch {
	case j.ChangesRequirement:
		return false, "the architect found it changes a requirement clause, so a person decides it"
	case j.Kind == JudgedFollowUp || j.Kind == JudgedCleanup:
		if r.Criterion != "" {
			return false, fmt.Sprintf("the architect read it as a %s ticket, but it moves a criterion, so a person decides it", j.Kind)
		}
		return true, fmt.Sprintf("a %s ticket that changes no requirement clause", j.Kind)
	case j.Kind == JudgedMove:
		if r.Criterion == "" {
			return false, "the architect read it as a move, but it moves no criterion, so a person decides it"
		}
		if !sameEpic {
			return false, "it moves a criterion to a ticket of another epic, so a person decides it"
		}
		return true, "a criterion moved between tickets of the same epic, changing no requirement clause"
	}
	return false, "the architect could not place it, so a person decides it"
}
