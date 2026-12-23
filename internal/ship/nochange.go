package ship

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// NoChange is Publish refusing a branch that differs from its base by no
// file: a pull request of it could never pass a check that needs a diff. It
// carries what the builder recorded, for the ticket, which is finished as a
// merged one is.
type NoChange struct {
	Branch  string
	Summary string   // the builder's report
	Commits []string // its commit messages, oldest first
}

func (n *NoChange) Error() string {
	return fmt.Sprintf("branch %s changes no file, so there is no pull request to open", n.Branch)
}

// maxRecord keeps the record within what a tracker takes in one comment.
const maxRecord = 60000

// RecordNoChange posts on the ticket what its builder recorded, saying no
// code changed.
func (p *Publisher) RecordNoChange(ctx context.Context, key string, n *NoChange) error {
	var b strings.Builder
	fmt.Fprintf(&b, "No code changed: this ticket's branch changes no file against %s, so afm opened no pull request.\n", p.cfg.Base)
	if summary := strings.TrimSpace(n.Summary); summary != "" {
		fmt.Fprintf(&b, "\n## What the builder reported\n\n%s\n", summary)
	}
	if len(n.Commits) > 0 {
		fmt.Fprintf(&b, "\n## Commit messages\n\n%s\n", strings.Join(n.Commits, "\n\n---\n\n"))
	}
	if err := p.tracker.Comment(ctx, key, truncate(b.String(), maxRecord)); err != nil {
		return fmt.Errorf("record %s, which changed no code: %w", key, err)
	}
	return nil
}

// truncate cuts s to at most n bytes on a rune boundary, saying it did.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	const cut = "\n\n(cut short)"
	end := n - len(cut)
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + cut
}

// unchanged returns a *NoChange for a branch that differs from the base by
// no file; nil when it has changes, or when nothing reads them.
func (p *Publisher) unchanged(ctx context.Context, w Work) error {
	if p.cfg.Unchanged == nil {
		return nil
	}
	commits, same, err := p.cfg.Unchanged(ctx, w.Dir, "HEAD")
	if err != nil {
		return err
	}
	if !same {
		return nil
	}
	return &NoChange{Branch: w.Branch, Summary: w.Summary, Commits: commits}
}
