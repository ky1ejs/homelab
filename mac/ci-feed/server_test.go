package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// serve starts the real server on loopback with one allowed client key,
// and returns its address and the server's public key.
func serve(t *testing.T, allowed ed25519.PublicKey, feed string) (string, ed25519.PublicKey) {
	t.Helper()
	priv, err := serverKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := tlsConfig(priv, []ed25519.PublicKey{allowed}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := newServer(&feedServer{path: feed, log: log.New(io.Discard, "", 0)}, log.New(io.Discard, "", 0))
	go func() { _ = srv.Serve(tls.NewListener(limitListener(ln, maxConns), cfg)) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().String(), priv.Public().(ed25519.PublicKey)
}

// client is how the dashboard calls: its own key in a certificate, and the
// server's key pinned.
func client(t *testing.T, own ed25519.PrivateKey, pinned ed25519.PublicKey) *http.Client {
	t.Helper()
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true}
	if own != nil {
		cert, err := selfSigned(own, time.Now(), x509.ExtKeyUsageClientAuth)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		k, ok := cs.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
		if !ok || !k.Equal(pinned) {
			return errors.New("not the pinned server")
		}
		return nil
	}
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: cfg}}
}

func TestAllowedKeyGetsTheFeed(t *testing.T) {
	feed := filepath.Join(t.TempDir(), "feed.json")
	if err := os.WriteFile(feed, fixture(t), 0o644); err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	addr, serverPub := serve(t, pub, feed)

	resp, err := client(t, priv, serverPub).Get("https://" + addr + "/v1/ci")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("got %d, Cache-Control %q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
	var got CIFeed
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Queue.Entries[0].Name != "app" || got.Slots.Busy != 1 {
		t.Fatalf("got %+v", got)
	}
}

func TestOtherCallersAreRefused(t *testing.T) {
	feed := filepath.Join(t.TempDir(), "feed.json")
	if err := os.WriteFile(feed, fixture(t), 0o644); err != nil {
		t.Fatal(err)
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	addr, serverPub := serve(t, pub, feed)

	_, other, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := client(t, other, serverPub).Get("https://" + addr + "/v1/ci"); err == nil {
		t.Error("a key the server does not hold was let in")
	}
	if _, err := client(t, nil, serverPub).Get("https://" + addr + "/v1/ci"); err == nil {
		t.Error("a caller with no certificate was let in")
	}
	// Plain HTTP gets no answer either.
	if resp, err := (&http.Client{Timeout: 5 * time.Second}).Get("http://" + addr + "/v1/ci"); err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Error("plain HTTP was served")
		}
	}
}

func TestOnlyTheOneRoute(t *testing.T) {
	feed := filepath.Join(t.TempDir(), "feed.json")
	if err := os.WriteFile(feed, fixture(t), 0o644); err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	addr, serverPub := serve(t, pub, feed)
	c := client(t, priv, serverPub)
	for _, req := range []struct{ method, path string }{
		{http.MethodGet, "/"}, {http.MethodGet, "/v1/ci/x"}, {http.MethodPost, "/v1/ci"}, {http.MethodGet, "/feed.json"},
	} {
		r, _ := http.NewRequest(req.method, "https://"+addr+req.path, nil)
		resp, err := c.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Errorf("%s %s answered 200", req.method, req.path)
		}
	}
}

func TestPinnedServerKeyIsChecked(t *testing.T) {
	feed := filepath.Join(t.TempDir(), "feed.json")
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	addr, _ := serve(t, pub, feed)
	wrong, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := client(t, priv, wrong).Get("https://" + addr + "/v1/ci"); err == nil {
		t.Fatal("a client pinning another server's key connected")
	}
}

func TestLimitListenerCaps(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	l := limitListener(ln, 1)
	for i := 0; i < 2; i++ {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	first, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan net.Conn, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			got <- c
		}
	}()
	select {
	case <-got:
		t.Fatal("a second connection was accepted while the first was open")
	case <-time.After(100 * time.Millisecond):
	}
	first.Close()
	first.Close() // twice frees one place, not two
	select {
	case c := <-got:
		c.Close()
	case <-time.After(2 * time.Second):
		t.Fatal("closing the first did not free its place")
	}
}

func TestRunNeedsEverything(t *testing.T) {
	if err := run("", "", "", "", log.New(io.Discard, "", 0)); err == nil {
		t.Fatal("ran with no settings")
	}
	keys := filepath.Join(t.TempDir(), "keys.pub")
	if err := os.WriteFile(keys, []byte("# no key yet\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run("127.0.0.1:0", keys, "feed.json", t.TempDir(), log.New(io.Discard, "", 0)); err == nil {
		t.Fatal("ran with no client key")
	}
}

func TestRefusedHandshakesAreLoggedOnceAMinute(t *testing.T) {
	var out strings.Builder
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	r := newRateLimited(&out, time.Minute, func() time.Time { return now })
	for i := 0; i < 1000; i++ {
		fmt.Fprintln(r, "http: TLS handshake error")
	}
	if n := strings.Count(out.String(), "\n"); n != 1 {
		t.Fatalf("%d lines within a minute", n)
	}
	now = now.Add(61 * time.Second)
	fmt.Fprintln(r, "http: TLS handshake error")
	if !strings.Contains(out.String(), "(999 more like it in the last 1m0s)") {
		t.Fatalf("no count of the dropped lines: %q", out.String())
	}
}

func TestKeylessFloodStillServesTheDashboard(t *testing.T) {
	feed := filepath.Join(t.TempDir(), "feed.json")
	if err := os.WriteFile(feed, fixture(t), 0o644); err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	addr, serverPub := serve(t, pub, feed)
	// Twelve callers that open a connection and say nothing, again and
	// again: each holds a place until handshakeTimeout.
	stop := make(chan struct{})
	defer close(stop)
	for i := 0; i < 12; i++ {
		go func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				c, err := net.Dial("tcp", addr)
				if err != nil {
					continue
				}
				time.Sleep(handshakeTimeout + 100*time.Millisecond)
				c.Close()
			}
		}()
	}
	time.Sleep(200 * time.Millisecond)
	c := client(t, priv, serverPub)
	for i := 0; i < 5; i++ {
		resp, err := c.Get("https://" + addr + "/v1/ci")
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		resp.Body.Close()
	}
}

// The server's own ErrorLog, not just the limiter: a flood of refused
// handshakes leaves a line or two in the log.
func TestServerLogStaysShortUnderAFlood(t *testing.T) {
	feed := filepath.Join(t.TempDir(), "feed.json")
	if err := os.WriteFile(feed, fixture(t), 0o644); err != nil {
		t.Fatal(err)
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	priv, err := serverKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := tlsConfig(priv, []ed25519.PublicKey{pub}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var buf syncBuffer
	logger := log.New(&buf, "", 0)
	srv := newServer(&feedServer{path: feed, log: logger}, logger)
	go func() { _ = srv.Serve(tls.NewListener(limitListener(ln, maxConns), cfg)) }()
	defer srv.Close()

	serverPub := priv.Public().(ed25519.PublicKey)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	c := client(t, other, serverPub)
	for i := 0; i < 200; i++ {
		if resp, err := c.Get("https://" + ln.Addr().String() + "/v1/ci"); err == nil {
			resp.Body.Close()
		}
	}
	time.Sleep(100 * time.Millisecond)
	if n := strings.Count(buf.String(), "\n"); n > 2 {
		t.Fatalf("%d log lines from 200 refused callers:\n%s", n, buf.String())
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
