// gmail-mcp serves one Gmail account to claude.ai as a remote MCP server, so
// Claude can search, read, draft and send -- including from a verified "Send
// mail as" alias, which the hosted Gmail connector cannot do.
//
// It is the second stack in this repo reachable from the internet, after
// vault-mcp, and it is built the same way on purpose: a resource server only,
// against the same hosted authorization server, published by its own Funnel
// sidecar. See README.md#trust-boundary.
//
// It is deliberately NOT a general Gmail client. There are no tools for
// labels, archive, trash, delete, filters or forwarding, and by default the
// Google scopes it holds could not do most of those if there were. The one
// exception is opt-in and has no tool: with SWEEP_LABEL set, the token also
// holds gmail.modify and sweep.go trashes old mail in that one label on a
// timer, and with LABELLER=on as well, labeller.go puts promotions into that
// label and, once LABELLER_TRIAL_DAYS have passed, archives them. With
// BRIEF_FEEDBACK_LABEL set, the token holds gmail.modify too and filer.go
// labels Kyle's replies to the daily brief and archives them; it never
// trashes. README.md#the-digest-sweep, README.md#the-digest-labeller,
// README.md#the-feedback-filer.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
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

	googleClientID     string
	googleClientSecret string
	account            string
	tokenKey           []byte
	tokenFile          string

	loginAddr     string
	loginRedirect string

	// localReadAddr is the read-only listener for callers on the NAS (the
	// daily brief's personal writer). Blank, the default, means none.
	localReadAddr string
	// localReadAllow is the only range it answers: the homelab-gmail-read
	// network's subnet, less its gateway. Required with localReadAddr.
	localReadAllow netip.Prefix

	// sweepLabel turns the digest sweep on: mail with this user label, older
	// than sweepAfterDays and not starred, goes to the trash. Blank, the
	// default, means no sweep and no gmail.modify scope.
	sweepLabel     string
	sweepAfterDays int

	// labeller turns the digest labeller on: Promotions mail with an
	// unsubscribe header gets sweepLabel, and leaves the inbox once
	// trialDays have passed. keepFile is the keep list. Off by default.
	labeller  bool
	trialDays int
	keepFile  string

	// feedbackLabel turns the feedback filer on: Kyle's replies to the
	// daily brief get this user label and leave the inbox. feedbackTo is
	// the brief's optional plus address. Blank, the default, means off.
	feedbackLabel string
	feedbackTo    string
}

