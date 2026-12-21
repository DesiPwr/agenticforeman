package claudecli

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// A turn that ended without a result, because the CLI fell over or the
// caller stopped it, is marked interrupted, so a hold for it is known as
// afm's fault without reading its text. A turn that failed is not.
func TestTurnsEndedWithoutAResultAreInterrupted(t *testing.T) {
	tests := []struct {
		prompt string
		cancel bool
		want   bool
	}{
		{prompt: "crash c", want: true},
		{prompt: "hang cancel", cancel: true, want: true},
		{prompt: "errorresult e"},
	}
	for _, tt := range tests {
		t.Run(tt.prompt, func(t *testing.T) {
			r, _ := testRunner(t, 30*time.Second)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.cancel {
				time.AfterFunc(300*time.Millisecond, cancel)
			}
			_, err := r.Start(ctx, Request{Dir: t.TempDir(), Prompt: tt.prompt})
			if err == nil {
				t.Fatal("Start: no error")
			}
			if got := errors.Is(err, runtime.ErrInterrupted); got != tt.want {
				t.Errorf("err = %v, interrupted %v, want %v", err, got, tt.want)
			}
		})
	}
}
