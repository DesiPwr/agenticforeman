package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"testing"
)

// appliedMigrations pins every released migration by its SHA-256. A store in
// the field has already run them, so editing one would leave those stores
// with a schema the code no longer describes. Change the schema by adding a
// migration and its hash at the end; never edit a line here.
var appliedMigrations = []string{
	"c22f0d622e1df8c8c3d5cea7a4257676087d92d70f572c17bf729095ad35a319",
	"2d580465630833bf1f4e8b06b5b09edb181f66d2658fb9baec8bb631d1a66276",
	"c9316cbd3a416d13a0aca535e02eff53e78a0800b801f2a47740aa7d3975faf0",
	"163f2738166ad14968825b832299103fb33286c0f207f4395eb8b84a2b095976",
	"25f060865d923a3013592692f6ff618160dc94c3e03eb13335592c1bb3fc544c",
	"01ad6e2fe6102f64080ef38c3dc9491974b8aeea3523c289a9f18a0e8567a7ff",
	"6c666b14a9d4173824d22e4dd89b19fd3e7fcc96c49ff4bddc5b88260d696220",
	"ec39f9cfc6f61ea0bccd38291c4de20030dc3ce7f49f72d9f2115a07dbef39c8",
	"f2aa1a81a836efeb4bd93ac04be196ae667447d38125adb9df476431d3db4162",
	"c63f2bf052f3ca0561b88622c4306bab866487b38c43d34296681d44aed36779",
	"57e62abedaa4ac608bf1186825671fc7e4dd56f25f9ab21b19a7a0102e1dec78",
	"a8affba1c4d6d0d8572f1d499ee31aef99d89bd697771a160c084cc3fa26eae9",
	"d1e84296f9bb83d97fba4fef55242b0843d62065d9471826b1c9cb86d7953a58",
	"1ac405ddfbaa6a97bfc9d790b8a8c1f8dba26a06dfb71d4e19e6273dd461dcb0",
	"7b968d6ef84faecfab8f348147b720e970108b32613631dc7386f981b823d89f",
	"c49ccb812ab77f271c58b2852c16dd2c983bcd4102de66a6631fcc1eab6cff54",
	"198cf56027762c5e9d118e32e5e307677b999471e198724a218af095a244c71c",
	"c6de320315b88d05b273e2f4a242fe0bb21fcc91267bc21760d19442b40e28cf",
	"d97de3b885dbb082d6f4fc74b597cde1e678e2abc64fbe6d805ca75c494727c1",
	"0a6f76660beccd3adb2db38ff0760a9847018e71913da0445c50ca30910165b0",
	"4230428510cb47d6688b8d57629bb682a2913073846c93aa84ae771885ad88ce",
	"45b0c8d0c1d1618615e409fe6b92b9b84b45dae1b962a0a8a688a81bbd8138c7",
	"064ddf2443ef11cf0b012e6c3db547da7a3d846f36930ab0164cf9969725ac66",
	"eb47124077f7b6ae4893768c1d332f5bb5ebcecc49bf54645ee33c9bb366a246",
	"c6c0926c020adbe8d1ff5bb4f376eec74387a40673b9c20d2380db9a710d7dc3",
	"d58582905a3af265ed7f61cc39f479b0ead06805e830584ec2b07b59a2cf73bd",
	"19fd20505459c5b0ef3ae9d67622472f9dd11eab8e464821dd4cf7e6c9fdf765",
	"14d49a6fca702ea57706f77a513d7d3408ed35b31a9c55f5cf4f359ea7f76768",
	"ac5b1d7084c4c4205a6e86efba9efff8fd514385903acddda4e97df834fdd51b",
	"adf144379975d3533e5def084063b92c7addd38a5122bd76cd93bc393cc4c808",
	"d70e3f16b0c4831bca3295ec0799e7cf2a84a06680a1b4df29d450d7fd9eb6cc",
	"8871e28d19cbe2a86fe7bc257a62b6ba8ebb0199fd27f716b195dc535e3ac95d",
	"000b0505e9c51a995c965a3f330d3cd52e0a9185bfb20a98c18ef533990f98b1",
	"76a0c1d074b52f9830068c705dc7b7337f92bca96e61af8e3dbc140b3c868723",
	"cea51871e5d797c5dc9386f02e39439886df46ddcc7fd196e5edaea3b3b73432",
	"d8c42345d9a7f83453b93482bf4204530619bda08af4236ff068d7384f77e853",
	"38241c1d6d47c0160dfc33b74bd019fab1f63bc334fc4f781bb335339d5cc42f",
	"571249d7d61e1b06405ef29d31d14075317a48884bc6483de5584ac468272a71",
	"d1d73be82dafae57b79231baa2ba069ebb8f33ed9006ff610cfea8d0d68f69a2",
	"17db4fd369edb9244b9f91d9aeed145c3d04ad8ba6e95d06247f07a63527d11a",
	"587ab412a41bd25dbaf0ae4749eebda1a71b19bf0c5bd96518faad9902c4c595",
	"ea00b834b8526ec228bb64236c7bcd95ee942aa59771f3cfce5fe5fbde785330",
	"fed82d1b456bfa04ab8c4986e212ff1f722e083bca5bdc20e803b733370d25e3",
	"cd9e217809e7de5e871c44a187ae48784f45a7fabb9477d677373137cdeb3f03",
	"17c6c814303f47730519fd6c6fdc02e4dcc16ffea2c7827e28c0ea180d423dc7",
	"d149bf4126249c51833a06d3cf1788358fdfebbdc8f94e52b2228f09f6719b46",
	"0da5ba8c4b3b333aa88c14db6ec3a7a859f9c0bf328fa172582818a48d88b902",
	"3c7184eed7ccb6fd3ebdbf6c3bada4236fc074dfb0b4c1e022d41648c51e3424",
	"b030e3e0bd014496e2f14545394633c9b67709a11641a66a9a1b045934709421",
	"bcbbb8431cd876064ad301778661a73745ae187e583b3c9d562765129ce05593",
	"41dae3d0085cd20b1ea27db5ba740941a922af277260dfd38b148abfaf01ebb3",
	"0999e096ed651d02cdf081edbf60d6b7c566f1c859a676a6ce8b7bd4b2849450",
	"3a9d9b3d50bb9826468c1a4e76ddf597031c1653aa7702abe94f75d9ec8febab",
	"d6393e267bf9e7c2b13920ea90d2adbf7b5f7b5cf49e94215d56c3bc9596426b",
	"f74330e867d020adcf0857fabc51243b8e93fe596d334762eb4205c623e97bb9",
	"1d271eb4d7087d69b6e2700838c2b41b49436dc0d148b7e87f042c9528924db7",
	"2c738b7ccd4d57e40b0bbd6ecaf67dc94cdcc118b419e44d51cbc4db5b669563",
	"b8a6623c1d31c7dded8cbe7db62160a14a035a4026af20bb64668168d7df4e07",
	"a724f8fda4241adde618bf3ae2c56e02637288038750509a2c7a652c89453fe3",
	"3a613f6608d47575a828806eb3960c320f95a826999ec5d5a3e001a867772e70",
	"fe060f17c48ff792cdae00b0f4c2d5e550c9672e6ff9f3c456762ea1542b734a",
	"0948004144b094b9b069172be5fc1f341a70eaccb107c1771654fc90abaeb300",
	"fd2ca96568e8fac806bd2f8e2fd56ff6db36463f88a912fedc56850f65aa2994",
	"a1b3aebcb3d712dddac4cb049271b1d04b15dff2aea9747c3f7f8d591e32f084",
	"9dd1a21f628667763183554c111b4782b8989ae3f11daf13c6598c670167a577",
	"5ee5e641bed9eb3bde942cc6a87f83c25b94ea6549c07cd9998a102ffe3e2a06",
	"e7f8e122d115fd8de4e84bd96ad993e32a6e7c0e9d3a142f47580b52fdfa3275",
	"3c85de702a578b548e29e8a3c160a0c3c0106f748d377d0c8611568f663347c6",
	"2309d32717c3b65b28362cf1114112faafd3774e91bad749fec70c913ab34e93",
	"78f50f7c9a5e017a3fce6552c79ab3167232f1ecff89f0aafce767725095a7f0",
	"a70395ca2dc30b669e41aff1e84fb048c1e0145dd10a8a644348c970cc2df41e",
	"3366c29625ac7e1e2828711d153feba8dd81d0c52fe8343563acdc2262745bb8",
	"45333e7efeafedbf2a1eeee61a63ada78082af9effad9976966804db962a3724",
	"0666de8415a3a5accce4eed6614a7f3b907e6f1fb2b122af6055de03a4f42376",
	"6c0295cc958c69bda1085824de2a672617c930b2d1ed9ae472cfdad33ae53935",
	"aa867d84c47be11f242a2375c2e72081fb0b91f21258d87fb74d5836d46b0e11",
	"a593be2362add94fd70fa457055979089e7b549c14390d8d22a89b177b486e04",
	"729e2f3d422f987f2bd794b9c28e5d81a1cc293106f117e47a9b5209fc9d0ebd",
	"9a0109d51b15a1331bfc79558a0ff85bda0d3f11600b58cbe06bd449b3cbd420",
	"466ca9bc6975eb6cadc9d1bb1ba251fb2ddd34d8df8573bb4ad6ba7a5bbc6a12",
	"7c79d1a8cb3503c04db786346bea03885eda64605e65ba95408904462285c9df",
	"bf6a54e8c2840ff3c5cedbe825271081ed4d4361237a23efee74297f862a81e5",
	"5995cd2b7c70df90fd94ae85748b830dc131d3c706d3af3a82b54efb022e52d4",
	"fca9a9543a899db4c05c56b7cf4998933c1ecc8292f6b259ead6d3f56d5ffa92",
}