// loadConfig fails closed. Every value that gates access is required, and a
// blank one refuses to start rather than meaning "no check": a blank that
// silently meant "allow" is how vault-mcp was once wide open on a public
// hostname (vault-mcp/README.md#two-schemes-that-shipped-and-were-removed).
func loadConfig(login bool) (*config, error) {
	c := &config{
		addr:               env("MCP_ADDR", ":8080"),
		oauthIssuer:        strings.TrimSpace(os.Getenv("OAUTH_ISSUER")),
		oauthResource:      strings.TrimSpace(os.Getenv("OAUTH_RESOURCE")),
		googleClientID:     strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_ID")),
		googleClientSecret: strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_SECRET")),
		account:            strings.ToLower(strings.TrimSpace(os.Getenv("GMAIL_ACCOUNT"))),
		tokenFile:          envOr("TOKEN_FILE", "/data/google-token.json"),
		loginAddr:          envOr("LOGIN_ADDR", ":8766"),
		loginRedirect:      envOr("LOGIN_REDIRECT", "http://127.0.0.1:8766/callback"),
		localReadAddr:      strings.TrimSpace(os.Getenv("LOCAL_READ_ADDR")),
		sweepLabel:         strings.TrimSpace(os.Getenv("SWEEP_LABEL")),
		feedbackLabel:      strings.TrimSpace(os.Getenv("BRIEF_FEEDBACK_LABEL")),
		feedbackTo:         strings.ToLower(strings.TrimSpace(os.Getenv("BRIEF_FEEDBACK_TO"))),
		keepFile:           envOr("KEEP_FILE", "/keep/Keep.md"),
	}
	c.oauthSubjects = csv(os.Getenv("OAUTH_ALLOWED_SUBJECTS"))
	c.oauthClients = csv(os.Getenv("OAUTH_ALLOWED_CLIENTS"))

	var missing []string
	need := func(name, v string) {
		if v == "" {
			missing = append(missing, name)
		}
	}
	need("GOOGLE_CLIENT_ID", c.googleClientID)
	need("GOOGLE_CLIENT_SECRET", c.googleClientSecret)
	need("GMAIL_ACCOUNT", c.account)
	if !login {
		// -login never listens publicly and authenticates no one; the
		// resource-server settings are irrelevant to it.
		need("OAUTH_ISSUER", c.oauthIssuer)
		need("OAUTH_RESOURCE", c.oauthResource)
		if len(c.oauthSubjects) == 0 {
			missing = append(missing, "OAUTH_ALLOWED_SUBJECTS")
		}
		if len(c.oauthClients) == 0 {
			missing = append(missing, "OAUTH_ALLOWED_CLIENTS")
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("required and not set: %s", strings.Join(missing, ", "))
	}

	key, err := parseKey(os.Getenv("GMAIL_TOKEN_KEY"))
	if err != nil {
		return nil, err
	}
	c.tokenKey = key

	if !login {
		u, err := url.Parse(c.oauthResource)
		if err != nil || u.Scheme != "https" || u.Path != "/mcp" {
			return nil, fmt.Errorf("OAUTH_RESOURCE must be the connector URL exactly, https://<host>/mcp; got %q", c.oauthResource)
		}
	}
	// A loopback redirect is what keeps Google's callback off the internet.
	// Refusing anything else means a typo cannot quietly register a public one.
	if u, err := url.Parse(c.loginRedirect); err != nil || u.Scheme != "http" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		return nil, fmt.Errorf("LOGIN_REDIRECT must be a loopback http URL; got %q", c.loginRedirect)
	}
	if _, err := checkLocalReadAddr(c.localReadAddr, c.addr); err != nil {
		return nil, err
	}
	if c.localReadAddr != "" {
		allow, err := parseLocalReadAllow(os.Getenv("LOCAL_READ_ALLOW_CIDR"))
		if err != nil {
			return nil, err
		}
		c.localReadAllow = allow
	}
	if err := checkSweepLabel(c.sweepLabel); err != nil {
		return nil, err
	}
	days, err := parseSweepAfterDays(os.Getenv("SWEEP_AFTER_DAYS"))
	if err != nil {
		return nil, err
	}
	c.sweepAfterDays = days
	if c.labeller, err = parseLabeller(os.Getenv("LABELLER")); err != nil {
		return nil, err
	}
	if c.labeller && c.sweepLabel == "" {
		return nil, errors.New("LABELLER=on needs SWEEP_LABEL: the label it puts mail in")
	}
	// The trial length matters only to the labeller, so a bad value can't
	// stop the server while the labeller is off.
	if c.labeller {
		if c.trialDays, err = parseTrialDays(os.Getenv("LABELLER_TRIAL_DAYS")); err != nil {
			return nil, err
		}
		// When the trial ends, what it labelled leaves the inbox, and the
		// sweep trashes labelled mail older than SWEEP_AFTER_DAYS outside the
		// inbox. A longer trial would send its oldest mail straight to the
		// trash.
		if c.trialDays > c.sweepAfterDays {
			return nil, fmt.Errorf("LABELLER_TRIAL_DAYS (%d) must not be longer than SWEEP_AFTER_DAYS (%d), or the sweep trashes the trial's oldest mail as soon as it is archived", c.trialDays, c.sweepAfterDays)
		}
	}
	if err := checkFeedbackConfig(c.feedbackLabel, c.feedbackTo, c.sweepLabel, c.account); err != nil {
		return nil, err
	}
	return c, nil
}

// needsModify reports whether anything on a timer changes labels, so the
// token needs gmail.modify: the sweep (and the labeller, which needs it) or
// the feedback filer.
func (c *config) needsModify() bool { return c.sweepLabel != "" || c.feedbackLabel != "" }

// checkLocalReadAddr refuses a LOCAL_READ_ADDR that is malformed or that
// shares the public listener's port, which would put the tokenless read tools
// behind the Funnel. Blank is fine: no local listener.
func checkLocalReadAddr(local, public string) (string, error) {
	if local == "" {
		return "", nil
	}
	_, port, err := net.SplitHostPort(local)
	if err != nil || port == "" {
		return "", fmt.Errorf("LOCAL_READ_ADDR must be host:port or :port, like :8090; got %q", local)
	}
	if _, publicPort, err := net.SplitHostPort(public); err == nil && publicPort == port {
		return "", errors.New("LOCAL_READ_ADDR must use another port than MCP_ADDR: the public listener needs OAuth, the local one has none")
	}
	return local, nil
}

