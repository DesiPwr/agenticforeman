package servers

import (
	"cmp"
	"fmt"
	"path/filepath"
)

// The release channels a server takes new releases on. A latest server
// takes the newest release whose CI passed; a proven one only a release a
// latest server on the host has run without trouble.
const (
	ChannelLatest = "latest"
	ChannelProven = "proven"
)

// DefaultBin is the binary afm self-update installs and every server
// without a bin of its own runs.
func DefaultBin(home string) string {
	return filepath.Join(home, ".afm", "bin", "afm")
}

// Binary is the afm binary the server runs: its own bin, or the default.
func (s Server) Binary(home string) string {
	return cmp.Or(s.Bin, DefaultBin(home))
}

// ChannelName is the server's channel, latest when it names none.
func (s Server) ChannelName() string {
	return cmp.Or(s.Channel, ChannelLatest)
}

// Proven reports whether the server is on the proven channel.
func (s Server) Proven() bool {
	return s.Channel == ChannelProven
}

func checkChannel(name, channel string) error {
	if channel == "" || channel == ChannelLatest || channel == ChannelProven {
		return nil
	}
	return fmt.Errorf("server %q: channel %q: want %s or %s", name, channel, ChannelLatest, ChannelProven)
}

// checkBinaries refuses a proven server that runs the same binary as a
// latest one: updating either would update both, which is what the proven
// channel exists to prevent.
func checkBinaries(l List, home string) error {
	for _, p := range l {
		if !p.Proven() {
			continue
		}
		for _, s := range l {
			if !s.Proven() && s.Binary(home) == p.Binary(home) {
				return fmt.Errorf("server %q is on the proven channel but shares its binary %s with server %q, "+
					"which is not: give it a bin of its own", p.Name, p.Binary(home), s.Name)
			}
		}
	}
	return nil
}
