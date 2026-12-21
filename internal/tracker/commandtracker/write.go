package commandtracker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// done is the reply to a write; anything in it beyond an error is ignored.
type done struct{}

// Comment adds a Markdown comment, then reads the ticket back and fails
// unless it has one more comment than before and the last has that body.
// Counting catches a dropped write when the previous comment said the same.
func (t *Tracker) Comment(ctx context.Context, key, body string) error {
	before, err := t.get(ctx, key)
	if err != nil {
		return fmt.Errorf("comment on %s: %w", key, err)
	}
	if err := t.call(ctx, "comment", map[string]string{"key": key, "body": body}, &done{}); err != nil {
		return fmt.Errorf("comment on %s: %w", key, err)
	}
	got, err := t.get(ctx, key)
	if err != nil {
		return fmt.Errorf("comment on %s: read back: %w", key, err)
	}
	n := len(got.Comments)
	if n != len(before.Comments)+1 {
		return fmt.Errorf("comment on %s: reads back with %d comments, want %d: %w", key, n, len(before.Comments)+1, tracker.ErrReadBack)
	}
	// Trackers may trim a comment's ends; anything else is another comment.
	if strings.TrimSpace(got.Comments[n-1]) != strings.TrimSpace(body) {
		return fmt.Errorf("comment on %s: last comment is not this one: %w", key, tracker.ErrReadBack)
	}
	return nil
}

// MoveTo moves a ticket to target, then reads it back and fails unless it
// is there. A ticket already there is left alone.
func (t *Tracker) MoveTo(ctx context.Context, key, target string) error {
	before, err := t.get(ctx, key)
	if err != nil {
		return fmt.Errorf("move %s to %s: %w", key, target, err)
	}
	if before.Status == target {
		return nil
	}
	if err := t.call(ctx, "move_to", map[string]string{"key": key, "target": target}, &done{}); err != nil {
		return fmt.Errorf("move %s to %s: %w", key, target, err)
	}
	got, err := t.get(ctx, key)
	if err != nil {
		return fmt.Errorf("move %s to %s: read back: %w", key, target, err)
	}
	if got.Status != target {
		return fmt.Errorf("move %s to %s: reads back as %q: %w", key, target, got.Status, tracker.ErrReadBack)
	}
	return nil
}

