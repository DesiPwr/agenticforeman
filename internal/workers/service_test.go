package workers

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// clock is a test's time, moved by hand.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

type fixture struct {
	svc   *Service
	st    *store.Store
	clock *clock
	id    workerjoin.Identity
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	id, err := workerjoin.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	// The store stamps links with the real time, so the test's clock starts
	// there and is moved on by hand.
	c := &clock{t: time.Now().UTC()}
	svc, err := New(Config{
		Store: st, Identity: id, Server: "main", Version: "v1.0.0",
		Addresses: []string{"http://127.0.0.1:7070"},
		Servers:   func(context.Context) []string { return []string{"main", "other"} },
		Repos:     func(context.Context) ([]string, error) { return []string{"acme/a", "acme/b"}, nil },
		Now:       c.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return fixture{svc: svc, st: st, clock: c, id: id}
}

// link makes a new join link and returns its code.
func (f fixture) link(t *testing.T) string {
	t.Helper()
	l, err := f.svc.MakeJoinLink(context.Background(), "ann")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := workerjoin.ParseLink(l.Link)
	if err != nil {
		t.Fatalf("the link %q does not read: %v", l.Link, err)
	}
	if parsed.Fingerprint != f.id.Fingerprint() || !slices.Equal(parsed.Addresses, []string{"http://127.0.0.1:7070"}) {
		t.Fatalf("link %+v", parsed)
	}
	return parsed.Code
}

type asked struct {
	name string
	key  workerjoin.MachineKey
	id   string
	// link is the fingerprint of the machine's key for the link.
	link string
}

// ask sends a join request from a machine named name offering offer: the
// request names its link key, and its API key is to be sealed to k.
func (f fixture) ask(t *testing.T, code, name string, offer workerjoin.Offer) (asked, error) {
	t.Helper()
	k, err := workerjoin.NewMachineKey()
	if err != nil {
		t.Fatal(err)
	}
	linkKey, err := workerjoin.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	req := &workerproto.JoinRequest{Name: name, Owner: "bob", PublicKey: linkKey.PublicKey(), Fingerprint: linkKey.Fingerprint(),
		Servers: offer.Servers, Slots: offer.Slots, Repos: offer.Repos, Hours: "Mon-Fri 09:00-18:00", AFMVersion: "v1.0.0",
		Addresses: []string{}, Checks: []workerproto.Check{{Name: "Docker", OK: true, Detail: "running"}}}
	facts := workerjoin.Facts{MemoryMB: 32768, CPUs: 8, DockerUp: true, DockerMemoryMB: 8192, DiskFreeMB: 100000,
		ClaudeLoggedIn: true, PlanUsage: 0.1, GitHubLogin: "bob", PushRepos: []string{"acme/a", "acme/b"}}
	sub, err := workerjoin.NewSubmission(code, req, facts, k.Public())
	if err != nil {
		t.Fatal(err)
	}
	a, err := f.svc.Join(context.Background(), sub, "127.0.0.1")
	return asked{name: name, key: k, id: a.RequestID, link: linkKey.Fingerprint()}, err
}

// A machine is kept under the key it links with, which the link
// lets in once it is approved, and its API key is sealed to the key it
// sent for that alone.
func TestTheMachineIsKeptByItsLinkKey(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, err := f.ask(t, f.link(t), "box", fullOffer())
	must(t, err)
	m, err := f.st.MachineByName(ctx, "box")
	must(t, err)
	if m.Fingerprint != a.link {
		t.Fatalf("kept under %s, its link key is %s", m.Fingerprint, a.link)
	}
	_, err = f.svc.ApproveWorker(ctx, "box", api.WorkerApprove{By: "ann"})
	must(t, err)
	ans, err := f.svc.JoinAnswer(ctx, a.id)
	must(t, err)
	if _, secret, err := workerjoin.Wait(ctx, answerOnce{ans}, a.id, a.key, time.Millisecond); err != nil || secret == "" {
		t.Fatalf("the sealing key does not open the API key: %v", err)
	}
	// A request with nowhere to seal its key is refused.
	linkKey, err := workerjoin.NewIdentity()
	must(t, err)
	req := &workerproto.JoinRequest{Name: "ark", Owner: "bob", PublicKey: linkKey.PublicKey(), Fingerprint: linkKey.Fingerprint(),
		Servers: []string{"main"}, Slots: 1, Repos: []string{"acme/a"}, Addresses: []string{}, Checks: []workerproto.Check{}}
	sub, err := workerjoin.NewSubmission(f.link(t), req, workerjoin.Facts{}, "")
	must(t, err)
	if _, err := f.svc.Join(ctx, sub, "127.0.0.1"); !errors.Is(err, api.ErrInvalid) {
		t.Fatalf("a request with no sealing key = %v, want ErrInvalid", err)
	}
}

func fullOffer() workerjoin.Offer {
	return workerjoin.Offer{Servers: []string{"main", "other"}, Slots: 2, Repos: []string{"acme/a", "acme/b"}}
}

func TestHelloProvesTheConductorAndListsWhatItHas(t *testing.T) {
	f := newFixture(t)
	code := f.link(t)
	h, err := f.svc.JoinHello(context.Background(), workerjoin.HelloRequest{Code: code, Nonce: "n1"}, "127.0.0.1")
	if err != nil {
		t.Fatalf("JoinHello: %v", err)
	}
	if err := workerjoin.VerifyConductor(f.id.Fingerprint(), h.PublicKey, "n1", h.Signature); err != nil {
		t.Fatalf("the hello does not prove the conductor: %v", err)
	}
	if !slices.Equal(h.Repos, []string{"acme/a", "acme/b"}) || !slices.Equal(h.Servers, []string{"main", "other"}) {
		t.Fatalf("hello %+v", h)
	}
}

func TestALinkIsUsedOnce(t *testing.T) {
	f := newFixture(t)
	code := f.link(t)
	if _, err := f.ask(t, code, "box", fullOffer()); err != nil {
		t.Fatalf("first join: %v", err)
	}
	_, err := f.ask(t, code, "box2", fullOffer())
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "used already") {
		t.Fatalf("second join by one link = %v, want a conflict saying it was used", err)
	}
	if _, err := f.svc.JoinHello(context.Background(), workerjoin.HelloRequest{Code: code, Nonce: "n"}, "1.2.3.4"); err == nil ||
		!strings.Contains(err.Error(), "used already") {
		t.Fatalf("hello on a used link = %v", err)
	}
	l, _ := f.svc.JoinLink(context.Background())
	if l.State != api.LinkUsed || l.UsedBy != "box" || l.Link != "" {
		t.Fatalf("link after use %+v", l)
	}
	refusals, _ := f.svc.WorkerRefusals(context.Background())
	if len(refusals) < 2 || refusals[0].Who == "" || refusals[0].At.IsZero() {
		t.Fatalf("refused attempts were not recorded with who and when: %+v", refusals)
	}
}

func TestALinkExpires(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.SetJoinLinkHours(context.Background(), 2, "ann"); err != nil {
		t.Fatal(err)
	}
	code := f.link(t)
	f.clock.t = f.clock.t.Add(2*time.Hour + time.Second)
	_, err := f.ask(t, code, "box", fullOffer())
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("join after expiry = %v, want a conflict saying it expired", err)
	}
	if l, _ := f.svc.JoinLink(context.Background()); l.State != api.LinkExpired {
		t.Fatalf("state %s, want expired", l.State)
	}
}