// parseLocalReadAllow reads LOCAL_READ_ALLOW_CIDR: the read network's IPv4
// subnet, exactly as docker-compose.yml pins it. Blank or anything else
// refuses to start: without it the tokenless listener would answer every
// network the container is on, the Funnel sidecar's included.
func parseLocalReadAllow(raw string) (netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	p, err := netip.ParsePrefix(raw)
	if err != nil || !p.Addr().Is4() || p.Bits() < 16 || p.Bits() > 30 || p.Masked() != p {
		return netip.Prefix{}, fmt.Errorf("LOCAL_READ_ALLOW_CIDR must be the homelab-gmail-read network's IPv4 subnet, /16 to /30, like 172.31.90.0/28 (docker-compose.yml sets it); got %q", raw)
	}
	return p, nil
}

// localCallerAllowed: the caller's address is inside allow and is not its
// gateway, the first host address, which Docker gives the NAS itself. Ranges
// narrower than /30 have no gateway to refuse; config never allows them, and
// tests use one for 127.0.0.1.
func localCallerAllowed(allow netip.Prefix, remoteAddr string) bool {
	ap, err := netip.ParseAddrPort(remoteAddr)
	if err != nil {
		return false
	}
	addr := ap.Addr().Unmap()
	if !allow.IsValid() || !allow.Contains(addr) {
		return false
	}
	return allow.Bits() > 30 || addr != allow.Masked().Addr().Next()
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

func env(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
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
	oauth *oauthVerifier
	tools *tools
	log   *slog.Logger
}

type writeExtenderKey struct{}

// extendWrite moves the current /mcp response's write deadline to d from now.
// Outside a request served by withAuth it does nothing.
func extendWrite(ctx context.Context, d time.Duration) {
	if f, ok := ctx.Value(writeExtenderKey{}).(func(time.Duration)); ok {
		f(d)
	}
}

func (s *server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tok := bearerToken(r); tok != "" {
			sub, err := s.oauth.verify(r.Context(), tok)
			if err == nil {
				ctx := withSubject(r.Context(), sub)
				// Only a signed-in call may move its own write deadline out,
				// and only a draft or send with attachments does; see heavy.
				rc := http.NewResponseController(w)
				ctx = context.WithValue(ctx, writeExtenderKey{}, func(d time.Duration) {
					_ = rc.SetWriteDeadline(time.Now().Add(d))
				})
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
			s.log.Warn("rejected: invalid access token", "err", err)
		} else {
			s.log.Warn("rejected: no credential")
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
	// The one route without an OAuth token: its URL's secret is the
	// credential, and it can only fill an upload slot. See uploads.go.
	if s.tools.uploads != nil {
		mux.Handle(uploadsPath, s.tools.uploads.handler(s.log))
	}
	return mux
}

// localReadHandler serves the local read listener: /healthz and a read-only
// /mcp with no OAuth. It is never behind the Funnel (funnel.json proxies
// MCP_ADDR only), and it answers only callers whose address is inside allow,
// the internal homelab-gmail-read network docker-compose.yml creates and
// pins, less that network's gateway, which is the NAS host. Anything else,
// the Funnel sidecar on the default network or the host, gets a 403. So who
// may read mail through it is which containers are attached to that network,
// which only root on the NAS can change. README.md#the-local-read-listener.
func (s *server) localReadHandler(allow netip.Prefix) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mcpHandler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return s.tools.readServer() },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true},
	)
	mux.Handle("/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mcpHandler.ServeHTTP(w, r.WithContext(withLocalCaller(r.Context())))
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !localCallerAllowed(allow, r.RemoteAddr) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func main() {
	showVersion := flag.Bool("version", false, "print version and exit")
	health := flag.Bool("healthcheck", false, "probe /healthz on the local listener and exit")
	doLogin := flag.Bool("login", false, "run the one-time Google consent and save the sealed refresh token")
	flag.Parse()

	if *showVersion {
		fmt.Println("gmail-mcp", version)
		return
	}
	if *health {
		os.Exit(probeHealth(env("MCP_ADDR", ":8080")))
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg, err := loadConfig(*doLogin)
	if err != nil {
		log.Error("configuration", "err", err)
		os.Exit(1)
	}
	client, err := newEgressClient(cfg.oauthIssuer)
	if err != nil {
		log.Error("configuration", "err", err)
		os.Exit(1)
	}
	google := newGoogleOAuth(cfg.googleClientID, cfg.googleClientSecret, client)
	store := &tokenStore{path: cfg.tokenFile, key: cfg.tokenKey, account: cfg.account}

	if *doLogin {
		if err := runLogin(cfg, google, store, os.Stdin, os.Stdout); err != nil {
			log.Error("login", "err", err)
			os.Exit(1)
		}
		return
	}

	// Refuse to serve without a usable token rather than start and fail every
	// call: the order is -login, then up, and this makes that order obvious.
	if _, err := store.Load(); err != nil {
		log.Error("google token", "err", err, "file", cfg.tokenFile)
		os.Exit(1)
	}

	s := &server{
		oauth: newOAuthVerifier(cfg.oauthIssuer, cfg.oauthResource, cfg.oauthSubjects, cfg.oauthClients, client, log),
		tools: &tools{
			gmail:      &gmailClient{base: gmailAPI, upload: gmailUploadAPI, http: client, tokens: &accessTokens{oauth: google, store: store}},
			uploads:    newUploadStore(),
			heavySlots: make(chan struct{}, maxHeavyCalls),
			publicBase: strings.TrimSuffix(cfg.oauthResource, "/mcp"),
			log:        log,
		},
		log: log,
	}

	httpSrv := &http.Server{
		Addr:              cfg.addr,
		Handler:           s.handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// The digest sweep, when SWEEP_LABEL is set. It holds the same Gmail
	// client as the tools but no tool and no listener reaches it.
	tokenHasModify := func() bool {
		scope, err := store.Scope()
		return err == nil && hasScope(scope, modifyScope)
	}
	if cfg.sweepLabel != "" {
		sw := &sweeper{
			gmail:     s.tools.gmail,
			label:     cfg.sweepLabel,
			afterDays: cfg.sweepAfterDays,
			now:       time.Now,
			log:       log,
			ready:     tokenHasModify,
		}
		log.Info("digest sweep on", "label", cfg.sweepLabel, "after_days", cfg.sweepAfterDays, "first_run_in", sweepFirstDelay.String())
		go sw.loop(ctx, sweepFirstDelay, sweepEvery)
	}
	if cfg.labeller {
		lb := &labeller{
			gmail:     s.tools.gmail,
			label:     cfg.sweepLabel,
			account:   cfg.account,
			trialDays: cfg.trialDays,
			keepFile:  cfg.keepFile,
			statePath: filepath.Join(filepath.Dir(cfg.tokenFile), labelStateName),
			now:       time.Now,
			log:       log,
			ready:     tokenHasModify,
		}
		log.Info("digest labeller on", "label", cfg.sweepLabel, "trial_days", cfg.trialDays, "first_run_in", labelFirstDelay.String())
		go lb.loop(ctx, labelFirstDelay, labelEvery)
	}
	if cfg.feedbackLabel != "" {
		fl := &filer{
			gmail:   s.tools.gmail,
			label:   cfg.feedbackLabel,
			account: cfg.account,
			to:      cfg.feedbackTo,
			log:     log,
			ready:   tokenHasModify,
		}
		log.Info("feedback filer on", "label", cfg.feedbackLabel, "plus_address", cfg.feedbackTo != "", "first_run_in", filerFirstDelay.String())
		go fl.loop(ctx, filerFirstDelay, filerEvery)
	}
	if !cfg.needsModify() && tokenHasModify() {
		log.Warn("the stored Google token holds gmail.modify, so it can trash mail, but SWEEP_LABEL and BRIEF_FEEDBACK_LABEL are blank; run `gmail-mcp -login` again to drop that scope")
	}

	var localSrv *http.Server
	if cfg.localReadAddr != "" {
		localSrv = &http.Server{
			Addr:              cfg.localReadAddr,
			Handler:           s.localReadHandler(cfg.localReadAllow),
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      60 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    32 << 10,
		}
		go func() {
			log.Info("local read listener", "addr", cfg.localReadAddr, "allow", cfg.localReadAllow.String(), "tools", "search_threads,read_thread")
			if err := localSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("serve local read", "err", err)
				os.Exit(1)
			}
		}()
	}
	go func() {
		log.Info("listening", "addr", cfg.addr, "resource", cfg.oauthResource, "subjects", len(cfg.oauthSubjects), "clients", len(cfg.oauthClients))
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
	if localSrv != nil {
		_ = localSrv.Shutdown(shutdownCtx)
	}
}
