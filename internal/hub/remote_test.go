package hub

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Forwarding a builder's lines to a server's HandleLine answers exactly
// as Serve answers them over stdio, and a line the conductor would not
// answer gets a JSON-RPC error saying why, notifications none.
func TestForwardAnswersAsServe(t *testing.T) {
	lines := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"contract_freeze","arguments":{"surface":"s","version":1}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"inbox"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"nope"}`,
	}
	in := strings.Join(lines, "\n") + "\n"
	run := func(network bool) string {
		f := newFixture(t)
		s := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
		var out strings.Builder
		var err error
		if network {
			err = Forward(context.Background(), strings.NewReader(in), &out, func(ctx context.Context, line []byte) ([]byte, error) {
				b, ok, err := s.HandleLine(ctx, line)
				if !ok {
					return nil, err
				}
				return b, err
			})
		} else {
			err = s.Serve(context.Background(), strings.NewReader(in), &out)
		}
		if err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	stdio, network := run(false), run(true)
	if stdio != network {
		t.Errorf("over the network:\n%s\nover stdio:\n%s", network, stdio)
	}
	if n := strings.Count(network, "\n"); n != 5 {
		t.Errorf("%d answers; want 5, none for the notification", n)
	}

	var out strings.Builder
	refuse := func(context.Context, []byte) ([]byte, error) {
		return nil, errors.New("lease L1 was revoked: the machine went offline")
	}
	if err := Forward(context.Background(), strings.NewReader(lines[1]+"\n"+lines[4]+"\n"), &out, refuse); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if strings.Count(got, "\n") != 1 || !strings.Contains(got, `"id":4`) || !strings.Contains(got, "lease L1 was revoked") || !strings.Contains(got, "-32000") {
		t.Errorf("refused answers = %q; want one error for id 4 naming the revoked lease", got)
	}
}