func TestMakeNewTurnsTheOldLinkOff(t *testing.T) {
	f := newFixture(t)
	old := f.link(t)
	fresh := f.link(t)
	_, err := f.ask(t, old, "box", fullOffer())
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "turned off") {
		t.Fatalf("join by the old link = %v, want it refused as turned off", err)
	}
	if _, err := f.ask(t, fresh, "box", fullOffer()); err != nil {
		t.Fatalf("join by the new link: %v", err)
	}
	// Turn off leaves no live link.
	third := f.link(t)
	if l, err := f.svc.TurnOffJoinLink(context.Background(), "ann"); err != nil || l.State != api.LinkOff {
		t.Fatalf("TurnOffJoinLink = %+v, %v", l, err)
	}
	if _, err := f.ask(t, third, "box3", fullOffer()); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("join by a link turned off = %v", err)
	}
	if _, err := f.ask(t, "not-a-code", "box4", fullOffer()); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("join by an unknown code = %v", err)
	}
}

func TestTheRequestWaitsWithARecommendation(t *testing.T) {
	f := newFixture(t)
	a, err := f.ask(t, f.link(t), "box", workerjoin.Offer{Servers: []string{"main", "gone"}, Slots: 2, Repos: []string{"acme/a", "acme/b"}})
	must(t, err)
	ctx := context.Background()
	m, err := f.svc.Worker(ctx, "box")
	must(t, err)
	if m.State != store.MachineAsked || m.Recommendation == nil || m.Facts == nil || len(m.Checks) == 0 {
		t.Fatalf("machine %+v", m)
	}
	if m.Recommendation.Slots != 2 || !slices.Equal(m.Recommendation.Servers, []string{"main"}) {
		t.Fatalf("recommendation %+v", m.Recommendation)
	}
	if len(m.History) == 0 || m.History[0].What != "asked to join" || m.History[0].By != "bob" {
		t.Fatalf("history %+v", m.History)
	}
	items, err := f.svc.WorkerFeed(ctx)
	if err != nil || len(items) != 1 {
		t.Fatalf("WorkerFeed = %+v, %v", items, err)
	}
	wantJoinItem(t, items[0])
	if ans, err := f.svc.JoinAnswer(ctx, a.id); err != nil || ans.State != workerjoin.StateAsked {
		t.Fatalf("JoinAnswer = %+v, %v", ans, err)
	}
}

