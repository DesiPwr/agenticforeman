package review

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// Requested is one of the ticket's criteria an open ticket request would
// move off it, with the person's decision that settles it. While it is
// open, QA and review do not fail the ticket on that criterion.
type Requested struct {
	Decision  int64
	Criterion string
}

// requested reads the ticket's open requests now: a builder may file one
// during any round.
func (in Input) requested(ctx context.Context) []Requested {
	if in.Requested == nil {
		return nil
	}
	return in.Requested(ctx)
}

// setAside takes out the must-fix findings on a requested criterion, and
// returns the rest, those set aside, and the requests they wait on.
func setAside(fs []Finding, reqs []Requested) (kept, aside []Finding, waits []Requested) {
	for _, f := range fs {
		i := slices.IndexFunc(reqs, func(r Requested) bool { return OnCriterion(f.Summary, r.Criterion) })
		if f.Severity != MustFix || i < 0 {
			kept = append(kept, f)
			continue
		}
		aside = append(aside, f)
		if !slices.Contains(waits, reqs[i]) {
			waits = append(waits, reqs[i])
		}
	}
	return kept, aside, waits
}

// mergeWaits is a with b's requests it does not already hold.
func mergeWaits(a, b []Requested) []Requested {
	for _, r := range b {
		if !slices.Contains(a, r) {
			a = append(a, r)
		}
	}
	return a
}

// OnCriterion reports whether a finding's summary is about criterion: it
// quotes it, or names nearly all of its longer words. Case, punctuation and
// word order are set aside, since agents paraphrase.
func OnCriterion(summary, criterion string) bool {
	have, want := words(summary), words(criterion)
	if len(want) == 0 {
		return false
	}
	if strings.Contains(" "+strings.Join(have, " ")+" ", " "+strings.Join(want, " ")+" ") {
		return true
	}
	var long, found int
	for _, w := range want {
		if len(w) < 4 {
			continue
		}
		long++
		if slices.Contains(have, w) {
			found++
		}
	}
	return long >= 2 && found*5 >= long*4
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// requestedNote tells QA or the reviewer which criteria are under request,
// so a finding on one quotes it and afm can set it aside.
func requestedNote(reqs []Requested) string {
	if len(reqs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nA person is deciding whether to move these criteria off this ticket, as its builder asked. " +
		"If one is not met, still report it as a must-fix finding whose summary quotes the criterion word for word; " +
		"afm sets it aside until the person decides:\n\n")
	for _, r := range reqs {
		fmt.Fprintf(&b, "- %q (decision %d)\n", r.Criterion, r.Decision)
	}
	return b.String()
}

// writeWaiting says which decisions the ticket waits on, and the findings
// set aside for them.
func writeWaiting(b *strings.Builder, o Outcome) {
	ids := make([]string, len(o.Waiting))
	for i, w := range o.Waiting {
		ids[i] = fmt.Sprintf("decision %d (%q)", w.Decision, w.Criterion)
	}
	fmt.Fprintf(b, "Review waits after %d fix rounds on %s: a ticket request would move that criterion off this ticket.\n",
		o.Rounds, strings.Join(ids, ", "))
	b.WriteString("\nSet aside until the person decides:\n\n")
	writeFindings(b, o.Aside)
}
