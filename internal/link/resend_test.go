package link

import (
	"bytes"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
)

// failing is a transport whose every send fails, as a connection cut
// after the conductor read the request does, counting the sends.
type failing struct{ sends atomic.Int32 }

func (f *failing) RoundTrip(*http.Request) (*http.Response, error) {
	f.sends.Add(1)
	return nil, errors.New("connection reset by peer")
}

// the link sent again any request whose body it could read again,
// so a work request was sent twice and its first answer, a grant the desk
// had already marked taken, was lost. Only a request its sender marks as
// safe to send again is sent again.
func TestTheLinkResendsOnlyARequestMarkedSafeToResend(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		key   string
		sends int32
	}{
		{"marked", "k1", sendTries},
		{"not marked", "", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := &failing{}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://conductor/workers/ann/work", bytes.NewReader([]byte("{}")))
			if err != nil {
				t.Fatal(err)
			}
			if tt.key != "" {
				req.Header.Set(ResendKey, tt.key)
			}
			res, err := (&retrying{next: f}).RoundTrip(req)
			if err == nil {
				_ = res.Body.Close()
				t.Fatal("a send that always fails succeeded")
			}
			if got := f.sends.Load(); got != tt.sends {
				t.Errorf("sends = %d; want %d", got, tt.sends)
			}
		})
	}
}
