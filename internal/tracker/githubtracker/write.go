package githubtracker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

type comment struct {
	ID       int64  `json:"id"`
	Body     string `json:"body"`
	IssueURL string `json:"issue_url"`
	User     *login `json:"user"`
	// CreatedAt is zero when GitHub gives none.
	CreatedAt time.Time `json:"created_at"`
}

// Comment adds a Markdown comment, then reads it back and fails unless it
// is on that issue with that body, ends trimmed.
func (t *Tracker) Comment(ctx context.Context, key, body string) error {
	if err := t.comment(ctx, key, body); err != nil {
		return fmt.Errorf("comment on %s: %w", key, err)
	}
	return nil
}

func (t *Tracker) comment(ctx context.Context, key, body string) error {
	is, err := t.getKey(ctx, key)
	if err != nil {
		return err
	}
	var made comment
	if err := t.api.Call(ctx, http.MethodPost, t.path("issues/%d/comments", is.Number), map[string]string{"body": body}, &made); err != nil {
		return err
	}
	var back comment
	err = t.api.Call(ctx, http.MethodGet, t.path("issues/comments/%d", made.ID), nil, &back)
	if errors.Is(err, github.ErrNotFound) {
		return fmt.Errorf("comment %d reads back missing: %w", made.ID, tracker.ErrReadBack)
	}
	if err != nil {
		return fmt.Errorf("read back: %w", err)
	}
	if t.keyOfURL(back.IssueURL) != key || strings.TrimSpace(back.Body) != strings.TrimSpace(body) {
		return fmt.Errorf("comment %d reads back on %q with another body: %w", made.ID, back.IssueURL, tracker.ErrReadBack)
	}
	return nil
}

// Comments reads a ticket's comments, oldest first, each with its author's
// login.
func (t *Tracker) Comments(ctx context.Context, key string) ([]tracker.Comment, error) {
	cs, err := t.comments(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("comments on %s: %w", key, err)
	}
	out := make([]tracker.Comment, 0, len(cs))
	for _, c := range cs {
		tc := tracker.Comment{Body: c.Body, At: c.CreatedAt}
		if c.User != nil {
			tc.Author = c.User.Login
		}
		out = append(out, tc)
	}
	return out, nil
}

// comments are a ticket's comments as GitHub lists them, oldest first.
func (t *Tracker) comments(ctx context.Context, key string) ([]comment, error) {
	is, err := t.getKey(ctx, key)
	if err != nil {
		return nil, err
	}
	return listAll[comment](ctx, t.api, t.path("issues/%d/comments", is.Number))
}

// MoveTo sets the ticket's status: done closes the issue as completed, a
// closed status closes it as not planned, and any other is its status label
// on an open issue, reopened when it was closed. Other status labels are
// taken off. The issue is read back.
func (t *Tracker) MoveTo(ctx context.Context, key, target string) error {
	if err := t.moveTo(ctx, key, target); err != nil {
		return fmt.Errorf("move %s to %s: %w", key, target, err)
	}
	return nil
}

func (t *Tracker) moveTo(ctx context.Context, key, target string) error {
	if !oneLine(target) {
		return fmt.Errorf("status %q must be one non-blank line", target)
	}
	is, err := t.getKey(ctx, key)
	if err != nil {
		return err
	}
	if t.status(is) == target {
		return nil
	}
	labels := slices.DeleteFunc(is.labelNames(), func(l string) bool { return strings.HasPrefix(l, StatusLabelPrefix) })
	in := map[string]any{}
	if reason, ok := t.closes(target); ok {
		in["state"], in["state_reason"] = "closed", reason
	} else {
		if err := t.ensureLabels(ctx, []string{StatusLabel(target)}); err != nil {
			return err
		}
		labels = append(labels, StatusLabel(target))
		in["state"] = "open"
		if is.State == "closed" {
			in["state_reason"] = "reopened"
		}
	}
	in["labels"] = labels
	if err := t.api.Call(ctx, http.MethodPatch, t.path("issues/%d", is.Number), in, nil); err != nil {
		return err
	}
	back, err := t.getIssue(ctx, is.Number)
	if err != nil {
		return fmt.Errorf("read back: %w", err)
	}
	if got := t.status(back); got != target {
		return fmt.Errorf("reads back in %q: %w", got, tracker.ErrReadBack)
	}
	return nil
}

// SetDescription replaces the issue's body and reads it back, ends trimmed.
func (t *Tracker) SetDescription(ctx context.Context, key, desc string) error {
	if err := t.setBody(ctx, key, desc); err != nil {
		return fmt.Errorf("set the description of %s: %w", key, err)
	}
	return nil
}

func (t *Tracker) setBody(ctx context.Context, key, desc string) error {
	n, err := t.Number(key)
	if err != nil {
		return err
	}
	if _, err := t.getIssue(ctx, n); err != nil {
		return err
	}
	if err := t.api.Call(ctx, http.MethodPatch, t.path("issues/%d", n), map[string]string{"body": desc}, nil); err != nil {
		return err
	}
	back, err := t.getIssue(ctx, n)
	if err != nil {
		return fmt.Errorf("read back: %w", err)
	}
	if strings.TrimSpace(back.body()) != strings.TrimSpace(desc) {
		return fmt.Errorf("the body reads back otherwise: %w", tracker.ErrReadBack)
	}
	return nil
}

// EditCriteria edits the Acceptance criteria section of the issue's body,
// keeping the rest, and reads it back.
func (t *Tracker) EditCriteria(ctx context.Context, key string, e tracker.CriteriaEdit) error {
	return tracker.EditDescriptionCriteria(ctx, t, key, e) //nolint:wrapcheck // it names the ticket
}

// EditRequirements edits the Requirements section of the issue's body,
// keeping the rest, and reads it back.
func (t *Tracker) EditRequirements(ctx context.Context, key string, e tracker.RequirementsEdit) error {
	return tracker.EditDescriptionRequirements(ctx, t, key, e) //nolint:wrapcheck // as above
}
