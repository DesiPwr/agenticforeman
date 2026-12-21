package intake

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Review and draft run apart, so drafting can wait for people's answers:
// review alone runs one turn, and draft later keeps review's questions and
// hands drafting each clause with the answers recorded against it.
func TestReviewThenDraftWithAnswers(t *testing.T) {
	j := newJob(t, Skills{})
	rt := &fakeRuntime{dir: j.Dir, writes: goodWrites()}
	q, err := Review(context.Background(), rt, j)
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	if len(q.Questions) != 1 || len(rt.reqs) != 1 || rt.reqs[0].Agent.Role != RoleReview {
		t.Fatalf("review = %+v after %d turns", q, len(rt.reqs))
	}
	if _, err := os.Stat(filepath.Join(j.Dir, DraftsFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("review alone wrote drafts: %v", err)
	}

	j.Clauses = slices.Clone(j.Clauses)
	j.Clauses[0].Answers = []string{"Decision 4, answered by ann: Half up."}
	d, l, err := DraftTickets(context.Background(), rt, j)
	if err != nil {
		t.Fatalf("DraftTickets: %v", err)
	}
	if len(d.Tickets) != 2 || len(l.Clauses) != 3 || len(rt.reqs) != 2 || rt.reqs[1].Agent.Role != RoleDraft {
		t.Fatalf("draft = %+v, %+v after %d turns", d, l, len(rt.reqs))
	}
	var cs []IndexedClause
	data, _ := os.ReadFile(filepath.Join(j.Dir, ClausesFile))
	if err := json.Unmarshal(data, &cs); err != nil || !slices.Equal(cs[0].Answers, j.Clauses[0].Answers) || len(cs[1].Answers) != 0 {
		t.Errorf("clauses.json = %s, %v; want the first clause's answer in it", data, err)
	}
	if _, err := ReadQuestions(j.Dir, j.Clauses); err != nil {
		t.Errorf("draft removed review's questions: %v", err)
	}
}