// wantJoinItem wants box's request in Needs you, saying what was left out,
// with Approve recommended, Adjust and Decline.
func wantJoinItem(t *testing.T, it api.FeedItem) {
	t.Helper()
	if it.Kind != api.InboxMachineJoin || it.Machine != "box" || !strings.Contains(it.Details, "gone") || !strings.Contains(it.Details, "not a server") {
		t.Fatalf("feed item %+v", it)
	}
	var opts []string
	for _, o := range it.Options {
		opts = append(opts, o.ID)
	}
	if !slices.Equal(opts, []string{api.OptionApprove, api.OptionAdjust, api.OptionDecline}) || !it.Options[0].Recommended {
		t.Fatalf("options %+v", it.Options)
	}
}

func TestApproveIssuesAKeyForThatMachineAlone(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, err := f.ask(t, f.link(t), "box", fullOffer())
	must(t, err)
	if _, _, err := f.svc.AuthenticateWorker(ctx, "box", "anything", "GET /workers/me"); !errors.Is(err, api.ErrUnauthorized) {
		t.Fatalf("an unapproved machine was let in: %v", err)
	}
	m, err := f.svc.ApproveWorker(ctx, "box", api.WorkerApprove{By: "ann"})
	must(t, err)
	if m.State != store.MachineApproved || m.SlotsAllowed != 2 || !slices.Equal(m.ReposAllowed, []string{"acme/a", "acme/b"}) {
		t.Fatalf("approved %+v", m)
	}
	ans, err := f.svc.JoinAnswer(ctx, a.id)
	if err != nil || ans.State != workerjoin.StateApproved {
		t.Fatalf("JoinAnswer = %+v, %v", ans, err)
	}
	approval, secret, err := workerjoin.Wait(ctx, answerOnce{ans}, a.id, a.key, time.Millisecond)
	must(t, err)
	if approval.Slots != 2 || approval.By != "ann" {
		t.Fatalf("approval %+v", approval)
	}
	if _, serves, err := f.svc.AuthenticateWorker(ctx, "box", secret, "GET /workers/me"); err != nil || !serves {
		t.Fatalf("the approved machine's key = %v (serves %v)", err, serves)
	}
	// Only the hash is kept: the store never holds the key itself.
	stored, _ := f.st.MachineByName(ctx, "box")
	if stored.KeyHash == secret || !workerjoin.SecretMatches(secret, stored.KeyHash) {
		t.Fatal("the store does not keep only the key's hash")
	}
	if _, err := f.svc.ApproveWorker(ctx, "box", api.WorkerApprove{By: "ann"}); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("approving twice = %v", err)
	}
	if items, _ := f.svc.WorkerFeed(ctx); len(items) != 0 {
		t.Fatalf("an approved machine still waits in Needs you: %+v", items)
	}
}

// answerOnce is a conductor that answers a poll with one answer.
type answerOnce struct{ a workerjoin.Answer }

func (answerOnce) Hello(context.Context, string, string) (workerjoin.Hello, error) {
	return workerjoin.Hello{}, nil
}
func (answerOnce) Submit(context.Context, workerjoin.Submission) (workerjoin.Asked, error) {
	return workerjoin.Asked{}, nil
}
func (o answerOnce) Poll(context.Context, string) (workerjoin.Answer, error) { return o.a, nil }

