package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

func TestACriteriaEditIsListedOnceUntilItIsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "afm.db")
	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	e := CriteriaEdit{RunID: 3, Ticket: "ABC-12", Add: []string{"b", "c"}, Remove: []string{"a"}, Why: "no"}
	first, err := st.AddCriteriaEdit(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	// The same change, met again by a later run, in another order.
	again, err := st.AddCriteriaEdit(ctx, CriteriaEdit{RunID: 4, Ticket: "ABC-12", Add: []string{"c", "b"}, Remove: []string{"a"}, Why: "still no"})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID || again.Why != "still no" {
		t.Errorf("again = %+v, want edit %d with the latest reason", again, first.ID)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	// It outlives the server.
	if st, err = Open(ctx, path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	open, err := st.OpenCriteriaEdits(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || !slices.Equal(open[0].Add, []string{"b", "c"}) || !slices.Equal(open[0].Remove, []string{"a"}) || open[0].RunID != 3 {
		t.Fatalf("open = %+v, want the one edit", open)
	}
	checkClosing(t, st, first.ID, e)
}

// checkClosing closes edit id, once, and keeps e again as a new one.
func checkClosing(t *testing.T, st *Store, id int64, e CriteriaEdit) {
	t.Helper()
	ctx := context.Background()
	if err := st.CloseCriteriaEdit(ctx, id, "ann"); err != nil {
		t.Fatal(err)
	}
	if err := st.CloseCriteriaEdit(ctx, id, "ann"); !errors.Is(err, ErrEditClosed) {
		t.Errorf("close again = %v, want ErrEditClosed", err)
	}
	if err := st.CloseCriteriaEdit(ctx, 99, "ann"); !errors.Is(err, ErrNotFound) {
		t.Errorf("close an unknown one = %v, want ErrNotFound", err)
	}
	if open, err := st.OpenCriteriaEdits(ctx); err != nil || len(open) != 0 {
		t.Errorf("open = %+v, %v; want none", open, err)
	}
	// Met again after it was closed, it is a new pending change.
	if next, err := st.AddCriteriaEdit(ctx, e); err != nil || next.ID == id {
		t.Errorf("after closing = %+v, %v; want a new edit", next, err)
	}
}
