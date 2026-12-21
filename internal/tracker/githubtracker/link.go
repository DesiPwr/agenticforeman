package githubtracker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Link records that from relates to to. "from blocks to" is GitHub's issue
// dependency: to is blocked by from. GitHub has no related link, so a
// related one is a comment on each issue naming the other ("Related to
// #12"). A link already there is left as it is, and each write is read
// back.
func (t *Tracker) Link(ctx context.Context, from, to string, kind tracker.LinkKind) error {
	if err := t.link(ctx, from, to, kind); err != nil {
		return fmt.Errorf("link %s %s %s: %w", from, kind, to, err)
	}
	return nil
}

func (t *Tracker) link(ctx context.Context, from, to string, kind tracker.LinkKind) error {
	if from == to {
		return errors.New("a ticket cannot link to itself")
	}
	src, err := t.getKey(ctx, from)
	if err != nil {
		return err
	}
	dst, err := t.getKey(ctx, to)
	if err != nil {
		return err
	}
	switch kind {
	case tracker.LinkBlocks:
		return t.block(ctx, src, dst)
	case tracker.LinkRelates:
		if err := t.relate(ctx, src, dst); err != nil {
			return err
		}
		return t.relate(ctx, dst, src)
	}
	return fmt.Errorf("unknown link kind %q", kind)
}

// blocks reports whether src is among dst's blockers.
func (t *Tracker) blocks(ctx context.Context, src, dst issue) (bool, error) {
	bs, err := t.blockedBy(ctx, dst.Number)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(bs, func(b issue) bool { return b.ID == src.ID }), nil
}

func (t *Tracker) block(ctx context.Context, src, dst issue) error {
	there, err := t.blocks(ctx, src, dst)
	if err != nil || there {
		return err
	}
	if err := t.api.Call(ctx, http.MethodPost, t.path("issues/%d/dependencies/blocked_by", dst.Number),
		map[string]int64{"issue_id": src.ID}, nil); err != nil {
		return err
	}
	there, err = t.blocks(ctx, src, dst)
	if err != nil {
		return fmt.Errorf("read back: %w", err)
	}
	if !there {
		return fmt.Errorf("read back finds no dependency: %w", tracker.ErrReadBack)
	}
	return nil
}

// relatedBody is the comment that relates an issue to issue n.
func relatedBody(n int) string { return fmt.Sprintf("Related to #%d", n) }

// relate comments on is that it relates to other, unless it says so.
func (t *Tracker) relate(ctx context.Context, is, other issue) error {
	key := t.Key(is.Number)
	cs, err := t.comments(ctx, key)
	if err != nil {
		return err
	}
	body := relatedBody(other.Number)
	if slices.ContainsFunc(cs, func(c comment) bool { return strings.TrimSpace(c.Body) == body }) {
		return nil
	}
	return t.comment(ctx, key, body)
}

// Unlink removes a link Link recorded: the dependency, or each related
// comment on either issue. A link not there is left as it is; what is
// removed is read back.
func (t *Tracker) Unlink(ctx context.Context, from, to string, kind tracker.LinkKind) error {
	if err := t.unlink(ctx, from, to, kind); err != nil {
		return fmt.Errorf("unlink %s %s %s: %w", from, kind, to, err)
	}
	return nil
}

func (t *Tracker) unlink(ctx context.Context, from, to string, kind tracker.LinkKind) error {
	src, err := t.getKey(ctx, from)
	if err != nil {
		return err
	}
	dst, err := t.getKey(ctx, to)
	if err != nil {
		return err
	}
	switch kind {
	case tracker.LinkBlocks:
		return t.unblock(ctx, src, dst)
	case tracker.LinkRelates:
		if err := t.unrelate(ctx, src, dst); err != nil {
			return err
		}
		return t.unrelate(ctx, dst, src)
	}
	return fmt.Errorf("unknown link kind %q", kind)
}

func (t *Tracker) unblock(ctx context.Context, src, dst issue) error {
	there, err := t.blocks(ctx, src, dst)
	if err != nil || !there {
		return err
	}
	if err := t.api.Call(ctx, http.MethodDelete, t.path("issues/%d/dependencies/blocked_by/%d", dst.Number, src.ID), nil, nil); err != nil {
		return err
	}
	there, err = t.blocks(ctx, src, dst)
	if err != nil {
		return fmt.Errorf("read back: %w", err)
	}
	if there {
		return fmt.Errorf("read back still finds the dependency: %w", tracker.ErrReadBack)
	}
	return nil
}

// unrelate deletes each comment on is relating it to other.
func (t *Tracker) unrelate(ctx context.Context, is, other issue) error {
	key := t.Key(is.Number)
	cs, err := t.comments(ctx, key)
	if err != nil {
		return err
	}
	body := relatedBody(other.Number)
	gone := false
	for _, c := range cs {
		if strings.TrimSpace(c.Body) != body {
			continue
		}
		if err := t.api.Call(ctx, http.MethodDelete, t.path("issues/comments/%d", c.ID), nil, nil); err != nil {
			return err
		}
		gone = true
	}
	if !gone {
		return nil
	}
	back, err := t.comments(ctx, key)
	if err != nil {
		return fmt.Errorf("read back: %w", err)
	}
	if slices.ContainsFunc(back, func(c comment) bool { return strings.TrimSpace(c.Body) == body }) {
		return fmt.Errorf("read back still finds %q on %s: %w", body, key, tracker.ErrReadBack)
	}
	return nil
}