func TestApprovingWiderThanOfferedIsRefusedNarrowingKept(t *testing.T) {
	cases := []struct {
		name string
		a    api.WorkerApprove
	}{
		{"more slots", api.WorkerApprove{Slots: intp(3)}},
		{"a repo not offered", api.WorkerApprove{Repos: &[]string{"acme/a", "acme/z"}}},
		{"a server not offered", api.WorkerApprove{Servers: &[]string{"main", "zzz"}}},
		{"every server", api.WorkerApprove{Servers: &[]string{store.AllServers}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			_, err := f.ask(t, f.link(t), "box", fullOffer())
			must(t, err)
			if _, err := f.svc.ApproveWorker(context.Background(), "box", c.a); !errors.Is(err, api.ErrInvalid) {
				t.Fatalf("ApproveWorker = %v, want ErrInvalid", err)
			}
			if m, _ := f.svc.Worker(context.Background(), "box"); m.State != store.MachineAsked {
				t.Fatalf("a refused approval changed the machine: %s", m.State)
			}
		})
	}
}

func TestNarrowingAnApprovalIsKept(t *testing.T) {
	f := newFixture(t)
	_, err := f.ask(t, f.link(t), "box", fullOffer())
	must(t, err)
	m, err := f.svc.ApproveWorker(context.Background(), "box", api.WorkerApprove{Slots: intp(1), Repos: &[]string{"acme/b"}, Servers: &[]string{"main"}, By: "ann"})
	if err != nil {
		t.Fatalf("narrowing: %v", err)
	}
	if m.SlotsAllowed != 1 || !slices.Equal(m.ReposAllowed, []string{"acme/b"}) || !slices.Equal(m.Servers, []string{"main"}) {
		t.Fatalf("narrowed approval not kept: %+v", m)
	}
	if last := m.History[len(m.History)-1]; last.What != "approved" || last.By != "ann" || !strings.Contains(last.Detail, "acme/b") {
		t.Fatalf("approval not recorded: %+v", last)
	}
}

func intp(n int) *int { return &n }

func TestDeclineAnswersTheMachine(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, err := f.ask(t, f.link(t), "box", fullOffer())
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.DeclineWorker(ctx, "box", api.WorkerDecline{Why: "not ours", By: "ann"})
	if err != nil || m.State != store.MachineDeclined {
		t.Fatalf("DeclineWorker = %+v, %v", m, err)
	}
	ans, err := f.svc.JoinAnswer(ctx, a.id)
	if err != nil || ans.State != workerjoin.StateDeclined || ans.Why != "not ours" {
		t.Fatalf("JoinAnswer = %+v, %v", ans, err)
	}
	if _, err := f.svc.ApproveWorker(ctx, "box", api.WorkerApprove{}); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("approving a declined machine = %v", err)
	}
}

func TestChangeServesAndNarrows(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	secret := f.approved(t, "box")
	m, err := f.svc.ChangeWorker(ctx, "box", api.WorkerChange{Servers: &[]string{}, By: "ann"})
	if err != nil || len(m.Servers) != 0 {
		t.Fatalf("serving none = %+v, %v", m, err)
	}
	if _, serves, err := f.svc.AuthenticateWorker(ctx, "box", secret, "x"); err != nil || serves {
		t.Fatalf("a machine serving none serves this server: %v %v", serves, err)
	}
	if _, err := f.svc.ChangeWorker(ctx, "box", api.WorkerChange{Servers: &[]string{"other"}, By: "ann"}); err != nil {
		t.Fatal(err)
	}
	if _, serves, _ := f.svc.AuthenticateWorker(ctx, "box", secret, "x"); serves {
		t.Fatal("a machine serving only another server serves this one")
	}
	if _, err := f.svc.ChangeWorker(ctx, "box", api.WorkerChange{Slots: intp(5), By: "ann"}); !errors.Is(err, api.ErrInvalid) {
		t.Fatalf("widening slots = %v", err)
	}
	m, err = f.svc.ChangeWorker(ctx, "box", api.WorkerChange{Servers: &[]string{"main", "other"}, Slots: intp(1), By: "ann"})
	if err != nil || m.SlotsAllowed != 1 {
		t.Fatalf("change = %+v, %v", m, err)
	}
	if last := m.History[len(m.History)-1]; last.What != "changed" || last.By != "ann" {
		t.Fatalf("change not recorded: %+v", last)
	}
}

