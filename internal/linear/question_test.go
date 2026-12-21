package linear

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// TestCreateKeepsTheKeyWhenItReadsBackOtherwise: the issue exists, so its
// key comes back with the error and is never filed again.
func TestCreateKeepsTheKeyWhenItReadsBackOtherwise(t *testing.T) {
	created := ok(`{"data":{"issueCreate":{"success":true,"issue":{"identifier":"DEV-23"}}}}`)
	for name, get := range map[string]responder{
		"title differs": ok(strings.Replace(getBody, `"Build it"`, `"Build"`, 1)),
		"read fails":    ok(`{"data":{"issue":null}}`),
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := newFake(t, map[string]responder{"CreateLookup": ok(lookupBody), "CreateIssue": created, "IssueGet": get})
			got, err := c.Create(context.Background(), newTicket())
			if !errors.Is(err, tracker.ErrReadBack) || got.Key != "DEV-23" {
				t.Fatalf("Create = %+v, %v; want DEV-23 and ErrReadBack", got, err)
			}
		})
	}
}

func TestFindQuestion(t *testing.T) {
	c, _ := newFake(t, map[string]responder{
		"FindQuestion": func(vars map[string]any) (int, string) {
			if vars["team"] != "DEV" || vars["marker"] != "afm marker: afm-decision-8" {
				t.Errorf("FindQuestion vars = %v", vars)
			}
			// Linear matches text anywhere, so another decision's question
			// comes back too; only a whole line counts.
			return 200, `{"data":{"issues":{"nodes":[
				{"identifier":"DEV-30","project":{"name":"P"},"description":"x\n\nafm marker: afm-decision-80"},
				{"identifier":"DEV-31","project":{"name":"Other"},"description":"x\n\nafm marker: afm-decision-8"},
				{"identifier":"DEV-23","project":{"name":"P"},"description":"x\n\nafm marker: afm-decision-8"}]}}}`
		},
		"IssueGet": ok(getBody),
	})
	got, err := c.FindQuestion(context.Background(), tracker.Query{Team: "DEV", Project: "P"}, "afm-decision-8")
	if err != nil || got.Key != "DEV-23" || got.URL == "" {
		t.Fatalf("FindQuestion = %+v, %v; want DEV-23 as read", got, err)
	}
}

func TestFindQuestionMiss(t *testing.T) {
	c, _ := newFake(t, map[string]responder{"FindQuestion": ok(`{"data":{"issues":{"nodes":[]}}}`)})
	if _, err := c.FindQuestion(context.Background(), tracker.Query{Team: "DEV"}, "afm-decision-8"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("FindQuestion = %v, want ErrNotFound", err)
	}
}
