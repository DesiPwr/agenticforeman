package app

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// conductorLink is this server's end of the link to its worker machines:
// whether it listens for them, where and with which key, what
// its firewall check found, and the versions it runs.
type conductorLink struct {
	st          *store.Store
	versions    link.Versions
	listening   bool
	addrs       []string
	fingerprint string
	firewall    string
	// join is the workers port's plain side, where machines join.
	join net.Listener
}

// linkDeps are what the link reads of the machine: its firewall (nil
// checks none) and the afm binary the firewall must let in; and where the
// workers' resources reports go (nil takes none).
type linkDeps struct {
	firewall  link.Firewall
	bin       string
	resources link.KeepResources
	// next serves a machine's other calls over the link, such as its
	// check-ins; nil serves none.
	next http.Handler
}

// startConductorLink starts listening for workers on o.WorkersAddr, when
// given, until ctx ends: the link itself, joining beside it on the same
// port once ServeJoin is called, a beacon on the same port for
// workers looking for this conductor, and a check of the firewall.
func startConductorLink(ctx context.Context, o cli.ServeOptions, st *store.Store, log *slog.Logger, d linkDeps) (*conductorLink, error) {
	cl := &conductorLink{st: st, versions: link.Versions{AFM: o.Version, Pack: link.PackVersion(ctx, o.Pack)}}
	if o.WorkersAddr == "" {
		return cl, nil
	}
	id, err := link.LoadOrCreate(identityFile(o.Store))
	if err != nil {
		return nil, err //nolint:wrapcheck // the error names the key file
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", o.WorkersAddr)
	if err != nil {
		return nil, fmt.Errorf("listen for workers on %s: %w", o.WorkersAddr, err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln, cl.join = splitTLS(ln, firstByteWait)
	cl.listening, cl.fingerprint, cl.addrs = true, id.Fingerprint(), advertised(ln.Addr().String(), port)
	srv := link.NewServer(link.ServerOptions{
		Identity: id, Machines: st, Log: log, Resources: d.resources, Next: d.next,
		Versions: func() link.Versions { return cl.versions }, Addresses: func() []string { return cl.addrs },
	})
	go func() {
		if err := srv.Serve(ctx, ln); err != nil {
			log.Error("the link to workers stopped", "err", err)
		}
	}()
	startBeacon(ctx, ln.Addr().String(), id.Fingerprint(), cl.addrs, log)
	cl.firewall = link.CheckFirewall(ctx, d.firewall, d.bin, port)
	if cl.firewall != "" {
		log.Warn(cl.firewall)
	}
	log.Info("afm listening for workers", "addresses", cl.addrs, "fingerprint", cl.fingerprint)
	return cl, nil
}

// JoinAddresses are where another machine joins: the workers port at each
// address the link has. Not listening for workers, there are none.
func (c *conductorLink) JoinAddresses() []string {
	out := make([]string, 0, len(c.addrs))
	for _, a := range c.addrs {
		out = append(out, "http://"+a)
	}
	return out
}

// ServeJoin answers joining machines with h on the workers port until ctx
// ends. Not listening for workers, it does nothing.
func (c *conductorLink) ServeJoin(ctx context.Context, h http.Handler, log *slog.Logger) {
	if c.join != nil {
		serveJoin(ctx, c.join, h, log)
	}
}

// advertised are the addresses workers reach this conductor at: the one
// it listens on when that names a host, else every address this machine
// has, on the port.
func advertised(addr string, port int) []string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return []string{addr}
	}
	if ip, err := netip.ParseAddr(host); err == nil && ip.IsUnspecified() {
		return link.LocalAddresses(port)
	}
	return []string{net.JoinHostPort(host, strconv.Itoa(port))}
}

// startBeacon answers workers looking for this conductor on addr's UDP
// port. Without it workers still connect at a known address, so a port
// it cannot have is logged, not fatal.
func startBeacon(ctx context.Context, addr, fingerprint string, addrs []string, log *slog.Logger) {
	pc, err := (&net.ListenConfig{}).ListenPacket(ctx, "udp", addr)
	if err != nil {
		log.Warn("workers cannot find this conductor again if its address changes", "err", err)
		return
	}
	go func() {
		if err := link.ServeBeacon(ctx, pc, fingerprint, func() []string { return addrs }); err != nil {
			log.Warn("the beacon for workers stopped", "err", err)
		}
	}()
}

// Links lists every machine's link beside the conductor's own.
func (c *conductorLink) Links(ctx context.Context) (api.WorkerLinkList, error) {
	ls, err := link.Links(ctx, c.st, c.versions)
	if err != nil {
		return api.WorkerLinkList{}, err //nolint:wrapcheck // the error says what it read
	}
	addrs := c.addrs
	if addrs == nil {
		addrs = []string{}
	}
	return api.WorkerLinkList{
		Listening: c.listening, Addresses: addrs, Fingerprint: c.fingerprint, Firewall: c.firewall,
		Conductor: c.versions, Machines: ls,
	}, nil
}

// Link is one machine's link.
func (c *conductorLink) Link(ctx context.Context, name string) (link.Link, error) {
	return link.MachineLink(ctx, c.st, name, c.versions) //nolint:wrapcheck // the error names the machine
}
