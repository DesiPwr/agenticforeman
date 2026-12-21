package hub

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

type ciLogArgs struct {
	Check  string `json:"check"`
	From   int    `json:"from"`
	To     int    `json:"to"`
	Search string `json:"search"`
}

// ciLogOut is part of a failed check's log, each line numbered as the fix
// prompt numbers them. Lines is how many the whole log has.
type ciLogOut struct {
	Check string `json:"check"`
	PR    int    `json:"pr"`
	Head  string `json:"head"`
	Lines int    `json:"lines"`
	Text  string `json:"text"`
	Note  string `json:"note,omitempty"`
}

// How much of a log one call returns: ciLogLines lines, each cut at
// ciLogLine bytes, and searchAround lines either side of each match.
const (
	ciLogLines   = 200
	ciLogLine    = 1000
	searchAround = 2
)

// ciLog reads part of a failed check's log on the builder's own pull
// request, from the logs afm kept for its last CI fix round: the builder
// needs no gh access, and cannot read another ticket's checks.
func ciLog(ctx context.Context, s *Server, a ciLogArgs) (any, error) {
	if s.id.Ticket == "" {
		return nil, errors.New("you are not working on a ticket")
	}
	if err := need("check", a.Check); err != nil {
		return nil, err
	}
	l, err := s.st.CILog(ctx, s.id.Ticket, a.Check)
	if errors.Is(err, store.ErrNotFound) {
		return nil, s.notOnYourPR(ctx, a.Check)
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	lines := strings.Split(l.Log, "\n")
	out := ciLogOut{Check: l.Check, PR: l.PR, Head: l.Head, Lines: len(lines)}
	if a.Search != "" {
		return searchLog(out, lines, a.Search)
	}
	from, to := a.From, a.To
	if from <= 0 && to <= 0 {
		from = len(lines) - ciLogLines + 1
	}
	from, to = max(from, 1), min(cmpOr(to, len(lines)), len(lines))
	if from > to {
		return nil, fmt.Errorf("lines %d to %d are not in the log, which has %d lines", a.From, a.To, len(lines))
	}
	if to-from+1 > ciLogLines {
		out.Note = fmt.Sprintf("%d lines at most are returned at a time: ask again from line %d", ciLogLines, from+ciLogLines)
		to = from + ciLogLines - 1
	}
	out.Text = numberLines(lines, from, to)
	return out, nil
}

func cmpOr(v, fallback int) int {
	if v > 0 {
		return v
	}
	return fallback
}

// searchLog returns the lines holding text, with a few either side of each.
func searchLog(out ciLogOut, lines []string, text string) (any, error) {
	var parts []string
	next, n := 0, 0
	for i, l := range lines {
		if !strings.Contains(l, text) || i < next {
			continue
		}
		from, to := max(i-searchAround, next), min(i+searchAround, len(lines)-1)
		if len(parts) > 0 && from > next {
			parts = append(parts, "...")
		}
		parts = append(parts, numberLines(lines, from+1, to+1))
		next, n = to+1, n+to-from+1
		if n >= ciLogLines {
			out.Note = fmt.Sprintf("more lines match after line %d: ask for a range, or search for something narrower", to+1)
			break
		}
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("no line of %s's log holds %q", out.Check, text)
	}
	out.Text = strings.Join(parts, "\n")
	return out, nil
}

// numberLines are lines from to to, counted from 1, each with its number.
func numberLines(lines []string, from, to int) string {
	var b strings.Builder
	for n := from; n <= to; n++ {
		l := lines[n-1]
		if len(l) > ciLogLine {
			l = strings.ToValidUTF8(l[:ciLogLine], "") + " [afm cut the rest of this line]"
		}
		if n > from {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%d: %s", n, l)
	}
	return b.String()
}

// notOnYourPR says a check is not one whose log afm kept for the builder's
// pull request, and which ones are.
func (s *Server) notOnYourPR(ctx context.Context, check string) error {
	names, err := s.st.CILogChecks(ctx, s.id.Ticket)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	if len(names) == 0 {
		return fmt.Errorf("%q is not a failed check on your pull request: afm keeps the logs of the checks a CI fix round sends you, and has none for %s", check, s.id.Ticket)
	}
	return fmt.Errorf("%q is not a failed check on your pull request: afm has the logs of %s", check, strings.Join(names, ", "))
}
