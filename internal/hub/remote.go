package hub

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
)

// codeServer is the JSON-RPC code of an answer the conductor would not
// give, such as for a lease it took back.
const codeServer = -32000

// HandleLine answers one MCP request line as Serve does: the answer's
// line, or false for a notification, which gets none. The conductor
// answers a worker's agents with it, so the tools, answers and refusals
// over the network are the ones over stdio.
func (s *Server) HandleLine(ctx context.Context, line []byte) ([]byte, bool, error) {
	resp, ok := s.handle(ctx, line)
	if !ok {
		return nil, false, nil
	}
	out, err := json.Marshal(resp)
	if err != nil {
		return nil, false, fmt.Errorf("hub: encode the answer: %w", err)
	}
	return out, true, nil
}

// Send hands one request line to the conductor and returns its answer
// line, nil for a notification.
type Send func(ctx context.Context, line []byte) ([]byte, error)

// Forward serves the hub's tools on a worker: it reads MCP requests from r
// and writes the conductor's answer to each to w, unchanged, until r ends
// or ctx is done. A request the conductor would not answer, as for a lease
// taken back, gets a JSON-RPC error saying why.
func Forward(ctx context.Context, r io.Reader, w io.Writer, send Send) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), maxLine)
	for sc.Scan() {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("hub: %w", err)
		}
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		out, err := send(ctx, line)
		if err != nil {
			out, err = refusedLine(line, err)
			if err != nil {
				return err
			}
		}
		if out == nil {
			continue
		}
		if _, err := w.Write(append(out, '\n')); err != nil {
			return fmt.Errorf("hub: write response: %w", err)
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("hub: read request: %w", err)
	}
	return nil
}

// Local answers one tool on the worker itself, given its arguments.
type Local func(ctx context.Context, args json.RawMessage) (any, error)

// ForwardWith is Forward with the tools in local answered on this machine
// rather than the conductor, such as stack_test, whose stack runs here:
// their answers and failures read as the hub's own, and every other line
// goes to send.
func ForwardWith(ctx context.Context, r io.Reader, w io.Writer, send Send, local map[string]Local) error {
	return Forward(ctx, r, w, func(ctx context.Context, line []byte) ([]byte, error) {
		if out, ok := answerLocal(ctx, line, local); ok {
			return out, nil
		}
		return send(ctx, line)
	})
}

// answerLocal answers line when it calls a tool of local; false leaves it
// to the conductor.
func answerLocal(ctx context.Context, line []byte, local map[string]Local) ([]byte, bool) {
	var req request
	if json.Unmarshal(line, &req) != nil || req.Method != "tools/call" || len(req.ID) == 0 || string(req.ID) == "null" {
		return nil, false
	}
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(req.Params, &p) != nil {
		return nil, false
	}
	fn, ok := local[p.Name]
	if !ok {
		return nil, false
	}
	if len(p.Arguments) == 0 {
		p.Arguments = json.RawMessage(`{}`)
	}
	v, err := fn(ctx, p.Arguments)
	res := jsonResult(v)
	if err != nil {
		res = errorResult(fmt.Errorf("%s: %w", p.Name, err))
	}
	out, err := json.Marshal(success(req.ID, res))
	if err != nil {
		return nil, false
	}
	return out, true
}

// Allowed is whether an agent of role may call tool, as the hub's table
// says.
func Allowed(role, tool string) bool {
	all := tools()
	i := slices.IndexFunc(all, func(t Tool) bool { return t.Name == tool })
	return i >= 0 && all[i].allows(role)
}

// refusedLine is the error answer to line, nil when line is a
// notification, which gets no answer.
func refusedLine(line []byte, why error) ([]byte, error) {
	var req request
	if json.Unmarshal(line, &req) != nil {
		req.ID = json.RawMessage("null")
	}
	if len(req.ID) == 0 {
		return nil, nil
	}
	out, err := json.Marshal(failure(req.ID, codeServer, why.Error()))
	if err != nil {
		return nil, fmt.Errorf("hub: encode the refusal: %w", err)
	}
	return out, nil
}
