// pillar-deploy: keeps the NAS running the newest attested build of Pillar's
// mail service, and nothing else.
//
//	pillar-deploy run              check every PILLAR_DEPLOY_INTERVAL (the container's command)
//	pillar-deploy tick             check once
//	pillar-deploy status           what is running, what was refused, what :main is now
//	pillar-deploy install DIGEST   verify and deploy one digest by hand, with the same
//	                               health check and roll back; how you retry or roll back
//	pillar-deploy -healthcheck     the container's healthcheck
//	pillar-deploy -version
//
// It runs in the pillar-deploy container, which holds the Docker socket, so
// it is as strong as root on the NAS. To keep that small it takes no input
// but the registry's answer, the health check's status code and its own
// settings; it listens on no port; and it acts on one image and one service.
// agent.go has the rules; README.md has how to use it.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/mail"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"
)

var Version = "dev"

type config struct {
	interval      time.Duration
	healthTimeout time.Duration
	stateDir      string
	stackDir      string
	dataDir       string
	dockerHost    string
	ghToken       string
	// Blank: deploys are not recorded on GitHub.
	deploymentsToken string
	mailFrom         string
	mailTo           string
	home             string
}

func loadConfig(getenv func(string) string) (config, error) {
	c := config{
		interval:         5 * time.Minute,
		healthTimeout:    90 * time.Second,
		stateDir:         "/state",
		stackDir:         getenv("STACK_DIR"),
		dockerHost:       "unix:///var/run/docker.sock",
		ghToken:          strings.TrimSpace(getenv("GH_TOKEN")),
		deploymentsToken: strings.TrimSpace(getenv("GITHUB_DEPLOYMENTS_TOKEN")),
		mailFrom:         strings.TrimSpace(getenv("PILLAR_DEPLOY_MAIL_FROM")),
		mailTo:           strings.TrimSpace(getenv("PILLAR_DEPLOY_MAIL_TO")),
		home:             "/tmp/agent",
	}
	var problems []string
	if v := getenv("PILLAR_DEPLOY_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Minute || d > time.Hour {
			problems = append(problems, fmt.Sprintf("PILLAR_DEPLOY_INTERVAL must be a duration from 1m to 1h, got %q", v))
		}
		c.interval = d
	}
	if v := getenv("PILLAR_DEPLOY_HEALTH_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 10*time.Second || d > 10*time.Minute {
			problems = append(problems, fmt.Sprintf("PILLAR_DEPLOY_HEALTH_TIMEOUT must be a duration from 10s to 10m, got %q", v))
		}
		c.healthTimeout = d
	}
	if v := getenv("STATE_DIR"); v != "" {
		c.stateDir = v
	}
	// The service's /data, read-only, for the database copy taken before a
	// new digest starts. Blank: no copy.
	c.dataDir = getenv("DATA_DIR")
	if v := getenv("DOCKER_HOST"); v != "" {
		c.dockerHost = v
	}
	if !strings.HasPrefix(c.stackDir, "/") {
		problems = append(problems, "STACK_DIR must be the absolute host path of this stack's folder")
	}
	if c.ghToken == "" {
		problems = append(problems, "GH_TOKEN is blank: gh will not run without a token (README.md#the-github-token)")
	}
	for _, kv := range [][2]string{{"PILLAR_DEPLOY_MAIL_FROM", c.mailFrom}, {"PILLAR_DEPLOY_MAIL_TO", c.mailTo}} {
		if _, err := mail.ParseAddress(kv[1]); err != nil {
			problems = append(problems, kv[0]+" must be an email address")
		}
	}
	if c.deploymentsToken != "" && c.deploymentsToken == c.ghToken {
		// gh would then hold a token that can write to the repo it
		// verifies, which is what keeping the two apart avoids.
		problems = append(problems, "PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN must be its own token, not PILLAR_DEPLOY_GH_TOKEN (README.md#deploys-on-github)")
	}
	if len(problems) > 0 {
		return c, errors.New(strings.Join(problems, "; "))
	}
	return c, nil
}

func newAgent(c config, lg *log.Logger) *agent {
	var github deployments
	if c.deploymentsToken != "" {
		github = newGitHubDeployments(c.deploymentsToken)
	}
	return &agent{
		reg:    newGHCR(),
		verify: gh{run: runCmd, token: c.ghToken, home: c.home},
		docker: docker{run: runCmd, host: c.dockerHost, home: c.home, stackDir: c.stackDir},
		health: newHealthz(c.healthTimeout),
		mail:   smtpMailer{addr: "mailer:2525", from: c.mailFrom, to: c.mailTo, now: time.Now},
		store:  store{dir: c.stateDir},
		now:    time.Now,
		log:    lg,

		dataDir: c.dataDir,
		github:  github,
	}
}

