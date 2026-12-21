package app

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// shutFirewall blocks every incoming connection.
type shutFirewall struct{}

func (shutFirewall) Blocks(context.Context, string, int) (bool, string, error) {
	return true, `in System Settings > Network > Firewall > Options, turn off "Block all incoming connections"`, nil
}

func TestTheConductorListensForWorkersChecksItsFirewallAndShowsEachLink(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	o := cli.ServeOptions{Store: filepath.Join(dir, "afm.db"), Version: "v1.2.0", WorkersAddr: "127.0.0.1:0"}
	cl, err := startConductorLink(ctx, o, st, discard(), linkDeps{firewall: shutFirewall{}, bin: "/bin/afm"})
	if err != nil {
		t.Fatal(err)
	}
	list, err := cl.Links(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !list.Listening || len(list.Addresses) != 1 || !strings.HasPrefix(list.Fingerprint, "SHA256:") {
		t.Fatalf("links %+v, want listening at one address with a key", list)
	}
	if !strings.Contains(list.Firewall, "Block all incoming connections") {
		t.Errorf("firewall %q does not name the setting", list.Firewall)
	}

	worker, err := link.LoadOrCreate(filepath.Join(dir, "worker.key"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateMachine(ctx, store.Machine{Name: "ann-mbp", Fingerprint: worker.Fingerprint(), State: store.MachineApproved}); err != nil {
		t.Fatal(err)
	}
	d := link.NewDialer(worker, list.Fingerprint, list.Addresses, link.DialerOptions{Timeout: time.Second})
	if _, err := link.NewClient(d).Report(ctx, link.Report{Machine: "ann-mbp", Addresses: []string{"10.0.0.5:0"}, Versions: link.Versions{AFM: "v1.2.0"}}); err != nil {
		t.Fatal(err)
	}
	l, err := cl.Link(ctx, "ann-mbp")
	if err != nil {
		t.Fatal(err)
	}
	if l.Route != list.Addresses[0] || l.Why == "" || l.AFMVersion != "v1.2.0" || !l.Work {
		t.Errorf("link %+v, want the route, why and versions", l)
	}
}

// A machine that has not joined has no key the link lets in, so it joins
// in plain HTTP on the same port (the join calls prove the conductor and
// seal the machine's key themselves), and the join link names that port at
// each address the link has, not the loopback API.
func TestAMachineJoinsOnTheWorkersPort(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	o := cli.ServeOptions{Store: filepath.Join(dir, "afm.db"), Addr: "127.0.0.1:7765", Version: "v1", WorkersAddr: "127.0.0.1:0"}
	cl, err := startConductorLink(ctx, o, st, discard(), linkDeps{})
	if err != nil {
		t.Fatal(err)
	}
	list, err := cl.Links(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := cl.JoinAddresses(); !slices.Equal(got, []string{"http://" + list.Addresses[0]}) {
		t.Fatalf("join addresses %v, want the workers port at %v", got, list.Addresses)
	}
	cl.ServeJoin(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "join "+r.URL.Path)
	}), discard())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cl.JoinAddresses()[0]+"/workers/join/hello", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("join on the workers port: %v", err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if string(body) != "join /workers/join/hello" {
		t.Fatalf("the workers port answered %q", body)
	}

	// The link still answers on the same port, to an approved machine.
	worker, err := link.LoadOrCreate(filepath.Join(dir, "worker.key"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateMachine(ctx, store.Machine{Name: "box", Fingerprint: worker.Fingerprint(), State: store.MachineApproved}); err != nil {
		t.Fatal(err)
	}
	d := link.NewDialer(worker, list.Fingerprint, list.Addresses, link.DialerOptions{Timeout: time.Second})
	if _, err := link.NewClient(d).Report(ctx, link.Report{Machine: "box", Addresses: []string{}, Versions: link.Versions{AFM: "v1"}}); err != nil {
		t.Fatalf("the link beside joining: %v", err)
	}
}

// A connection that says nothing is closed in time, not kept forever.
func TestASilentConnectionToTheWorkersPortIsClosed(t *testing.T) {
	ctx := context.Background()
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tlsLn, plainLn := splitTLS(ln, 50*time.Millisecond)
	defer func() { _ = tlsLn.Close() }()
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read on a silent connection = %v, want it closed by the port", err)
	}
	// Closing one side closes the port for both.
	_ = tlsLn.Close()
	if _, err := plainLn.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("accept after close = %v, want net.ErrClosed", err)
	}
}

func TestAConductorNotListeningForWorkersSaysSo(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	cl, err := startConductorLink(ctx, cli.ServeOptions{Store: filepath.Join(dir, "afm.db"), Version: "v1"}, st, discard(), linkDeps{firewall: shutFirewall{}})
	if err != nil {
		t.Fatal(err)
	}
	list, err := cl.Links(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if list.Listening || list.Firewall != "" || list.Conductor.AFM != "v1" || len(list.Machines) != 0 {
		t.Errorf("links %+v, want not listening and no firewall check", list)
	}
	// Not listening, it has nowhere a machine could join, and serving
	// joining does nothing.
	if got := cl.JoinAddresses(); len(got) != 0 {
		t.Errorf("join addresses %v, want none", got)
	}
	cl.ServeJoin(ctx, http.NotFoundHandler(), discard())
}
