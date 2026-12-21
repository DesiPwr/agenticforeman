package hub

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// twoRepoFixture is a run over o/api and o/web. o/api has a backend surface
// covering src/** and each repo has a migrations surface the DB agent owns;
// DEV-1 is built in o/api and DEV-2 in o/web.
func twoRepoFixture(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t)
	ctx := context.Background()
	run, err := f.st.CreateRun(ctx, store.Run{Epic: "E", StartedBy: "naresh", State: "running", Repo: "o/api"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetRunRepos(ctx, run.ID, []store.RunRepo{{Repo: "o/api"}, {Repo: "o/web"}}); err != nil {
		t.Fatal(err)
	}
	for _, sf := range []store.Surface{
		{RunID: run.ID, Repo: "o/api", Name: "backend", Paths: []string{"src/**"}},
		{RunID: run.ID, Repo: "o/api", Name: "migrations", Paths: []string{"db/"}, Owner: RoleDB},
		{RunID: run.ID, Repo: "o/web", Name: "migrations", Paths: []string{"db/"}, Owner: RoleDB},
	} {
		if err := f.st.SaveSurface(ctx, sf); err != nil {
			t.Fatal(err)
		}
	}
	for key, repo := range map[string]string{"DEV-1": "o/api", "DEV-2": "o/web"} {
		if err := f.st.SaveTicket(ctx, store.Ticket{RunID: run.ID, Key: key, Repo: repo, State: "building"}); err != nil {
			t.Fatal(err)
		}
	}
	f.run = run
	return f
}

func TestABackendSurfaceNeverMatchesAWebReposFiles(t *testing.T) {
	f := twoRepoFixture(t)
	ctx := context.Background()
	root := t.TempDir()

	web := editor(t, f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2"), root)
	if out := web("Write", "file_path", filepath.Join(root, "src", "app.ts")); out != nil {
		t.Errorf("web ticket editing its own src/app.ts = %v, want it allowed: o/api's backend surface is not in o/web", out)
	}
	api := editor(t, f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1"), root)
	if out := api("Write", "file_path", filepath.Join(root, "src", "main.go")); out == nil {
		t.Error("api ticket editing src/main.go with no lease was allowed, want it denied")
	}

	got, err := UnleasedFiles(ctx, f.st, f.run.ID, "DEV-2", []string{"src/app.ts", "db/001.sql"})
	if err != nil {
		t.Fatal(err)
	}
	want := []Violation{{Path: "db/001.sql", Surface: "o/web:migrations"}}
	if len(got) != 1 || got[0] != want[0] {
		t.Errorf("UnleasedFiles(DEV-2) = %+v, want %+v: only its own repo's migrations", got, want)
	}

	// A web ticket cannot claim the backend surface: it is not in its repo.
	callFails(t, f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2"), "claim", `{"surface":"backend","reason":"r"}`, "o/api")
}

// In a run of two repos, the contract change and pause events name their
// surface repo:name, so the timeline shows which repo's.
func TestContractEventsNameTheSurfacesRepoInARunOfSeveral(t *testing.T) {
	f := twoRepoFixture(t)
	if err := f.st.SaveTicket(context.Background(), store.Ticket{RunID: f.run.ID, Key: "DEV-3", Repo: "o/web", State: "building"}); err != nil {
		t.Fatal(err)
	}
	architect := f.server(t, RoleArchitect, "architect", "")
	f.link(t, "DEV-2", "migrations", store.RelProduces)
	f.link(t, "DEV-3", "migrations", store.RelConsumes)
	call(t, f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2"), "contract_propose", `{"surface":"migrations","text":"v1\n"}`)
	call(t, architect, "contract_freeze", `{"surface":"o/web:migrations","version":1}`)
	consumer := f.server(t, RoleBuilder, "builder-DEV-3", "DEV-3")
	ask := func() int64 {
		return decodeChange(t, call(t, consumer, "contract_change", `{"surface":"migrations","change":"add a column","reason":"needed"}`)).Request
	}
	call(t, architect, "contract_change_decide", `{"request":`+itoa(ask())+`,"accept":false,"reason":"no"}`)
	call(t, architect, "contract_change_decide", `{"request":`+itoa(ask())+`,"accept":true,"reason":"ok","text":"v2\n"}`)
	for _, kind := range []string{EventContractChangeRequested, EventContractChangeRefused, EventContractChangeAccepted, EventContractPaused} {
		evs := f.eventsOf(t, kind)
		if len(evs) == 0 {
			t.Errorf("no %s event", kind)
		}
		for _, e := range evs {
			if !strings.Contains(e.Body, `"surface":"o/web:migrations"`) {
				t.Errorf("%s event body = %s, want surface o/web:migrations", kind, e.Body)
			}
		}
	}
}

func TestTwoReposMigrationsLeasesAreGrantedAtOnce(t *testing.T) {
	f := twoRepoFixture(t)
	ctx := context.Background()
	var reqs []int64
	for _, key := range []string{"DEV-1", "DEV-2"} {
		var out leaseOut
		if err := json.Unmarshal([]byte(call(t, f.server(t, RoleBuilder, "builder-"+key, key), "claim",
			`{"surface":"migrations","reason":"a table"}`)), &out); err != nil {
			t.Fatal(err)
		}
		reqs = append(reqs, out.Request)
	}
	db := f.server(t, RoleDB, "db", "")
	for _, id := range reqs {
		args, _ := json.Marshal(map[string]any{"request": id, "yes": true, "reason": "ok", "migration": "0042"})
		call(t, db, "grant", string(args))
	}
	leases, err := f.st.ListLeases(ctx, f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range leases {
		if l.State != store.LeaseGranted {
			t.Errorf("lease %d (%s in %s) is %s, want granted", l.ID, l.TicketKey, l.Repo, l.State)
		}
	}
	root := t.TempDir()
	web := editor(t, f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2"), root)
	if out := web("Write", "file_path", filepath.Join(root, "db", "0042.sql")); out != nil {
		t.Errorf("web ticket editing under its migrations lease = %v, want it allowed", out)
	}
}
