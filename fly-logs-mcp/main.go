// fly-logs-mcp serves the recent logs of a few Fly.io apps to claude.ai as a
// remote MCP server, so an agent can read why an app is crashing without
// anyone at a terminal running `fly logs`. Fly's own MCP connector has no
// tool that reads logs.
//
// Read-only, three ways over: the Fly token must carry a read-only
// organization caveat or the server will not start (token.go), the only Fly
// call in the binary is the logs read (fly.go), and only apps named in
// FLY_LOGS_APPS can be asked for (tools.go). The token can read every app in
// its organization; FLY_LOGS_APPS is what narrows that here.
//
// Built like gmail-mcp on purpose: a resource server only, against the same
// hosted authorization server (WorkOS AuthKit), published by its own Funnel
// sidecar with its own tag. See README.md#trust-boundary.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	stdlog "log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const version = "0.1.0"

type config struct {
	addr          string
	oauthIssuer   string
	oauthResource string
	oauthSubjects []string
	oauthClients  []string

	flyAuth string // the Authorization header value for Fly; never logged
	token   tokenInfo
	apps    []string
}

// Fly app names: lower-case letters, digits and hyphens, starting with a
// letter or digit, at most 63 characters (a DNS label: the app's
// <name>.fly.dev).
var appNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

const maxApps = 50

// loadConfig fails closed, as gmail-mcp's does: every value that gates
// access is required, and a blank one refuses to start rather than meaning
// "no check". FLY_LOGS_APPS is one of them: blank does not mean every app
// the token can read.
func loadConfig(getenv func(string) string, now time.Time) (*config, error) {
	c := &config{
		addr:          strings.TrimSpace(getenv("MCP_ADDR")),
		oauthIssuer:   strings.TrimSpace(getenv("OAUTH_ISSUER")),
		oauthResource: strings.TrimSpace(getenv("OAUTH_RESOURCE")),
		oauthSubjects: csv(getenv("OAUTH_ALLOWED_SUBJECTS")),
		oauthClients:  csv(getenv("OAUTH_ALLOWED_CLIENTS")),
		apps:          csv(getenv("FLY_LOGS_APPS")),
	}
	if c.addr == "" {
		c.addr = ":8080"
	}
	var missing []string
	need := func(name string, ok bool) {
		if !ok {
			missing = append(missing, name)
		}
	}
	need("OAUTH_ISSUER", c.oauthIssuer != "")
	need("OAUTH_RESOURCE", c.oauthResource != "")
	need("OAUTH_ALLOWED_SUBJECTS", len(c.oauthSubjects) > 0)
	need("OAUTH_ALLOWED_CLIENTS", len(c.oauthClients) > 0)
	need("FLY_API_TOKEN", strings.TrimSpace(getenv("FLY_API_TOKEN")) != "")
	need("FLY_LOGS_APPS", len(c.apps) > 0)
	if len(missing) > 0 {
		return nil, fmt.Errorf("required and not set: %s", strings.Join(missing, ", "))
	}
	u, err := url.Parse(c.oauthResource)
	if err != nil || u.Scheme != "https" || u.Path != "/mcp" || u.Hostname() == "" {
		return nil, fmt.Errorf("OAUTH_RESOURCE must be the connector URL exactly, https://<host>/mcp; got %q", c.oauthResource)
	}
	if len(c.apps) > maxApps {
		return nil, fmt.Errorf("FLY_LOGS_APPS names %d apps; at most %d", len(c.apps), maxApps)
	}
	seen := map[string]bool{}
	for _, a := range c.apps {
		if !appNameRE.MatchString(a) {
			return nil, fmt.Errorf("FLY_LOGS_APPS: %q is not a Fly app name (lower-case letters, digits and hyphens)", a)
		}
		if seen[a] {
			return nil, fmt.Errorf("FLY_LOGS_APPS names %q twice", a)
		}
		seen[a] = true
	}
	// Never quote the token's value in an error: this message is logged.
	c.flyAuth, c.token, err = parseFlyToken(getenv("FLY_API_TOKEN"), now)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func csv(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func probeHealth(addr string) int {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		host, port = "", strings.TrimPrefix(addr, ":")
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck:", err)
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "healthcheck: status", resp.StatusCode)
		return 1
	}
	return 0
}

