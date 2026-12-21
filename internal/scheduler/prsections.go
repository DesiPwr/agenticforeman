package scheduler

import (
	"context"
	"regexp"

	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// sectionStore reads the sections of its pull request's description a
// builder wrote with the hub's pr_section. *store.Store is one.
type sectionStore interface {
	PRSections(ctx context.Context, key string) ([]store.PRSection, error)
}

// prSections are the sections key's builder wrote, for the next push to
// set. A store that cannot be read gives none: the push still goes, and
// the next one tries again.
func (s *Scheduler) prSections(ctx context.Context, key string) []ship.Section {
	st, ok := s.d.Store.(sectionStore)
	if !ok {
		return nil
	}
	secs, err := st.PRSections(ctx, key)
	if err != nil {
		s.log.Warn("read the builder's pull request sections", "ticket", key, "err", err)
		return nil
	}
	out := make([]ship.Section, len(secs))
	for i, sec := range secs {
		out[i] = ship.Section{Heading: sec.Heading, Markdown: sec.Markdown}
	}
	return out
}

// asksForDescription matches a check's log or comment asking for content
// in the pull request's description, such as a requirements review.
var asksForDescription = regexp.MustCompile(`(?i)\b(pr|pull request)('s)? (description|body)\b`)

// prSectionHint tells a builder in a CI fix round how to answer a check
// asking for description content, which it cannot edit itself.
const prSectionHint = "\nA failed check asks for content in the pull request's description. You cannot edit the pull request, " +
	"but afm can: call the hub's pr_section tool with the heading and its Markdown, and afm writes that section after your turn, " +
	"replacing every copy of that heading and keeping its own sections. Cite tickets by their keys.\n"
