package linear

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var _ tracker.StatusLister = (*Client)(nil)

func TestStatuses(t *testing.T) {
	c, _ := newFake(t, map[string]responder{
		"TeamStates": func(vars map[string]any) (int, string) {
			if vars["team"] != "DEV" {
				t.Errorf("TeamStates vars = %v", vars)
			}
			return http.StatusOK, `{"data":{"teams":{"nodes":[{"states":{"nodes":[{"name":"Todo"},{"name":"Done"}]}}]}}}`
		},
	})
	got, err := c.Statuses(context.Background(), "DEV")
	if err != nil {
		t.Fatalf("Statuses: %v", err)
	}
	if want := []string{"Todo", "Done"}; !slices.Equal(got, want) {
		t.Errorf("Statuses = %q, want %q", got, want)
	}
}

func TestStatusesOfAnUnknownTeam(t *testing.T) {
	c, _ := newFake(t, map[string]responder{"TeamStates": ok(`{"data":{"teams":{"nodes":[]}}}`)})
	if _, err := c.Statuses(context.Background(), "NOPE"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("Statuses of an unknown team = %v, want ErrNotFound", err)
	}
}

func TestStatusesFails(t *testing.T) {
	c, _ := newFake(t, map[string]responder{"TeamStates": func(map[string]any) (int, string) {
		return http.StatusInternalServerError, "down"
	}})
	if _, err := c.Statuses(context.Background(), "DEV"); err == nil {
		t.Error("Statuses on a failing Linear returned no error")
	}
}
