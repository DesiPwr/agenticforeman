package review

import (
	"strings"
	"testing"
)

// QA is told the merged state GitHub gives a blocker in another repo, so
// it never judges the ticket against a producer it takes for unmerged
// .
func TestQAIsToldItsBlockersStateOnGitHub(t *testing.T) {
	brief := "Blockers in other repos, as GitHub has them now:\n- XY-4745 (acme/orbit): pull request #12 merged as 528faeeb"
	got := qaPrompt(Input{Key: "XY-4743", Criteria: "* It works", Blockers: brief}, nil, nil, "", nil)
	if !strings.Contains(got, brief) {
		t.Errorf("QA prompt does not carry the blockers' state:\n%s", got)
	}
	if strings.Contains(qaPrompt(Input{Key: "XY-4743", Criteria: "* It works"}, nil, nil, "", nil), "Blockers in other repos") {
		t.Error("a ticket with no blocker in another repo is told of one")
	}
}
