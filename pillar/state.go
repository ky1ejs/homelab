package main

// What the agent remembers between ticks, as small text files in one folder
// of the sandbox (PILLAR_HOME/deploy on the NAS, /state in the container), so
// that `cat` answers "what is running" without the agent:
//
//	running      the digest the pillar container was last started from, or
//	             absent when it is stopped
//	healthy      the last digest that answered /healthz with 200; the one a
//	             failed deploy goes back to
//	tried        the last :main digest the agent started, whatever came of
//	             it. A digest is started once: this file is what stops a bad
//	             one being restarted every tick
//	pending      a new :main digest not yet started: "digest since tries".
//	             It waits for settleTime (the attestation lands after the
//	             image), then gets maxAttempts at the verify and the pull, one
//	             per check, before it is refused
//	inflight     the digest being started, from just before the restart until
//	             its health is known. Present at start-up means the agent was
//	             stopped partway, and the first tick finishes the job
//	rollback-from  the digest that failed, while the last healthy one is
//	             being put back; so a stop partway still ends in the email
//	unhealthy    the running digest, when it failed its last health check
//	             and there was nothing better to put back
//	refused.log  one line per digest that failed: time, digest, reason
//	commits      "digest commit" per line, newest last: the pillar commit
//	             each verified digest was built from, as its attestation
//	             says, for recording deploys on GitHub (github.go). The last
//	             keepCommits digests are kept
//	github-deployment  the id of the GitHub deployment last marked
//	             success, so a later failure can mark it inactive
//	last-check   when the agent last read :main, for the healthcheck
//	db-before/   the service's database as it was before the last new digest
//	             started, for putting back by hand (README.md)
//
// Each write goes to a temporary file that is then renamed over the old one,
// so a crash mid-write leaves the old value, never half a digest.

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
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
	Running      string
	Healthy      string
	Tried        string
	Inflight     string
	Unhealthy    string
	RollbackFrom string
	Pending      pending
	Refused      map[string]string // digest -> reason
}

