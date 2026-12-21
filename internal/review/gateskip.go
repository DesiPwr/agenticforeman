package review

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/DesiPwr/agenticforeman/internal/gatenotes"
)

// stackTestNote tells a gate reviewer to run the ticket's integration tests
// inside its stack, as the builder and QA do, rather than report them not
// run because the repo's own integration target cannot reach the stack.
const stackTestNote = "\nThe ticket's integration tests run inside its stack: run the ones the change touches through the hub's " +
	"stack_test tool, one test at a time with its package, rather than reporting the integration tests not run.\n"

// SkipSuggestion is a held not-run item, as the review wrote it, and the
// gate_may_skip entry that would have let the gate skip it.
type SkipSuggestion struct {
	Item  string
	Entry string
}

// Allowance is a not-run item a person let the gate skip for one ticket,
// by answering the decision afm filed when it held the ticket on it: the
// item as that round worded it, the entry afm suggested for it, and the
// decision. A later round's item that rewords it is skipped too.
type Allowance struct {
	Decision int64
	Item     string
	Entry    string
}

// AllowedSkip is a not-run item a round skipped under an earlier allowance:
// the item as this round worded it, the allowing decision, and the earlier
// round's wording it was matched against.
type AllowedSkip struct {
	Item     string `json:"item"`
	Decision int64  `json:"decision"`
	Earlier  string `json:"earlier"`
}

// sortNotRun splits a gate review's not-run items into those the pack's
// gate_may_skip, or an allowance a person gave for the ticket, lets it
// leave out and those that still hold the ticket. An item naming a
// gate_must_run entry always holds, even when gate_may_skip or an
// allowance names it too; a held item naming neither gets a suggested
// entry. An item the gate did not run only because it may not edit files
// is left to the builder's evidence first, and one naming no check, or only
// one in passed, the checks that passed on the reviewed head, is dropped.
// With none of them set the rest is left as it was read.
func sortNotRun(v gateVerdict, maySkip, mustRun []string, allowed []Allowance, passed []gatenotes.Check) gateVerdict {
	v = dropUnheld(leaveToEvidence(v, mustRun), mustRun, passed)
	if len(maySkip) == 0 && len(mustRun) == 0 && len(allowed) == 0 {
		return v
	}
	var held, skipped []string
	for _, item := range v.notRun {
		must, may := names(item, mustRun), names(item, maySkip)
		if must {
			held = append(held, item)
			continue
		}
		if may {
			skipped = append(skipped, item)
			continue
		}
		if a, ok := allowedBy(item, allowed); ok {
			skipped = append(skipped, item)
			v.allowed = append(v.allowed, AllowedSkip{Item: item, Decision: a.Decision, Earlier: a.Item})
			continue
		}
		held = append(held, item)
		v.suggested = append(v.suggested, SkipSuggestion{Item: item, Entry: suggestEntry(item)})
	}
	v.incomplete, v.skipped = strings.Join(held, "; "), strings.Join(skipped, "; ")
	return v
}

// allowedBy is the first allowance item rewords, if any.
func allowedBy(item string, allowed []Allowance) (Allowance, bool) {
	for _, a := range allowed {
		if rewords(item, a) {
			return a, true
		}
	}
	return Allowance{}, false
}

// rewords says whether item is a's gap worded again: it names a's entry,
// as a pack entry is named, or it shares most of its significant words
// with a's item or entry. A gate words one unrunnable check differently
// each round ("not listed in the store", then "no S3 listing"), so exact
// words are not required; but two of every three words, of the longer
// wording, must be shared, so "integration tests for the web UI" is not
// "integration tests for the API".
func rewords(item string, a Allowance) bool {
	if a.Entry != "" && names(item, []string{a.Entry}) {
		return true
	}
	have := gapSet(withoutAsides(item))
	for _, earlier := range []string{a.Item, a.Entry} {
		want := gapSet(withoutAsides(earlier))
		shared := 0
		for w := range want {
			if have[w] {
				shared++
			}
		}
		if shared >= 2 && 3*shared >= 2*max(len(have), len(want)) {
			return true
		}
	}
	return sameSubject(item, a) || sameVersioned(item, a)
}

