package intake

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// NotCarried is a clause no draft or ticket carries and nobody marked
// nothing to build or deferred. It is never written by a stage: it is what
// is left, and intake does not move on while any clause has it.
const NotCarried = "uncarried"

// ErrUncarried is a ledger with a clause still uncarried.
var ErrUncarried = errors.New("clauses not carried")

// Sizes a draft may have, as the architect sizes tickets.
var Sizes = []string{"S", "M", "L"}

// Flag is a draft whose criterion keeps behaviour unchanged where a clause
// it cites changes it: the way a requirement gets cited and still undone.
// Why says what the criterion keeps as it is.
type Flag struct {
	Draft     string `json:"draft"`
	Criterion string `json:"criterion"`
	Clause    string `json:"clause"`
	Why       string `json:"why"`
}

// Row is one clause in the ledger: the drafts and tracker tickets carrying
// it, or the reason none does, and any drafts flagged against it.
type Row struct {
	Clause  string
	Status  string
	Drafts  []string
	Tickets []string
	Reason  string
	Flags   []Flag
}

// Coverage is the ledger of clauses, in their order. A clause is carried
// by every draft citing it and every tracker ticket a carried mark names;
// else it is as marked nothing to build or deferred, with a reason; else
// uncarried. A mark without a reason counts for nothing, and carrying wins
// over a mark, since a ticket building the clause settles it.
func Coverage(clauses []IndexedClause, drafts []DraftTicket, marks []LedgerEntry) []Row {
	rows := make([]Row, len(clauses))
	at := make(map[string]int, len(clauses))
	for i, c := range clauses {
		at[c.ID] = i
		rows[i] = Row{Clause: c.ID, Status: NotCarried}
	}
	for _, m := range marks {
		if i, ok := at[m.Clause]; ok {
			mark(&rows[i], m)
		}
	}
	for _, d := range drafts {
		for _, id := range d.Clauses {
			if i, ok := at[id]; ok {
				rows[i].Drafts = append(rows[i].Drafts, d.ID)
				rows[i].Flags = append(rows[i].Flags, flags(d, clauses[i])...)
			}
		}
	}
	for i := range rows {
		if len(rows[i].Drafts) > 0 || len(rows[i].Tickets) > 0 {
			rows[i].Status, rows[i].Reason = Carried, ""
		}
	}
	return rows
}

// mark applies one ledger entry to its row: a carried entry adds its
// tickets; nothing to build or deferred counts only with a reason.
func mark(r *Row, m LedgerEntry) {
	switch {
	case m.Status == Carried:
		r.Tickets = append(r.Tickets, m.Tickets...)
	case (m.Status == NothingToBuild || m.Status == Deferred) && strings.TrimSpace(m.Reason) != "":
		r.Status, r.Reason = m.Status, m.Reason
	}
}

// flags are d's criteria that keep as it is what clause changes.
func flags(d DraftTicket, clause IndexedClause) []Flag {
	var out []Flag
	for _, c := range d.Criteria {
		if subject := keepsUnchanged(c, clause.Text); subject != "" {
			out = append(out, Flag{Draft: d.ID, Criterion: c, Clause: clause.ID,
				Why: fmt.Sprintf("the criterion keeps %q as it is, where the clause changes it", subject)})
		}
	}
	return out
}

var (
	// keepPhrase is a subject said to stay as it is: "stays unchanged",
	// "remains the same", "works as today", or a trailing ", unchanged".
	// "No change" is left out: Modify criteria use it for the outcome they
	// build ("refused with no change on any line"), not for keeping a
	// subject.
	keepPhrase = regexp.MustCompile(`(?i)\s+(?:stays?|remains?|is|are|keeps?|kept|left|works?|behaves?)\s+` +
		`(?:unchanged|the same|as (?:it is |they are )?today|as before|as is)\b|,\s*unchanged\s*(?:[.;,]|$)`)
	clauseBreak = regexp.MustCompile(`[,;:.]`)
	word        = regexp.MustCompile(`[a-z0-9]+`)
)

// keepsUnchanged is the subject a criterion keeps as it is, when that
// subject is what the clause talks of (they share a content word), else
// "". A cited clause states behaviour to build, so keeping its subject as
// it is undoes it. Only the words the phrase is said of count, the part of
// the criterion just before it, so a criterion that merely mentions the
// clause's subject elsewhere is not flagged.
func keepsUnchanged(criterion, clause string) string {
	in := contentWords(clause)
	for _, m := range keepPhrase.FindAllStringIndex(criterion, -1) {
		subject := criterion[:m[0]]
		if breaks := clauseBreak.FindAllStringIndex(subject, -1); len(breaks) > 0 {
			subject = subject[breaks[len(breaks)-1][1]:]
		}
		subject = strings.TrimSpace(subject)
		if slices.ContainsFunc(contentWords(subject), func(w string) bool { return slices.Contains(in, w) }) {
			return subject
		}
	}
	return ""
}

// contentWords are the lower-case words of s long enough to carry meaning,
// with a plural s dropped so "installer" meets "installers".
func contentWords(s string) []string {
	var out []string
	for _, w := range word.FindAllString(strings.ToLower(s), -1) {
		if len(w) < 4 || stopWords[w] {
			continue
		}
		out = append(out, strings.TrimSuffix(w, "s"))
	}
	return out
}

var stopWords = map[string]bool{
	"unchanged": true, "same": true, "stay": true, "stays": true, "remain": true, "remains": true,
	"change": true, "today": true, "before": true, "with": true, "that": true, "this": true,
	"their": true, "they": true, "them": true, "from": true, "have": true, "will": true,
	"must": true, "shall": true, "should": true, "when": true, "where": true, "keep": true,
	"keeps": true, "like": true, "else": true, "every": true, "each": true, "into": true,
}

// Uncarried lists the clauses of rows still uncarried.
func Uncarried(rows []Row) []string {
	return clausesWhere(rows, func(r Row) bool { return r.Status == NotCarried })
}

// Flagged lists the clauses a draft's "unchanged" criterion contradicts.
func Flagged(rows []Row) []string {
	return clausesWhere(rows, func(r Row) bool { return len(r.Flags) > 0 })
}

func clausesWhere(rows []Row, keep func(Row) bool) []string {
	var out []string
	for _, r := range rows {
		if keep(r) {
			out = append(out, r.Clause)
		}
	}
	return out
}

// CheckCoverage is nil when no clause is uncarried, else an error wrapping
// ErrUncarried that lists them.
func CheckCoverage(rows []Row) error {
	u := Uncarried(rows)
	if len(u) == 0 {
		return nil
	}
	return fmt.Errorf("%d %w: %s; carry each in a draft, or mark it nothing to build or deferred with a reason",
		len(u), ErrUncarried, strings.Join(u, ", "))
}
