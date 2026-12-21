package cli

import (
	"bytes"
	"context"
	"testing"
	"time"
)

func TestServePlanAge(t *testing.T) {
	var got ServeOptions
	var stderr bytes.Buffer
	a := App{Stdout: &bytes.Buffer{}, Stderr: &stderr, ServeFn: func(_ context.Context, o ServeOptions) error { got = o; return nil }}
	if code := a.Run(context.Background(), []string{"serve", "--plan-age", "72h"}); code != exitOK || got.PlanAge != 72*time.Hour {
		t.Fatalf("exit %d, options %+v, stderr %q; want plans to wait 72 hours", code, got, stderr.String())
	}
	if code := a.Run(context.Background(), []string{"serve", "--plan-age", "0s"}); code != exitUsage {
		t.Fatalf("exit %d; want a zero age refused", code)
	}
}
