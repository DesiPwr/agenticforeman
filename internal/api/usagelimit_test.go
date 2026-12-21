package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

type limitBackend struct {
	fakeBackend
	limit float64
	by    string
}

func (b *limitBackend) UsageLimit(context.Context) (UsageLimit, error) {
	return UsageLimit{Limit: b.limit, Default: 0.8}, nil
}

func (b *limitBackend) SetUsageLimit(ctx context.Context, limit float64, by string) (UsageLimit, error) {
	if limit <= 0 || limit > 1 {
		return UsageLimit{}, fmt.Errorf("above 0 and at most 1, not %v: %w", limit, ErrInvalid)
	}
	b.limit, b.by = limit, by
	return b.UsageLimit(ctx)
}

// The plan usage limit is one server setting, read and changed
// through the API.
func TestTheUsageLimitIsReadAndSet(t *testing.T) {
	t.Parallel()
	b := &limitBackend{limit: 0.8}
	ts := newTestServer(t, b)
	got := call(t, ts, "GET", "/usage-limit", "")
	var u UsageLimit
	if got.code != http.StatusOK || json.Unmarshal([]byte(got.body), &u) != nil || u.Limit != 0.8 || u.Default != 0.8 {
		t.Fatalf("GET = %d %s; want 0.8 of the default 0.8", got.code, got.body)
	}
	got = call(t, ts, "PUT", "/usage-limit", `{"limit":0.85,"by":"ann"}`)
	if got.code != http.StatusOK || b.limit != 0.85 || b.by != "ann" {
		t.Errorf("PUT = %d %s; kept %v by %q", got.code, got.body, b.limit, b.by)
	}
	if got := call(t, ts, "PUT", "/usage-limit", `{"limit":1.5}`); got.code != http.StatusBadRequest {
		t.Errorf("PUT 1.5 = %d %s; want 400", got.code, got.body)
	}
	if got := call(t, ts, "PUT", "/usage-limit", `{"limit":0.9,"extra":1}`); got.code != http.StatusBadRequest {
		t.Errorf("PUT with an unknown field = %d; want 400", got.code)
	}
	none := newTestServer(t, &fakeBackend{})
	if got := call(t, none, "GET", "/usage-limit", ""); got.code != http.StatusNotFound {
		t.Errorf("a server keeping no such setting = %d; want 404", got.code)
	}
}

// The client reads and sets it.
func TestTheClientReadsAndSetsTheUsageLimit(t *testing.T) {
	t.Parallel()
	b := &limitBackend{limit: 0.8}
	ts := newTestServer(t, b)
	c, err := NewClient(ts.URL, testToken, ts.Client())
	if err != nil {
		t.Fatal(err)
	}
	if u, err := c.SetUsageLimit(context.Background(), 0.7, "ann"); err != nil || u.Limit != 0.7 {
		t.Fatalf("SetUsageLimit = %+v, %v", u, err)
	}
	if u, err := c.UsageLimit(context.Background()); err != nil || u.Limit != 0.7 {
		t.Errorf("UsageLimit = %+v, %v", u, err)
	}
}
