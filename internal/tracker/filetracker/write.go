package filetracker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Link records that from relates to to. "from blocks to" is kept on to, as
// blocked_by, since that is what decides whether to is ready; "related" is
// kept on from. A link that already exists, related ones on either ticket, is
// left as it is.
func (t *Tracker) Link(_ context.Context, from, to string, kind tracker.LinkKind) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.link(from, to, kind); err != nil {
		return fmt.Errorf("link %s %s %s: %w", from, kind, to, err)
	}
	return nil
}

func (t *Tracker) link(from, to string, kind tracker.LinkKind) error {
	if from == to {
		return errors.New("a ticket cannot link to itself")
	}
	src, err := t.read(from)
	if err != nil {
		return err
	}
	dst, err := t.read(to)
	if err != nil {
		return err
	}
	switch kind {
	case tracker.LinkBlocks:
		if slices.Contains(dst.blockedBy, from) {
			return nil
		}
		dst.blockedBy = append(dst.blockedBy, from)
		return t.store(dst)
	case tracker.LinkRelates:
		// Related runs both ways, so a link kept on either ticket is this one.
		if slices.Contains(src.related, to) || slices.Contains(dst.related, from) {
			return nil
		}
		src.related = append(src.related, to)
		return t.store(src)
	}
	return fmt.Errorf("unknown link kind %q", kind)
}

// Unlink removes a link Link recorded; related ones are removed from both
// tickets. A link not there is left as it is.
func (t *Tracker) Unlink(_ context.Context, from, to string, kind tracker.LinkKind) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.unlink(from, to, kind); err != nil {
		return fmt.Errorf("unlink %s %s %s: %w", from, kind, to, err)
	}
	return nil
}

func (t *Tracker) unlink(from, to string, kind tracker.LinkKind) error {
	src, err := t.read(from)
	if err != nil {
		return err
	}
	dst, err := t.read(to)
	if err != nil {
		return err
	}
	switch kind {
	case tracker.LinkBlocks:
		return t.drop(&dst, &dst.blockedBy, from)
	case tracker.LinkRelates:
		if err := t.drop(&src, &src.related, to); err != nil {
			return err
		}
		return t.drop(&dst, &dst.related, from)
	}
	return fmt.Errorf("unknown link kind %q", kind)
}

// drop takes key out of list, one of tk's links, storing tk when it was
// there.
func (t *Tracker) drop(tk *ticket, list *[]string, key string) error {
	if !slices.Contains(*list, key) {
		return nil
	}
	*list = slices.DeleteFunc(*list, func(k string) bool { return k == key })
	return t.store(*tk)
}

// SetDescription replaces the ticket's description, keeping its front
// matter, and reads it back.
func (t *Tracker) SetDescription(_ context.Context, key, desc string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	tk, err := t.read(key)
	if err != nil {
		return fmt.Errorf("set the description of %s: %w", key, err)
	}
	tk.description = desc
	if err := t.store(tk); err != nil {
		return fmt.Errorf("set the description of %s: %w", key, err)
	}
	return nil
}

// EditCriteria edits the Acceptance criteria section of the ticket's
// description, keeping the rest, and reads it back.
func (t *Tracker) EditCriteria(ctx context.Context, key string, e tracker.CriteriaEdit) error {
	return tracker.EditDescriptionCriteria(ctx, t, key, e)
}

// commentMark starts each comment in a ticket's comments file.
const commentMark = "<!-- afm comment -->\n"

// Comment appends a Markdown comment to the ticket's comments file, then
// reads the file back and fails unless the comment is its last one.
func (t *Tracker) Comment(_ context.Context, key, body string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, err := t.read(key); err != nil {
		return fmt.Errorf("comment on %s: %w", key, err)
	}
	path := filepath.Join(t.dir, key+".comments.md")
	old, err := os.ReadFile(path) //nolint:gosec // key was checked by read, so path is inside dir
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("comment on %s: %w", key, err)
	}
	want := strings.TrimSpace(body)
	data := string(old) + commentMark + want + "\n\n"
	if err := t.write(path, []byte(data)); err != nil {
		return fmt.Errorf("comment on %s: %w", key, err)
	}
	got, err := os.ReadFile(path) //nolint:gosec // as above
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("comment on %s: read back: %w", key, err)
	}
	parts := strings.Split(string(got), commentMark)
	if len(parts) < 2 || strings.TrimSpace(parts[len(parts)-1]) != want {
		return fmt.Errorf("comment on %s: %w", key, tracker.ErrReadBack)
	}
	return nil
}

// Comments reads a ticket's comments, oldest first, from its comments file.
// The file names no authors.
func (t *Tracker) Comments(_ context.Context, key string) ([]tracker.Comment, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, err := t.read(key); err != nil {
		return nil, fmt.Errorf("comments on %s: %w", key, err)
	}
	data, err := os.ReadFile(filepath.Join(t.dir, key+".comments.md")) //nolint:gosec // key was checked by read, so path is inside dir
	if errors.Is(err, os.ErrNotExist) {
		return []tracker.Comment{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("comments on %s: %w", key, err)
	}
	parts := strings.Split(string(data), commentMark)
	out := make([]tracker.Comment, 0, len(parts))
	for _, p := range parts[1:] {
		out = append(out, tracker.Comment{Body: strings.TrimSpace(p)})
	}
	return out, nil
}
