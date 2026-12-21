// Package workerjoin is how a worker machine joins a conductor:
// the join link, the conductor's identity a worker checks before trusting
// it, the key a machine is issued on approval, the checks a machine runs on
// itself, and the recommendation the conductor makes from them. It holds
// no store and serves nothing; internal/workers does that on the conductor
// and afm worker join on the machine.
package workerjoin

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// LinkPrefix starts every join link, so one is told from any other text.
const LinkPrefix = "afm-join:"

// ErrBadLink is a join link that cannot be read.
var ErrBadLink = errors.New("not an afm join link")

// Link is a conductor's join link: the addresses it answers at, a one-time
// join code, and the fingerprint of its identity, which a worker checks the
// conductor proves before sending it anything.
type Link struct {
	Addresses   []string `json:"a"`
	Code        string   `json:"c"`
	Fingerprint string   `json:"f"`
}

// String is the link as the operator copies it.
func (l Link) String() string {
	b, _ := json.Marshal(l) //nolint:errchkjson // strings and a list of strings always marshal
	return LinkPrefix + base64.RawURLEncoding.EncodeToString(b)
}

// ParseLink reads a link as String writes it, refusing one that lacks an
// address, a code or a fingerprint.
func ParseLink(s string) (Link, error) {
	s = strings.TrimSpace(s)
	rest, ok := strings.CutPrefix(s, LinkPrefix)
	if !ok {
		return Link{}, fmt.Errorf("%w: it should start with %s", ErrBadLink, LinkPrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil {
		return Link{}, fmt.Errorf("%w: %w", ErrBadLink, err)
	}
	var l Link
	if err := json.Unmarshal(raw, &l); err != nil {
		return Link{}, fmt.Errorf("%w: %w", ErrBadLink, err)
	}
	switch {
	case len(l.Addresses) == 0:
		return Link{}, fmt.Errorf("%w: it names no address", ErrBadLink)
	case l.Code == "":
		return Link{}, fmt.Errorf("%w: it holds no join code", ErrBadLink)
	case l.Fingerprint == "":
		return Link{}, fmt.Errorf("%w: it holds no fingerprint", ErrBadLink)
	}
	return l, nil
}
