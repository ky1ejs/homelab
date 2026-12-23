package scheduler

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Queue is one entry's queued jobs at its last successful poll: how many
// trusted queued jobs carry its label and when the oldest of them was
// created. It counts the jobs poll puts in the demand count
// (scheduler.go), so a run that fails the trust test has no job in it. An
// entry on hold still has its trusted jobs counted, though the hold keeps
// every one of them waiting (TestQueueOfHeldEntryCountsTrustedJobs).
type Queue struct {
	Polled time.Time
	Jobs   int
	// Oldest is the oldest queued job's creation time, zero with no jobs.
	Oldest time.Time
}

// Queues is scheduler.queue, which Serve writes after every pass beside
// scheduler.health, for `hl ci queue` (mac/cli/homelab), the heartbeat's
// queue lines (mac/ci/heartbeat) and the diagnostics collector's ci_queue
// (mac/diag-mcp/mac-diag) to read (DESIGN.md section 7, "Health, and
// Cut's fallback"). The file is lines
// of words, for a bash 3.2 reader, one per entry polled since the start:
//
//	queue <entry> <poll epoch> <jobs> <oldest job's creation epoch, or ->
//
// An entry's line is from its last successful poll, so a failed poll
// leaves it as it was and its poll epoch says how old it is.
//
// Nothing in it is text from GitHub: the entry is the config's name, and
// the rest are numbers. A name that is not one plain word is left out, so
// no config spelling can add a line or a terminal escape to hl's output.
type Queues map[string]Queue

// Format is the file's bytes.
func (q Queues) Format() []byte {
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(q)) {
		if !plainWord(name) {
			continue
		}
		e := q[name]
		oldest := "-"
		if e.Jobs > 0 && !e.Oldest.IsZero() {
			oldest = fmt.Sprint(e.Oldest.Unix())
		}
		fmt.Fprintf(&b, "queue %s %d %d %s\n", name, e.Polled.Unix(), e.Jobs, oldest)
	}
	return []byte(b.String())
}

// plainWord is true for a non-empty name of letters, digits, '.', '_' and
// '-' alone.
func plainWord(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// QueueWriter writes the queue file. QueueFile is the real one.
type QueueWriter interface {
	Write(Queues) error
}

// QueueFile is scheduler.queue at Path, written whole through a temporary
// name and a rename, as every file here.
type QueueFile struct {
	Path string
}

func (f QueueFile) Write(q Queues) error {
	return writeFile(filepath.Dir(f.Path), f.Path, q.Format())
}
