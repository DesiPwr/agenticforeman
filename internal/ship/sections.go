package ship

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Section is a named section of a pull request's description a builder
// wrote, such as the follow-up tickets a requirements review asks for.
type Section struct {
	Heading  string
	Markdown string
}

// OwnHeadings are the sections afm writes itself. A builder's section of
// one of these names is left out: afm alone writes them.
var OwnHeadings = []string{"Summary", "Acceptance criteria", "Checked at the CI step", "Tooling changes"}

// IsOwnHeading reports whether heading names one of afm's own sections.
func IsOwnHeading(heading string) bool {
	return slices.ContainsFunc(OwnHeadings, func(h string) bool { return strings.EqualFold(h, strings.TrimSpace(heading)) })
}

// BodyEditor is the part of the code host that rewrites a pull request's
// description. *github.Client is one.
type BodyEditor interface {
	Pull(ctx context.Context, number int) (github.Pull, error)
	EditBody(ctx context.Context, number int, body string) error
}

// writeSections sets summary, when there is one, and the builder's sections
// in the open pull request's description, keeping the rest, so it says what
// the review gate was shown. Failing to is warned of and the push
// stands: the code is what CI judges first.
func (p *Publisher) writeSections(ctx context.Context, key string, pr int, summary string, sections []Section) {
	summary = strings.TrimSpace(summary)
	if len(sections) == 0 && summary == "" {
		return
	}
	h, ok := p.host.(BodyEditor)
	if !ok {
		p.warn(ctx, key, fmt.Sprintf("this code host cannot edit pull request descriptions, so the builder's sections are not on pull request #%d", pr))
		return
	}
	pull, err := h.Pull(ctx, pr)
	if err != nil {
		p.warn(ctx, key, fmt.Sprintf("could not read pull request #%d to write the builder's sections: %v", pr, err))
		return
	}
	body := pull.Body
	if summary != "" {
		body = withSummary(body, summary)
	}
	body = WithSections(body, sections)
	if body == pull.Body {
		return
	}
	if err := h.EditBody(ctx, pr, body); err != nil {
		p.warn(ctx, key, fmt.Sprintf("could not write the builder's sections into pull request #%d: %v", pr, err))
		return
	}
	if err := checkRepeats(ctx, h, pr); err != nil {
		p.warn(ctx, key, fmt.Sprintf("pull request #%d after writing the builder's sections: %v", pr, err))
	}
}

// criteriaHeading is afm's own section the ticket's criteria go under.
const criteriaHeading = "Acceptance criteria"

// summaryHeading is afm's own section the builder's summary goes under.
const summaryHeading = "Summary"

// withSummary is body with its summary set to summary. afm writes its own
// sections that go with the summary (CI step, tooling, waived findings)
// after it and before the criteria, so the summary runs up to the criteria
// heading; without one, up to the next heading. A body with no summary
// gets one before its criteria, or at the top.
func withSummary(body, summary string) string {
	block := []string{"## " + summaryHeading, "", strings.TrimSpace(summary)}
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	if strings.TrimSpace(body) == "" {
		return strings.Join(block, "\n") + "\n"
	}
	isSummary := func(l string) bool { return isHeading(l, summaryHeading) }
	isCriteria := func(l string) bool { return isHeading(l, criteriaHeading) }
	start := slices.IndexFunc(lines, isSummary)
	if start < 0 {
		start = max(slices.IndexFunc(lines, isCriteria), 0)
		return strings.Join(slices.Concat(lines[:start], block, []string{""}, lines[start:]), "\n") + "\n"
	}
	end := slices.IndexFunc(lines[start+1:], isCriteria)
	if end < 0 {
		end = sectionEnd(lines, start)
	} else {
		end += start + 1
	}
	if end < len(lines) {
		block = append(block, "")
	}
	return strings.Join(slices.Concat(lines[:start], block, lines[end:]), "\n") + "\n"
}

// Describe sets the open pull request's description to the ticket as it is
// now, without a push: its acceptance criteria where the description has
// that section, and the builder's sections, keeping the rest. changed says
// whether it was edited; an edit after which a heading still repeats is
// changed with an error naming the headings.
func (p *Publisher) Describe(ctx context.Context, t Ticket, pr int, sections []Section) (bool, error) {
	h, ok := p.host.(BodyEditor)
	if !ok {
		return false, errors.New("describe: this code host cannot edit pull request descriptions")
	}
	pull, err := h.Pull(ctx, pr)
	if err != nil {
		return false, fmt.Errorf("describe pull request #%d: %w", pr, err)
	}
	body := WithSections(withCriteria(pull.Body, tracker.Criteria(t.Description)), sections)
	if body == pull.Body {
		return false, nil
	}
	if err := h.EditBody(ctx, pr, body); err != nil {
		return false, fmt.Errorf("describe pull request #%d: %w", pr, err)
	}
	if err := checkRepeats(ctx, h, pr); err != nil {
		return true, fmt.Errorf("describe pull request #%d: %w", pr, err)
	}
	return true, nil
}

