package hub

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// crossRepoAPI is twoRepoFixture with o/api's backend produced by DEV-1 and
// consumed by DEV-2 in o/web and DEV-3 in o/api.
func crossRepoAPI(t *testing.T) fixture {
	t.Helper()
	f := twoRepoFixture(t)
	if err := f.st.SaveTicket(context.Background(), store.Ticket{RunID: f.run.ID, Key: "DEV-3", Repo: "o/api", State: "building"}); err != nil {
		t.Fatal(err)
	}
	f.link(t, "DEV-1", "backend", store.RelProduces)
	f.link(t, "DEV-2", "backend", store.RelConsumes)
	f.link(t, "DEV-3", "backend", store.RelConsumes)
	return f
}

// A contract is its producer's repo's: a web builder may read o/api's
// contract but not propose one.
func TestOnlyTheSurfacesRepoProposesItsContract(t *testing.T) {
	f := crossRepoAPI(t)
	web := f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2")
	callFails(t, web, "contract_propose", `{"surface":"backend","text":"v1\n"}`, "o/api")
	callFails(t, web, "contract_propose", `{"surface":"o/api:backend","text":"v1\n"}`, "o/api")
	if got, err := f.st.ListContractVersions(context.Background(), f.run.ID, "o/api:backend"); err != nil || len(got) != 0 {
		t.Fatalf("versions after the web proposals = %+v, %v; want none", got, err)
	}

	call(t, f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1"), "contract_propose", `{"surface":"backend","text":"v1\n"}`)
	call(t, f.server(t, RoleArchitect, "architect", ""), "contract_freeze", `{"surface":"o/api:backend","version":1}`)
	var out contractOut
	if err := json.Unmarshal([]byte(call(t, web, "contract_get", `{"surface":"backend"}`)), &out); err != nil {
		t.Fatal(err)
	}
	if out.Version != 1 || out.Text != "v1\n" {
		t.Errorf("web contract_get = %+v, want o/api's v1", out)
	}
}

// A contract change after freeze pauses its consumers in every repo of the
// run, as within one repo.
func TestAFrozenContractChangePausesConsumersInEveryRepo(t *testing.T) {
	f := crossRepoAPI(t)
	producer := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	architect := f.server(t, RoleArchitect, "architect", "")
	call(t, producer, "contract_propose", `{"surface":"backend","text":"GET /a\n"}`)
	call(t, architect, "contract_freeze", `{"surface":"o/api:backend","version":1}`)
	call(t, producer, "contract_propose", `{"surface":"backend","text":"GET /b\n"}`)
	var out frozenOut
	if err := json.Unmarshal([]byte(call(t, architect, "contract_freeze", `{"surface":"o/api:backend","version":2}`)), &out); err != nil {
		t.Fatal(err)
	}
	if want := []string{"DEV-2", "DEV-3"}; !slices.Equal(out.Paused, want) {
		t.Errorf("paused = %v, want %v: the web consumer and the api one", out.Paused, want)
	}
	for _, key := range []string{"DEV-2", "DEV-3"} {
		ps := f.pauses(t, key)
		if len(ps) != 1 || ps[0].Repo != "o/api" || ps[0].Surface != "backend" || ps[0].ToVersion != 2 {
			t.Errorf("%s's open pauses = %+v, want one on o/api:backend to v2", key, ps)
		}
	}
	// The paused web builder may call nothing but the hub until it acks.
	if _, denied := f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2").paused(context.Background(), "Bash"); !denied {
		t.Error("the paused web builder may still run Bash")
	}
}
