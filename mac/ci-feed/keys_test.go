package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSSHKeyRoundTrip(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	line := formatSSHEd25519(pub, "test")
	got, err := parseSSHEd25519(line)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Equal(pub) {
		t.Fatal("the key changed")
	}
}

func TestParseAuthorizedKeys(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	keys, err := parseAuthorizedKeys("# the dashboard\n\n  " + formatSSHEd25519(pub, "homelab-dash") + "  \n")
	if err != nil || len(keys) != 1 || !keys[0].Equal(pub) {
		t.Fatalf("got %v, %v", keys, err)
	}
	for name, text := range map[string]string{
		"nothing":       "# no key yet\n",
		"an RSA key":    "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQ== x\n",
		"not base64":    "ssh-ed25519 !!!! x\n",
		"a short key":   "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAQA= x\n",
		"the type lies": strings.Replace(formatSSHEd25519(pub, ""), "AAAAC3NzaC1lZDI1NTE5", "AAAAC3NzaC1lZDI1NTE4", 1),
	} {
		if _, err := parseAuthorizedKeys(text); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestServerKeyIsMadeOnceAndKept(t *testing.T) {
	dir := t.TempDir()
	a, err := serverKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := serverKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Equal(b) {
		t.Fatal("a second start made a new key")
	}
	st, err := os.Stat(filepath.Join(dir, "server.key"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("server.key: %v, %v", st.Mode(), err)
	}
	pubText, err := os.ReadFile(filepath.Join(dir, "server.pub"))
	if err != nil {
		t.Fatal(err)
	}
	pub, err := parseSSHEd25519(string(pubText))
	if err != nil || !pub.Equal(a.Public().(ed25519.PublicKey)) {
		t.Fatalf("server.pub does not hold the key: %v", err)
	}
	st, _ = os.Stat(filepath.Join(dir, "server.pub"))
	if st.Mode().Perm() != 0o644 {
		t.Fatalf("server.pub is %v", st.Mode())
	}
}

func TestServerKeyRefusesAnotherFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.key"), []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := serverKey(dir); err == nil {
		t.Fatal("a file that is not a key was taken")
	}
}