func TestAppliedMigrationsAreNeverEdited(t *testing.T) {
	t.Parallel()
	if len(migrations) < len(appliedMigrations) {
		t.Fatalf("%d migrations, but %d were released: one was removed", len(migrations), len(appliedMigrations))
	}
	for i, want := range appliedMigrations {
		sum := sha256.Sum256([]byte(migrations[i]))
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("migration %d hash = %s, want %s: add a new migration instead of editing this one", i+1, got, want)
		}
	}
	for i := len(appliedMigrations); i < len(migrations); i++ {
		sum := sha256.Sum256([]byte(migrations[i]))
		t.Errorf("migration %d has no pinned hash: add %q to appliedMigrations", i+1, hex.EncodeToString(sum[:]))
	}
}

func TestOpenAppliesEveryMigration(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	var version int
	if err := s.db.QueryRowContext(context.Background(), "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != len(migrations) {
		t.Errorf("schema version = %d, want %d", version, len(migrations))
	}
}

// TestEveryRecordCarriesItsRunID checks the schema itself: each table but
// runs has a run_id column that cannot be empty and points at a run.
func TestEveryRecordCarriesItsRunID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	want := []string{"tickets", "sessions", "messages", "tasks", "surfaces", "leases", "contracts", "contract_versions", "decisions", "events", "ticket_surfaces", "contract_pauses", "turn_usage"}

	rows, err := s.db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name != 'runs'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	_ = rows.Close()
	for _, w := range want {
		if !slices.Contains(tables, w) {
			t.Errorf("table %s is missing", w)
		}
	}
	for _, table := range tables {
		// A project and its history are what runs start from, so they outlive
		// them, as does a repo's stack peak, measured across runs and tries,
		// and a requirements document taken in for an epic, with its ledger,
		// its drafts, a delta's proposals and its events, a followed document
		// with the versions its reads took in, and the options an epic's
		// builds start from, and a ticket's epic as the tracker reported it,
		// which is the tracker's, not a run's, and a repo's name as GitHub
		// spells it, which is GitHub's, and the releases the server took,
		// which are the server's, and a ticket no kept project can build,
		// which no run holds, and the operator's switches, which are the
		// server's, and the worker machines, their history and figures, which
		// serve every run, as do the join links, requests, settings and
		// refusals; a machine's ticket lease carries its run; and a machine's
		// reports, alerts and slot suggestions, which are the machine's, and
		// a person's waivers of review findings, which are the ticket's, kept
		// for every run that builds it again, and an in-stack check's
		// measured use, which like a stack peak is measured across runs, and
		// the server's settings, which are the server's, and the machine a
		// person pinned a ticket to, which holds for every run that builds it
		// until it is removed, and a criteria edit afm could not write, which
		// waits for the operator after its run ends and may come from an
		// intake, with no run. A decision has a run or an intake:
		// checkRunOrIntake checks it.
		if slices.Contains([]string{"projects", "project_changes", "stack_peaks", "intake_docs", "intake_clauses",
			"intake_ledger", "intake_drafts", "intake_proposals", "intake_events", "person_decisions",
			"intake_follows", "intake_follow_news", "epic_builds", "ticket_epics", "repo_names", "release_takes", "unplaced_tickets",
			"switches", "machines", "machine_history", "machine_figures",
			"join_links", "machine_joins", "worker_settings", "worker_refusals",
			"machine_resources", "machine_alerts", "machine_suggestions", "review_waivers", "check_usage", "server_settings",
			"ticket_pins", "criteria_edits"}, table) {
			continue
		}
		var notNull, refs int
		err := s.db.QueryRowContext(ctx,
			`SELECT (SELECT "notnull" FROM pragma_table_info(?1) WHERE name = 'run_id'),
			        (SELECT count(*) FROM pragma_foreign_key_list(?1) WHERE "table" = 'runs' AND "from" = 'run_id')`,
			table).Scan(&notNull, &refs)
		if err != nil {
			t.Errorf("table %s has no run_id column: %v", table, err)
			continue
		}
		if notNull != 1 || refs != 1 {
			t.Errorf("table %s: run_id not null = %d, references runs = %d; want 1 and 1", table, notNull, refs)
		}
	}
}

