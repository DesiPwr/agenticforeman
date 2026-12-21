package tracker

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

const withCriteria = "Build it.\n\n## Acceptance criteria\n\n* It works"

func TestHasCriteria(t *testing.T) {
	tests := []struct {
		name string
		desc string
		want bool
	}{
		{name: "heading then bullet after blank line", desc: withCriteria, want: true},
		{name: "heading then bullet directly below", desc: "## Acceptance criteria\n- It works", want: true},
		{name: "any heading level, any case", desc: "### acceptance Criteria\n\n1. It works", want: true},
		{name: "task list bullet", desc: "## Acceptance criteria\n\n- [ ] It works", want: true},
		{name: "heading with trailing colon", desc: "## Acceptance criteria:\n* It works", want: true},
		{name: "windows line endings", desc: "## Acceptance criteria\r\n\r\n* It works\r\n", want: true},
		{name: "empty description", desc: "", want: false},
		{name: "no heading", desc: "* It works", want: false},
		{name: "heading with nothing under it", desc: "## Acceptance criteria\n\n", want: false},
		{name: "heading followed by prose", desc: "## Acceptance criteria\n\nTo be written.\n* later", want: false},
		{name: "heading followed by another heading", desc: "## Acceptance criteria\n## Notes\n* x", want: false},
		{name: "phrase in prose is not a heading", desc: "The acceptance criteria are below\n* x", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := HasCriteria(tt.desc); got != tt.want {
				t.Errorf("HasCriteria(%q) = %v, want %v", tt.desc, got, tt.want)
			}
		})
	}
}

func TestClassify(t *testing.T) {
	ticket := func(key string) Ticket { return Ticket{Key: key, Description: withCriteria} }
	tests := []struct {
		name       string
		candidates []Candidate
		want       ReadySet
	}{
		{
			name:       "keeps the given order",
			candidates: []Candidate{{Ticket: ticket("T-2")}, {Ticket: ticket("T-1")}},
			want:       ReadySet{Ready: []Ticket{ticket("T-2"), ticket("T-1")}},
		},
		{
			name: "unfinished blocker excludes, finished blocker does not",
			candidates: []Candidate{
				{Ticket: ticket("T-10"), Blockers: []Blocker{{Key: "T-1", Done: true}, {Key: "T-2"}}},
				{Ticket: ticket("T-11"), Blockers: []Blocker{{Key: "T-1", Done: true}}},
			},
			want: ReadySet{
				Ready:   []Ticket{ticket("T-11")},
				Blocked: []Blocked{{Ticket: ticket("T-10"), By: []string{"T-2"}}},
			},
		},
		{
			name:       "missing criteria is held, with a reason",
			candidates: []Candidate{{Ticket: Ticket{Key: "T-20", Description: "No criteria yet."}}},
			want: ReadySet{Held: []Held{{
				Ticket: Ticket{Key: "T-20", Description: "No criteria yet."}, Reason: ReasonNoCriteria,
			}}},
		},
		{
			// A person must write the criteria whatever the blockers say, so
			// held wins over blocked: it is the list someone acts on.
			name:       "missing criteria and blocked is held",
			candidates: []Candidate{{Ticket: Ticket{Key: "T-21"}, Blockers: []Blocker{{Key: "T-2"}}}},
			want:       ReadySet{Held: []Held{{Ticket: Ticket{Key: "T-21"}, Reason: ReasonNoCriteria}}},
		},
		{
			// a blocker closed without its work done will never
			// merge, so it holds nobody, and the set says it was closed.
			name: "blocker closed without work does not hold, open one does",
			candidates: []Candidate{
				{Ticket: ticket("T-30"), Blockers: []Blocker{{Key: "Q-1", Closed: true}}},
				{Ticket: ticket("T-31"), Blockers: []Blocker{{Key: "Q-1", Closed: true}, {Key: "T-2"}}},
			},
			want: ReadySet{
				Ready:   []Ticket{ticket("T-30")},
				Blocked: []Blocked{{Ticket: ticket("T-31"), By: []string{"T-2"}}},
				Closed:  map[string][]string{"T-30": {"Q-1"}, "T-31": {"Q-1"}},
			},
		},
		{name: "nothing in the state", want: ReadySet{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.candidates)
			got.Linked = nil // TestClassifyListsEveryLink covers it
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Classify() =\n%+v\nwant\n%+v", got, tt.want)
			}
		})
	}
}

