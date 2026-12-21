package tracker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestQuestionTicketCarriesItsMarker(t *testing.T) {
	q := validQuestion()
	q.Marker = "afm-decision-8"
	got, err := q.Ticket()
	if err != nil {
		t.Fatalf("Ticket: %v", err)
	}
	if !strings.HasSuffix(got.Description, "\n\nafm marker: afm-decision-8") {
		t.Errorf("description = %q, want it to end with the marker", got.Description)
	}
}

// TestFileQuestionKeepsTheKeyOnAReadBackMismatch is a past flood: the
// tracker made the ticket but shortened its title, so it read back
// differently. The ticket exists, so its key is returned and it is linked.
func TestFileQuestionKeepsTheKeyOnAReadBackMismatch(t *testing.T) {
	r := &recorder{readBack: fmt.Errorf("reads back with another title: %w", ErrReadBack)}
	got, err := FileQuestion(context.Background(), r, validQuestion())
	if !errors.Is(err, ErrReadBack) {
		t.Fatalf("FileQuestion err = %v, want ErrReadBack", err)
	}
	if got.Key != "DEV-99" {
		t.Errorf("key = %q, want DEV-99 kept despite the mismatch", got.Key)
	}
	if len(r.links) != 1 {
		t.Errorf("links = %v, want the question linked anyway", r.links)
	}
}

func TestFileQuestionKeepsTheKeyWhenALinkFails(t *testing.T) {
	r := &recorder{linkErr: errors.New("boom")}
	got, err := FileQuestion(context.Background(), r, validQuestion())
	if err == nil || got.Key != "DEV-99" {
		t.Fatalf("FileQuestion = %+v, %v; want DEV-99 and the link's error", got, err)
	}
}

// TestFileQuestionDropsAKeylessMismatch: an error with no ticket is a
// failed filing, whatever it wraps.
func TestFileQuestionDropsAKeylessMismatch(t *testing.T) {
	r := &recorder{createErr: fmt.Errorf("gone: %w", ErrReadBack)}
	got, err := FileQuestion(context.Background(), r, validQuestion())
	if err == nil || got.Key != "" || len(r.links) != 0 {
		t.Fatalf("FileQuestion = %+v, %v, links %v; want no key, no link and the error", got, err, r.links)
	}
}
