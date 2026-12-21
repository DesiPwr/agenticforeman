// Package link is the link between a worker
// machine and its conductor, and what keeps a worker ready to build.
//
// Every connection is TLS 1.3 and both ends prove who they are with a key
// each made for itself: the conductor lets in only a key an approved
// machine joined with, and a worker talks only to the conductor whose
// fingerprint it was given, so an impostor at the conductor's address is
// refused. A key never leaves the machine that made it; only its public
// half and fingerprint do.
//
// A worker tells the conductor every address it has, picks the fastest
// route to the conductor that works and falls back to another when it
// fails, and finds the conductor again by its fingerprint when its address
// changes. It runs the conductor's afm version and pack, updating itself
// between tickets, and while idle clones its repos and builds their stack
// images ahead of time.
package link

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

// Identity is this machine's key for the link and a certificate made from
// it. The certificate is made afresh at each start; the key, and so the
// fingerprint, stays.
type Identity struct {
	key  ed25519.PrivateKey
	cert tls.Certificate
}

// LoadOrCreate reads the key at path, making it (mode 0600) when there is
// none. A key others can read is refused rather than used.
func LoadOrCreate(path string) (*Identity, error) {
	key, err := readKey(path)
	if errors.Is(err, os.ErrNotExist) {
		key, err = writeKey(path)
	}
	if err != nil {
		return nil, err
	}
	cert, err := certificate(key)
	if err != nil {
		return nil, err
	}
	return &Identity{key: key, cert: cert}, nil
}

func readKey(path string) (ed25519.PrivateKey, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read the link key: %w", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("the link key %s can be read by others (mode %v): make it 0600 or remove it", path, info.Mode().Perm())
	}
	data, err := os.ReadFile(path) //nolint:gosec // afm's own key file in its home
	if err != nil {
		return nil, fmt.Errorf("read the link key: %w", err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("the link key %s is not a PEM key", path)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("read the link key %s: %w", path, err)
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("the link key %s is not an ed25519 key", path)
	}
	return key, nil
}

func writeKey(path string) (ed25519.PrivateKey, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("make a link key: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("make a link key: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("make the link key's folder: %w", err)
	}
	data := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return nil, fmt.Errorf("write the link key: %w", err)
	}
	return key, nil
}

// certificate is a self-signed certificate for key. Nobody trusts it for
// its signer: each end pins the other's key by fingerprint instead.
func certificate(key ed25519.PrivateKey) (tls.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("make the link certificate: %w", err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "afm link"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("make the link certificate: %w", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// Fingerprint names this machine's key: what the other end pins.
func (id *Identity) Fingerprint() string {
	return Fingerprint(id.key.Public().(ed25519.PublicKey))
}

// Sign signs msg with the key. The conductor proves itself with it to a
// machine joining by its link, so the join link's fingerprint is
// the one the link pins.
func (id *Identity) Sign(msg []byte) []byte {
	return ed25519.Sign(id.key, msg)
}

// PublicKey is the public half of the key, base64, as a join request
// carries it.
func (id *Identity) PublicKey() string {
	return base64.StdEncoding.EncodeToString(id.key.Public().(ed25519.PublicKey))
}

// Fingerprint is the SHA-256 of a public key, as "SHA256:" and unpadded
// base64, the form ssh shows.
func Fingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// peerFingerprint is the fingerprint of the key the other end's
// certificate holds.
func peerFingerprint(certs []*x509.Certificate) (string, error) {
	if len(certs) == 0 {
		return "", errors.New("the other end showed no key")
	}
	pub, ok := certs[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return "", errors.New("the other end's key is not an ed25519 key")
	}
	return Fingerprint(pub), nil
}

// The checks below are VerifyConnection, not VerifyPeerCertificate:
// VerifyConnection runs on every connection, a resumed session's too, so
// resuming never skips the key check.

// ServerTLS is the conductor's side: it asks every connection for its key
// and lets it in only when allow accepts the key's fingerprint.
func (id *Identity) ServerTLS(allow func(fingerprint string) error) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{id.cert},
		ClientAuth:   tls.RequireAnyClientCert,
		VerifyConnection: func(cs tls.ConnectionState) error {
			fp, err := peerFingerprint(cs.PeerCertificates)
			if err != nil {
				return err
			}
			if err := allow(fp); err != nil {
				return fmt.Errorf("refuse key %s: %w", fp, err)
			}
			return nil
		},
	}
}

// ClientTLS is a worker's side: it shows its key and talks only to the
// conductor whose key has fingerprint want.
func (id *Identity) ClientTLS(want string) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{id.cert},
		// The conductor's certificate is self-signed, so no authority vouches
		// for it; VerifyConnection pins its key by fingerprint instead.
		InsecureSkipVerify: true, //nolint:gosec // G402: the peer is checked by fingerprint below
		VerifyConnection: func(cs tls.ConnectionState) error {
			fp, err := peerFingerprint(cs.PeerCertificates)
			if err != nil {
				return err
			}
			if fp != want {
				return fmt.Errorf("%w: it showed key %s, the conductor's is %s", ErrImpostor, fp, want)
			}
			return nil
		},
	}
}

// ErrImpostor means the other end is not the conductor this worker joined.
var ErrImpostor = errors.New("not the conductor this machine joined")