// the listing names each ticket's blocker links, finished or
// not, and an empty list for one with none, so a link removed in the
// tracker is seen at the next listing.
func TestClassifyListsEveryLink(t *testing.T) {
	ticket := func(key string) Ticket { return Ticket{Key: key, Description: withCriteria} }
	got := Classify([]Candidate{
		{Ticket: ticket("T-10"), Blockers: []Blocker{{Key: "T-1", Done: true}, {Key: "T-2"}}},
		{Ticket: ticket("T-11")},
		{Ticket: Ticket{Key: "T-12"}, Blockers: []Blocker{{Key: "T-3"}}},
	}).Linked
	want := map[string][]string{"T-10": {"T-1", "T-2"}, "T-11": {}, "T-12": {"T-3"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Linked = %v, want %v", got, want)
	}
}

func validQuestion() Question {
	return Question{
		Team: "DEV", Project: "P", Status: "Todo",
		Summary:     "Q: Which currency do invoices use?",
		Context:     "The PRD says invoices are in one currency but not which.",
		Options:     []string{"Euro", "The customer's own currency"},
		Recommended: 1,
		Source:      "https://example.com/review",
		Blocks:      "DEV-7",
	}
}

func TestQuestionTicket(t *testing.T) {
	got, err := validQuestion().Ticket()
	if err != nil {
		t.Fatalf("Ticket: %v", err)
	}
	want := NewTicket{
		Team: "DEV", Project: "P", Status: "Todo",
		Title:  "Q: Which currency do invoices use?",
		Labels: []string{LabelQuestion},
		Description: "**Context:** The PRD says invoices are in one currency but not which.\n\n" +
			"**Options we see:**\n\n1. Euro\n2. The customer's own currency (recommended)\n\n" +
			"Raised from: https://example.com/review",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Ticket() =\n%+v\nwant\n%+v", got, want)
	}
}

func TestQuestionTicketRefusesBadQuestions(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Question)
		want   string
	}{
		{name: "summary without Q:", change: func(q *Question) { q.Summary = "Which currency?" }, want: "Q:"},
		{name: "summary without ?", change: func(q *Question) { q.Summary = "Q: Which currency" }, want: "?"},
		{name: "no context", change: func(q *Question) { q.Context = " " }, want: "context"},
		{name: "no options", change: func(q *Question) { q.Options = nil }, want: "options"},
		{name: "recommended out of range", change: func(q *Question) { q.Recommended = 2 }, want: "recommended"},
		{name: "negative recommended", change: func(q *Question) { q.Recommended = -1 }, want: "recommended"},
		{name: "no source", change: func(q *Question) { q.Source = "" }, want: "source"},
		{name: "blocks nothing", change: func(q *Question) { q.Blocks = "" }, want: "blocks"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := validQuestion()
			tt.change(&q)
			_, err := q.Ticket()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want one mentioning %q", err, tt.want)
			}
		})
	}
}

// recorder is a creator and linker that remembers what it was asked to do.
type recorder struct {
	created   []NewTicket
	links     [][3]string
	createErr error
	linkErr   error
	// readBack, when set, is returned with the created ticket, as an
	// adapter does when the ticket reads back other than asked.
	readBack error
}

func (r *recorder) Create(_ context.Context, nt NewTicket) (Ticket, error) {
	if r.createErr != nil {
		return Ticket{}, r.createErr
	}
	r.created = append(r.created, nt)
	return Ticket{Key: "DEV-99", Title: nt.Title}, r.readBack
}

func (r *recorder) Link(_ context.Context, from, to string, kind LinkKind) error {
	if r.linkErr != nil {
		return r.linkErr
	}
	r.links = append(r.links, [3]string{from, to, string(kind)})
	return nil
}

func TestFileQuestion(t *testing.T) {
	r := &recorder{}
	got, err := FileQuestion(context.Background(), r, validQuestion())
	if err != nil {
		t.Fatalf("FileQuestion: %v", err)
	}
	if got.Key != "DEV-99" {
		t.Errorf("key = %q, want DEV-99", got.Key)
	}
	if len(r.created) != 1 || r.created[0].Title != validQuestion().Summary {
		t.Errorf("created = %+v", r.created)
	}
	if want := [][3]string{{"DEV-99", "DEV-7", string(LinkBlocks)}}; !reflect.DeepEqual(r.links, want) {
		t.Errorf("links = %v, want %v", r.links, want)
	}
}

func TestFileQuestionFailures(t *testing.T) {
	boom := errors.New("boom")
	bad := validQuestion()
	bad.Summary = "no"
	tests := []struct {
		name string
		r    *recorder
		q    Question
	}{
		{name: "invalid question creates nothing", r: &recorder{}, q: bad},
		{name: "create fails", r: &recorder{createErr: boom}, q: validQuestion()},
		{name: "link fails", r: &recorder{linkErr: boom}, q: validQuestion()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := FileQuestion(context.Background(), tt.r, tt.q); err == nil {
				t.Fatal("FileQuestion succeeded, want an error")
			}
			if tt.q.Summary == "no" && len(tt.r.created) != 0 {
				t.Errorf("an invalid question was created: %+v", tt.r.created)
			}
		})
	}
}
