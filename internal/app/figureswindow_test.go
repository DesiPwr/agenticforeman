package app

import (
	"context"
	"errors"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The server reads and keeps the figures window, refusing one
// outside an hour to a week.
func TestTheServerKeepsTheFiguresWindow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	w, err := f.b.FiguresWindow(ctx)
	if err != nil || w.Hours != store.DefaultFiguresHours || w.MaxHours != store.MaxFiguresHours || w.KeptDays != 7 {
		t.Fatalf("window = %+v, %v; want the default", w, err)
	}
	if w, err := f.b.SetFiguresWindow(ctx, 12, "ann"); err != nil || w.Hours != 12 {
		t.Fatalf("set = %+v, %v; want 12", w, err)
	}
	if _, err := f.b.SetFiguresWindow(ctx, 0, "ann"); !errors.Is(err, api.ErrInvalid) {
		t.Errorf("set 0: err = %v; want ErrInvalid", err)
	}
	if s, err := f.st.WorkerSettings(ctx); err != nil || s.FiguresHours != 12 {
		t.Errorf("kept %+v, %v; want 12", s, err)
	}
}
