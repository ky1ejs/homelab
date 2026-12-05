// Command mail-relay is the homelab's one way out for email: a send-only SMTP
// server, reachable only from the containers attached to its internal Docker
// networks, that hands each message to Gmail's API under the homelab's only
// Gmail send grant.
//
//	mail-relay serve     listen for SMTP (the container's command)
//	mail-relay login     the one-time Google consent
//	mail-relay health    exit 0 if the server answers (the healthcheck)
//	mail-relay version
//
// Every stack that sends mail (monitoring's weekly report, Beszel's alerts,
// the daily brief) hands it here, so none of them holds a Gmail credential
// and a new sender needs no new Google setup. DECISIONS.md, "One mail relay
// for every sender", has the reasoning.
//
// Standard library only, like every stack here that holds a credential: CI
// fails the build if go.mod gains a require.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/mail"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var version = "dev"

type config struct {
	account                string
	allow                  map[string]bool
	clientID, clientSecret string
	tokenKey               []byte
	stateDir               string
	listen                 string
	maxPerHour, maxPerDay  int
}

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}

func bareAddress(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	a, err := mail.ParseAddress(raw)
	if err != nil || a.Name != "" || a.Address != raw {
		return "", false
	}
	return strings.ToLower(a.Address), true
}

func loadConfig(getenv func(string, string) string) (*config, error) {
	c := &config{
		stateDir: getenv("RELAY_STATE_DIR", "/state"),
		listen:   getenv("RELAY_LISTEN", ":2525"),
		allow:    map[string]bool{},
	}
	var errs []error
	var ok bool
	if c.account, ok = bareAddress(getenv("RELAY_ACCOUNT", "")); !ok {
		errs = append(errs, errors.New("RELAY_ACCOUNT must be one bare email address: the Gmail account the relay sends as"))
	}
	// The account itself is always a recipient: a list that left it out
	// would refuse the homelab's own reports to you.
	if c.account != "" {
		c.allow[c.account] = true
	}
	for _, raw := range strings.FieldsFunc(getenv("RELAY_ALLOW_TO", ""), func(r rune) bool { return r == ',' || r == ' ' }) {
		a, ok := bareAddress(raw)
		if !ok {
			errs = append(errs, fmt.Errorf("RELAY_ALLOW_TO: %q is not a bare email address", truncate(raw, 80)))
			continue
		}
		c.allow[a] = true
	}
	c.clientID = getenv("GMAIL_CLIENT_ID", "")
	c.clientSecret = getenv("GMAIL_CLIENT_SECRET", "")
	if c.clientID == "" || c.clientSecret == "" {
		errs = append(errs, errors.New("GMAIL_CLIENT_ID and GMAIL_CLIENT_SECRET are required (README.md#the-google-client)"))
	}
	key, err := parseKey(getenv("RELAY_TOKEN_KEY", ""))
	if err != nil {
		errs = append(errs, err)
	}
	c.tokenKey = key
	c.maxPerHour = intVar(getenv, &errs, "RELAY_MAX_PER_HOUR", "20", 1, 1000)
	c.maxPerDay = intVar(getenv, &errs, "RELAY_MAX_PER_DAY", "200", 1, 2000)
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return c, nil
}

func intVar(getenv func(string, string) string, errs *[]error, name, def string, lo, hi int) int {
	n, err := strconv.Atoi(getenv(name, def))
	if err != nil || n < lo || n > hi {
		*errs = append(*errs, fmt.Errorf("%s must be a whole number from %d to %d", name, lo, hi))
	}
	return n
}

func (c *config) store() *tokenStore {
	return &tokenStore{path: c.stateDir + "/google-token.json", key: c.tokenKey, account: c.account}
}

func (c *config) oauth() *googleOAuth {
	return newGoogleOAuth(c.clientID, c.clientSecret, &http.Client{Timeout: 60 * time.Second})
}

func main() {
	log.SetFlags(0)
	if len(os.Args) != 2 {
		usage(os.Stderr)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var err error
	switch os.Args[1] {
	case "serve":
		err = cmdServe(ctx)
	case "login":
		err = cmdLogin()
	case "health":
		err = cmdHealth(env("RELAY_LISTEN", ":2525"))
	case "version":
		fmt.Println(version)
	default:
		usage(os.Stderr)
		os.Exit(2)
	}
	if err != nil {
		log.Printf("mail-relay %s: %v", os.Args[1], err)
		os.Exit(1)
	}
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "usage: mail-relay serve | login | health | version")
}

func cmdServe(ctx context.Context) error {
	cfg, err := loadConfig(env)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.listen)
	if err != nil {
		return err
	}
	logger := log.New(os.Stderr, "", log.LstdFlags|log.LUTC)
	// Starts without a token, so the callers get a clear 451 ("not signed
	// in") instead of a connection refused, and `login` can be run while it
	// is up.
	signedIn := "yes"
	if _, err := cfg.store().Load(); err != nil {
		signedIn = "no, " + err.Error()
	}
	// Counts, not addresses: these logs get pasted into chats.
	logger.Printf("mail-relay %s listening on %s; %d allowed recipient(s); limits %d/hour %d/day; signed in: %s",
		version, cfg.listen, len(cfg.allow), cfg.maxPerHour, cfg.maxPerDay, signedIn)
	srv := newServer(cfg, newGmailSender(cfg.oauth(), cfg.store(), cfg.maxPerHour, cfg.maxPerDay), logger)
	go func() {
		<-ctx.Done()
		// Shutdown first: idle sessions are told 421 and no new send
		// starts, so Serve waits for at most the sends under way.
		srv.Shutdown()
		ln.Close()
	}()
	return srv.Serve(ln)
}

func cmdLogin() error {
	cfg, err := loadConfig(env)
	if err != nil {
		return err
	}
	return runLogin(cfg.account, cfg.oauth(), cfg.store(), os.Stdin, os.Stdout)
}

// cmdHealth checks that the server greets. It says nothing about the Google
// token: a relay that is up but not signed in still answers, and says why it
// cannot send, which `homelab status mail-relay` shows separately.
func cmdHealth(listen string) error {
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		return err
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), 5*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return err
	}
	if !strings.HasPrefix(line, "220 ") {
		return fmt.Errorf("unexpected greeting %q", strings.TrimSpace(line))
	}
	_, _ = io.WriteString(conn, "QUIT\r\n")
	return nil
}

// allowed lists the allowlist, sorted, for the tests.
func (c *config) allowed() []string {
	var out []string
	for a := range c.allow {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}
