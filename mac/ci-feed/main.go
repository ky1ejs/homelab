// mac-ci-feed serves the mac studio's CI figures to the NAS dashboard: one
// read-only endpoint, GET /v1/ci (api/ci-feed.yaml), on the LAN address,
// over TLS that answers only callers whose key it holds. The NAS pulls, as
// the Beszel hub does from mac/beszel's agent, and the Studio starts
// nothing (docs/decisions/0002).
//
// It runs as nobody and reads one file, the feed mac/diag-mcp's collector
// writes. It runs no command, writes nothing but its own key, and holds no
// credential to anything else.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

// maxConns caps the connections served at once. The dashboard opens one
// a minute at most; the cap keeps a caller that opens many from holding
// the server's memory, since each one costs a TLS handshake before its
// key is known.
const maxConns = 8

func main() {
	var (
		listen     = flag.String("listen", "", "the address to listen on, such as 192.168.40.2:45877")
		clientKeys = flag.String("client-keys", "", "the file of callers' ssh-ed25519 public keys")
		feed       = flag.String("feed", "", "the feed file the collector writes")
		keyDir     = flag.String("key-dir", "", "the directory for the server's own key")
	)
	flag.Parse()
	logger := log.New(os.Stderr, "", log.LstdFlags|log.LUTC)
	if err := run(*listen, *clientKeys, *feed, *keyDir, logger); err != nil {
		logger.Fatalf("mac-ci-feed: %v", err)
	}
}

func run(listen, clientKeys, feed, keyDir string, logger *log.Logger) error {
	if listen == "" || clientKeys == "" || feed == "" || keyDir == "" {
		return errors.New("-listen, -client-keys, -feed and -key-dir are all required")
	}
	text, err := os.ReadFile(clientKeys)
	if err != nil {
		return err
	}
	allowed, err := parseAuthorizedKeys(string(text))
	if err != nil {
		return fmt.Errorf("%s: %w", clientKeys, err)
	}
	priv, err := serverKey(keyDir)
	if err != nil {
		return fmt.Errorf("the server's key: %w", err)
	}
	cfg, err := tlsConfig(priv, allowed, time.Now())
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	srv := newServer(&feedServer{path: feed, log: logger}, logger)
	logger.Printf("serving %s on %s for %d key(s)", feed, listen, len(allowed))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shut)
	}()
	err = srv.Serve(tls.NewListener(limitListener(ln, maxConns), cfg))
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// newServer serves the generated handler and nothing else. Its time limits
// also bound the TLS handshake, which net/http runs on a *tls.Conn under
// the shortest of them, so a caller with no key cannot hold a connection
// open.
func newServer(fs StrictServerInterface, logger *log.Logger) *http.Server {
	h := HandlerWithOptions(NewStrictHandler(fs, nil), StdHTTPServerOptions{})
	return &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			h.ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
		ErrorLog:          logger,
	}
}

// limitListener accepts at most n connections at once; the rest wait in
// the kernel's backlog.
func limitListener(ln net.Listener, n int) net.Listener {
	return &limited{Listener: ln, sem: make(chan struct{}, n)}
}

type limited struct {
	net.Listener
	sem chan struct{}
}

func (l *limited) Accept() (net.Conn, error) {
	l.sem <- struct{}{}
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.sem
		return nil, err
	}
	return &limitedConn{Conn: c, release: func() { <-l.sem }}, nil
}

type limitedConn struct {
	net.Conn
	release func()
	once    sync.Once
}

func (c *limitedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}
