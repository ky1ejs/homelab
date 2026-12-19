package scheduler

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// queueLog keeps every queue file Serve writes.
type queueLog struct{ written []Queues }

func (q *queueLog) Write(x Queues) error {
	q.written = append(q.written, maps.Clone(x))
	return nil
}

// Serve writes scheduler.queue after every pass: each polled entry's count
// of the queued jobs the demand count counts and its oldest's creation
// time. A job on another label is not counted, and an entry whose poll
// fails keeps the line of its last successful poll.
func TestServeWritesQueuesAfterEveryPass(t *testing.T) {
	e := newEnv(t, config(cutEntry(), repoEntry("orca", 5)))
	start := e.clock.Now()
	// Both slots drain, so the jobs stay queued.
	for i := range 2 {
		e.slots.set(i, func(v *SlotView) { v.Drain = true })
	}
	e.gh.queue("cut-watch/cut", Run{Private: true}, 2, "cut-mac")
	e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "something-else")
	sl := &fakeSleep{clock: e.clock, n: 2, onSleep: func(i int) {
		if i == 0 {
			e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
			e.gh.failNext("ky1ejs/orca", errors.New("a 502"))
		}
	}}
	q := &queueLog{}
	d := Deps{GitHub: e.gh, Remover: e.gh, Slots: e.slots, Store: FileStore{Path: e.path}, Now: e.clock.Now, Queue: q}
	if err := Serve(context.Background(), e.cfg, d, &fakeVMs{}, sl.sleep); err != nil {
		t.Fatal(err)
	}
	if len(q.written) != 3 {
		t.Fatalf("written %d times, want 3: %+v", len(q.written), q.written)
	}
	first := q.written[0]
	if c := first["cut"]; !c.Polled.Equal(start) || c.Jobs != 2 || !c.Oldest.Equal(start) {
		t.Fatalf("first pass, Cut: %+v", c)
	}
	if o := first["orca"]; !o.Polled.Equal(start) || o.Jobs != 0 || !o.Oldest.IsZero() {
		t.Fatalf("first pass, orca: %+v", o)
	}
	next := q.written[1]
	if c := next["cut"]; !c.Polled.After(start) || c.Jobs != 3 || !c.Oldest.Equal(start) {
		t.Fatalf("second pass, Cut with a newer job, the oldest still the first: %+v", c)
	}
	if o := next["orca"]; !o.Polled.Equal(start) {
		t.Fatalf("orca's poll failed and its line moved: %+v", o)
	}
}

// The file as hl ci queue reads it: one line an entry, its numbers, "-"
// for no oldest job, and no line for a name that is not one plain word.
func TestQueuesFormat(t *testing.T) {
	at := time.Unix(1_800_000_000, 0)
	q := Queues{
		"orca":           {Polled: at.Add(-time.Minute)},
		"cut":            {Polled: at, Jobs: 3, Oldest: at.Add(-10 * time.Minute)},
		"two words":      {Polled: at, Jobs: 1, Oldest: at},
		"line\nqueue x":  {Polled: at, Jobs: 1, Oldest: at},
		"esc\x1b[2J":     {Polled: at, Jobs: 1, Oldest: at},
		"":               {Polled: at},
		"app_2.mac-mini": {Polled: at, Jobs: 1},
	}
	got := string(q.Format())
	want := "queue app_2.mac-mini 1800000000 1 -\nqueue cut 1800000000 3 1799999400\nqueue orca 1799999940 0 -\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := string(Queues{}.Format()); got != "" {
		t.Fatalf("no entries: %q", got)
	}

	path := filepath.Join(t.TempDir(), "scheduler.queue")
	if err := (QueueFile{Path: path}).Write(q); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != want {
		t.Fatalf("the file holds %q %v", b, err)
	}
}

// A held entry's line counts every trusted queued job on its label, all of
// them kept waiting by the hold, and leaves out the untrusted run's job,
// which is also not the oldest it names even when queued first.
func TestQueueOfHeldEntryCountsTrustedJobs(t *testing.T) {
	e := newEnv(t, config(cutEntry()))
	e.gh.queue("cut-watch/cut", Run{Private: true, Event: "issue_comment"}, 1, "cut-mac")
	e.clock.advance(time.Minute)
	trustedAt := e.clock.Now()
	e.gh.queue("cut-watch/cut", Run{Private: true}, 2, "cut-mac")
	res := e.pass()
	if !e.slots.holds["cut-watch/cut"] {
		t.Fatal("no hold file written")
	}
	if len(res.Assigned) != 0 {
		t.Fatalf("assigned %v during a hold", res.Assigned)
	}
	if c := res.Queues["cut"]; c.Jobs != 2 || !c.Oldest.Equal(trustedAt) {
		t.Fatalf("held Cut: %+v, want the 2 trusted jobs, the oldest created at %v", c, trustedAt)
	}
}
