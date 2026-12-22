package commandtracker

import (
	"context"
	"errors"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

func TestAssignAs(t *testing.T) {
	ann, nobody := "ann", ""
	cases := map[string]struct {
		mode  string
		owner *string
		want  string
		err   error
	}{
		"its assignee":                {owner: &ann, want: "ann"},
		"nobody to copy":              {owner: &nobody, err: tracker.ErrNoAssignee},
		"a program that names nobody": {err: tracker.ErrNoAssignee},
		"a program without assign":    {mode: "noassign", owner: &ann, err: tracker.ErrUnsupported},
		"a write that does not stick": {mode: "drop", owner: &ann, err: tracker.ErrReadBack},
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			tr, _ := open(t, tt.mode, fakeTicket{Key: "J-1", Assignee: tt.owner}, fakeTicket{Key: "J-2"})
			got, err := tr.AssignAs(context.Background(), "J-2", "J-1")
			if !errors.Is(err, tt.err) {
				t.Fatalf("AssignAs error = %v, want %v", err, tt.err)
			}
			if err == nil && got.Assignee != tt.want {
				t.Errorf("assignee = %q, want %q", got.Assignee, tt.want)
			}
		})
	}
}
