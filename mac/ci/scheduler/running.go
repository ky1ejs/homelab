package scheduler

import (
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Running is the job a slot's runner holds, as the entry's last poll saw
// it: the run GitHub gave the runner, its commit and its pull request into
// the entry's repository. The NAS dashboard links them (dashboard/
// README.md), through the diagnostics collector's ci_running
// (mac/diag-mcp/mac-diag). Nothing in it names a job, a branch or a
// command: the commit is 40 hex digits, the rest are numbers and the
// config's names (AGENTS.md).
type Running struct {
	Entry  string
	Owner  string
	Repo   string
	Polled time.Time
	RunID  int64
	// HeadSHA is the run's commit, or "" when GitHub gave none that is
	// one. PullRequest is 0 when the run has none from and into the repository.
	HeadSHA     string
	PullRequest int64
}

// RunningSlots is scheduler.running, which Serve writes after every pass
// beside scheduler.queue, by slot counted from 1, as the runner counts
// (files.go). The file is lines of words, one per slot whose runner held
// a job at its entry's last poll:
//
//	running <slot> <entry> <poll epoch> <owner>/<repo> <run id> <commit, or -> <pull request, or ->
//
// A slot whose entry's poll failed keeps its line from the poll before, so
// its poll epoch says how old it is; a slot whose runner holds nothing, or
// that holds no assignment, has no line. A name that is not one plain word
// is left out, as in scheduler.queue.
type RunningSlots map[int]Running

// Format is the file's bytes.
func (r RunningSlots) Format() []byte {
	var b strings.Builder
	for _, slot := range slices.Sorted(maps.Keys(r)) {
		j := r[slot]
		if slot < 1 || !plainWord(j.Entry) || !plainWord(j.Owner) || !plainWord(j.Repo) || j.RunID < 1 {
			continue
		}
		sha, pr := "-", "-"
		if commitSHA.MatchString(j.HeadSHA) {
			sha = j.HeadSHA
		}
		if j.PullRequest > 0 && j.PullRequest <= maxPullRequest {
			pr = fmt.Sprint(j.PullRequest)
		}
		fmt.Fprintf(&b, "running %d %s %d %s/%s %d %s %s\n", slot, j.Entry, j.Polled.Unix(), j.Owner, j.Repo, j.RunID, sha, pr)
	}
	return []byte(b.String())
}

// RunningWriter writes the running file. RunningFile is the real one.
type RunningWriter interface {
	Write(RunningSlots) error
}

// RunningFile is scheduler.running at Path, written whole through a
// temporary name and a rename, as every file here.
type RunningFile struct {
	Path string
}

func (f RunningFile) Write(r RunningSlots) error {
	return writeFile(filepath.Dir(f.Path), f.Path, r.Format())
}

// writeRunning records the pass's slots in d.Running, if set. running is
// Serve's, kept across its rebuilds with New: a slot the pass saw is
// replaced or, holding nothing, dropped, and one whose entry was not
// polled keeps its line. A failed write is logged: the file is for a
// person to read, and nothing waits on it.
func writeRunning(d Deps, log *slog.Logger, res Result, running RunningSlots) {
	if d.Running == nil {
		return
	}
	for slot, j := range res.Running {
		if j == nil {
			delete(running, slot)
		} else {
			running[slot] = *j
		}
	}
	if err := d.Running.Write(running); err != nil {
		log.Warn("writing the running file failed", "err", err)
	}
}

// running is Result.Running: each slot whose entry was polled this pass,
// or that holds no assignment, with the run its runner holds at GitHub,
// matched by the runner's name, or nil.
func running(views []SlotView, polls map[string]*entryPoll, entries []Entry, now time.Time) map[int]*Running {
	byName := map[string]Entry{}
	for _, e := range entries {
		byName[e.Name] = e
	}
	out := map[int]*Running{}
	for i, v := range views {
		a := v.Assignment
		if a == nil {
			out[i+1] = nil
			continue
		}
		p, e := polls[a.Entry], byName[a.Entry]
		if p == nil {
			continue
		}
		r, ok := p.running[a.RunnerName]
		if a.RunnerName == "" || !ok {
			out[i+1] = nil
			continue
		}
		out[i+1] = &Running{
			Entry: a.Entry, Owner: e.Owner, Repo: e.Repo, Polled: now,
			RunID: r.ID, HeadSHA: r.HeadSHA, PullRequest: r.PullRequest,
		}
	}
	return out
}
