package link

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// ResourcesPath is the link route a worker sends its resources report to
// , about every 30 seconds. The machine is the one its key
// proved, so it needs no other credential.
const ResourcesPath = "/link/resources"

// KeepResources is the conductor taking machine's resources report; its
// error is said to the worker.
type KeepResources func(ctx context.Context, machine string, r *workerproto.Resources) error

func (s *Server) resources(w http.ResponseWriter, r *http.Request) {
	m, _ := MachineFrom(r.Context())
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "read the report: "+err.Error(), http.StatusBadRequest)
		return
	}
	msg, err := workerproto.Decode(raw)
	if err != nil {
		http.Error(w, "read the report: "+err.Error(), http.StatusBadRequest)
		return
	}
	res, ok := msg.(*workerproto.Resources)
	if !ok {
		http.Error(w, fmt.Sprintf("a %s message is not a resources report", msg.Kind()), http.StatusBadRequest)
		return
	}
	if res.Machine != m.Name {
		http.Error(w, fmt.Sprintf("this key is machine %s's, so it may not report for %s", m.Name, res.Machine), http.StatusForbidden)
		return
	}
	if err := s.o.Resources(r.Context(), m.Name, res); err != nil {
		s.o.Log.Warn("refused a worker's resources", "machine", m.Name, "err", err)
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// SendResources sends this machine's resources report to the conductor
// over the route in use, so the client is a worker's resource sender. A
// conductor older than a field of the report refuses it by name, so it is
// sent the report without that field.
func (c *Client) SendResources(ctx context.Context, r *workerproto.Resources) error {
	if c.d.Current().Route.Addr == "" {
		if _, err := c.d.Pick(ctx); err != nil {
			return err
		}
	}
	status, msg, err := c.postResources(ctx, r)
	for err == nil && status == http.StatusBadRequest {
		older, ok := withoutRefused(*r, msg)
		if !ok {
			break
		}
		r = &older
		status, msg, err = c.postResources(ctx, r)
	}
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return fmt.Errorf("the conductor refused the resources report: %d %s: %s", status, http.StatusText(status), msg)
	}
	return nil
}

// withoutRefused is r without the field an older conductor's refusal names,
// and false when it names none that r may leave out.
func withoutRefused(r workerproto.Resources, refusal string) (workerproto.Resources, bool) {
	switch {
	case r.OS != "" && strings.Contains(refusal, `unknown field "os"`):
		r.OS = ""
	case len(r.Checks) > 0 && strings.Contains(refusal, `unknown field "checks"`):
		r.Checks = nil
	default:
		return r, false
	}
	return r, true
}

// postResources posts r once, and returns the conductor's status and what
// it said.
func (c *Client) postResources(ctx context.Context, r *workerproto.Resources) (int, string, error) {
	raw, err := workerproto.Encode(r)
	if err != nil {
		return 0, "", fmt.Errorf("encode the resources report: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://conductor"+ResourcesPath, bytes.NewReader(raw))
	if err != nil {
		return 0, "", fmt.Errorf("send resources to the conductor: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	// The conductor keeps the latest figures, so one sent twice is one.
	req.Header.Set(ResendKey, rand.Text())
	res, err := c.http.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("send resources to the conductor: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	msg, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	return res.StatusCode, strings.TrimSpace(string(msg)), nil
}
