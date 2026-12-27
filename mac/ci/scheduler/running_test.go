package scheduler

import (
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

const testSHA = "acb5820ced9479c074f688cc328bf03f341a511d"

// Each slot's job comes from the run GitHub gave its runner, matched by the
// runner's name: its commit and pull request, nothing named.
func TestRunningSlots(t *testing.T) {
	bothWays(t, func(t *testing.T, newEnv func(*testing.T, Config) *env) {
		e := newEnv(t, config(repoEntry("orca", 0)))
		runID, jobs := e.gh.queue("ky1ejs/orca", Run{Private: true, HeadSHA: testSHA, PullRequest: 31}, 1, "orca")
		e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
		res := e.pass()
		if j, ok := res.Running[1]; !ok || j != nil {
			t.Fatalf("an assignment not taken yet: %+v, %v", j, ok)
		}
		a := e.slots.take(0, "mac-studio-1-20261217120000")
		e.slots.take(1, "mac-studio-2-20261217120000")
		e.gh.start("ky1ejs/orca", jobs[0], a.RunnerName)
		e.clock.advance(15 * time.Second)
		res = e.pass()
		want := Running{Entry: "orca", Owner: "ky1ejs", Repo: "orca", Polled: e.clock.Now(), RunID: runID, HeadSHA: testSHA, PullRequest: 31}
		if j := res.Running[1]; j == nil || *j != want {
			t.Fatalf("slot 1: %+v, want %+v", j, want)
		}
		// Slot 2's runner holds no job yet: known, and none.
		if j, ok := res.Running[2]; !ok || j != nil {
			t.Fatalf("slot 2 waiting for a job: %+v, %v", j, ok)
		}
		e.gh.finish("ky1ejs/orca", jobs[0])
		e.clock.advance(15 * time.Second)
		res = e.pass()
		if j := res.Running[1]; j != nil {
			t.Fatalf("a finished job: %+v", j)
		}
	})
}

// A slot whose entry was not polled is left out, so Serve keeps its line.
func TestRunningSlotsUnpolledEntry(t *testing.T) {
	e := newEnv(t, config(repoEntry("orca", 0)))
	_, jobs := e.gh.queue("ky1ejs/orca", Run{Private: true, HeadSHA: testSHA}, 1, "orca")
	e.pass()
	a := e.slots.take(0, "mac-studio-1-20261217120000")
	e.gh.start("ky1ejs/orca", jobs[0], a.RunnerName)
	e.clock.advance(15 * time.Second)
	e.gh.failNext("ky1ejs/orca", errors.New("down"))
	res := e.pass()
	if _, ok := res.Running[1]; ok {
		t.Fatalf("a slot of an entry whose poll failed: %+v", res.Running[1])
	}
}

func TestRunningSlotsFormat(t *testing.T) {
	at := time.Unix(1766840000, 0)
	got := string(RunningSlots{
		2: {Entry: "pillar", Owner: "ky1ejs", Repo: "pillar", Polled: at, RunID: 9, HeadSHA: testSHA, PullRequest: 227},
		1: {Entry: "cut", Owner: "cut-watch", Repo: "cut", Polled: at, RunID: 8},
		// Left out: names that are not plain words, a run with no ID, a
		// slot 0.
		3: {Entry: "bad name", Owner: "ky1ejs", Repo: "pillar", Polled: at, RunID: 1},
		4: {Entry: "x", Owner: "ky1ejs", Repo: "a/b", Polled: at, RunID: 1},
		5: {Entry: "x", Owner: "ky1ejs", Repo: "pillar", Polled: at},
		0: {Entry: "x", Owner: "ky1ejs", Repo: "pillar", Polled: at, RunID: 1},
		// A commit that is not one, and a pull request out of range: "-".
		6: {Entry: "x", Owner: "ky1ejs", Repo: "pillar", Polled: at, RunID: 1, HeadSHA: "main\nrunning 1", PullRequest: 1000000000},
	}.Format())
	want := "running 1 cut 1766840000 cut-watch/cut 8 - -\n" +
		"running 2 pillar 1766840000 ky1ejs/pillar 9 " + testSHA + " 227\n" +
		"running 6 x 1766840000 ky1ejs/pillar 1 - -\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

type recordedRunning struct{ last RunningSlots }

func (r *recordedRunning) Write(s RunningSlots) error {
	r.last = RunningSlots{}
	for k, v := range s {
		r.last[k] = v
	}
	return nil
}

// Serve's map: a slot the pass saw replaces or drops its line, one it did
// not see keeps it.
func TestWriteRunningKeepsUnseenSlots(t *testing.T) {
	rec := &recordedRunning{}
	d := Deps{Running: rec}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	kept := RunningSlots{}
	writeRunning(d, log, Result{Running: map[int]*Running{1: {Entry: "cut", RunID: 1}, 2: {Entry: "pillar", RunID: 2}}}, kept)
	writeRunning(d, log, Result{Running: map[int]*Running{1: nil}}, kept)
	if len(rec.last) != 1 || rec.last[2].RunID != 2 {
		t.Fatalf("after slot 1 ended, with slot 2 unseen: %+v", rec.last)
	}
}
