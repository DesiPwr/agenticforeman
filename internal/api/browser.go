package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// signInCodeTTL is how long a link from afm ui stays good. The browser
	// opens it at once, so a short life leaves little to steal.
	signInCodeTTL = 2 * time.Minute
	// sessionTTL is how long a browser stays signed in.
	sessionTTL = 7 * 24 * time.Hour
	// csrfHeader is the header every browser call that changes something
	// carries. Its value is only in the page the server sends, which another
	// site cannot read, and a cross-site request cannot set it without a
	// preflight the server never answers.
	csrfHeader = "X-AFM-CSRF"
)

// browserAuth signs browsers in. Sessions are signed with the API token
// rather than kept in memory, so they outlive a restart (the token file
// does) and the page's event stream reconnects without a new sign-in.
// Only the one-time codes are kept, since a restart may safely drop them.
type browserAuth struct {
	key []byte
	now func() time.Time

	mu    sync.Mutex
	codes map[string]signInCode
}

// signInCode is a one-time code's expiry and who asked for it.
type signInCode struct {
	exp time.Time
	by  string
}

// browserSession is a signed-in browser: its session ID, and the person
// who ran afm ui to sign it in, "" when that afm ui named nobody.
type browserSession struct {
	id, by string
}

func newBrowserAuth(token string, now func() time.Time) *browserAuth {
	return &browserAuth{key: []byte(token), now: now, codes: map[string]signInCode{}}
}

// newCode returns a code good for one sign-in, as by, within
// signInCodeTTL.
func (b *browserAuth) newCode(by string) (string, error) {
	code, err := randomHex(32)
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	for c, sc := range b.codes {
		if !now.Before(sc.exp) {
			delete(b.codes, c)
		}
	}
	b.codes[code] = signInCode{exp: now.Add(signInCodeTTL), by: by}
	return code, nil
}

// useCode returns who a good code signs in, and spends it either way.
func (b *browserAuth) useCode(code string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	sc, ok := b.codes[code]
	delete(b.codes, code)
	return sc.by, ok && b.now().Before(sc.exp)
}

// newSession returns a cookie value: when it expires, a random ID, who
// signed in, and their signature. The name is signed with the rest, so a
// browser cannot answer as someone else by editing its cookie.
func (b *browserAuth) newSession(by string) (string, error) {
	id, err := randomHex(16)
	if err != nil {
		return "", err
	}
	exp := strconv.FormatInt(b.now().Add(sessionTTL).Unix(), 10)
	signed := exp + "." + id + "." + base64.RawURLEncoding.EncodeToString([]byte(by))
	return signed + "." + b.sign("session", signed), nil
}

// session returns the session of a cookie value this server signed and
// that has not expired. A cookie from before names were kept has three
// parts and names nobody.
func (b *browserAuth) session(value string) (browserSession, bool) {
	parts := strings.Split(value, ".")
	var signed, name, mac string
	switch len(parts) {
	case 3:
		signed, mac = parts[0]+"."+parts[1], parts[2]
	case 4:
		signed, name, mac = strings.Join(parts[:3], "."), parts[2], parts[3]
	default:
		return browserSession{}, false
	}
	if !hmac.Equal([]byte(mac), []byte(b.sign("session", signed))) {
		return browserSession{}, false
	}
	unix, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || !b.now().Before(time.Unix(unix, 0)) {
		return browserSession{}, false
	}
	by, err := base64.RawURLEncoding.DecodeString(name)
	if err != nil {
		return browserSession{}, false
	}
	return browserSession{id: parts[1], by: string(by)}, true
}

// csrf is the browser header's value for a session.
func (b *browserAuth) csrf(id string) string {
	return b.sign("csrf", id)
}

// sign is an HMAC of msg under the token, kept apart by purpose so a
// session's signature is never also its header value.
func (b *browserAuth) sign(purpose, msg string) string {
	m := hmac.New(sha256.New, b.key)
	m.Write([]byte(purpose + "\x00" + msg))
	return hex.EncodeToString(m.Sum(nil))
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("make random value: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
