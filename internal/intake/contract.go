package intake

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

// The intake directory's files (docs/design.md, Intake output contract).
// afm writes the inputs; review writes QuestionsFile; draft writes
// DraftsFile and LedgerFile. afm reads nothing else a stage leaves there.
const (
	DocumentFile  = "document.md"
	ClausesFile   = "clauses.json"
	QuestionsFile = "questions.json"
	DraftsFile    = "drafts.json"
	LedgerFile    = "ledger.json"
)

// ErrMalformed is a stage's output that breaks the contract. Its message
// names the file and the field.
var ErrMalformed = errors.New("intake output breaks the contract")

// IndexedClause is a clause with its id, as clauses.json lists it. Answers
// are people's answers to review's questions about it, in the order given;
// drafting reads the clause as they settle it.
type IndexedClause struct {
	ID          string   `json:"id"`
	Requirement string   `json:"requirement"`
	Sentence    int      `json:"sentence"`
	Label       string   `json:"label,omitempty"`
	Text        string   `json:"text"`
	Answers     []string `json:"answers,omitempty"`
}

// Questions is what review found: questions a lookup answered, with where,
// and those left for a person, each with options and a recommendation.
type Questions struct {
	Answered  []Answered `json:"answered"`
	Questions []Question `json:"questions"`
}

// Answered is a question a lookup settled; Source is where, such as a file
// and line or a query.
type Answered struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
	Source   string `json:"source"`
}

// Question is one for a person. Recommended counts options from 1; Reason,
// optional, says why it is recommended. TrackerKey, optional, names a
// tracker ticket already open that asks the same question: afm links to it
// rather than ask again, and reads its answer there.
type Question struct {
	ID          string   `json:"id"`
	Question    string   `json:"question"`
	Owner       string   `json:"owner"`
	Options     []string `json:"options"`
	Recommended int      `json:"recommended"`
	Reason      string   `json:"reason,omitempty"`
	Clauses     []string `json:"clauses,omitempty"`
	TrackerKey  string   `json:"tracker_key,omitempty"`
}

// Drafts are the tickets draft wrote.
type Drafts struct {
	Tickets []DraftTicket `json:"tickets"`
}

// DraftTicket is one drafted ticket. A foundation ticket makes a surface
// others share; a consumer only uses them, and names the tickets it waits
// for in DependsOn, with Reasons saying, for any of them, the interface,
// table or contract it runs through. Size is S, M or L. Description is the
// rest of the ticket in Markdown, as the drafting skill or prompt wrote it:
// afm carries it to the tracker and reads nothing in it.
type DraftTicket struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Kind        string            `json:"kind"`
	Repo        string            `json:"repo"`
	Size        string            `json:"size"`
	Description string            `json:"description,omitempty"`
	Criteria    []string          `json:"criteria"`
	Clauses     []string          `json:"clauses"`
	DependsOn   []string          `json:"depends_on,omitempty"`
	Reasons     map[string]string `json:"-"`
}

