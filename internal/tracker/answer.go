package tracker

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// AnswerPrefix starts a comment that answers a question ticket.
const AnswerPrefix = "Answer:"

// Comment is one comment on a ticket. Author is who wrote it, empty when the
// tracker does not say. At is when it was written, zero when the tracker
// does not say: a zero time is neither before nor after anything.
type Comment struct {
	Author string
	Body   string
	At     time.Time
}

// CommentLister reads a ticket's comments, oldest first. It is apart from
// Tracker so that a tracker which cannot read comments still builds; afm
// then reads answers to its questions only in afm.
type CommentLister interface {
	Comments(ctx context.Context, key string) ([]Comment, error)
}

// Activity is one entry of a ticket's history: a move to the status Moved,
// or, when Moved is empty, a comment.
type Activity struct {
	Moved   string
	Comment Comment
}

// HistoryReader reads a ticket's status moves and comments, oldest first,
// in the order they happened, whoever made them. afm reads it to tell a
// ticket QA failed since its last merge when it is planned. It is
// apart from Tracker because not every tracker can; one that cannot plans
// tickets as before. A tracker that has no history for it wraps
// ErrUnsupported.
type HistoryReader interface {
	History(ctx context.Context, key string) ([]Activity, error)
}

// AnswerOption reads a comment as an answer to a question with options: it
// starts "Answer:" and names one option, by its number ("Answer: 2",
// "Answer: option 2") or by its text. What follows the option is the note.
// It reports the option, 1-based, and false for a comment that is not an
// answer or names no option.
func AnswerOption(body string, options []string) (int, string, bool) {
	rest, ok := cutFoldPrefix(strings.TrimSpace(body), AnswerPrefix)
	if !ok {
		return 0, "", false
	}
	rest = strings.TrimSpace(rest)
	if n, note, ok := byNumber(rest, len(options)); ok {
		return n, note, true
	}
	for i, o := range options {
		if after, ok := cutFoldPrefix(rest, strings.TrimSpace(o)); ok && !startsWord(after) {
			return i + 1, trimNote(after), true
		}
	}
	return 0, "", false
}

// AnswerText reads a comment as an answer, whether or not it names an
// option: what follows "Answer:", and false for a comment that is not one.
func AnswerText(body string) (string, bool) {
	rest, ok := cutFoldPrefix(strings.TrimSpace(body), AnswerPrefix)
	return strings.TrimSpace(rest), ok
}

// byNumber reads an option number at the start of s, after an optional
// "option", and the note after it.
func byNumber(s string, count int) (int, string, bool) {
	if after, ok := cutFoldPrefix(s, "option"); ok {
		s = strings.TrimSpace(after)
	}
	end := strings.IndexFunc(s, func(r rune) bool { return !unicode.IsDigit(r) })
	if end < 0 {
		end = len(s)
	}
	n, err := strconv.Atoi(s[:end])
	if err != nil || n < 1 || n > count || startsWord(s[end:]) {
		return 0, "", false
	}
	return n, trimNote(s[end:]), true
}

// startsWord reports whether s goes straight on with a letter or digit, so
// the option named before it was only the start of a longer word.
func startsWord(s string) bool {
	return s != "" && (unicode.IsLetter(rune(s[0])) || unicode.IsDigit(rune(s[0])))
}

// trimNote drops the punctuation and space between an option and its note.
func trimNote(s string) string {
	return strings.TrimSpace(strings.TrimLeft(s, ".,:;)- \t\n"))
}

func cutFoldPrefix(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return "", false
	}
	return s[len(prefix):], true
}
