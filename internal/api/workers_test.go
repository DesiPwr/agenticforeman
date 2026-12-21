package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// Every worker route the worker machine parts fill is there, behind the token,
// answering 501 with the part that builds it on a server with no worker
// backend; the joining and approval routes are built when one is configured.
// The work, events and results routes are built too (TestWorkerBuildRoutes).
func TestWorkerRoutesAnswerNotImplementedWithTheirPart(t *testing.T) {
	t.Parallel()
	ts := newTestServer(t, &fakeBackend{})
	built := map[string]bool{"POST /workers/ann-mbp/work": true, "POST /workers/ann-mbp/events": true, "POST /workers/ann-mbp/results": true}
	want := map[string]string{
		"POST /workers/join":              "workers-1",
		"GET /workers":                    "workers-1",
		"GET /workers/ann-mbp":            "workers-1",
		"POST /workers/ann-mbp/approve":   "workers-1",
		"POST /workers/ann-mbp/decline":   "workers-1",
		"POST /workers/ann-mbp/hello":     "workers-2",
		"POST /workers/ann-mbp/heartbeat": "workers-2",
		"POST /workers/ann-mbp/work":      "workers-3",
		"POST /workers/ann-mbp/events":    "workers-3",
		"POST /workers/ann-mbp/results":   "workers-3",
		"GET /workers/ann-mbp/messages":   "workers-4",
		"PUT /workers/ann-mbp":            "workers-1",
		"DELETE /workers/ann-mbp":         "workers-1",
		"GET /workers/me":                 "workers-1",
		"GET /workers/link":               "workers-1",
		"POST /workers/link":              "workers-1",
		"PUT /workers/link":               "workers-1",
		"DELETE /workers/link":            "workers-1",
		"GET /workers/refusals":           "workers-1",
		"GET /workers/ann-mbp/link":       "workers-5",
		"POST /workers/ann-mbp/figures":   "workers-6",
		"GET /workers/ann-mbp/timings":    "workers-6",
	}
	if len(WorkerRoutes) != len(want) {
		t.Errorf("%d worker routes; want %d", len(WorkerRoutes), len(want))
	}
	for route, part := range want {
		t.Run(route, func(t *testing.T) {
			t.Parallel()
			method, path, _ := strings.Cut(route, " ")
			got := call(t, ts, method, path, "{}")
			if built[route] {
				if got.code == http.StatusNotImplemented {
					t.Errorf("status = 501; %s is built and answers", route)
				}
				return
			}
			wantNotBuilt(t, got, part)
			if refused := send(t, ts, method, path, "", "{}"); refused.code != http.StatusUnauthorized {
				t.Errorf("without the token: status = %d; want 401", refused.code)
			}
		})
	}
}

// wantNotBuilt checks an answer is 501 naming part and what it builds.
func wantNotBuilt(t *testing.T, got answer, part string) {
	t.Helper()
	if got.code != http.StatusNotImplemented {
		t.Fatalf("status = %d, body %s; want 501", got.code, got.body)
	}
	var body NotBuilt
	if err := json.Unmarshal([]byte(got.body), &body); err != nil {
		t.Fatalf("body %s: %v", got.body, err)
	}
	if body.Part != part || !strings.Contains(body.Error, part) || !strings.Contains(body.Error, WorkerParts[part]) {
		t.Errorf("body = %+v; want it to name %s, %s", body, part, WorkerParts[part])
	}
}

// Every part a route or command names is one of the six.
func TestWorkerPartsAreTheSix(t *testing.T) {
	t.Parallel()
	if len(WorkerParts) != 6 {
		t.Errorf("parts = %v; want workers-1 to workers-6", WorkerParts)
	}
	for _, r := range WorkerRoutes {
		if WorkerParts[r.Part] == "" {
			t.Errorf("route %s %s names part %q, which is not one of the six", r.Method, r.Path, r.Part)
		}
	}
}
