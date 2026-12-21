package lineartest

import (
	"context"
	"fmt"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

func TestServerAnswersPickedReadsAndCountsThem(t *testing.T) {
	status := map[string]string{}
	var keys []string
	for n := 1; n <= 60; n++ {
		key := fmt.Sprintf("DEV-%d", n)
		status[key] = "Todo"
		keys = append(keys, key)
	}
	s, c := New(t, status)
	set, err := c.ListReady(context.Background(), tracker.Query{State: "Todo", Keys: append(keys, "DEV-999")})
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if len(set.Ready) != 60 || len(set.LeftOut) != 1 {
		t.Errorf("ready %d, left out %d; want 60 and DEV-999", len(set.Ready), len(set.LeftOut))
	}
	// Two pages for 60 tickets, and DEV-999 read on its own.
	if ops := s.Ops(); ops["PickedIssues"] != 2 || ops["PickedIssue"] != 1 || s.Calls() != 3 {
		t.Errorf("calls = %v, want 2 batched pages and 1 single read", ops)
	}
}
