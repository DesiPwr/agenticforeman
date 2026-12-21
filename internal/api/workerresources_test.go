package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

type resourcesBackend struct {
	fakeBackend
	mu      sync.Mutex
	got     []workerproto.Resources
	since   time.Duration
	failFor string
}

func (b *resourcesBackend) ReportResources(_ context.Context, name string, r *workerproto.Resources) error {
	if name == b.failFor {
		return fmt.Errorf("machine %q: %w", name, ErrNotFound)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.got = append(b.got, *r)
	return nil
}

func (b *resourcesBackend) WorkerResources(context.Context) ([]WorkerResources, error) {
	return []WorkerResources{{Name: "ann-mbp", State: "online", Approved: 3, Affordable: 5, Slots: 3}}, nil
}

func (b *resourcesBackend) WorkerHistory(_ context.Context, name string, since time.Duration) (WorkerHistory, error) {
	b.mu.Lock()
	b.since = since
	b.mu.Unlock()
	return WorkerHistory{Name: name, Approved: 3}, nil
}

// A worker's resources report is checked against its fixed
// schema before the conductor keeps it.
func TestReportResources(t *testing.T) {
	t.Parallel()
	b := &resourcesBackend{failFor: "ghost"}
	ts := newTestServer(t, b)
	ok := envelope(t, &workerproto.Resources{Machine: "ann-mbp", MemoryFreeMB: 4096})
	if got := call(t, ts, "POST", "/workers/ann-mbp/resources", ok); got.code != http.StatusNoContent {
		t.Fatalf("report = %d %s; want 204", got.code, got.body)
	}
	if len(b.got) != 1 || b.got[0].MemoryFreeMB != 4096 {
		t.Errorf("kept %+v; want the report", b.got)
	}
	extra := strings.Replace(ok, `"machine":"ann-mbp"`, `"machine":"ann-mbp","processes":["Safari"]`, 1)
	for _, tt := range []struct {
		name, path, body string
		code             int
	}{
		{"an extra field", "/workers/ann-mbp/resources", extra, http.StatusBadRequest},
		{"another kind", "/workers/ann-mbp/resources", `{"kind":"drop","version":1,"body":{"machine":"ann-mbp","why":""}}`, http.StatusBadRequest},
		{"another machine", "/workers/bob-mbp/resources", ok, http.StatusBadRequest},
		{"an unknown machine", "/workers/ghost/resources", envelope(t, &workerproto.Resources{Machine: "ghost"}), http.StatusNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := call(t, ts, "POST", tt.path, tt.body); got.code != tt.code {
				t.Errorf("report = %d %s; want %d", got.code, got.body, tt.code)
			}
		})
	}
}

func TestWorkerResourcesAndHistory(t *testing.T) {
	t.Parallel()
	b := &resourcesBackend{}
	ts := newTestServer(t, b)
	got := call(t, ts, "GET", "/workers/resources", "")
	var list []WorkerResources
	if err := json.Unmarshal([]byte(got.body), &list); err != nil || got.code != http.StatusOK {
		t.Fatalf("list = %d %s: %v", got.code, got.body, err)
	}
	if len(list) != 1 || list[0].Affordable != 5 || list[0].Approved != 3 {
		t.Errorf("list = %+v", list)
	}
	got = call(t, ts, "GET", "/workers/ann-mbp/resources?hours=48", "")
	var h WorkerHistory
	if err := json.Unmarshal([]byte(got.body), &h); err != nil || got.code != http.StatusOK || h.Name != "ann-mbp" {
		t.Fatalf("history = %d %s: %v", got.code, got.body, err)
	}
	if h.Figures == nil || h.Extras == nil {
		t.Errorf("history lists are null: %s", got.body)
	}
	if b.since != 48*time.Hour {
		t.Errorf("asked for %v; want 48 hours", b.since)
	}
	call(t, ts, "GET", "/workers/ann-mbp/resources", "")
	if b.since != 24*time.Hour {
		t.Errorf("asked by default for %v; want 24 hours", b.since)
	}
	if got := call(t, ts, "GET", "/workers/ann-mbp/resources?hours=x", ""); got.code != http.StatusBadRequest {
		t.Errorf("hours=x = %d; want 400", got.code)
	}
}

func TestClientReportsResources(t *testing.T) {
	t.Parallel()
	b := &resourcesBackend{failFor: "ghost"}
	c, err := NewClient(newTestServer(t, b).URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ReportResources(context.Background(), &workerproto.Resources{Machine: "ann-mbp", CPUs: 4}); err != nil {
		t.Fatalf("ReportResources: %v", err)
	}
	if len(b.got) != 1 || b.got[0].CPUs != 4 {
		t.Errorf("kept %+v; want the report", b.got)
	}
	if err := c.ReportResources(context.Background(), &workerproto.Resources{Machine: "ghost"}); err == nil {
		t.Error("a refused report was not said")
	}
}

// A server whose backend keeps no machines says so.
func TestWorkerResourcesWithoutABackend(t *testing.T) {
	t.Parallel()
	ts := newTestServer(t, &fakeBackend{})
	if got := call(t, ts, "GET", "/workers/resources", ""); got.code != http.StatusNotFound {
		t.Errorf("list = %d; want 404", got.code)
	}
}
