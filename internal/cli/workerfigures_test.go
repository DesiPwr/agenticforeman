package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// afm worker figures shows how long worker figures stay at full
// detail, and --hours sets it.
func TestAfmWorkerFiguresShowsAndSetsTheWindow(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	hours := 24
	answer := func(w http.ResponseWriter) {
		_ = json.NewEncoder(w).Encode(api.FiguresWindow{Hours: hours, MaxHours: 168, KeptDays: 7})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /workers/figures-window", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		answer(w)
	})
	mux.HandleFunc("PUT /workers/figures-window", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var req api.FiguresWindowRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		hours = req.Hours
		answer(w)
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	run := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		app := App{Stdout: &stdout, Stderr: &stderr, Connect: func(string) (*api.Client, error) { return api.NewClient(ts.URL, cliToken, nil) }}
		code := app.Run(context.Background(), append([]string{"worker", "figures"}, args...))
		return code, stdout.String(), stderr.String()
	}
	code, out, errOut := run()
	if code != exitOK || !strings.Contains(out, "full detail for 24 hours") || !strings.Contains(out, "kept 7 days") {
		t.Fatalf("exit %d, %q %q; want the window and how long figures are kept", code, out, errOut)
	}
	code, out, errOut = run("--hours", "6")
	mu.Lock()
	got := hours
	mu.Unlock()
	if code != exitOK || got != 6 || !strings.Contains(out, "full detail for 6 hours") {
		t.Errorf("exit %d, %q %q; want it set to 6", code, out, errOut)
	}
	if code, _, errOut := run("extra"); code != exitUsage || !strings.Contains(errOut, "usage: afm worker figures") {
		t.Errorf("exit %d, %q; want usage", code, errOut)
	}
}
