package linear

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var _ tracker.CommentLister = (*Client)(nil)

func TestComments(t *testing.T) {
	// Linear lists newest first; afm reads them oldest first.
	body := `{"data":{"issue":{"comments":{"nodes":[
		{"body":"Answer: 2","createdAt":"2026-11-30T10:00:00.000Z","user":{"name":"Naresh"}},
		{"body":"Q filed","createdAt":"2026-11-30T09:00:00.000Z","user":null}
	]}}}}`
	c, _ := newFake(t, map[string]responder{"IssueComments": ok(body)})
	got, err := c.Comments(context.Background(), "DEV-200")
	if err != nil {
		t.Fatalf("Comments: %v", err)
	}
	want := []tracker.Comment{{Body: "Q filed"}, {Author: "Naresh", Body: "Answer: 2"}}
	if !slices.Equal(got, want) {
		t.Errorf("Comments = %+v, want %+v", got, want)
	}
}

func TestCommentsMissingTicket(t *testing.T) {
	for name, body := range map[string]string{"null issue": `{"data":{"issue":null}}`, "entity not found": entityNotFound} {
		t.Run(name, func(t *testing.T) {
			c, _ := newFake(t, map[string]responder{"IssueComments": ok(body)})
			if _, err := c.Comments(context.Background(), "DEV-404"); !errors.Is(err, tracker.ErrNotFound) {
				t.Errorf("err = %v, want ErrNotFound", err)
			}
		})
	}
}
