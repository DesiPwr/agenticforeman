package hub

import (
	"bufio"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// serve feeds lines to a builder's server over its stdio loop and returns
// each response line decoded.
func serve(t *testing.T, lines ...string) []map[string]any {
	t.Helper()
	f := newFixture(t)
	s := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	var out strings.Builder
	if err := s.Serve(context.Background(), strings.NewReader(strings.Join(lines, "\n")+"\n"), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	var got []map[string]any
	sc := bufio.NewScanner(strings.NewReader(out.String()))
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("response %q: %v", sc.Text(), err)
		}
		got = append(got, m)
	}
	return got
}

func TestServeHandshakeListAndCall(t *testing.T) {
	got := serve(t,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"contract_freeze","arguments":{"surface":"invoice-api","version":1}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"inbox"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"ping"}`,
	)
	if len(got) != 5 {
		t.Fatalf("got %d responses, want 5 (none for the notification): %v", len(got), got)
	}

	init := got[0]["result"].(map[string]any)
	if init["protocolVersion"] != "2025-06-18" || init["capabilities"].(map[string]any)["tools"] == nil {
		t.Errorf("initialize = %v, want the client's version echoed and tools offered", init)
	}

	var names []string
	for _, tool := range got[1]["result"].(map[string]any)["tools"].([]any) {
		m := tool.(map[string]any)
		names = append(names, m["name"].(string))
		if m["inputSchema"].(map[string]any)["type"] != "object" {
			t.Errorf("tool %v has no object input schema", m)
		}
	}
	if strings.Contains(strings.Join(names, ","), "contract_freeze") {
		t.Errorf("builder's tools/list = %v, want no contract_freeze", names)
	}

	refused := got[2]["result"].(map[string]any)
	if refused["isError"] != true || !strings.Contains(textOf(refused), "refused") {
		t.Errorf("builder's contract_freeze = %v, want a refusal", refused)
	}
	if ok := got[3]["result"].(map[string]any); ok["isError"] == true {
		t.Errorf("inbox = %v, want success", ok)
	}
	if got[4]["id"] != float64(5) || got[4]["result"] == nil {
		t.Errorf("ping = %v, want an empty result", got[4])
	}
}

func textOf(result map[string]any) string {
	content := result["content"].([]any)
	return content[0].(map[string]any)["text"].(string)
}

func TestServeOldClientVersionGetsOurs(t *testing.T) {
	got := serve(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2023-01-01"}}`)
	if v := got[0]["result"].(map[string]any)["protocolVersion"]; v != latestProtocol {
		t.Errorf("protocolVersion = %v, want %s", v, latestProtocol)
	}
}

func TestServeErrors(t *testing.T) {
	got := serve(t,
		`not json`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":"nope"}`,
		`{"jsonrpc":"2.0","id":null,"method":"ping"}`,
		``,
	)
	want := []float64{codeParse, codeNoMethod, codeBadParams, codeInvalidRequest}
	if len(got) != len(want) {
		t.Fatalf("got %d responses, want %d: %v", len(got), len(want), got)
	}
	for i, code := range want {
		e, ok := got[i]["error"].(map[string]any)
		if !ok || e["code"] != code {
			t.Errorf("response %d = %v, want error code %v", i, got[i], code)
		}
	}
}

func TestServeNullIDIsInvalid(t *testing.T) {
	got := serve(t, `{"jsonrpc":"2.0","id":null,"method":"tools/call","params":{"name":"inbox"}}`)
	if len(got) != 1 {
		t.Fatalf("got %d responses, want 1: %v", len(got), got)
	}
	e, ok := got[0]["error"].(map[string]any)
	if !ok || e["code"] != float64(codeInvalidRequest) || got[0]["id"] != nil {
		t.Errorf("null id = %v, want an invalid-request error with a null id", got[0])
	}
}

func TestServeLogsUnparseableCall(t *testing.T) {
	f := newFixture(t)
	s := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":"nope"}` + "\n"
	var out strings.Builder
	if err := s.Serve(context.Background(), strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	ev := f.events(t)
	if len(ev) != 1 || ev[0].Kind != EventToolCall {
		t.Fatalf("events = %+v, want one tool_call", ev)
	}
	var rec CallRecord
	if err := json.Unmarshal([]byte(ev[0].Body), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Outcome != OutcomeError || rec.Agent != "builder-DEV-1" || !strings.Contains(rec.Detail, "params") {
		t.Errorf("logged %+v, want an error outcome naming the bad params", rec)
	}
}

func TestServeStopsWhenContextEnds(t *testing.T) {
	f := newFixture(t)
	s := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out strings.Builder
	err := s.Serve(ctx, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), &out)
	if err == nil || out.Len() != 0 {
		t.Errorf("Serve after cancel = %v with %q, want the context error and no output", err, out.String())
	}
}
