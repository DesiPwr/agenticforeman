package link

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// Kind is the kind of network a route crosses.
type Kind string

// The kinds of route, as the operator reads them.
const (
	KindThisMachine Kind = "this machine"
	KindLocal       Kind = "local network"
	KindVPN         Kind = "VPN"
	KindOther       Kind = "other network"
)

// vpnRange is the shared address space (RFC 6598) that mesh VPNs such as
// Tailscale give their machines.
var vpnRange = netip.MustParsePrefix("100.64.0.0/10")

// vpnSuffixes are host names a mesh VPN gives its machines.
var vpnSuffixes = []string{".ts.net", ".tailscale.net"}

// Classify says which kind of network addr (host:port) crosses.
func Classify(addr string) Kind {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return KindOther
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		if slices.ContainsFunc(vpnSuffixes, func(s string) bool { return strings.HasSuffix(strings.ToLower(host), s) }) {
			return KindVPN
		}
		return KindOther
	}
	switch {
	case ip.IsLoopback():
		return KindThisMachine
	case vpnRange.Contains(ip.Unmap()):
		return KindVPN
	case ip.IsPrivate(), ip.IsLinkLocalUnicast():
		return KindLocal
	}
	return KindOther
}

// Route is one address of the conductor, the kind of network it crosses,
// and how long a ping over it took.
type Route struct {
	Addr      string        `json:"addr"`
	Kind      Kind          `json:"kind"`
	RoundTrip time.Duration `json:"round_trip"`
}

// Choice is the route in use and why it was chosen.
type Choice struct {
	Route Route     `json:"route"`
	Why   string    `json:"why"`
	At    time.Time `json:"at"`
}

// ErrNoRoute means none of the conductor's addresses works.
var ErrNoRoute = errors.New("no route to the conductor works")

// probed is one address's probe: its route or why it failed.
type probed struct {
	route Route
	err   error
}

// choose picks the fastest route that worked, saying why, and naming the
// others and why each failed.
func choose(results []probed, timeout time.Duration) (Choice, error) {
	var ok, failed []probed
	for _, r := range results {
		if r.err == nil {
			ok = append(ok, r)
		} else {
			failed = append(failed, r)
		}
	}
	slices.SortStableFunc(ok, func(a, b probed) int { return int(a.route.RoundTrip - b.route.RoundTrip) })
	var notes []string
	for _, r := range ok[min(1, len(ok)):] {
		notes = append(notes, fmt.Sprintf("%s %s took %s", r.route.Addr, r.route.Kind.across(), ms(r.route.RoundTrip)))
	}
	for _, r := range failed {
		notes = append(notes, fmt.Sprintf("%s %s", r.route.Addr, failure(r.err, timeout)))
	}
	if len(ok) == 0 {
		return Choice{}, fmt.Errorf("%w: %s", ErrNoRoute, strings.Join(notes, "; "))
	}
	best := ok[0].route
	why := fmt.Sprintf("%s %s answered in %s, the fastest of %d routes that work",
		best.Addr, best.Kind.across(), ms(best.RoundTrip), len(ok))
	if len(ok) == 1 {
		why = fmt.Sprintf("%s %s answered in %s, the only route that works", best.Addr, best.Kind.across(), ms(best.RoundTrip))
	}
	if len(notes) > 0 {
		why += ": " + strings.Join(notes, "; ")
	}
	return Choice{Route: best, Why: why, At: time.Now()}, nil
}

// failure says why a route failed, as the operator reads it.
func failure(err error, timeout time.Duration) string {
	var ne net.Error
	switch {
	case errors.Is(err, ErrImpostor):
		return "is " + ErrImpostor.Error()
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return "did not answer within " + ms(timeout)
	}
	return "failed: " + err.Error()
}

func ms(d time.Duration) string {
	if d < time.Millisecond {
		return d.Round(10 * time.Microsecond).String()
	}
	return d.Round(time.Millisecond).String()
}

// across says where a route of kind k goes, as in "over the VPN".
func (k Kind) across() string {
	if k == KindThisMachine {
		return "on this machine"
	}
	return "over the " + string(k)
}
