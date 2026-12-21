package hub

import (
	"context"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

type prSectionArgs struct {
	Heading  string `json:"heading"`
	Markdown string `json:"markdown"`
}

type prSectionOut struct {
	Heading string `json:"heading"`
	Note    string `json:"note"`
}

// prSection keeps a section of the builder's ticket's pull request
// description, which afm writes on the next push. Builders cannot push or
// edit the pull request, so this is how one answers a check asking for
// description content. afm's own sections stay afm's.
func prSection(ctx context.Context, s *Server, a prSectionArgs) (any, error) {
	heading := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(a.Heading), "#"))
	if err := need("heading", heading, "markdown", strings.TrimSpace(a.Markdown)); err != nil {
		return nil, err
	}
	if s.id.Ticket == "" {
		return nil, fmt.Errorf("%w: only a builder on a ticket has a pull request", errRefused)
	}
	if ship.IsOwnHeading(heading) {
		return nil, fmt.Errorf("the %q section is one afm writes itself; choose another heading", heading)
	}
	if inner := sectionHeading(a.Markdown); inner != "" {
		return nil, fmt.Errorf("the text holds the heading %q, which starts a section of its own that a later write cannot replace; "+
			"set it with its own pr_section call, or use ### for a heading inside this section", inner)
	}
	err := s.st.SetPRSection(ctx, store.PRSection{RunID: s.id.RunID, TicketKey: s.id.Ticket, Heading: heading, Markdown: strings.TrimSpace(a.Markdown)})
	if err != nil {
		return nil, err //nolint:wrapcheck // dispatch adds the tool name
	}
	return prSectionOut{Heading: heading, Note: "afm writes it into your pull request's description after your turn, before or with its push, " +
		"replacing every copy of this heading and keeping afm's own sections; you need no gh pr edit"}, nil
}

// sectionHeading is the first heading of level one or two in markdown,
// without its marks, or "" when it has none.
func sectionHeading(markdown string) string {
	for _, l := range strings.Split(markdown, "\n") {
		if strings.HasPrefix(l, "# ") || strings.HasPrefix(l, "## ") {
			return strings.TrimSpace(strings.TrimLeft(l, "#"))
		}
	}
	return ""
}
