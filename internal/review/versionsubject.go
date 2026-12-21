package review

import "regexp"

// A gate that cannot confirm a document's latest version, its pinned copy
// being older, words that gap from scratch each round: "the requirements
// repo's latest requirements version could not be read", then "comparison
// against requirements v0.23", then "whether requirements v0.22 or v0.23 is
// the latest". They share almost no words but one thing whose version is in
// question, so an allowance about a thing's latest version matches a later
// item about that thing's version, however it is worded.

// versionNumber is a version or a commit, such as "v0.23" or "4c7e2a1".
var versionNumber = regexp.MustCompile(`^(v?\d+(\.\d+)+|[0-9a-f]{7,40})$`)

// versionNouns stand after the thing whose version they are.
var versionNouns = map[string]bool{"version": true, "versions": true, "copy": true, "revision": true, "commit": true}

// latestWords stand before the thing whose newest version they mean, or
// after its possessor: "the latest requirements", "the repo's latest copy".
var latestWords = map[string]bool{"latest": true, "newest": true}

// freshWords say an item is about whether a version is the newest, which an
// allowance must be for a later item to match it by version: two items that
// only name a version, such as "the tests under python 3.12" and "the lint
// under python 3.11", are about different checks.
var freshWords = map[string]bool{
	"latest": true, "newest": true, "pinned": true, "older": true, "newer": true, "outdated": true, "stale": true,
	"predates": true,
}

// containerWords hold some thing's versions but say nothing of which thing,
// so the word before one stands for it: "the requirements repo at 9b1e0d4"
// is about requirements, and "the repo at abc1234" names no subject at all,
// or any check on any repo would match.
var containerWords = map[string]bool{
	"repo": true, "repos": true, "repository": true, "branch": true, "checkout": true, "clone": true, "tree": true,
	"head": true, "main": true,
}

// notVersioned are words beside a version that are not what it is of.
var notVersioned = map[string]bool{
	"pinned": true, "older": true, "newer": true, "against": true, "whether": true, "comparison": true,
	"compared": true, "only": true, "s": true,
}

// sameVersioned says whether item is about the version of a thing a's item
// or entry says it could not confirm the newest version of.
func sameVersioned(item string, a Allowance) bool {
	later := versionedSubjects(item)
	for _, earlier := range []string{a.Item, a.Entry} {
		if !aboutFreshness(earlier) {
			continue
		}
		for w := range versionedSubjects(earlier) {
			if later[w] {
				return true
			}
		}
	}
	return false
}

// aboutFreshness says whether s asks if a version is the newest.
func aboutFreshness(s string) bool {
	for _, w := range rawWords(withoutAsides(s)) {
		if freshWords[w] {
			return true
		}
	}
	return false
}

// versionedSubjects are the things whose version s names, stemmed: the word
// before a version, a commit or a version noun, and the word after "latest"
// or the possessor before it. Asides say why, so they do not count.
func versionedSubjects(s string) map[string]bool {
	ws := rawWords(withoutAsides(s))
	out := map[string]bool{}
	add := func(i int) {
		if w, ok := subjectAt(ws, i); ok {
			out[w] = true
		}
	}
	for i, w := range ws {
		switch {
		case latestWords[w]:
			add(i + 1)
			if i >= 2 && ws[i-1] == "s" {
				add(i - 2)
			}
		case versionNumber.MatchString(w), versionNouns[w]:
			add(i - 1)
		}
	}
	return out
}

// subjectAt is the subject ws[i] names, stemmed, if any: a container word
// stands for the word before it, and a word that only says something of a
// version is none.
func subjectAt(ws []string, i int) (string, bool) {
	if i >= 0 && i < len(ws) && containerWords[ws[i]] {
		i--
	}
	if i < 0 || i >= len(ws) {
		return "", false
	}
	w := ws[i]
	if versionNumber.MatchString(w) || versionNouns[w] || latestWords[w] || containerWords[w] || notVersioned[w] || gapWords[w] || kindWords[w] {
		return "", false
	}
	return stem(dropExt(w)), true
}
