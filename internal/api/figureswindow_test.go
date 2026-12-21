package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

type windowBackend struct {
	fakeBackend
	hours int
	by    string
}

func (b *windowBackend) FiguresWindow(context.Context) (FiguresWindow, error) {
	return FiguresWindow{Hours: b.hours, MaxHours: 168, KeptDays: 7}, nil
}

func (b *windowBackend) SetFiguresWindow(ctx context.Context, hours int, by string) (FiguresWindow, error) {
	if hours < 1 || hours > 168 {
		return FiguresWindow{}, fmt.Errorf("1 to 168 hours, not %d: %w", hours, ErrInvalid)
	}
	b.hours, b.by = hours, by
	return b.FiguresWindow(ctx)
}

// How long worker figures stay at full detail is a setting,
// read and changed through the API.
func TestTheFiguresWindowIsReadAndSet(t *testing.T) {
	t.Parallel()
	b := &windowBackend{hours: 24}
	ts := newTestServer(t, b)
	got := call(t, ts, "GET", "/workers/figures-window", "")
	var w FiguresWindow
	if got.code != http.StatusOK || json.Unmarshal([]byte(got.body), &w) != nil || w.Hours != 24 || w.MaxHours != 168 {
		t.Fatalf("GET = %d %s; want 24 of at most 168", got.code, got.body)
	}
	got = call(t, ts, "PUT", "/workers/figures-window", `{"hours":6,"by":"ann"}`)
	if got.code != http.StatusOK || b.hours != 6 || b.by != "ann" {
		t.Errorf("PUT = %d %s; kept %d by %q", got.code, got.body, b.hours, b.by)
	}
	if got := call(t, ts, "PUT", "/workers/figures-window", `{"hours":0}`); got.code != http.StatusBadRequest {
		t.Errorf("PUT 0 = %d %s; want 400", got.code, got.body)
	}
	if got := call(t, ts, "PUT", "/workers/figures-window", `{"hours":6,"extra":1}`); got.code != http.StatusBadRequest {
		t.Errorf("PUT with an unknown field = %d; want 400", got.code)
	}
	none := newTestServer(t, &fakeBackend{})
	if got := call(t, none, "GET", "/workers/figures-window", ""); got.code != http.StatusNotFound {
		t.Errorf("a server keeping no workers = %d; want 404", got.code)
	}
}
