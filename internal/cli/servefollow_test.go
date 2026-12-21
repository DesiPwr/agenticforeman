package cli

import (
	"bytes"
	"context"
	"testing"
	"time"
)

func TestServeFollowEvery(t *testing.T) {
	var got ServeOptions
	var stderr bytes.Buffer
	a := App{Stdout: &bytes.Buffer{}, Stderr: &stderr, ServeFn: func(_ context.Context, o ServeOptions) error { got = o; return nil }}
	if code := a.Run(context.Background(), []string{"serve", "--follow-every", "10m"}); code != exitOK || got.FollowEvery != 10*time.Minute {
		t.Fatalf("exit %d, options %+v, stderr %q; want follow every 10 minutes", code, got, stderr.String())
	}
	if code := a.Run(context.Background(), []string{"serve", "--follow-every", "0s"}); code != exitUsage {
		t.Fatalf("exit %d; want a zero interval refused", code)
	}
}