type server struct {
	oauth    *oauthVerifier
	tools    *tools
	log      *slog.Logger
	rejected *rateLog
}

func (s *server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tok := bearerToken(r); tok != "" {
			sub, err := s.oauth.verify(r.Context(), tok)
			if err == nil {
				next.ServeHTTP(w, r.WithContext(withSubject(r.Context(), sub)))
				return
			}
			s.rejected.warn("rejected: invalid access token", "err", err)
		} else {
			s.rejected.warn("rejected: no credential")
		}
		w.Header().Set("WWW-Authenticate", s.oauth.challenge())
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc(resourceMetadataPath, s.oauth.resourceMetadata)
	mux.HandleFunc(resourceMetadataPath+"/mcp", s.oauth.resourceMetadata)
	mcpHandler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return s.tools.server() },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true},
	)
	mux.Handle("/mcp", s.withAuth(mcpHandler))
	return mux
}

func main() {
	showVersion := flag.Bool("version", false, "print version and exit")
	health := flag.Bool("healthcheck", false, "probe /healthz on the local listener and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("fly-logs-mcp", version)
		return
	}
	if *health {
		addr := os.Getenv("MCP_ADDR")
		if addr == "" {
			addr = ":8080"
		}
		os.Exit(probeHealth(addr))
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg, err := loadConfig(os.Getenv, time.Now())
	if err != nil {
		log.Error("configuration", "err", err)
		os.Exit(1)
	}
	client, err := newEgressClient(cfg.oauthIssuer)
	if err != nil {
		log.Error("configuration", "err", err)
		os.Exit(1)
	}
	expires := "none named"
	if !cfg.token.expires.IsZero() {
		expires = cfg.token.expires.Format(time.DateOnly)
		if time.Until(cfg.token.expires) < 30*24*time.Hour {
			log.Warn("the Fly token expires within 30 days: make a new one with `fly tokens create readonly <org>`", "expires", expires)
		}
	}
	// Facts about the token, never the token.
	log.Info("fly token", "read_only", true, "org_id", cfg.token.orgID, "expires", expires)

	allow := make(map[string]bool, len(cfg.apps))
	for _, a := range cfg.apps {
		allow[a] = true
	}
	// Anyone can reach the Funnel URL, so neither failed sign-ins nor TLS
	// handshake errors may write a line each.
	rejected := newRateLog(log, time.Minute)
	s := &server{
		oauth: newOAuthVerifier(cfg.oauthIssuer, cfg.oauthResource, cfg.oauthSubjects, cfg.oauthClients, client, log),
		tools: &tools{
			fly:   &flyClient{base: flyAPIBase, http: client, auth: cfg.flyAuth},
			apps:  cfg.apps,
			allow: allow,
			now:   time.Now,
			log:   log,
			slots: make(chan struct{}, maxConcurrent),
		},
		log:      log,
		rejected: rejected,
	}

	httpSrv := &http.Server{
		Addr:              cfg.addr,
		Handler:           s.handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// Over readTimeout, with room for a call that waited for a slot.
		WriteTimeout:   90 * time.Second,
		IdleTimeout:    120 * time.Second,
		MaxHeaderBytes: 32 << 10,
		ErrorLog:       stdlog.New(rejected.writer("http server"), "", 0),
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		log.Info("listening", "addr", cfg.addr, "resource", cfg.oauthResource, "apps", strings.Join(cfg.apps, ","),
			"subjects", len(cfg.oauthSubjects), "clients", len(cfg.oauthClients))
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("serve", "err", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
}
