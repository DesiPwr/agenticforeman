package cli

import (
	"bytes"
	"context"
	"testing"
	"time"
)

// how long a worker may go without checking in is a setting of
// afm serve; zero or less is refused, and unset is the default.
func TestServeWorkerTimeout(t *testing.T) {
	t.Parallel()
	var got ServeOptions
	var stderr bytes.Buffer
	a := App{Stdout: &bytes.Buffer{}, Stderr: &stderr, ServeFn: func(_ context.Context, o ServeOptions) error { got = o; return nil }}
	if code := a.Run(context.Background(), []string{"serve", "--worker-timeout", "90s"}); code != exitOK || got.WorkerTimeout != 90*time.Second {
		t.Fatalf("exit %d, options %+v, stderr %q; want a 90s timeout", code, got, stderr.String())
	}
	if code := a.Run(context.Background(), []string{"serve"}); code != exitOK || got.WorkerTimeout != 0 {
		t.Fatalf("exit %d, timeout %s; want the default, zero", code, got.WorkerTimeout)
	}
	if code := a.Run(context.Background(), []string{"serve", "--worker-timeout", "0s"}); code != exitUsage {
		t.Fatalf("exit %d; want a zero timeout refused", code)
	}
}