func TestRemoveCutsTheMachineOff(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	secret := f.approved(t, "box")
	run, err := f.st.CreateRun(ctx, store.Run{Epic: "E", StartedBy: "n", State: store.RunPlanned, Repo: "acme/a"})
	if err != nil {
		t.Fatal(err)
	}
	box, _ := f.st.MachineByName(ctx, "box")
	if _, err := f.st.GrantMachineLease(ctx, store.MachineLease{RunID: run.ID, Ticket: "DEV-1", MachineID: box.ID}); err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.RemoveWorker(ctx, "box", api.WorkerRemove{By: "ann", Why: "left"})
	if err != nil || m.State != store.MachineRemoved {
		t.Fatalf("RemoveWorker = %+v, %v", m, err)
	}
	if _, _, err := f.svc.AuthenticateWorker(ctx, "box", secret, "GET /workers/me"); !errors.Is(err, api.ErrUnauthorized) {
		t.Fatalf("a removed machine's key = %v, want refused", err)
	}
	if _, err := f.st.LiveMachineLease(ctx, "DEV-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the removed machine still holds its ticket: %v", err)
	}
	if _, err := f.svc.RemoveWorker(ctx, "box", api.WorkerRemove{By: "ann"}); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("removing twice = %v", err)
	}
}

// approved has a machine named name join and be approved as recommended,
// returning its key.
func (f fixture) approved(t *testing.T, name string) string {
	t.Helper()
	ctx := context.Background()
	a, err := f.ask(t, f.link(t), name, fullOffer())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ApproveWorker(ctx, name, api.WorkerApprove{By: "ann"}); err != nil {
		t.Fatal(err)
	}
	ans, err := f.svc.JoinAnswer(ctx, a.id)
	if err != nil {
		t.Fatal(err)
	}
	_, secret, err := workerjoin.Wait(ctx, answerOnce{ans}, a.id, a.key, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	return secret
}

func TestJoinRefusesABadRequest(t *testing.T) {
	cases := map[string]string{"reserved name": "me", "empty name": "", "bad name": "a/b", "link": "link", "the links list": "links"}
	for label, name := range cases {
		t.Run(label, func(t *testing.T) {
			f := newFixture(t)
			if _, err := f.ask(t, f.link(t), name, fullOffer()); !errors.Is(err, api.ErrInvalid) {
				t.Fatalf("join as %q = %v, want ErrInvalid", name, err)
			}
		})
	}
	f := newFixture(t)
	if _, err := f.ask(t, f.link(t), "box", fullOffer()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ask(t, f.link(t), "box", fullOffer()); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("a second machine of one name = %v", err)
	}
}

func TestTakeWorkerOption(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if _, err := f.ask(t, f.link(t), "box", fullOffer()); err != nil {
		t.Fatal(err)
	}
	it := api.FeedItem{Kind: api.InboxMachineJoin, Machine: "box"}
	if _, err := f.svc.TakeWorkerOption(ctx, it, api.OptionAdjust, `{"slots": 9}`, "ann"); !errors.Is(err, api.ErrInvalid) {
		t.Fatalf("adjusting wider = %v", err)
	}
	if _, err := f.svc.TakeWorkerOption(ctx, it, api.OptionAdjust, `not json`, "ann"); !errors.Is(err, api.ErrInvalid) {
		t.Fatalf("adjusting with no JSON = %v", err)
	}
	res, err := f.svc.TakeWorkerOption(ctx, it, api.OptionAdjust, `{"repos": ["acme/a"]}`, "ann")
	if err != nil || !strings.Contains(res, "approved") {
		t.Fatalf("adjust = %q, %v", res, err)
	}
	if m, _ := f.svc.Worker(ctx, "box"); !slices.Equal(m.ReposAllowed, []string{"acme/a"}) {
		t.Fatalf("adjusted repos %v", m.ReposAllowed)
	}
	g := newFixture(t)
	if _, err := g.ask(t, g.link(t), "box", fullOffer()); err != nil {
		t.Fatal(err)
	}
	if res, err := g.svc.TakeWorkerOption(ctx, it, api.OptionDecline, "", "ann"); err != nil || !strings.Contains(res, "declined") {
		t.Fatalf("decline = %q, %v", res, err)
	}
	h := newFixture(t)
	if _, err := h.ask(t, h.link(t), "box", fullOffer()); err != nil {
		t.Fatal(err)
	}
	if res, err := h.svc.TakeWorkerOption(ctx, it, api.OptionApprove, "", "ann"); err != nil || !strings.Contains(res, "approved") {
		t.Fatalf("approve = %q, %v", res, err)
	}
}