func main() {
	healthcheck := flag.Bool("healthcheck", false, "exit 0 if the agent checked the registry recently")
	version := flag.Bool("version", false, "print the version")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: pillar-deploy run | tick | status | install DIGEST | -healthcheck | -version")
	}
	flag.Parse()
	if *version {
		fmt.Println(Version)
		return
	}
	lg := log.New(os.Stderr, "pillar-deploy: ", log.LstdFlags|log.LUTC)

	c, err := loadConfig(os.Getenv)
	if *healthcheck {
		os.Exit(healthy(c, time.Now()))
	}
	if err != nil {
		lg.Fatalf("refusing to start: %v", err)
	}
	if err := os.MkdirAll(c.home, 0o700); err != nil {
		lg.Fatalf("make %s: %v", c.home, err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	a := newAgent(c, lg)

	switch flag.Arg(0) {
	case "run", "":
		lg.Printf("%s: checking %s:%s every %s", Version, serviceImage, serviceTag, c.interval)
		if a.github != nil {
			lg.Printf("recording deploys on GitHub as deployments of %s, environment %s", sourceRepo, githubEnvironment)
		} else {
			lg.Printf("not recording deploys on GitHub: PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN is blank")
		}
		for {
			if err := a.tick(ctx); err != nil {
				lg.Printf("%v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(c.interval):
			}
		}
	case "tick":
		if err := a.tick(ctx); err != nil {
			lg.Fatal(err)
		}
	case "install":
		if flag.NArg() != 2 {
			lg.Fatal("usage: pillar-deploy install sha256:...")
		}
		if err := a.installByHand(ctx, flag.Arg(1)); err != nil {
			lg.Fatal(err)
		}
	case "status":
		if err := status(ctx, a, os.Stdout); err != nil {
			lg.Fatal(err)
		}
	default:
		flag.Usage()
		os.Exit(2)
	}
}

// healthy is 0 when the agent read the registry within three intervals:
// a container that is up but stuck, or that cannot reach ghcr, shows as
// unhealthy in `homelab status`.
func healthy(c config, now time.Time) int {
	t, err := store{dir: c.stateDir}.lastCheck()
	if err != nil || now.Sub(t) > 3*c.interval+time.Minute {
		return 1
	}
	return 0
}

func status(ctx context.Context, a *agent, w io.Writer) error {
	st, err := a.store.load()
	if err != nil {
		return err
	}
	show := func(k, v string) {
		if v == "" {
			v = "-"
		}
		fmt.Fprintf(w, "%-12s %s\n", k, v)
	}
	show("running", st.Running)
	show("healthy", st.Healthy)
	if st.Unhealthy != "" {
		show("unhealthy", st.Unhealthy+" failed its last health check")
	}
	show("tried", st.Tried)
	if st.Pending.Digest != "" {
		show("pending", fmt.Sprintf("%s seen %s, %d of %d tries used", st.Pending.Digest, st.Pending.Since.Format(time.RFC3339), st.Pending.Attempts, maxAttempts))
	}
	if st.Inflight != "" {
		show("starting", st.Inflight+" (being started now, or the agent was stopped partway and its next check finishes it)")
	}
	if a.github == nil {
		show("github", "off: PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN is blank")
	} else if id, err := a.store.deployment(); err == nil && id > 0 {
		show("github", fmt.Sprintf("on, %s environment %s; live deployment %d", sourceRepo, githubEnvironment, id))
	} else {
		show("github", fmt.Sprintf("on, %s environment %s; no deployment live", sourceRepo, githubEnvironment))
	}
	if st.Running != "" {
		if commit, err := a.store.commit(st.Running); err == nil && commit != "" {
			show("commit", commit+" (of the running digest)")
		}
	}
	if t, err := a.store.lastCheck(); err == nil {
		show("last check", t.Format(time.RFC3339))
	} else {
		show("last check", "")
	}
	latest, err := a.reg.Digest(ctx)
	if err != nil {
		show(":"+serviceTag+" now", "could not read: "+err.Error())
	} else {
		_, why := decide(latest, st)
		show(":"+serviceTag+" now", latest+" ("+why+")")
	}
	refused := make([]string, 0, len(st.Refused))
	for d := range st.Refused {
		refused = append(refused, d)
	}
	sort.Strings(refused)
	for _, d := range refused {
		show("refused", d+" "+st.Refused[d])
	}
	return nil
}