// sameSubject says whether item names the check a allowed, or a part of
// it: every word of a's subject, in its item or its entry, is in item's
// subject. A subject is the words outside asides that say which check,
// not that it was not run or how much of it, so "the local unit pytest
// selection" names "the Unit Tests gate" though no word of its entry
// carries over. The earlier subject must be covered,
// not the later one, so a broader check is held: "the new stack tests"
// is not "the 20 runs in a row criterion" (each new stack test 20 times),
// and an aside, which says why rather than what, never counts. Two words
// of the earlier subject are needed, so one such as "unit" is not enough.
func sameSubject(item string, a Allowance) bool {
	later := subjectWords(subjectText(item))
	for _, earlier := range []string{a.Item, a.Entry} {
		want := subjectWords(subjectText(earlier))
		if len(want) >= 2 && covers(later, want) {
			return true
		}
	}
	return false
}

// subjectText is the part of a not-run item that names its check: without
// its asides, and before a colon that begins an account of what was run
// instead ("the 20-runs-in-a-row criterion: 3 sequential stack runs here
// plus 3 in round 1, not 20"), which says why, as an
// aside does. With nothing before the colon, all of it is kept.
func subjectText(item string) string {
	s := withoutAsides(item)
	if head, _, ok := strings.Cut(s, ": "); ok && strings.TrimSpace(head) != "" {
		return head
	}
	return s
}

// covers says whether have holds every word of want.
func covers(have, want map[string]bool) bool {
	for w := range want {
		if !have[w] {
			return false
		}
	}
	return true
}

// subjectWords are s's significant words, stemmed, without those that only
// say a check was not run or how much of it, each once. A hyphenated phrase
// of three or more words, such as "20-runs-in-a-row", is read as its words
// instead, so it is the phrase spaced out; a two-word name such as make's
// "test-integration" stays one word, so it is not "make test". A test
// runner named for tests, such as pytest, names tests too.
func subjectWords(s string) map[string]bool {
	out := map[string]bool{}
	add := func(w string) {
		if gapWords[w] || kindWords[w] || stopWords[w] {
			return
		}
		w = stem(dropExt(w))
		out[w] = true
		if strings.HasSuffix(w, "test") {
			out["test"] = true
		}
	}
	for _, w := range rawWords(s) {
		parts := strings.Split(w, "-")
		if len(parts) < 3 {
			add(w)
			continue
		}
		for _, p := range parts {
			add(p)
		}
	}
	return out
}

// kindWords say what kind of check, or how much of it, a gap is about
// rather than which check, so a subject leaves them out: "the full Unit
// Tests pytest step" and "the local unit pytest selection" are both about
// unit pytest.
var kindWords = map[string]bool{
	"criterion": true, "criteria": true, "check": true, "checks": true, "step": true, "steps": true, "gate": true,
	"job": true, "suite": true, "full": true, "whole": true, "entire": true, "local": true, "partial": true,
	"selection": true, "subset": true, "rerun": true, "once": true, "verified": true, "checked": true,
}

// gapSet is s's significant words, stemmed, without those that only say a
// check was not run, each once.
func gapSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range rawWords(s) {
		if !gapWords[w] {
			out[stem(dropExt(w))] = true
		}
	}
	return out
}

// names says whether item holds every significant word of any of entries,
// in any order, so a review may word a gap freely: "round-memory write"
// names "the round-memory file was not written". A hyphenated word stays
// one word, so "make test" does not name "make test-integration". Words in
// a bracketed aside say why it was not run rather than what, so they do not
// count: "integration tests (make test-integration was not available)"
// does not name "make test".
func names(item string, entries []string) bool {
	have := gapTerms(withoutAsides(item))
	for _, e := range entries {
		want := gapTerms(e)
		if len(want) > 0 && !slices.ContainsFunc(want, func(w string) bool { return !slices.Contains(have, w) }) {
			return true
		}
	}
	return false
}

