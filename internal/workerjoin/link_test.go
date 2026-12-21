package workerjoin

import (
	"errors"
	"strings"
	"testing"
)

func TestLinkRoundTrips(t *testing.T) {
	l := Link{Addresses: []string{"http://127.0.0.1:7070", "http://10.0.0.2:7070"}, Code: "abc123", Fingerprint: "SHA256:xyz"}
	s := l.String()
	if !strings.HasPrefix(s, LinkPrefix) {
		t.Fatalf("link %q lacks prefix %q", s, LinkPrefix)
	}
	got, err := ParseLink("  " + s + "\n")
	if err != nil {
		t.Fatalf("ParseLink: %v", err)
	}
	if got.Code != l.Code || got.Fingerprint != l.Fingerprint || strings.Join(got.Addresses, ",") != strings.Join(l.Addresses, ",") {
		t.Fatalf("got %+v, want %+v", got, l)
	}
}

func TestParseLinkRefusesBadLinks(t *testing.T) {
	good := Link{Addresses: []string{"http://127.0.0.1:1"}, Code: "c", Fingerprint: "f"}
	for name, s := range map[string]string{
		"empty":          "",
		"no prefix":      "https://example.com",
		"not base64":     LinkPrefix + "!!!",
		"not json":       LinkPrefix + "aGVsbG8",
		"no code":        Link{Addresses: good.Addresses, Fingerprint: "f"}.String(),
		"no fingerprint": Link{Addresses: good.Addresses, Code: "c"}.String(),
		"no address":     Link{Code: "c", Fingerprint: "f"}.String(),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseLink(s); !errors.Is(err, ErrBadLink) {
				t.Fatalf("ParseLink(%q) = %v, want ErrBadLink", s, err)
			}
		})
	}
}