// checkRunOrIntake checks person_decisions, whose intake questions have no
// run: run_id and intake_id each point at their table, and the schema
// refuses a row with both or neither.
func TestEveryDecisionHasARunOrAnIntake(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	var refs int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_foreign_key_list('person_decisions')
		WHERE ("table" = 'runs' AND "from" = 'run_id') OR ("table" = 'intake_docs' AND "from" = 'intake_id')`).Scan(&refs); err != nil || refs != 2 {
		t.Errorf("person_decisions references = %d, %v; want run_id to runs and intake_id to intake_docs", refs, err)
	}
	insert := `INSERT INTO person_decisions (run_id, intake_id, asker, question, tickets, hold, options, recommended, reason, state, created_at)
		VALUES (?, ?, 'a', 'q', '[]', '[]', '[]', 1, 'r', 'open', 'now')`
	for _, ids := range [][2]any{{nil, nil}, {mustCreateRun(t, s).ID, mustIntake(t, s)}} {
		if _, err := s.db.ExecContext(ctx, insert, ids[0], ids[1]); err == nil {
			t.Errorf("a decision with run %v and intake %v was kept", ids[0], ids[1])
		}
	}
}

func mustIntake(t *testing.T, s *Store) int64 {
	t.Helper()
	d, err := s.CreateIntake(context.Background(), IntakeDoc{Name: "schema-check", Version: "1", Epic: "DEV-1", Format: "markdown"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return d.ID
}
