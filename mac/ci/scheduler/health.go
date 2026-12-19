package scheduler

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Health is scheduler.health, which Serve writes after every pass and
// mac/ci/heartbeat and `hl ci` (mac/cli/homelab) read (DESIGN.md section 7, "Health, and Cut's
// fallback"). Cut's workflows send their jobs to the Studio only while
// the Mac CI check is up, and a slot waiting for an assignment looks
// healthy to the heartbeat, so this file is what takes the check down
// when the scheduler is dead, stuck, cannot poll Cut, or stops assigning:
// the heartbeat pings /fail when it is missing, when its pass is older
// than 3 of its intervals and at least 5 minutes, when Cut's last
// successful poll is over 10 minutes old, or when Cut has wanted a runner
// (more queued jobs than runners waiting, or a hold) for over 10 minutes
// while a slot sat idle for as long.
//
// The file is lines of words, for a bash 3.2 reader:
//
//	pass <epoch> <interval seconds>
//	poll <entry> <epoch>     one per entry polled since the start
//	want <entry> <epoch>     since when the entry has had more queued jobs
//	                         than runners waiting, or a hold, polled
//	                         without a break
//	error <text>             the pass's last error, if it had one
//
// Every pass writes it, whatever each entry returned, so another entry's
// backoff never ages it. A pass that ends on an error writes it too, with
// the error; a rebuild that keeps failing writes nothing, so the file ages.
type Health struct {
	Pass     time.Time
	Interval time.Duration
	// Polls are each entry's last successful poll since the start.
	Polls map[string]time.Time
	// Wants are, for each entry in Result.Wanting at its every poll since,
	// the time of the first of those polls. A poll that finds the entry's
	// queue covered ends it; a failed poll leaves it as it was.
	Wants map[string]time.Time
	// Err is the pass's last error, or "".
	Err string
}

// maxHealthErr bounds the error line: the heartbeat sends it on, in its
// ping's body.
const maxHealthErr = 300

// Format is the file's bytes.
func (h Health) Format() []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "pass %d %d\n", h.Pass.Unix(), int64(h.Interval/time.Second))
	for _, name := range slices.Sorted(maps.Keys(h.Polls)) {
		fmt.Fprintf(&b, "poll %s %d\n", name, h.Polls[name].Unix())
	}
	for _, name := range slices.Sorted(maps.Keys(h.Wants)) {
		fmt.Fprintf(&b, "want %s %d\n", name, h.Wants[name].Unix())
	}
	if h.Err != "" {
		e := strings.Join(strings.Fields(h.Err), " ")
		if len(e) > maxHealthErr {
			e = e[:maxHealthErr]
		}
		fmt.Fprintf(&b, "error %s\n", e)
	}
	return []byte(b.String())
}

// HealthWriter writes the health file. HealthFile is the real one.
type HealthWriter interface {
	Write(Health) error
}

// HealthFile is scheduler.health at Path, written whole through a
// temporary name and a rename, as every file here.
type HealthFile struct {
	Path string
}

func (f HealthFile) Write(h Health) error {
	return writeFile(filepath.Dir(f.Path), f.Path, h.Format())
}
