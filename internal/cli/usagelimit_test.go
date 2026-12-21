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

// afm usage-limit shows the server's plan usage limit, and --set
// sets it as a fraction or a percent.
func TestAfmUsageLimitShowsAndSetsTheLimit(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	limit := 0.8
	answer := func(w http.ResponseWriter) {
		_ = json.NewEncoder(w).Encode(api.UsageLimit{Limit: limit, Default: 0.8})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /usage-limit", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		answer(w)
	})
	mux.HandleFunc("PUT /usage-limit", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var req api.UsageLimitRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		limit = req.Limit
		answer(w)
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	run := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		app := App{Stdout: &stdout, Stderr: &stderr, Connect: func(string) (*api.Client, error) { return api.NewClient(ts.URL, cliToken, nil) }}
		code := app.Run(context.Background(), append([]string{"usage-limit"}, args...))
		return code, stdout.String(), stderr.String()
	}
	got := func() float64 {
		mu.Lock()
		defer mu.Unlock()
		return limit
	}
	code, out, errOut := run()
	if code != exitOK || !strings.Contains(out, "80%") {
		t.Fatalf("exit %d, %q %q; want the 80%% limit", code, out, errOut)
	}
	if code, out, errOut := run("--set", "85%"); code != exitOK || got() != 0.85 || !strings.Contains(out, "85%") {
		t.Errorf("--set 85%%: exit %d, %q %q, kept %v; want 0.85", code, out, errOut, got())
	}
	if code, _, errOut := run("--set", "0.7"); code != exitOK || got() != 0.7 {
		t.Errorf("--set 0.7: exit %d, %q, kept %v; want 0.7", code, errOut, got())
	}
	for _, bad := range []string{"150%", "2", "0", "lots"} {
		if code, _, errOut := run("--set", bad); code != exitUsage || !strings.Contains(errOut, "usage-limit") {
			t.Errorf("--set %s: exit %d, %q; want usage", bad, code, errOut)
		}
	}
	if code, _, errOut := run("extra"); code != exitUsage || !strings.Contains(errOut, "usage: afm usage-limit") {
		t.Errorf("exit %d, %q; want usage", code, errOut)
	}
}