// mdLink is a Markdown link, read as its text, as a pack entry pasted from
// a rendered ticket can be: "[tickets.py](<http://tickets.py>)" is "tickets.py".
var mdLink = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)

// stopWords carry no meaning in a gap, so neither side needs them.
var stopWords = map[string]bool{
	"a": true, "an": true, "the": true, "of": true, "to": true, "and": true, "or": true, "not": true, "no": true,
	"is": true, "are": true, "was": true, "were": true, "be": true, "been": true, "in": true, "on": true, "for": true,
	"with": true, "it": true, "its": true, "this": true, "that": true, "by": true, "as": true, "at": true,
	"could": true, "can": true, "did": true, "do": true, "does": true,
}

// gapTerms are s's significant words, stemmed, for matching.
func gapTerms(s string) []string {
	var out []string
	for _, w := range rawWords(s) {
		out = append(out, stem(dropExt(w)))
	}
	return out
}

// rawWords are s's significant words, lower case, without punctuation or
// backticks but with any file extension, as an operator would write them.
func rawWords(s string) []string {
	s = mdLink.ReplaceAllString(strings.ToLower(s), "$1")
	var out []string
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return !wordRune(r) && r != '.' }) {
		if w = strings.Trim(w, ".-_"); w != "" && !stopWords[dropExt(w)] {
			out = append(out, w)
		}
	}
	return out
}

// dropExt drops a file extension, so "tickets.py" is the word "tickets".
func dropExt(w string) string {
	i := strings.LastIndexByte(w, '.')
	if i <= 0 || len(w)-i-1 > 4 || strings.ContainsFunc(w[i+1:], func(r rune) bool { return !unicode.IsLetter(r) }) {
		return w
	}
	return w[:i]
}

// stem drops a common suffix, then a final e and a doubled final letter, so
// "write", "written" and "writes" are one word, as are "test" and "tests".
func stem(w string) string {
	for _, suf := range []string{"ing", "ed", "en", "s"} {
		if len(w)-len(suf) >= 2 && strings.HasSuffix(w, suf) {
			w = w[:len(w)-len(suf)]
			break
		}
	}
	if len(w) > 2 && strings.HasSuffix(w, "e") {
		w = w[:len(w)-1]
	}
	if n := len(w); n > 2 && w[n-1] == w[n-2] && unicode.IsLetter(rune(w[n-1])) {
		w = w[:n-1]
	}
	return w
}

// aside is a bracketed aside in a not-run item, such as "(no DB)", which
// says why rather than what. A Markdown link is kept, as its text.
var aside = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]`)

// withoutAsides is item without its bracketed asides, or all of it when
// nothing is left outside them.
func withoutAsides(item string) string {
	rest := aside.ReplaceAllString(mdLink.ReplaceAllString(item, "$1"), " ")
	if strings.TrimSpace(rest) == "" {
		return item
	}
	return rest
}

// gapWords say that something was not run rather than what it was, so a
// suggested entry leaves them out and still matches other wordings.
var gapWords = map[string]bool{
	"run": true, "ran": true, "skipped": true, "refused": true, "available": true, "unavailable": true,
	"marker": true, "says": true,
}

// suggestEntry is a gate_may_skip entry that matches item: its significant
// words without asides or words that only say it was not run.
func suggestEntry(item string) string {
	var out []string
	for _, w := range rawWords(withoutAsides(item)) {
		if !gapWords[w] && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	if len(out) == 0 {
		return strings.TrimSpace(item)
	}
	return strings.Join(out, " ")
}

// wordRune is a rune that continues a word or a command name.
func wordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_'
}
