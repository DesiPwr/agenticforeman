package claudecli

import (
	"errors"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// TestErrorsAreRuntimeErrors guards that the errors the conductor acts on
// are the runtime's, so code holding only a runtime.Runtime can match them.
func TestErrorsAreRuntimeErrors(t *testing.T) {
	for _, tt := range []struct{ cli, rt error }{
		{ErrAuth, runtime.ErrAuth}, {ErrUsageCap, runtime.ErrUsageCap}, {ErrTimeCap, runtime.ErrTimeCap},
	} {
		if !errors.Is(tt.cli, tt.rt) {
			t.Errorf("%v is not %v", tt.cli, tt.rt)
		}
	}
}
