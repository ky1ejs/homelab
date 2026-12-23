package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const sshEd25519 = "ssh-ed25519"

// parseAuthorizedKeys reads the callers' public keys: one ssh-ed25519 line
// each, as mac/keys/dashboard-ci.pub holds them. Blank and # lines are
// skipped, and any other line is an error, so a mistyped key stops the
// server rather than leaving a caller out without a word.
func parseAuthorizedKeys(text string) ([]ed25519.PublicKey, error) {
	var keys []ed25519.PublicKey
	for n, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, err := parseSSHEd25519(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n+1, err)
		}
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return nil, errors.New("no key")
	}
	return keys, nil
}

// parseSSHEd25519 reads "ssh-ed25519 <base64> [comment]".
func parseSSHEd25519(line string) (ed25519.PublicKey, error) {
	f := strings.Fields(line)
	if len(f) < 2 || f[0] != sshEd25519 {
		return nil, errors.New("not an ssh-ed25519 key")
	}
	b, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil {
		return nil, errors.New("the key is not base64")
	}
	typ, rest, ok := sshString(b)
	if !ok || string(typ) != sshEd25519 {
		return nil, errors.New("the key's type is not ssh-ed25519")
	}
	k, rest, ok := sshString(rest)
	if !ok || len(rest) != 0 || len(k) != ed25519.PublicKeySize {
		return nil, errors.New("the key is not 32 bytes")
	}
	return ed25519.PublicKey(k), nil
}

func sshString(b []byte) (s, rest []byte, ok bool) {
	if len(b) < 4 {
		return nil, nil, false
	}
	n := binary.BigEndian.Uint32(b)
	if uint64(n) > uint64(len(b)-4) {
		return nil, nil, false
	}
	return b[4 : 4+n], b[4+n:], true
}

// formatSSHEd25519 is parseSSHEd25519's inverse.
func formatSSHEd25519(k ed25519.PublicKey, comment string) string {
	var b bytes.Buffer
	for _, s := range [][]byte{[]byte(sshEd25519), k} {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(s)))
		b.Write(s)
	}
	return sshEd25519 + " " + base64.StdEncoding.EncodeToString(b.Bytes()) + " " + comment
}

// serverKey is the server's own key, made on its first start and kept in
// dir. Its public half goes beside it as server.pub, the line the
// dashboard pins (DASH_CI_FEED_SERVER_KEY): the key never leaves the
// Studio, and a new one, after the directory is lost, is a new line to
// pin.
func serverKey(dir string) (ed25519.PrivateKey, error) {
	path := filepath.Join(dir, "server.key")
	priv, err := readKey(path)
	if errors.Is(err, os.ErrNotExist) {
		priv, err = createKey(path)
	}
	if err != nil {
		return nil, err
	}
	pub := formatSSHEd25519(priv.Public().(ed25519.PublicKey), "mac-studio-ci-feed") + "\n"
	if err := writeFileAtomic(filepath.Join(dir, "server.pub"), []byte(pub), 0o644); err != nil {
		return nil, err
	}
	return priv, nil
}

func readKey(path string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil || blk.Type != "PRIVATE KEY" {
		return nil, fmt.Errorf("%s is not a PEM private key", path)
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	priv, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%s is not an ed25519 key", path)
	}
	return priv, nil
}

func createKey(path string) (ed25519.PrivateKey, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if err := pem.Encode(f, &pem.Block{Type: "PRIVATE KEY", Bytes: der}); err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return nil, err
	}
	return priv, nil
}

func writeFileAtomic(path string, b []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// tlsConfig serves a certificate made from the server's key and accepts a
// connection only when the caller's certificate holds one of the allowed
// keys. Neither side checks a certificate chain or its dates: each pins the
// other's key, as SSH does, and TLS 1.3's handshake makes each prove it
// holds its private key.
func tlsConfig(priv ed25519.PrivateKey, allowed []ed25519.PublicKey, now time.Time) (*tls.Config, error) {
	cert, err := selfSigned(priv, now, x509.ExtKeyUsageServerAuth)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAnyClientCert,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("no client certificate")
			}
			k, ok := cs.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
			if !ok {
				return errors.New("the client's key is not ed25519")
			}
			for _, a := range allowed {
				if k.Equal(a) {
					return nil
				}
			}
			return errors.New("the client's key is not allowed")
		},
	}, nil
}

// selfSigned is a certificate for priv's public key. Only the key in it
// matters to the other side.
func selfSigned(priv ed25519.PrivateKey, now time.Time, usage x509.ExtKeyUsage) (tls.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "mac-studio-ci-feed"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{usage},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, priv.Public(), priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}, nil
}
