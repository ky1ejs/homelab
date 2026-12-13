package main

// What the agent remembers between ticks, as small text files in one folder
// of the sandbox (PILLAR_HOME/deploy on the NAS, /state in the container), so
// that `cat` answers "what is running" without the agent:
//
//	running      the digest the pillar container was last started from, or
//	             absent when it is stopped
//	healthy      the last digest that answered /healthz with 200; the one a
//	             failed deploy goes back to
//	tried        the last :main digest the agent acted on, whatever came of
//	             it. A digest is tried once: this file is what stops a bad
//	             one being retried every tick
//	refused.log  one line per digest that failed: time, digest, reason
//	last-check   when the agent last read :main, for the healthcheck
//
// Each write goes to a temporary file that is then renamed over the old one,
// so a crash mid-write leaves the old value, never half a digest.

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

var digestRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func validDigest(d string) bool { return digestRe.MatchString(d) }

// short is how a digest appears in a subject line: enough to match it to the
// sha- tag in the registry, short enough to read.
func short(d string) string {
	if len(d) >= len("sha256:")+12 {
		return d[:len("sha256:")+12]
	}
	return d
}

type store struct{ dir string }

type state struct {
	Running string
	Healthy string
	Tried   string
	Refused map[string]string // digest -> reason
}

func (s store) path(name string) string { return filepath.Join(s.dir, name) }

// readDigest reads one of the one-line files. Absent is "", and so is
// anything that is not a digest: the agent wrote these, so a malformed one
// means a hand edit, and treating it as absent fails safe (the next tick
// verifies :main again rather than trusting the edit).
func (s store) readDigest(name string) (string, error) {
	b, err := os.ReadFile(s.path(name))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	d := strings.TrimSpace(string(b))
	if !validDigest(d) {
		return "", nil
	}
	return d, nil
}

func (s store) load() (state, error) {
	var st state
	var err error
	if st.Running, err = s.readDigest("running"); err != nil {
		return st, err
	}
	if st.Healthy, err = s.readDigest("healthy"); err != nil {
		return st, err
	}
	if st.Tried, err = s.readDigest("tried"); err != nil {
		return st, err
	}
	st.Refused = map[string]string{}
	f, err := os.Open(s.path("refused.log"))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		// time digest reason...
		fields := strings.SplitN(sc.Text(), " ", 3)
		if len(fields) == 3 && validDigest(fields[1]) {
			st.Refused[fields[1]] = fields[2]
		}
	}
	return st, sc.Err()
}

func (s store) write(name, value string) error {
	tmp, err := os.CreateTemp(s.dir, "."+name+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(value + "\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path(name))
}

// set writes a digest, or removes the file when d is "".
func (s store) set(name, d string) error {
	if d == "" {
		err := os.Remove(s.path(name))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !validDigest(d) {
		return fmt.Errorf("refusing to record %q as %s: not a digest", d, name)
	}
	return s.write(name, d)
}

func (s store) refuse(now time.Time, d, reason string) error {
	f, err := os.OpenFile(s.path("refused.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	// One line per refusal, so a newline in a reason cannot forge another.
	reason = strings.Join(strings.Fields(reason), " ")
	if _, err := fmt.Fprintf(f, "%s %s %s\n", now.UTC().Format(time.RFC3339), d, reason); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (s store) checked(now time.Time) error {
	return s.write("last-check", now.UTC().Format(time.RFC3339))
}

func (s store) lastCheck() (time.Time, error) {
	b, err := os.ReadFile(s.path("last-check"))
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
}

// lock holds an exclusive lock on the state folder until the returned func
// is called, so `pillar-deploy install` run by hand cannot interleave with a
// tick of the running agent. It waits rather than failing: a tick holds it
// for at most a pull and a health check.
func (s store) lock() (func(), error) {
	f, err := os.OpenFile(s.path(".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}
