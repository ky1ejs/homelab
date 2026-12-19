// agent-runs keeps the dataset of agent runs on the NAS: it copies new
// archives from the bucket, decrypts them in memory and writes the tables
// DuckDB reads. See README.md.
//
//	agent-runs loop                 pull and derive, then again every
//	                                AGENT_RUNS_INTERVAL (the container's command)
//	agent-runs pull                 copy new archives from the bucket once
//	agent-runs derive               rebuild the tables once
//	agent-runs backfill -in PATH [-source NAME]
//	                                archive transcripts saved before the exporter
//	agent-runs healthcheck          exit 0 when the last loop pass succeeded recently
//	agent-runs version
//
// Exit codes: 0 done, 1 failed, 64 usage, 78 configuration.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"filippo.io/age"
)

// version is set at build time (Dockerfile).
var version = "dev"

const (
	exitFail   = 1
	exitUsage  = 64
	exitConfig = 78
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

type config struct {
	data     string
	identity string
	interval time.Duration
	minFree  uint64
	getenv   func(string) string
}

func loadConfig(getenv func(string) string) (config, error) {
	c := config{
		data:     getenv("AGENT_RUNS_DATA"),
		identity: getenv("AGENT_RUNS_IDENTITY"),
		getenv:   getenv,
	}
	if c.data == "" {
		c.data = "/data"
	}
	if c.identity == "" {
		c.identity = "/run/secrets/age-identity"
	}
	iv := getenv("AGENT_RUNS_INTERVAL")
	if iv == "" {
		iv = "1h"
	}
	d, err := time.ParseDuration(iv)
	if err != nil || d < time.Minute {
		return c, errors.New("AGENT_RUNS_INTERVAL must be a duration of a minute or more, such as 1h")
	}
	c.interval = d
	gb := getenv("AGENT_RUNS_MIN_FREE_GB")
	if gb == "" {
		gb = "20"
	}
	n, err := strconv.ParseUint(gb, 10, 32)
	if err != nil {
		return c, errors.New("AGENT_RUNS_MIN_FREE_GB must be a whole number of GiB, such as 20")
	}
	c.minFree = n << 30
	return c, nil
}

func (c config) store() (Store, error) {
	return newS3Store(c.getenv("AGENT_RUNS_ENDPOINT"), c.getenv("AGENT_RUNS_BUCKET"),
		c.getenv("AGENT_RUNS_ACCESS_KEY_ID"), c.getenv("AGENT_RUNS_SECRET_ACCESS_KEY"))
}

// identities reads the age identity that decrypts the archives. It is the one
// secret that opens every transcript, so a copy that others can read is
// refused rather than used.
func (c config) identities() ([]age.Identity, error) {
	f, err := os.Open(c.identity)
	if err != nil {
		return nil, fmt.Errorf("AGENT_RUNS_IDENTITY: %w", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	// Group bits too: on the NAS the container's group is 100, everyone.
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("AGENT_RUNS_IDENTITY: %s can be read by others than its owner; chmod 400 it", c.identity)
	}
	ids, err := age.ParseIdentities(io.LimitReader(f, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("AGENT_RUNS_IDENTITY: %w", err)
	}
	return ids, nil
}

func (c config) recipients() ([]age.Recipient, error) {
	r := strings.TrimSpace(c.getenv("AGENT_RUNS_RECIPIENT"))
	if r == "" {
		return nil, errors.New("AGENT_RUNS_RECIPIENT is empty: set it to the age public key the exporters use")
	}
	rs, err := age.ParseRecipients(strings.NewReader(r))
	if err != nil {
		return nil, fmt.Errorf("AGENT_RUNS_RECIPIENT: %w", err)
	}
	return rs, nil
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	lg := log.New(stderr, "", log.LstdFlags|log.LUTC)
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: agent-runs loop|pull|derive|backfill|healthcheck|version")
		return exitUsage
	}
	cmd, rest := args[0], args[1:]
	if cmd == "version" {
		fmt.Fprintln(stdout, "agent-runs", version)
		return 0
	}
	c, err := loadConfig(getenv)
	if err != nil {
		lg.Print(err)
		return exitConfig
	}
	switch cmd {
	case "healthcheck":
		return healthcheck(c, time.Now(), stderr)
	case "pull":
		st, err := c.store()
		if err != nil {
			lg.Print(err)
			return exitConfig
		}
		r, err := pull(ctx, st, c.data, c.minFree, lg)
		fmt.Fprintf(stdout, "pull: %d copied, %d already here, %d skipped\n", r.Copied, r.Present, r.Skipped)
		if err != nil {
			lg.Print(err)
			return exitFail
		}
		return 0
	case "derive":
		ids, err := c.identities()
		if err != nil {
			lg.Print(err)
			return exitConfig
		}
		r, err := derive(c.data, ids, lg)
		fmt.Fprintf(stdout, "derive: %d archives, %d sessions, %d runs, %d unreadable\n", r.Archives, r.Sessions, r.Runs, r.Unreadable)
		if err != nil {
			lg.Print(err)
			return exitFail
		}
		return 0
	case "backfill":
		fs := flag.NewFlagSet("backfill", flag.ContinueOnError)
		fs.SetOutput(stderr)
		in := fs.String("in", "", "a .tgz or a folder of transcripts")
		source := fs.String("source", "backfill", "where the transcripts came from, such as mac-studio")
		if err := fs.Parse(rest); err != nil || *in == "" || fs.NArg() > 0 {
			fmt.Fprintln(stderr, "usage: agent-runs backfill -in PATH [-source NAME]")
			return exitUsage
		}
		rs, err := c.recipients()
		if err != nil {
			lg.Print(err)
			return exitConfig
		}
		ids, err := c.identities()
		if err != nil {
			lg.Print(err)
			return exitConfig
		}
		r, err := backfill(*in, c.data, *source, rs, ids, lg)
		fmt.Fprintf(stdout, "backfill: %d archives written, %d already here\n", r.Written, r.Present)
		if err != nil {
			lg.Print(err)
			return exitFail
		}
		return 0
	case "loop":
		st, err := c.store()
		if err != nil {
			lg.Print(err)
			return exitConfig
		}
		ids, err := c.identities()
		if err != nil {
			lg.Print(err)
			return exitConfig
		}
		return loop(ctx, c, st, ids, lg)
	}
	fmt.Fprintf(stderr, "agent-runs: unknown command %q\n", cmd)
	return exitUsage
}

// loop runs a pass at once and then every interval until ctx ends. A pass
// that fails is logged and the next one tries again; the healthcheck turns
// unhealthy once no pass has succeeded for three intervals.
func loop(ctx context.Context, c config, st Store, ids []age.Identity, lg *log.Logger) int {
	for {
		pass(ctx, c, st, ids, lg)
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(c.interval):
		}
	}
}

// pass pulls, then derives from whatever is here even when some archives
// failed to copy, so one bad object does not freeze the tables. Only a pass
// where both succeed counts for the healthcheck.
func pass(ctx context.Context, c config, st Store, ids []age.Identity, lg *log.Logger) bool {
	pr, perr := pull(ctx, st, c.data, c.minFree, lg)
	if perr != nil {
		lg.Print(perr)
	}
	dr, derr := derive(c.data, ids, lg)
	if derr != nil {
		lg.Print(derr)
	}
	lg.Printf("pass: %d copied, %d archives, %d sessions, %d runs, %d unreadable",
		pr.Copied, dr.Archives, dr.Sessions, dr.Runs, dr.Unreadable)
	if perr != nil || derr != nil {
		return false
	}
	if err := markOK(c.data, time.Now()); err != nil {
		lg.Print(err)
		return false
	}
	return true
}

func okPath(data string) string { return filepath.Join(data, "state", "last-ok") }

func markOK(data string, now time.Time) error {
	p := okPath(data)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(now.UTC().Format(time.RFC3339)+"\n"), 0o640)
}

func healthcheck(c config, now time.Time, stderr io.Writer) int {
	b, err := os.ReadFile(okPath(c.data))
	if err != nil {
		fmt.Fprintln(stderr, "no pass has succeeded yet")
		return exitFail
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	if err != nil {
		fmt.Fprintln(stderr, "last-ok does not hold a time")
		return exitFail
	}
	if age := now.Sub(t); age > 3*c.interval {
		fmt.Fprintf(stderr, "the last good pass was %s ago\n", age.Round(time.Minute))
		return exitFail
	}
	return 0
}