// pending is a :main digest waiting to be started.
type pending struct {
	Digest   string
	Since    time.Time // when the agent first saw it
	Attempts int       // verifies or pulls tried so far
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
	if st.Inflight, err = s.readDigest("inflight"); err != nil {
		return st, err
	}
	if st.Unhealthy, err = s.readDigest("unhealthy"); err != nil {
		return st, err
	}
	if st.RollbackFrom, err = s.readDigest("rollback-from"); err != nil {
		return st, err
	}
	if st.Pending, err = s.readPending(); err != nil {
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

// readPending reads "digest since attempts". Anything malformed is no
// pending digest: the next tick starts its wait again, which is the safe way
// to be wrong.
func (s store) readPending() (pending, error) {
	b, err := os.ReadFile(s.path("pending"))
	if errors.Is(err, os.ErrNotExist) {
		return pending{}, nil
	}
	if err != nil {
		return pending{}, err
	}
	f := strings.Fields(string(b))
	if len(f) != 3 || !validDigest(f[0]) {
		return pending{}, nil
	}
	since, err := time.Parse(time.RFC3339, f[1])
	if err != nil {
		return pending{}, nil
	}
	n, err := strconv.Atoi(f[2])
	if err != nil || n < 0 {
		return pending{}, nil
	}
	return pending{Digest: f[0], Since: since, Attempts: n}, nil
}

// setPending writes p, or removes the file when p has no digest.
func (s store) setPending(p pending) error {
	if p.Digest == "" {
		return s.set("pending", "")
	}
	if !validDigest(p.Digest) {
		return fmt.Errorf("refusing to record %q as pending: not a digest", p.Digest)
	}
	return s.write("pending", fmt.Sprintf("%s %s %d", p.Digest, p.Since.UTC().Format(time.RFC3339), p.Attempts))
}

// dbFiles are the service's SQLite database and the two files SQLite keeps
// beside it while it runs (pillar's docs/service.md, PILLAR_DB_PATH).
var dbFiles = []string{"pillar.db", "pillar.db-wal", "pillar.db-shm"}

// snapshot copies the database files from dataDir into db-before, replacing
// the last copy, and returns how many it copied. With no pillar.db yet (the
// first install) it copies nothing and keeps any earlier copy. It builds the
// copy beside the old one and swaps them, so a failure leaves the old copy.
func (s store) snapshot(dataDir, running string, now time.Time) (int, error) {
	if _, err := os.Stat(filepath.Join(dataDir, dbFiles[0])); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	tmp, err := os.MkdirTemp(s.dir, ".db-before.*")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(tmp)
	n := 0
	for _, name := range dbFiles {
		ok, err := copyFile(filepath.Join(dataDir, name), filepath.Join(tmp, name))
		if err != nil {
			return 0, fmt.Errorf("copy %s: %w", name, err)
		}
		if ok {
			n++
		}
	}
	from := "nothing"
	if running != "" {
		from = running
	}
	note := fmt.Sprintf("copied %s, with %s installed\n", now.UTC().Format(time.RFC3339), from)
	if err := os.WriteFile(filepath.Join(tmp, "FROM"), []byte(note), 0o600); err != nil {
		return 0, err
	}
	old := s.path("db-before")
	if err := os.RemoveAll(old); err != nil {
		return 0, err
	}
	if err := os.Rename(tmp, old); err != nil {
		return 0, err
	}
	return n, nil
}

// hasSnapshot is whether a database copy is in db-before.
func (s store) hasSnapshot() bool {
	_, err := os.Stat(filepath.Join(s.path("db-before"), dbFiles[0]))
	return err == nil
}

// copyFile copies src to dst, 0600. A missing src is not an error: SQLite
// removes its -wal and -shm files when the last connection closes cleanly.
func copyFile(src, dst string) (bool, error) {
	in, err := os.Open(src)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false, err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return false, err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return false, err
	}
	return true, out.Close()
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

// keepCommits is how many digest-to-commit lines the commits file keeps:
// far more than the one healthy digest a roll back needs.
const keepCommits = 50

// commit is the commit digest d was built from, or "" when none is recorded.
func (s store) commit(d string) (string, error) {
	lines, err := s.commitLines()
	if err != nil {
		return "", err
	}
	commit := ""
	for _, l := range lines {
		if f := strings.Fields(l); len(f) == 2 && f[0] == d && commitRe.MatchString(f[1]) {
			commit = f[1]
		}
	}
	return commit, nil
}

// setCommit records that d was built from commit, replacing any older line
// for d and keeping the newest keepCommits lines.
func (s store) setCommit(d, commit string) error {
	if !validDigest(d) || !commitRe.MatchString(commit) {
		return fmt.Errorf("refusing to record %q as the commit of %q", commit, d)
	}
	lines, err := s.commitLines()
	if err != nil {
		return err
	}
	kept := lines[:0]
	for _, l := range lines {
		if f := strings.Fields(l); len(f) == 2 && f[0] != d && validDigest(f[0]) && commitRe.MatchString(f[1]) {
			kept = append(kept, f[0]+" "+f[1])
		}
	}
	kept = append(kept, d+" "+commit)
	if len(kept) > keepCommits {
		kept = kept[len(kept)-keepCommits:]
	}
	return s.write("commits", strings.Join(kept, "\n"))
}

func (s store) commitLines() ([]string, error) {
	b, err := os.ReadFile(s.path("commits"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n"), nil
}

// deployment is the id in github-deployment, or 0 when there is none.
func (s store) deployment() (int64, error) {
	b, err := os.ReadFile(s.path("github-deployment"))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	id, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil || id <= 0 {
		return 0, nil
	}
	return id, nil
}

// setDeployment writes id, or removes the file when id is 0.
func (s store) setDeployment(id int64) error {
	if id <= 0 {
		err := os.Remove(s.path("github-deployment"))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return s.write("github-deployment", strconv.FormatInt(id, 10))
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
