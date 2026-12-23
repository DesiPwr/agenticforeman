package hub

import (
	"strings"
	"testing"
)

// The gate's agents read the frozen contract of their ticket's surfaces, and
// are refused every tool that writes or changes one.
func TestTheGatesAgentsReadButNeverWriteContracts(t *testing.T) {
	f := newFixture(t)
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	call(t, builder, "contract_propose", `{"surface":"invoice-api","text":"v1 text"}`)
	call(t, f.server(t, RoleArchitect, "architect", ""), "contract_freeze", `{"surface":"invoice-api","version":1}`)

	for _, role := range []string{RoleReviewer, RoleQA} {
		s := f.server(t, role, role+"-DEV-1", "DEV-1")
		if got := call(t, s, "contract_get", `{"surface":"invoice-api"}`); !strings.Contains(got, "v1 text") {
			t.Errorf("%s contract_get = %s, want the frozen text", role, got)
		}
		for _, tool := range []string{"contract_propose", "contract_change", "contract_freeze", "contract_refuse", "contract_change_decide"} {
			callFails(t, s, tool, `{"surface":"invoice-api","text":"v2","version":1,"change":"x","reason":"y"}`, "refused")
		}
	}
}