// withCriteria is body with its acceptance criteria section set to
// criteria. A body without that section, or one whose criteria differ
// only in spacing, is returned as it is.
func withCriteria(body, criteria string) string {
	text, ok := sectionText(body, criteriaHeading)
	if !ok || criteria == "" || squash(text) == squash(criteria) {
		return body
	}
	return withSection(body, Section{Heading: criteriaHeading, Markdown: criteria})
}

// sectionText is the text under body's level-two heading, up to the next
// heading of level one or two.
func sectionText(body, heading string) (string, bool) {
	lines := strings.Split(body, "\n")
	start := slices.IndexFunc(lines, func(l string) bool { return isHeading(l, heading) })
	if start < 0 {
		return "", false
	}
	var out []string
	for _, l := range lines[start+1:] {
		if strings.HasPrefix(l, "# ") || strings.HasPrefix(l, "## ") {
			break
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n"), true
}

// squash is text without its blank lines and outer spaces, to compare.
func squash(text string) string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// WithSections is body with each section set: one under the same level-two
// heading, whatever its case, is replaced up to the next heading of level
// one or two; any other is added at the end. Sections of afm's own
// headings are left out.
func WithSections(body string, sections []Section) string {
	for _, s := range sections {
		if IsOwnHeading(s.Heading) || strings.TrimSpace(s.Heading) == "" {
			continue
		}
		body = withSection(body, s)
	}
	return body
}

// withSection is body with s written once: where its heading first is, with
// every later copy taken out, as stale copies contradict the current one
// ; at the end when body has none.
func withSection(body string, s Section) string {
	block := []string{"## " + strings.TrimSpace(s.Heading), "", strings.TrimSpace(s.Markdown)}
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	start := slices.IndexFunc(lines, func(l string) bool { return isHeading(l, s.Heading) })
	if start < 0 {
		if strings.TrimSpace(body) == "" {
			return strings.Join(block, "\n") + "\n"
		}
		return strings.Join(slices.Concat(lines, []string{""}, block), "\n") + "\n"
	}
	rest := withoutSection(lines[sectionEnd(lines, start):], s.Heading)
	if len(rest) > 0 {
		block = append(block, "")
	}
	return strings.Join(slices.Concat(lines[:start], block, rest), "\n") + "\n"
}

// withoutSection is lines with every section under heading taken out, and
// the blank lines that ended each.
func withoutSection(lines []string, heading string) []string {
	var out []string
	for i := 0; i < len(lines); {
		if !isHeading(lines[i], heading) {
			out = append(out, lines[i])
			i++
			continue
		}
		i = sectionEnd(lines, i)
		for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
			out = out[:len(out)-1]
		}
		if len(out) > 0 && i < len(lines) {
			out = append(out, "")
		}
	}
	return out
}

// sectionEnd is the index of the first heading of level one or two after
// the one at start, or len(lines).
func sectionEnd(lines []string, start int) int {
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "# ") || strings.HasPrefix(lines[i], "## ") {
			return i
		}
	}
	return len(lines)
}

// RepeatedHeadings are the level-two headings body holds more than once,
// whatever their case, each named as first written, in the order first
// seen.
func RepeatedHeadings(body string) []string {
	seen := map[string]int{}
	var order []string
	for _, l := range strings.Split(body, "\n") {
		h, ok := strings.CutPrefix(l, "## ")
		if !ok {
			continue
		}
		h = strings.TrimSpace(h)
		k := strings.ToLower(h)
		if seen[k] == 0 {
			order = append(order, h)
		}
		seen[k]++
	}
	var out []string
	for _, h := range order {
		if seen[strings.ToLower(h)] > 1 {
			out = append(out, h)
		}
	}
	return out
}

// repeatedError says which headings body still repeats, or is nil.
func repeatedError(body string) error {
	r := RepeatedHeadings(body)
	if len(r) == 0 {
		return nil
	}
	q := make([]string, len(r))
	for i, h := range r {
		q[i] = fmt.Sprintf("%q", h)
	}
	return fmt.Errorf("its description repeats the headings %s; set each with pr_section to keep one copy", strings.Join(q, ", "))
}

// checkRepeats reads pull request pr back after an edit and says which
// headings it still repeats: what GitHub holds is what a review reads.
func checkRepeats(ctx context.Context, h BodyEditor, pr int) error {
	pull, err := h.Pull(ctx, pr)
	if err != nil {
		return fmt.Errorf("read pull request #%d back: %w", pr, err)
	}
	return repeatedError(pull.Body)
}

// isHeading reports whether line is the level-two heading named heading.
func isHeading(line, heading string) bool {
	h, ok := strings.CutPrefix(line, "## ")
	return ok && strings.EqualFold(strings.TrimSpace(h), strings.TrimSpace(heading))
}
