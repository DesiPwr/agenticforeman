package linear

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var _ tracker.DescriptionWriter = (*Client)(nil)

func descriptionBody(desc string) string {
	b, _ := json.Marshal(desc)
	return `{"data":{"issue":{"id":"uuid-137","description":` + string(b) + `}}}`
}

func TestSetDescription(t *testing.T) {
	const want = "## Acceptance criteria\n\n* at, kind, title, detail and actor\n"
	tests := []struct {
		name    string
		stored  string
		wantErr error
	}{
		{name: "read back", stored: want},
		{name: "read back differs", stored: "## Acceptance criteria\n\n* at, kind, title and detail\n", wantErr: tracker.ErrReadBack},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var sent map[string]any
			c, f := newFake(t, map[string]responder{
				"IssueID": ok(`{"data":{"issue":{"id":"uuid-137"}}}`),
				"SetIssueDescription": func(vars map[string]any) (int, string) {
					sent = vars
					return http.StatusOK, `{"data":{"issueUpdate":{"success":true}}}`
				},
				"IssueDescription": ok(descriptionBody(tt.stored)),
			})
			err := c.SetDescription(context.Background(), "DEV-137", want)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("SetDescription err = %v, want %v", err, tt.wantErr)
			}
			if sent["id"] != "uuid-137" || sent["description"] != want {
				t.Errorf("mutation vars = %v, want the issue's id and the description", sent)
			}
			if got := f.ops(); !slices.Equal(got, []string{"IssueID", "SetIssueDescription", "IssueDescription"}) {
				t.Errorf("ops = %v", got)
			}
		})
	}
}

func TestSetDescriptionMissingTicket(t *testing.T) {
	c, _ := newFake(t, map[string]responder{"IssueID": ok(`{"data":{"issue":null}}`)})
	if err := c.SetDescription(context.Background(), "DEV-404", "x"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}