type createArgs struct {
	Team        string   `json:"team"`
	Project     string   `json:"project"`
	Status      string   `json:"status"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Priority    int      `json:"priority"`
	Labels      []string `json:"labels"`
	Parent      string   `json:"parent,omitempty"`
}

// Create makes a ticket, then reads it back by the key the program returned
// and fails unless it is the ticket asked for. A ticket made but reading
// back otherwise is returned with the error, at least by its key.
func (t *Tracker) Create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error) {
	args := createArgs{
		Team: nt.Team, Project: nt.Project, Status: nt.Status, Title: nt.Title,
		Description: nt.Description, Priority: nt.Priority, Labels: nt.Labels, Parent: nt.Parent,
	}
	if args.Labels == nil {
		args.Labels = []string{}
	}
	var reply struct {
		Key string `json:"key"`
	}
	if err := t.call(ctx, "create", args, &reply); err != nil {
		return tracker.Ticket{}, fmt.Errorf("create %q: %w", nt.Title, err)
	}
	if reply.Key == "" {
		return tracker.Ticket{}, fmt.Errorf("create %q: reply has no key", nt.Title)
	}
	got, err := t.get(ctx, reply.Key)
	if errors.Is(err, tracker.ErrNotFound) {
		return tracker.Ticket{Key: reply.Key}, fmt.Errorf("create %q: read back %s: %w: %w", nt.Title, reply.Key, tracker.ErrReadBack, err)
	}
	if err != nil {
		// Made, but not read: it exists all the same.
		return tracker.Ticket{Key: reply.Key}, fmt.Errorf("create %q: read back %s: %w: %w", nt.Title, reply.Key, tracker.ErrReadBack, err)
	}
	if err := matches(got.ticket(), nt); err != nil {
		return got.ticket(), fmt.Errorf("create %q: %s %w", nt.Title, reply.Key, err)
	}
	return got.ticket(), nil
}

// matches reports whether got is the ticket nt asked for. A description may
// come back with its ends trimmed and labels in another order; a ticket made
// with no status may land in whatever status the tracker starts with.
func matches(got tracker.Ticket, nt tracker.NewTicket) error {
	var differ []string
	if got.Title != nt.Title {
		differ = append(differ, "title")
	}
	if strings.TrimSpace(got.Description) != strings.TrimSpace(nt.Description) {
		differ = append(differ, "description")
	}
	if got.Priority != nt.Priority {
		differ = append(differ, "priority")
	}
	if nt.Status != "" && got.Status != nt.Status {
		differ = append(differ, "status")
	}
	if !sameSet(got.Labels, nt.Labels) {
		differ = append(differ, "labels")
	}
	if nt.Parent != "" && got.Parent != nt.Parent {
		differ = append(differ, "parent")
	}
	if len(differ) > 0 {
		return fmt.Errorf("reads back with another %s: %w", strings.Join(differ, ", "), tracker.ErrReadBack)
	}
	return nil
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

// Link records that from relates to to as kind says, then reads the tickets
// back and fails unless the link is there. A link already there is left
// alone.
func (t *Tracker) Link(ctx context.Context, from, to string, kind tracker.LinkKind) error {
	if kind != tracker.LinkBlocks && kind != tracker.LinkRelates {
		return fmt.Errorf("link %s %s %s: unknown link kind", from, kind, to)
	}
	there, err := t.hasLink(ctx, from, to, kind)
	if err != nil || there {
		return wrapLink(err, from, to, kind)
	}
	args := map[string]string{"from": from, "to": to, "kind": string(kind)}
	if err := t.call(ctx, "link", args, &done{}); err != nil {
		return wrapLink(err, from, to, kind)
	}
	there, err = t.hasLink(ctx, from, to, kind)
	if err != nil {
		return wrapLink(fmt.Errorf("read back: %w", err), from, to, kind)
	}
	if !there {
		return wrapLink(fmt.Errorf("read back finds no link: %w", tracker.ErrReadBack), from, to, kind)
	}
	return nil
}

// Unlink removes a link Link recorded, then reads the tickets back and fails
// while it is still there. A link not there is left alone.
func (t *Tracker) Unlink(ctx context.Context, from, to string, kind tracker.LinkKind) error {
	if kind != tracker.LinkBlocks && kind != tracker.LinkRelates {
		return fmt.Errorf("unlink %s %s %s: unknown link kind", from, kind, to)
	}
	there, err := t.hasLink(ctx, from, to, kind)
	if err != nil || !there {
		return wrapUnlink(err, from, to, kind)
	}
	args := map[string]string{"from": from, "to": to, "kind": string(kind)}
	if err := t.call(ctx, "unlink", args, &done{}); err != nil {
		return wrapUnlink(err, from, to, kind)
	}
	there, err = t.hasLink(ctx, from, to, kind)
	if err != nil {
		return wrapUnlink(fmt.Errorf("read back: %w", err), from, to, kind)
	}
	if there {
		return wrapUnlink(fmt.Errorf("read back still finds the link: %w", tracker.ErrReadBack), from, to, kind)
	}
	return nil
}

func wrapUnlink(err error, from, to string, kind tracker.LinkKind) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("unlink %s %s %s: %w", from, kind, to, err)
}

// hasLink reports whether the link is recorded. "from blocks to" is listed
// in from's blocks. Related runs both ways, so either ticket may list it.
func (t *Tracker) hasLink(ctx context.Context, from, to string, kind tracker.LinkKind) (bool, error) {
	src, err := t.get(ctx, from)
	if err != nil {
		return false, err
	}
	if kind == tracker.LinkBlocks {
		return slices.Contains(src.Blocks, to), nil
	}
	if slices.Contains(src.Related, to) {
		return true, nil
	}
	dst, err := t.get(ctx, to)
	if err != nil {
		return false, err
	}
	return slices.Contains(dst.Related, from), nil
}

func wrapLink(err error, from, to string, kind tracker.LinkKind) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("link %s %s %s: %w", from, kind, to, err)
}

// FileQuestion creates q's question ticket and links it as blocking q.Blocks,
// through Create and Link, so both writes are read back.
func (t *Tracker) FileQuestion(ctx context.Context, q tracker.Question) (tracker.Ticket, error) {
	return tracker.FileQuestion(ctx, t, q)
}

// FindQuestion asks the program for an open question in q's team and
// project marked with marker. A program without find_question replies
// bad_request, which wraps tracker.ErrUnsupported.
func (t *Tracker) FindQuestion(ctx context.Context, q tracker.Query, marker string) (tracker.Ticket, error) {
	var reply struct {
		Ticket *wireTicket `json:"ticket"`
	}
	args := map[string]string{"team": q.Team, "project": q.Project, "marker": marker}
	err := t.call(ctx, "find_question", args, &reply)
	if errors.Is(err, errBadRequest) {
		return tracker.Ticket{}, fmt.Errorf("find question %s: %w: %w", marker, tracker.ErrUnsupported, err)
	}
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("find question %s: %w", marker, err)
	}
	if reply.Ticket == nil || reply.Ticket.Key == "" {
		return tracker.Ticket{}, fmt.Errorf(`find question %s: reply has no "ticket" with a key`, marker)
	}
	return reply.Ticket.ticket(), nil
}
