package workerjoin

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// ErrWrongConductor is an address that does not prove it is the conductor
// a join link names.
var ErrWrongConductor = errors.New("the conductor's fingerprint does not match the link")

// Identity is the conductor's own key: workers check it proves itself with
// it before sending anything, so a link sent to a look-alike address is
// refused. It is the key of the conductor's end of the link, so a
// join link's fingerprint is the one afm worker connect pins.
type Identity struct {
	pub  ed25519.PublicKey
	sign func(msg []byte) []byte
}

// Signer is a key that signs and says its public half, base64, as
// link.Identity does.
type Signer interface {
	Sign(msg []byte) []byte
	PublicKey() string
}

// IdentityOf is the identity of key.
func IdentityOf(key Signer) (Identity, error) {
	pub, err := base64.StdEncoding.DecodeString(key.PublicKey())
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return Identity{}, errors.New("the conductor's key is not an ed25519 key")
	}
	return Identity{pub: pub, sign: key.Sign}, nil
}

// NewIdentity makes a new identity that lives only in memory, as tests
// use.
func NewIdentity() (Identity, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Identity{}, fmt.Errorf("make the conductor's identity: %w", err)
	}
	return Identity{pub: pub, sign: func(msg []byte) []byte { return ed25519.Sign(priv, msg) }}, nil
}

// PublicKey is the identity's public half, base64.
func (i Identity) PublicKey() string {
	return base64.StdEncoding.EncodeToString(i.pub)
}

// Fingerprint is what a join link holds of the identity.
func (i Identity) Fingerprint() string {
	return fingerprint(i.pub)
}

// Sign proves the identity on a worker's nonce.
func (i Identity) Sign(nonce string) string {
	return base64.StdEncoding.EncodeToString(i.sign([]byte(signedNonce(nonce))))
}

// signedNonce keeps a conductor's signature from serving as one over
// anything but a worker's join nonce.
func signedNonce(nonce string) string { return "afm join nonce\x00" + nonce }

func fingerprint(pub []byte) string {
	sum := sha256.Sum256(pub)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// VerifyConductor checks that pub is the key fp names and that it signed
// nonce, or answers ErrWrongConductor.
func VerifyConductor(fp, pub, nonce, sig string) error {
	key, err := base64.StdEncoding.DecodeString(pub)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: it sent no key", ErrWrongConductor)
	}
	if subtle.ConstantTimeCompare([]byte(fingerprint(key)), []byte(fp)) != 1 {
		return fmt.Errorf("%w: it answered as %s, the link names %s", ErrWrongConductor, fingerprint(key), fp)
	}
	s, err := base64.StdEncoding.DecodeString(sig)
	if err != nil || !ed25519.Verify(key, []byte(signedNonce(nonce)), s) {
		return fmt.Errorf("%w: it did not prove it holds the key", ErrWrongConductor)
	}
	return nil
}

// MachineKey is the key a machine makes to join. Its public half goes in
// the join request; on approval the conductor seals the machine's API key
// to it, so only this machine can read the key, and keeps only the API
// key's hash.
type MachineKey struct {
	priv *ecdh.PrivateKey
}

// NewMachineKey makes a machine key.
func NewMachineKey() (MachineKey, error) {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return MachineKey{}, fmt.Errorf("make this machine's key: %w", err)
	}
	return MachineKey{priv: priv}, nil
}

// ParseMachineKey reads a key as String writes it.
func ParseMachineKey(s string) (MachineKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return MachineKey{}, fmt.Errorf("read this machine's key: %w", err)
	}
	priv, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return MachineKey{}, fmt.Errorf("read this machine's key: %w", err)
	}
	return MachineKey{priv: priv}, nil
}

// String is the private key, for the machine's own file only.
func (k MachineKey) String() string { return base64.StdEncoding.EncodeToString(k.priv.Bytes()) }

// Public is the public half, base64.
func (k MachineKey) Public() string {
	return base64.StdEncoding.EncodeToString(k.priv.PublicKey().Bytes())
}

// Fingerprint names the key in the conductor's list.
func (k MachineKey) Fingerprint() string { return fingerprint(k.priv.PublicKey().Bytes()) }

// PublicFingerprint is the fingerprint of a public half as Public writes it.
func PublicFingerprint(public string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(public)
	if err != nil || len(raw) != 32 {
		return "", errors.New("not a machine's public key")
	}
	return fingerprint(raw), nil
}

const sealInfo = "afm machine key"

// Seal encrypts secret to the machine key whose public half is public: an
// ephemeral X25519 key agreement, HKDF-SHA256 and AES-GCM.
func Seal(public, secret string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(public)
	if err != nil {
		return "", fmt.Errorf("seal a machine's key: %w", err)
	}
	to, err := ecdh.X25519().NewPublicKey(raw)
	if err != nil {
		return "", fmt.Errorf("seal a machine's key: %w", err)
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", fmt.Errorf("seal a machine's key: %w", err)
	}
	aead, err := sealAEAD(eph, to)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("seal a machine's key: %w", err)
	}
	out := append(eph.PublicKey().Bytes(), nonce...)
	out = aead.Seal(out, nonce, []byte(secret), nil)
	return base64.StdEncoding.EncodeToString(out), nil
}

// Open reads what Seal sealed to this key.
func (k MachineKey) Open(sealed string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || len(raw) < 32 {
		return "", errors.New("open the machine's key: not a sealed key")
	}
	from, err := ecdh.X25519().NewPublicKey(raw[:32])
	if err != nil {
		return "", fmt.Errorf("open the machine's key: %w", err)
	}
	aead, err := sealAEAD(k.priv, from)
	if err != nil {
		return "", err
	}
	rest := raw[32:]
	if len(rest) < aead.NonceSize() {
		return "", errors.New("open the machine's key: not a sealed key")
	}
	plain, err := aead.Open(nil, rest[:aead.NonceSize()], rest[aead.NonceSize():], nil)
	if err != nil {
		return "", fmt.Errorf("open the machine's key: %w", err)
	}
	return string(plain), nil
}

func sealAEAD(priv *ecdh.PrivateKey, pub *ecdh.PublicKey) (cipher.AEAD, error) {
	shared, err := priv.ECDH(pub)
	if err != nil {
		return nil, fmt.Errorf("agree a key: %w", err)
	}
	key, err := hkdf.Key(sha256.New, shared, nil, sealInfo, 32)
	if err != nil {
		return nil, fmt.Errorf("derive a key: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("derive a key: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("derive a key: %w", err)
	}
	return aead, nil
}

// NewSecret is a new random secret: a machine's API key or a join code.
func NewSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make a secret: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// HashSecret is what the conductor keeps of a secret.
func HashSecret(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// SecretMatches reports whether secret is the one hash was made from.
func SecretMatches(secret, hash string) bool {
	if secret == "" || hash == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(HashSecret(secret)), []byte(hash)) == 1
}