// UnmarshalJSON reads a ticket whose depends_on lists bare ids, objects
// with an id and a reason, or both.
func (t *DraftTicket) UnmarshalJSON(data []byte) error {
	type plain DraftTicket
	var raw struct {
		plain
		DependsOn []json.RawMessage `json:"depends_on"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err //nolint:wrapcheck // readJSON names the file
	}
	*t = DraftTicket(raw.plain)
	t.DependsOn, t.Reasons = nil, nil
	for i, r := range raw.DependsOn {
		dep, err := dependency(r)
		if err != nil {
			return fmt.Errorf("ticket %q: depends_on[%d]: %w", t.ID, i, err)
		}
		t.DependsOn = append(t.DependsOn, dep.ID)
		if dep.Reason == "" {
			continue
		}
		if t.Reasons == nil {
			t.Reasons = map[string]string{}
		}
		t.Reasons[dep.ID] = dep.Reason
	}
	return nil
}

// Dependency is one entry of a ticket's depends_on: the ticket it waits
// for and, optionally, what it runs through.
type Dependency struct {
	ID     string `json:"id"`
	Reason string `json:"reason,omitempty"`
}

// dependency reads a bare id or an object with an id.
func dependency(r json.RawMessage) (Dependency, error) {
	var id string
	if err := json.Unmarshal(r, &id); err == nil {
		return Dependency{ID: id}, nil
	}
	var d Dependency
	if err := json.Unmarshal(r, &d); err != nil {
		return Dependency{}, errors.New(`give a ticket id, or an object with "id" and "reason"`)
	}
	if strings.TrimSpace(d.ID) == "" {
		return Dependency{}, errors.New(`no "id"`)
	}
	d.Reason = strings.TrimSpace(d.Reason)
	return d, nil
}

// Kinds of draft.
const (
	KindFoundation = "foundation"
	KindConsumer   = "consumer"
)

// Ledger marks every clause carried, nothing to build or deferred.
type Ledger struct {
	Clauses []LedgerEntry `json:"clauses"`
}

// LedgerEntry is one clause's mark: the tickets carrying it, or the reason
// none does.
type LedgerEntry struct {
	Clause  string   `json:"clause"`
	Status  string   `json:"status"`
	Tickets []string `json:"tickets,omitempty"`
	Reason  string   `json:"reason,omitempty"`
}

// Ledger statuses.
const (
	Carried        = "carried"
	NothingToBuild = "nothing_to_build"
	Deferred       = "deferred"
)

// ReadQuestions reads and checks review's output against clauses.
func ReadQuestions(dir string, clauses []IndexedClause) (Questions, error) {
	var raw struct {
		Answered  *[]Answered `json:"answered"`
		Questions *[]Question `json:"questions"`
	}
	if err := readJSON(dir, QuestionsFile, &raw); err != nil {
		return Questions{}, err
	}
	c := checker{file: QuestionsFile, clauses: clauseIDs(clauses)}
	c.present(raw.Answered != nil, "", "answered")
	c.present(raw.Questions != nil, "", "questions")
	q := Questions{Answered: deref(raw.Answered), Questions: deref(raw.Questions)}
	for i, a := range q.Answered {
		at := fmt.Sprintf("answered[%d]", i)
		c.present(a.Question != "", at, "question")
		c.present(a.Answer != "", at, "answer")
		c.present(a.Source != "", at, "source")
	}
	for i, x := range q.Questions {
		at := fmt.Sprintf("questions[%d]", i)
		c.present(x.ID != "", at, "id")
		c.present(x.Question != "", at, "question")
		c.present(x.Owner != "", at, "owner")
		c.must(len(x.Options) >= 2, at, `"options" needs at least two`)
		c.must(x.Recommended >= 1 && x.Recommended <= len(x.Options), at, `"recommended" must name one of the options, counting from 1`)
		c.known(at, x.Clauses)
		c.must(!strings.ContainsFunc(x.TrackerKey, unicode.IsSpace), at, `"tracker_key" must be one ticket key, such as PROJ-123`)
	}
	return q, c.err()
}

// ReadDraft reads and checks draft's output: the tickets, and a ledger
// marking clauses, each at most once. A clause the ledger leaves out is not
// malformed: Coverage keeps it as uncarried, and intake waits on it.
func ReadDraft(dir string, clauses []IndexedClause) (Drafts, Ledger, error) {
	var rawD struct {
		Tickets *[]DraftTicket `json:"tickets"`
	}
	var rawL struct {
		Clauses *[]LedgerEntry `json:"clauses"`
	}
	if err := errors.Join(readJSON(dir, DraftsFile, &rawD), readJSON(dir, LedgerFile, &rawL)); err != nil {
		return Drafts{}, Ledger{}, err
	}
	d, l := Drafts{Tickets: deref(rawD.Tickets)}, Ledger{Clauses: deref(rawL.Clauses)}
	ids := clauseIDs(clauses)
	dc := checker{file: DraftsFile, clauses: ids}
	dc.present(rawD.Tickets != nil && len(d.Tickets) > 0, "", "tickets")
	checkTickets(&dc, d.Tickets)
	lc := checker{file: LedgerFile, clauses: ids}
	lc.present(rawL.Clauses != nil, "", "clauses")
	checkLedger(&lc, l.Clauses, d.Tickets)
	return d, l, errors.Join(dc.err(), lc.err())
}

// checkTickets checks each draft.
func checkTickets(c *checker, ts []DraftTicket) {
	var ids []string
	for i, t := range ts {
		at := fmt.Sprintf("tickets[%d]", i)
		c.present(t.ID != "", at, "id")
		c.must(!slices.Contains(ids, t.ID), at, fmt.Sprintf("ticket id %q twice", t.ID))
		ids = append(ids, t.ID)
		c.present(t.Title != "", at, "title")
		c.must(t.Kind == KindFoundation || t.Kind == KindConsumer, at, `"kind" must be foundation or consumer`)
		c.present(t.Repo != "", at, "repo")
		c.must(slices.Contains(Sizes, t.Size), at, `"size" must be S, M or L`)
		c.present(len(t.Criteria) > 0, at, "criteria")
		c.present(len(t.Clauses) > 0, at, "clauses")
		c.known(at, t.Clauses)
	}
	for i, t := range ts {
		for _, dep := range t.DependsOn {
			c.must(slices.Contains(ids, dep), fmt.Sprintf("tickets[%d]", i), fmt.Sprintf("depends on unknown ticket %q", dep))
		}
	}
}

// checkLedger checks each entry. A carried entry names tickets that cite
// its clause, so the ledger and the drafts cannot disagree on who carries it.
func checkLedger(c *checker, es []LedgerEntry, tickets []DraftTicket) {
	var seen []string
	for i, e := range es {
		at := fmt.Sprintf("clauses[%d]", i)
		c.present(e.Clause != "", at, "clause")
		c.known(at, []string{e.Clause})
		c.must(!slices.Contains(seen, e.Clause), at, fmt.Sprintf("clause %q twice", e.Clause))
		seen = append(seen, e.Clause)
		switch e.Status {
		case Carried:
			c.must(len(e.Tickets) > 0, at, `carried but no "tickets"`)
			for _, t := range e.Tickets {
				i := slices.IndexFunc(tickets, func(d DraftTicket) bool { return d.ID == t })
				c.must(i >= 0, at, fmt.Sprintf("unknown ticket %q", t))
				c.must(i < 0 || slices.Contains(tickets[i].Clauses, e.Clause), at, fmt.Sprintf("ticket %q does not cite it", t))
			}
		case NothingToBuild, Deferred:
			c.present(e.Reason != "", at, "reason")
		default:
			c.must(false, at, `"status" must be carried, nothing_to_build or deferred`)
		}
	}
}

func readJSON(dir, name string, v any) error {
	data, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // afm made the directory
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrMalformed, name, err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrMalformed, name, err)
	}
	return nil
}

// checker gathers every way one file breaks the contract.
type checker struct {
	file    string
	clauses []string
	errs    []error
}

func (c *checker) must(ok bool, at, what string) {
	if ok {
		return
	}
	if at != "" {
		what = at + ": " + what
	}
	c.errs = append(c.errs, fmt.Errorf("%w: %s: %s", ErrMalformed, c.file, what))
}

func (c *checker) present(ok bool, at, field string) {
	c.must(ok, at, fmt.Sprintf("no %q", field))
}

func (c *checker) known(at string, ids []string) {
	for _, id := range ids {
		c.must(slices.Contains(c.clauses, id), at, fmt.Sprintf("unknown clause %q", id))
	}
}

func (c *checker) err() error { return errors.Join(c.errs...) }

func clauseIDs(cs []IndexedClause) []string {
	ids := make([]string, len(cs))
	for i, c := range cs {
		ids[i] = c.ID
	}
	return ids
}

func deref[T any](p *[]T) []T {
	if p == nil {
		return nil
	}
	return *p
}
