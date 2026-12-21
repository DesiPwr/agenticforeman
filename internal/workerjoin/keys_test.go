package workerjoin

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"testing"
)

// edKey is a signer as link.Identity is.
type edKey struct{ priv ed25519.PrivateKey }

func (k edKey) Sign(msg []byte) []byte { return ed25519.Sign(k.priv, msg) }
func (k edKey) PublicKey() string {
	return base64.StdEncoding.EncodeToString(k.priv.Public().(ed25519.PublicKey))
}

// notEd is a signer whose public half is no ed25519 key.
type notEd struct{ edKey }

func (notEd) PublicKey() string { return "c2hvcnQ=" }

func TestIdentityOfAKeyProvesItself(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := IdentityOf(edKey{priv})
	if err != nil {
		t.Fatalf("IdentityOf: %v", err)
	}
	if id.PublicKey() != (edKey{priv}).PublicKey() {
		t.Fatalf("public key %s", id.PublicKey())
	}
	if _, err := IdentityOf(notEd{edKey{priv}}); err == nil {
		t.Fatal("a key that is not ed25519 made an identity")
	}
	sig := id.Sign("nonce-1")
	if err := VerifyConductor(id.Fingerprint(), id.PublicKey(), "nonce-1", sig); err != nil {
		t.Fatalf("VerifyConductor: %v", err)
	}
}

func TestVerifyConductorRefusesAnotherConductor(t *testing.T) {
	genuine, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	fake, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct{ fp, pub, nonce, sig string }{
		"fake key, own signature":      {genuine.Fingerprint(), fake.PublicKey(), "n", fake.Sign("n")},
		"real key, fake signature":     {genuine.Fingerprint(), genuine.PublicKey(), "n", fake.Sign("n")},
		"real key, other nonce signed": {genuine.Fingerprint(), genuine.PublicKey(), "n", genuine.Sign("m")},
		"not a key":                    {genuine.Fingerprint(), "!!", "n", genuine.Sign("n")},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if err := VerifyConductor(c.fp, c.pub, c.nonce, c.sig); !errors.Is(err, ErrWrongConductor) {
				t.Fatalf("got %v, want ErrWrongConductor", err)
			}
		})
	}
}

func TestSealedKeyOpensOnlyForItsMachine(t *testing.T) {
	mk, err := NewMachineKey()
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewMachineKey()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := Seal(mk.Public(), "the-secret")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	got, err := mk.Open(sealed)
	if err != nil || got != "the-secret" {
		t.Fatalf("Open = %q, %v", got, err)
	}
	if _, err := other.Open(sealed); err == nil {
		t.Fatal("another machine's key opened the sealed key")
	}
	back, err := ParseMachineKey(mk.String())
	if err != nil {
		t.Fatalf("ParseMachineKey: %v", err)
	}
	if back.Public() != mk.Public() || back.Fingerprint() != mk.Fingerprint() {
		t.Fatal("a machine key did not survive being kept")
	}
}

func TestSecretHashMatchesOnlyItsSecret(t *testing.T) {
	s, err := NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	h := HashSecret(s)
	if !SecretMatches(s, h) {
		t.Fatal("secret does not match its own hash")
	}
	if SecretMatches(s+"x", h) || SecretMatches("", h) || SecretMatches(s, "") {
		t.Fatal("a wrong secret or empty hash matched")
	}
}
