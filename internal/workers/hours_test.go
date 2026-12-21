package workers

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// A machine that offered limited hours (the fixture's Mon-Fri 09:00-18:00)
// is approved and changed within them only: never any time, never longer.
func TestHoursAreNeverWidened(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	_, err := f.ask(t, f.link(t), "box", fullOffer())
	must(t, err)
	for _, wider := range []string{"", "Mon-Sun 09:00-18:00", "Mon-Fri 08:00-18:00", "whenever"} {
		_, err := f.svc.ApproveWorker(ctx, "box", api.WorkerApprove{Hours: &wider, By: "ann"})
		if !errors.Is(err, api.ErrInvalid) {
			t.Errorf("approve with hours %q = %v, want ErrInvalid", wider, err)
		}
	}
	narrower := "Mon-Fri 10:00-16:00"
	m, err := f.svc.ApproveWorker(ctx, "box", api.WorkerApprove{Hours: &narrower, By: "ann"})
	if err != nil || m.HoursAllowed != narrower {
		t.Fatalf("approve with narrower hours = %+v, %v", m, err)
	}
	for _, wider := range []string{"", "Sat 10:00-12:00", "Mon-Fri 09:00-18:30"} {
		_, err := f.svc.ChangeWorker(ctx, "box", api.WorkerChange{Hours: &wider, By: "ann"})
		if !errors.Is(err, api.ErrInvalid) {
			t.Errorf("change to hours %q = %v, want ErrInvalid", wider, err)
		}
	}
	if m, err := f.svc.Worker(ctx, "box"); err != nil || m.HoursAllowed != narrower {
		t.Fatalf("a refused change changed it: %+v, %v", m, err)
	}
	// Back up to all it offered is not wider than it offered.
	offered := "Mon-Fri 09:00-18:00"
	if m, err := f.svc.ChangeWorker(ctx, "box", api.WorkerChange{Hours: &offered, By: "ann"}); err != nil || m.HoursAllowed != offered {
		t.Fatalf("change to the hours it offered = %+v, %v", m, err)
	}
}

// A machine that offered any time may be given any hours.
func TestAnyTimeOfferedTakesAnyHours(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	must(t, askWithHours(t, f, "box", ""))
	hours := "Sat-Sun 00:00-24:00"
	if m, err := f.svc.ApproveWorker(ctx, "box", api.WorkerApprove{Hours: &hours, By: "ann"}); err != nil || m.HoursAllowed != hours {
		t.Fatalf("approve = %+v, %v", m, err)
	}
}

// A request whose hours do not read is refused, saying how to write them.
func TestJoinRefusesUnreadableHours(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	err := askWithHours(t, f, "box", "after lunch")
	if !errors.Is(err, api.ErrInvalid) || !strings.Contains(err.Error(), "Mon-Fri 09:00-18:00") {
		t.Fatalf("join with unreadable hours = %v, want ErrInvalid with an example", err)
	}
}

// The servers a machine may be set to serve are those it offered, or every
// one of the conductor's when it offered all, so Setup can choose some.
func TestServerChoicesListEveryServerForAMachineOfferingAll(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	_, err := f.ask(t, f.link(t), "all", workerjoin.Offer{Servers: []string{workerjoin.AllServers}, Slots: 1, Repos: []string{"acme/a"}})
	must(t, err)
	_, err = f.ask(t, f.link(t), "some", workerjoin.Offer{Servers: []string{"other"}, Slots: 1, Repos: []string{"acme/a"}})
	must(t, err)
	for name, want := range map[string][]string{"all": {"main", "other"}, "some": {"other"}} {
		m, err := f.svc.Worker(ctx, name)
		must(t, err)
		if strings.Join(m.ServerChoices, ",") != strings.Join(want, ",") {
			t.Errorf("%s: server choices %v, want %v", name, m.ServerChoices, want)
		}
	}
}

func askWithHours(t *testing.T, f fixture, name, hours string) error {
	t.Helper()
	k, err := workerjoin.NewMachineKey()
	must(t, err)
	linkKey, err := workerjoin.NewIdentity()
	must(t, err)
	req := &workerproto.JoinRequest{Name: name, Owner: "bob", PublicKey: linkKey.PublicKey(), Fingerprint: linkKey.Fingerprint(),
		Servers: []string{"main"}, Slots: 1, Repos: []string{"acme/a"}, Hours: hours, Addresses: []string{}, Checks: []workerproto.Check{}}
	sub, err := workerjoin.NewSubmission(f.link(t), req, workerjoin.Facts{MemoryMB: 32768, CPUs: 8, DockerUp: true, DockerMemoryMB: 8192,
		ClaudeLoggedIn: true, GitHubLogin: "bob", PushRepos: []string{"acme/a"}}, k.Public())
	must(t, err)
	_, err = f.svc.Join(context.Background(), sub, "127.0.0.1")
	return err
}
