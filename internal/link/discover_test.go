package link

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// listen serves f's link on a new loopback address until the returned
// stop, so a test can move the conductor.
func (f *conductorFixture) listen(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = f.srv.Serve(ctx, ln); close(done) }()
	stop := func() { cancel(); <-done }
	t.Cleanup(stop)
	return ln.Addr().String(), stop
}

// beacon serves a beacon on loopback answering with fingerprint and
// addrs, returning its address.
func beacon(t *testing.T, fingerprint string, addrs func() []string) string {
	t.Helper()
	pc, err := (&net.ListenConfig{}).ListenPacket(context.Background(), "udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = ServeBeacon(ctx, pc, fingerprint, addrs) }()
	return pc.LocalAddr().String()
}

func TestWorkersFindAMovedConductorByItsFingerprint(t *testing.T) {
	f := startConductor(t, store.MachineApproved)
	ctx := context.Background()
	d := NewDialer(f.worker, f.conductor.Fingerprint(), []string{f.addr}, DialerOptions{Timeout: 400 * time.Millisecond})
	c := NewClient(d)
	if _, err := c.Report(ctx, Report{Machine: "ann-mbp", Versions: f.versions}); err != nil {
		t.Fatal(err)
	}
	// The conductor moves: its old address goes, a new one comes.
	f.stop()
	moved, _ := f.listen(t)
	f.advertise(moved)
	// An impostor answers too, claiming the conductor's fingerprint at its
	// own address.
	impostor := startPingServer(t, newIdentity(t), allowAll)
	targets := []string{
		beacon(t, f.conductor.Fingerprint(), func() []string { return []string{impostor.addr} }),
		beacon(t, f.conductor.Fingerprint(), func() []string { return []string{moved} }),
		beacon(t, "SHA256:someone-else", func() []string { return []string{"127.0.0.1:1"} }),
	}
	if _, err := c.Report(ctx, Report{Machine: "ann-mbp", Versions: f.versions}); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("the old address still answered: %v", err)
	}
	got, err := d.Find(ctx, targets)
	if err != nil {
		t.Fatal(err)
	}
	if got.Route.Addr != moved {
		t.Fatalf("found %s (%s), want the conductor's new address %s", got.Route.Addr, got.Why, moved)
	}
	if !strings.Contains(got.Why, impostor.addr) || !strings.Contains(got.Why, "not the conductor") {
		t.Errorf("why %q does not say the impostor was refused", got.Why)
	}
	if slices.Contains(d.Addresses(), "127.0.0.1:1") {
		t.Error("an answer for another fingerprint was taken")
	}
	if _, err := c.Report(ctx, Report{Machine: "ann-mbp", Versions: f.versions}); err != nil {
		t.Fatalf("the worker did not reconnect at the new address: %v", err)
	}
	m, err := f.st.MachineByName(ctx, "ann-mbp")
	if err != nil {
		t.Fatal(err)
	}
	if m.Route != moved {
		t.Errorf("the conductor records route %s, want %s", m.Route, moved)
	}
}

func TestFindFailsWhenNoBeaconAnswers(t *testing.T) {
	d := NewDialer(newIdentity(t), "SHA256:x", nil, DialerOptions{Timeout: 200 * time.Millisecond})
	silent := beacon(t, "SHA256:other", func() []string { return nil })
	if _, err := d.Find(context.Background(), []string{silent, "not an address"}); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("err %v, want ErrNoRoute", err)
	}
}

func TestLocalAddressesAreThisMachinesOwnOnThePort(t *testing.T) {
	addrs := LocalAddresses(7443)
	if len(addrs) == 0 {
		t.Fatal("no addresses")
	}
	for _, a := range addrs {
		if _, port, err := net.SplitHostPort(a); err != nil || port != "7443" {
			t.Errorf("address %q is not on port 7443", a)
		}
	}
	for _, b := range BeaconTargets(7443, []string{"10.1.2.3:9999", "bad"}) {
		if _, port, err := net.SplitHostPort(b); err != nil || port != "7443" {
			t.Errorf("beacon target %q is not on port 7443", b)
		}
	}
	if !slices.Contains(BeaconTargets(7443, []string{"10.1.2.3:9999"}), "10.1.2.3:7443") {
		t.Error("the conductor's last known host is not asked")
	}
}
