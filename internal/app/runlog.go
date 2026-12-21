package app

import (
	"context"
	"log/slog"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// runLog is a log handler that also keeps every line with a "run" attribute
// in the store, under that run, so GET /runs/{id}/log can page through what
// the server said about it. Each line still goes to next as before.
type runLog struct {
	next  slog.Handler
	st    *store.Store
	attrs []slog.Attr // from With, which loggers made for one run carry
}

func newRunLog(st *store.Store, next slog.Handler) *runLog {
	return &runLog{next: next, st: st}
}

// Enabled is next's: a line too quiet for the terminal is not kept either.
func (h *runLog) Enabled(ctx context.Context, l slog.Level) bool { return h.next.Enabled(ctx, l) }

// Handle writes the line to next, then keeps it if it names a run. A failed
// write to the store is dropped: logging it would come back here.
func (h *runLog) Handle(ctx context.Context, r slog.Record) error {
	err := h.next.Handle(ctx, r)
	var run int64
	attrs := map[string]string{}
	keep := func(a slog.Attr) bool {
		v := a.Value.Resolve()
		if a.Key == "run" {
			if id, ok := runID(v); ok {
				run = id
				return true
			}
		}
		attrs[a.Key] = v.String()
		return true
	}
	for _, a := range h.attrs {
		keep(a)
	}
	r.Attrs(keep)
	if run > 0 {
		l := toLogLine(run, r.Level.String(), r.Message, attrs)
		l.CreatedAt = r.Time
		_, _ = h.st.AppendLog(context.WithoutCancel(ctx), l)
	}
	return err //nolint:wrapcheck // next's errors are its own
}

// WithAttrs keeps the attributes, so a logger made for one run names it.
func (h *runLog) WithAttrs(as []slog.Attr) slog.Handler {
	return &runLog{next: h.next.WithAttrs(as), st: h.st, attrs: append(append([]slog.Attr(nil), h.attrs...), as...)}
}

// WithGroup groups next's lines; the kept line's attributes stay flat.
func (h *runLog) WithGroup(name string) slog.Handler {
	return &runLog{next: h.next.WithGroup(name), st: h.st, attrs: h.attrs}
}

func runID(v slog.Value) (int64, bool) {
	switch v.Kind() {
	case slog.KindInt64:
		return v.Int64(), true
	case slog.KindUint64:
		return int64(v.Uint64()), true //nolint:gosec // run IDs are small
	}
	return 0, false
}
