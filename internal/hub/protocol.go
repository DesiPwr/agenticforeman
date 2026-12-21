package hub

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
)

// MCP over stdio is JSON-RPC 2.0, one message per line. The hub needs only
// the handshake, ping and the two tool methods, so it speaks them directly
// rather than adding an SDK dependency.

// latestProtocol is the newest MCP version the hub speaks; a client asking
// for one the hub does not know gets this one, as the spec allows.
const latestProtocol = "2025-06-18"

var protocols = []string{"2024-11-05", "2025-03-26", latestProtocol}

// JSON-RPC error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeNoMethod       = -32601
	codeBadParams      = -32602
)

// maxLine bounds one message; a contract proposal is the largest a tool takes.
const maxLine = 8 << 20

type request struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Serve reads requests from r and writes responses to w until r ends or ctx
// is done. Notifications get no response.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), maxLine)
	enc := json.NewEncoder(w)
	for sc.Scan() {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("hub: %w", err)
		}
		if len(sc.Bytes()) == 0 {
			continue
		}
		resp, ok := s.handle(ctx, sc.Bytes())
		if !ok {
			continue
		}
		if err := enc.Encode(resp); err != nil {
			return fmt.Errorf("hub: write response: %w", err)
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("hub: read request: %w", err)
	}
	return nil
}

// handle answers one line, and reports false for a notification, which
// gets no answer.
func (s *Server) handle(ctx context.Context, line []byte) (response, bool) {
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		return failure(json.RawMessage("null"), codeParse, "parse error: "+err.Error()), true
	}
	if len(req.ID) == 0 {
		return response{}, false
	}
	// JSON-RPC lets a request's id be null, but MCP does not, and an answer
	// with a null id could not be told apart from a parse error's.
	if string(req.ID) == "null" {
		return failure(req.ID, codeInvalidRequest, "invalid request: id must not be null"), true
	}
	switch req.Method {
	case "initialize":
		return success(req.ID, handshake(req.Params)), true
	case "ping":
		return success(req.ID, struct{}{}), true
	case "tools/list":
		return success(req.ID, map[string]any{"tools": s.Tools()}), true
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			// Every call is logged, including one too malformed to name its tool.
			err = fmt.Errorf("tools/call params: %w", err)
			if logErr := s.logCall(ctx, "", req.Params, err); logErr != nil {
				err = fmt.Errorf("%w; the call could not be logged: %w", err, logErr)
			}
			return failure(req.ID, codeBadParams, err.Error()), true
		}
		return success(req.ID, s.Call(ctx, p.Name, p.Arguments)), true
	default:
		return failure(req.ID, codeNoMethod, "method not found: "+req.Method), true
	}
}

// handshake answers initialize: the protocol version and the tools capability.
func handshake(params json.RawMessage) any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p) // a bad version field just gets ours
	version := latestProtocol
	if slices.Contains(protocols, p.ProtocolVersion) {
		version = p.ProtocolVersion
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      map[string]string{"name": "afm-hub", "version": "0.1"},
	}
}

func success(id json.RawMessage, result any) response {
	return response{JSONRPC: "2.0", ID: id, Result: result}
}

func failure(id json.RawMessage, code int, msg string) response {
	return response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}
