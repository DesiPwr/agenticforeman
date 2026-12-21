package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/setup"
)

func TestSetupReportsThisServersSetup(t *testing.T) {
	report := setup.Report{Server: "team", Pack: "/packs/team", Items: []setup.Item{
		{Name: "git installed", State: setup.Done},
		{Name: "LINEAR_API_KEY set for the tracker", State: setup.Missing, Fix: "Put it in ~/.afm/team/env."},
	}}
	cfg := ServerConfig{UI: testUI(), Setup: func(context.Context, func(setup.Report)) (setup.Report, error) { return report, nil }}
	ts := newUIServer(t, cfg)
	got := call(t, ts, http.MethodGet, "/setup", "")
	var r setup.Report
	if err := json.Unmarshal([]byte(got.body), &r); err != nil || got.code != http.StatusOK {
		t.Fatalf("GET /setup = %d %s: %v", got.code, got.body, err)
	}
	if r.Server != "team" || len(r.Items) != 2 || r.Items[1] != report.Items[1] {
		t.Errorf("GET /setup = %+v, want %+v", r, report)
	}
	c, err := NewClient(ts.URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cr, err := c.Setup(t.Context()); err != nil || len(cr.Items) != 2 {
		t.Errorf("Client.Setup = %+v, %v", cr, err)
	}
}

// GET /setup/stream sends the report each time a row's check ends, then
// the whole report, so the Setup page fills in row by row.
func TestSetupStreamSendsEachRowAsItsCheckEnds(t *testing.T) {
	checking := setup.Report{Items: []setup.Item{{Name: "git installed", State: setup.Checking}}}
	done := setup.Report{Items: []setup.Item{{Name: "git installed", State: setup.Done}}}
	cfg := ServerConfig{UI: testUI(), Setup: func(_ context.Context, progress func(setup.Report)) (setup.Report, error) {
		progress(checking)
		return done, nil
	}}
	ts := newUIServer(t, cfg)
	got := call(t, ts, http.MethodGet, "/setup/stream", "")
	want := "event: progress\ndata: {\"progress\":{\"server\":\"\",\"pack\":\"\",\"items\":[{\"name\":\"git installed\",\"state\":\"checking\"}]}}\n\n" +
		"event: done\ndata: {\"report\":{\"server\":\"\",\"pack\":\"\",\"items\":[{\"name\":\"git installed\",\"state\":\"done\"}]}}"
	// call trims the stream's last blank line.
	if got.code != http.StatusOK || got.body != want {
		t.Errorf("GET /setup/stream = %d %q, want 200 %q", got.code, got.body, want)
	}

	cfg.Setup = func(context.Context, func(setup.Report)) (setup.Report, error) {
		return setup.Report{}, errors.New("pack gone")
	}
	ts = newUIServer(t, cfg)
	if got := call(t, ts, http.MethodGet, "/setup/stream", ""); !strings.Contains(got.body, "event: done\ndata: {\"error\":\"pack gone\"}") {
		t.Errorf("GET /setup/stream failing = %d %q, want a done event with the error", got.code, got.body)
	}
}

func TestSetupWithNoneHereIsNotFound(t *testing.T) {
	ts := newUIServer(t, ServerConfig{UI: testUI()})
	if got := call(t, ts, http.MethodGet, "/setup", ""); got.code != http.StatusNotFound {
		t.Errorf("GET /setup = %d %s, want 404", got.code, got.body)
	}
	cfg := ServerConfig{UI: testUI(), Setup: func(context.Context, func(setup.Report)) (setup.Report, error) {
		return setup.Report{}, errors.New("pack gone")
	}}
	ts = newUIServer(t, cfg)
	if got := call(t, ts, http.MethodGet, "/setup", ""); got.code != http.StatusInternalServerError {
		t.Errorf("GET /setup failing = %d %s, want 500", got.code, got.body)
	}
}

func TestSetupNeedsTheToken(t *testing.T) {
	cfg := ServerConfig{UI: testUI(), Setup: func(context.Context, func(setup.Report)) (setup.Report, error) { return setup.Report{}, nil }}
	ts := newUIServer(t, cfg)
	if got := send(t, ts, http.MethodGet, "/setup", "", ""); got.code != http.StatusUnauthorized {
		t.Errorf("GET /setup with no token = %d, want 401", got.code)
	}
}
