package link

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"time"
)

// beaconQuery is what a worker sends to ask where the conductor is.
const beaconQuery = "afm-link?"

// beaconAnswer is a conductor saying which key it holds and where it
// listens. Anyone can send one, so a worker believes only an address
// whose key then proves the fingerprint.
type beaconAnswer struct {
	Fingerprint string   `json:"fingerprint"`
	Addresses   []string `json:"addresses"`
}

// ServeBeacon answers every query on pc with fingerprint and the
// addresses the conductor listens on now, until ctx ends.
func ServeBeacon(ctx context.Context, pc net.PacketConn, fingerprint string, addrs func() []string) error {
	go func() {
		<-ctx.Done()
		_ = pc.Close()
	}()
	buf := make([]byte, 512)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			return unlessStopped(ctx, fmt.Errorf("read the beacon: %w", err))
		}
		if string(buf[:n]) != beaconQuery {
			continue
		}
		out, err := json.Marshal(beaconAnswer{Fingerprint: fingerprint, Addresses: addrs()})
		if err != nil {
			return fmt.Errorf("answer the beacon: %w", err)
		}
		_, _ = pc.WriteTo(out, from)
	}
}

// unlessStopped is err, or nil once ctx ended: then the read failed only
// because stopping closed the socket.
func unlessStopped(ctx context.Context, err error) error {
	select {
	case <-ctx.Done():
		return nil
	default:
		return err
	}
}

// Find looks for the conductor again by its fingerprint: it asks every
// beacon target where the conductor is, adds each address given for this
// conductor's fingerprint, and picks the fastest route whose key proves
// it. An impostor's address fails its handshake and is not used.
func (d *Dialer) Find(ctx context.Context, targets []string) (Choice, error) {
	found, err := d.ask(ctx, targets)
	if err != nil {
		return Choice{}, err
	}
	if len(found) == 0 {
		return Choice{}, fmt.Errorf("%w: no beacon answered for this conductor's key %s", ErrNoRoute, d.want)
	}
	d.SetAddresses(merge(found, d.Addresses()))
	return d.Pick(ctx)
}

// ask sends the query to every target and gathers, for Timeout, the
// addresses answered for this conductor's fingerprint.
func (d *Dialer) ask(ctx context.Context, targets []string) ([]string, error) {
	pc, err := listenBroadcast(ctx)
	if err != nil {
		return nil, fmt.Errorf("look for the conductor: %w", err)
	}
	defer func() { _ = pc.Close() }()
	for _, t := range targets {
		to, err := net.ResolveUDPAddr("udp", t)
		if err != nil {
			continue
		}
		_, _ = pc.WriteTo([]byte(beaconQuery), to)
	}
	deadline := time.Now().Add(d.opts.Timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = pc.SetReadDeadline(deadline)
	return d.answers(pc)
}

// answers reads beacon answers from pc until its deadline, keeping the
// addresses given for this conductor's fingerprint.
func (d *Dialer) answers(pc net.PacketConn) ([]string, error) {
	var found []string
	buf := make([]byte, 4096)
	for {
		n, _, err := pc.ReadFrom(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				return found, nil
			}
			return found, fmt.Errorf("look for the conductor: %w", err)
		}
		var a beaconAnswer
		if json.Unmarshal(buf[:n], &a) != nil || a.Fingerprint != d.want {
			continue
		}
		found = merge(found, a.Addresses)
	}
}

// listenBroadcast is a UDP socket that may send to broadcast addresses.
func listenBroadcast(ctx context.Context) (net.PacketConn, error) {
	lc := net.ListenConfig{Control: allowBroadcast}
	return lc.ListenPacket(ctx, "udp4", ":0") //nolint:wrapcheck // the caller wraps
}

// LocalAddresses are this machine's addresses on port, as a worker tells
// the conductor and a conductor tells its workers: local network first,
// then VPN, then others; this machine's loopback only when it has no
// other.
func LocalAddresses(port int) []string {
	var out []string
	for _, ip := range interfaceIPs() {
		if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
			continue
		}
		out = append(out, net.JoinHostPort(ip.String(), strconv.Itoa(port)))
	}
	rank := map[Kind]int{KindLocal: 0, KindVPN: 1, KindOther: 2}
	slices.SortStableFunc(out, func(a, b string) int { return rank[Classify(a)] - rank[Classify(b)] })
	if len(out) == 0 {
		out = []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
	}
	return out
}

// BeaconTargets are where a worker asks for its conductor on port: each
// host the conductor was last known at, and the broadcast address of
// each local network this machine is on.
func BeaconTargets(port int, known []string) []string {
	var out []string
	add := func(host string) {
		t := net.JoinHostPort(host, strconv.Itoa(port))
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	for _, k := range known {
		if host, _, err := net.SplitHostPort(k); err == nil {
			add(host)
		}
	}
	for _, b := range broadcasts() {
		add(b.String())
	}
	return out
}

// interfaceIPs are the addresses of this machine's interfaces that are up.
func interfaceIPs() []netip.Addr {
	var out []netip.Addr
	for _, p := range interfacePrefixes() {
		out = append(out, p.Addr())
	}
	return out
}

// broadcasts are the broadcast addresses of this machine's IPv4 local
// networks.
func broadcasts() []netip.Addr {
	var out []netip.Addr
	for _, p := range interfacePrefixes() {
		ip := p.Addr()
		if !ip.Is4() || ip.IsLoopback() || !ip.IsPrivate() {
			continue
		}
		b := ip.As4()
		bits := p.Bits()
		for i := range 4 {
			// Set every host bit: those past the prefix length.
			for bit := range 8 {
				if i*8+bit >= bits {
					b[i] |= 0x80 >> bit
				}
			}
		}
		out = append(out, netip.AddrFrom4(b))
	}
	return out
}

func interfacePrefixes() []netip.Prefix {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []netip.Prefix
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				ip, ok := netip.AddrFromSlice(n.IP)
				if !ok {
					continue
				}
				ones, _ := n.Mask.Size()
				out = append(out, netip.PrefixFrom(ip.Unmap(), ones))
			}
		}
	}
	return out
}
