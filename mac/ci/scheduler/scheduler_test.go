package scheduler

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// One test per acceptance criterion of HOMELAB-7, each named for it, then
// the smaller rules they rest on.

// Never more than 2 slots assigned, whatever the queue holds.
func TestNeverMoreThanTwoSlots(t *testing.T) {
	t.Run("a config with a third slot is refused", func(t *testing.T) {
		cfg := config(cutEntry())
		cfg.Slots = 3
		_, err := New(cfg, Deps{GitHub: newFakeGitHub(&fakeClock{t0}), Slots: newFakeSlots(3), Store: FileStore{Path: t.TempDir() + "/s.json"}, Now: time.Now})
		if err == nil || !strings.Contains(err.Error(), "slots is 3") {
			t.Fatalf("New with 3 slots: %v", err)
		}
	})
	t.Run("a deep queue fills two slots and no more", func(t *testing.T) {
		big := repoEntry("pr-bar", 0)
		big.MaxSlots = 2
		e := newEnv(t, config(cutEntry(), big, repoEntry("orca", 5)))
		// A third slot exists on disk; the scheduler must never touch it.
		e.slots.views = append(e.slots.views, SlotView{Phase: PhaseIdle})
		e.gh.queue("cut-watch/cut", Run{Private: true}, 30, "cut-mac")
		e.gh.queue("ky1ejs/pr-bar", Run{Private: true}, 30, "pr-bar")
		e.gh.queue("ky1ejs/orca", Run{Private: true}, 30, "orca")
		for i := range 50 {
			e.pass()
			if n := e.slots.live(); n > SlotCap {
				t.Fatalf("pass %d: %d slots assigned", i, n)
			}
			// Runners take what they are given, and slots end now and then.
			for s := range 2 {
				if v, _ := e.slots.Read(s); v.Assignment != nil && !v.Taken {
					e.slots.take(s, fmt.Sprintf("mac-studio-%d-x%d", s, i))
				} else if v.Assignment != nil && i%3 == 0 {
					e.slots.end(s)
				}
			}
			e.clock.advance(30 * time.Second)
		}
		if v, _ := e.slots.Read(2); v.Assignment != nil {
			t.Fatal("the third slot got an assignment")
		}
		if len(e.slots.assigns) < 10 {
			t.Fatalf("only %d assignments in 50 passes: the test proves nothing", len(e.slots.assigns))
		}
	})
}

// One queued job is provisioned for once: a second poll that still sees it
// queued assigns nothing more.
func TestOneQueuedJobOneAssignment(t *testing.T) {
	e := newEnv(t, config(cutEntry()))
	e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")

	if got := len(e.pass().Assigned); got != 1 {
		t.Fatalf("first poll: %d assignments, want 1", got)
	}
	e.clock.advance(15 * time.Second)
	if got := len(e.pass().Assigned); got != 0 {
		t.Fatalf("second poll, assignment not yet taken: %d more, want 0", got)
	}
	e.slots.take(0, "mac-studio-0-20261217120015")
	for i := range 3 {
		e.clock.advance(15 * time.Second)
		if got := len(e.pass().Assigned); got != 0 {
			t.Fatalf("poll %d with the runner registered and the job still queued: %d more, want 0", i+3, got)
		}
	}
	if len(e.slots.assigns) != 1 || len(e.slots.releases) != 0 || len(e.slots.withdrawn) != 0 {
		t.Fatalf("assigns %d, releases %v, withdrawn %v", len(e.slots.assigns), e.slots.releases, e.slots.withdrawn)
	}
	if e.gh.notMod == 0 {
		t.Fatal("no poll was answered 304: the ETags were not sent back")
	}
}

// Only jobs from configured, enabled repositories whose labels match the
// entry's are eligible. The config has no per-entry switch (mac/ci/
// settings.nix): an entry is enabled by being listed, and removed to stop
// it. Whether the scheduler runs at all is section 11's switch, launchd's.
func TestOnlyConfiguredEnabledMatchingJobsEligible(t *testing.T) {
	e := newEnv(t, config(cutEntry()))
	e.gh.queue("ky1ejs/unlisted", Run{Private: true}, 1, "unlisted")   // not configured
	e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")           // not configured either
	e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "macos-latest") // GitHub's runners
	e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "orca")         // another entry's label
	e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac", "gpu")
	e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "self-hosted", "cut-mac")
	e.gh.queue("cut-watch/cut", Run{Private: true}, 1)

	if got := e.pass().Assigned; len(got) != 0 {
		t.Fatalf("assigned %v", got)
	}
	if n := len(e.gh.queuedCalls("ky1ejs/orca")) + len(e.gh.queuedCalls("ky1ejs/unlisted")); n != 0 {
		t.Fatalf("polled an unlisted repository %d times", n)
	}

	e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "CUT-MAC")
	e.clock.advance(15 * time.Second)
	if got := e.pass().Assigned; len(got) != 1 || got[0].Entry != "cut" {
		t.Fatalf("the matching job: assigned %v", got)
	}
}

// A job from a run the design calls untrusted is never eligible (section
// 6): no runner is registered while one is queued, the repository is held,
// and its idle runners are released at once.
func TestUntrustedRunNeverEligible(t *testing.T) {
	public := repoEntry("pr-bar", 0)
	public.Public, public.AllowPublicRepositories = true, true
	unflagged := repoEntry("pr-bar", 0)

	cases := []struct {
		name  string
		entry Entry
		run   Run
		setup func(g *fakeGitHub)
	}{
		{name: "pull_request_target", entry: unflagged, run: Run{Private: true, Event: "pull_request_target"}},
		{name: "issue_comment", entry: unflagged, run: Run{Private: true, Event: "issue_comment"}},
		{name: "fork pull request", entry: unflagged, run: Run{Private: true, Event: "pull_request", HeadRepository: "outsider/pr-bar"}},
		{name: "public run, entry without the flag", entry: unflagged, run: Run{Private: false}},
		{name: "public, fork approval not for all", entry: public, run: Run{},
			setup: func(g *fakeGitHub) { g.forkPolicy["ky1ejs/pr-bar"] = "first_time_contributors" }},
		{name: "public, outside actor", entry: public, run: Run{Actor: "outsider", TriggeringActor: "outsider"}},
		{name: "public, outsider's run re-run by a maintainer", entry: public, run: Run{Actor: "outsider", TriggeringActor: "kyle"}},
		{name: "public, read-only collaborator", entry: public, run: Run{Actor: "reader", TriggeringActor: "reader"},
			setup: func(g *fakeGitHub) { g.perms["ky1ejs/pr-bar\x00reader"] = "read" }},
		{name: "public, maintainer's run re-run by an outsider", entry: public, run: Run{Actor: "kyle", TriggeringActor: "outsider"}},
		{name: "public, empty actor", entry: public, run: Run{Actor: "", TriggeringActor: "kyle"}},
		{name: "public, empty triggering actor", entry: public, run: Run{Actor: "kyle", TriggeringActor: ""}},
		{name: "public, the actor check errs", entry: public, run: Run{},
			setup: func(g *fakeGitHub) { g.permErr = errors.New("502") }},
		{name: "public, the fork-approval read errs", entry: public, run: Run{},
			setup: func(g *fakeGitHub) { g.forkErr = errors.New("502") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, config(c.entry))
			e.gh.forkPolicy["ky1ejs/pr-bar"] = requiredForkApproval
			e.gh.perms["ky1ejs/pr-bar\x00kyle"] = "admin"
			if c.setup != nil {
				c.setup(e.gh)
			}
			e.gh.queue("ky1ejs/pr-bar", c.run, 1, "pr-bar")
			if got := e.pass().Assigned; len(got) != 0 {
				t.Fatalf("assigned %v", got)
			}
			if !e.slots.holds["ky1ejs/pr-bar"] {
				t.Fatal("no hold file written")
			}
		})
	}

	t.Run("mixed queue: an idle runner is released at once, nothing registered", func(t *testing.T) {
		e := newEnv(t, config(unflagged))
		e.gh.queue("ky1ejs/pr-bar", Run{Private: true}, 2, "pr-bar")
		if got := len(e.pass().Assigned); got != 2 {
			t.Fatalf("trusted jobs: %d assignments, want 2", got)
		}
		e.slots.take(0, "mac-studio-0-20261217120000")
		e.clock.advance(15 * time.Second)
		e.gh.queue("ky1ejs/pr-bar", Run{Private: true, Event: "pull_request_target"}, 1, "pr-bar")
		res := e.pass()
		if len(res.Assigned) != 0 {
			t.Fatalf("assigned %v during a hold", res.Assigned)
		}
		if e.slots.releases[0] == "" {
			t.Fatal("the idle runner was not released in the same pass")
		}
		if len(e.slots.withdrawn) != 1 {
			t.Fatalf("the untaken assignment was not withdrawn: %v", e.slots.withdrawn)
		}
		// The hold lifts once the untrusted run is gone.
		e.gh.cancel("ky1ejs/pr-bar", 4)
		e.slots.end(0)
		e.clock.advance(15 * time.Second)
		e.pass()
		if e.slots.holds["ky1ejs/pr-bar"] {
			t.Fatal("hold still written after the untrusted run ended")
		}
	})

	t.Run("public, trusted: a collaborator with write, an organisation member", func(t *testing.T) {
		e := newEnv(t, config(public))
		e.gh.forkPolicy["ky1ejs/pr-bar"] = requiredForkApproval
		e.gh.perms["ky1ejs/pr-bar\x00kyle"] = "write"
		e.gh.members["ky1ejs\x00member"] = true
		e.gh.queue("ky1ejs/pr-bar", Run{Actor: "kyle", TriggeringActor: "member"}, 1, "pr-bar")
		if got := e.pass().Assigned; len(got) != 1 {
			t.Fatalf("assigned %v, want one", got)
		}
	})
}

// Fairness: with two repositories always queued, neither waits more than
// the bound the design states; a higher priority goes first without
// starving the lower. Section 7's bound: with E entries with demand, an
// entry waits at most ceil(E / slots) jobs' running time. The record asks
// for three entries, two with 20-job backlogs.
func TestFairnessBoundAndPriority(t *testing.T) {
	const run = 10 * time.Minute
	cfg := config(cutEntry(), repoEntry("pr-bar", 0), repoEntry("orca", 5))
	e := newEnv(t, cfg)
	backlog := map[string][]int64{}
	_, backlog["cut"] = e.gh.queue("cut-watch/cut", Run{Private: true}, 20, "cut-mac")
	_, backlog["pr-bar"] = e.gh.queue("ky1ejs/pr-bar", Run{Private: true}, 20, "pr-bar")
	_, backlog["orca"] = e.gh.queue("ky1ejs/orca", Run{Private: true}, 3, "orca")
	repoOf := map[string]string{"cut": "cut-watch/cut", "pr-bar": "ky1ejs/pr-bar", "orca": "ky1ejs/orca"}

	type running struct {
		entry string
		job   int64
		ends  time.Time
	}
	slots := map[int]*running{}
	var order []string
	served := map[string][]time.Time{}
	var lastInterval time.Duration

	for step := 0; step < 2000; step++ {
		now := e.clock.Now()
		for s, r := range slots {
			if !now.Before(r.ends) {
				e.gh.finish(repoOf[r.entry], r.job)
				e.slots.end(s)
				delete(slots, s)
			}
		}
		res := e.pass()
		lastInterval = res.Interval
		for _, a := range res.Assigned {
			s := -1
			for i := range 2 {
				if v, _ := e.slots.Read(i); v.Assignment != nil && v.Assignment.ID == a.ID {
					s = i
				}
			}
			name := fmt.Sprintf("mac-studio-%d-%s", s, now.Format(runnerTimeFmt))
			e.slots.take(s, name)
			job := backlog[a.Entry][0]
			backlog[a.Entry] = backlog[a.Entry][1:]
			e.gh.start(repoOf[a.Entry], job, name)
			slots[s] = &running{a.Entry, job, now.Add(run)}
			order = append(order, a.Entry)
			served[a.Entry] = append(served[a.Entry], now)
		}
		if len(order) == 43 && len(slots) == 0 {
			break
		}
		e.clock.advance(res.Interval)
	}
	if len(order) != 43 {
		t.Fatalf("served %d of 43 jobs: %v", len(order), order)
	}
	if order[0] != "cut" {
		t.Fatalf("first served %q, want cut, the highest priority", order[0])
	}
	if order[1] != "orca" {
		t.Fatalf("second served %q, want orca: cut is at its maxSlots and orca outranks pr-bar", order[1])
	}
	if order[2] != "pr-bar" {
		t.Fatalf("third served %q, want pr-bar, which has waited longest", order[2])
	}

	// Between two turns of an entry that still has work, every other entry
	// is served at most once.
	for i, name := range order {
		next := -1
		for j := i + 1; j < len(order); j++ {
			if order[j] == name {
				next = j
				break
			}
		}
		if next < 0 {
			continue
		}
		count := map[string]int{}
		for _, other := range order[i+1 : next] {
			count[other]++
			if count[other] > 1 {
				t.Fatalf("between %s's turns %d and %d, %s was served twice: %v", name, i, next, other, order[i:next+1])
			}
		}
	}

	// The bound: ceil(E/2) jobs' running time, plus one poll for the slot
	// to be seen free. While orca still has a job queued E is 3, so 2 jobs;
	// once its last job is handed out E is 2, so 1 job.
	orcaDone := served["orca"][len(served["orca"])-1]
	for name, times := range served {
		prev := t0
		for i, at := range times {
			bound := run + lastInterval
			if prev.Before(orcaDone) {
				bound = 2*run + lastInterval
			}
			if wait := at.Sub(prev); wait > bound {
				t.Errorf("%s's turn %d came %v after its last, over the bound %v", name, i, wait, bound)
			}
			prev = at
		}
	}
}

// A cancelled or superseded job frees its claim; a registration no job
// took is removed.
func TestCancelledOrSupersededJobFreesClaim(t *testing.T) {
	t.Run("runner registered, run cancelled: released after two polls", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		runID, _ := e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
		e.pass()
		a := e.slots.take(0, "mac-studio-0-20261217120000")
		e.gh.cancel("cut-watch/cut", runID)
		e.clock.advance(15 * time.Second)
		e.pass()
		if len(e.slots.releases) != 0 {
			t.Fatal("released after one poll; the record waits for two")
		}
		e.clock.advance(15 * time.Second)
		e.pass()
		if e.slots.releases[0] != a.ID {
			t.Fatalf("releases %v, want slot 0 released for %s", e.slots.releases, a.ID)
		}
	})
	t.Run("not yet taken, run superseded: withdrawn after two polls", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		runID, _ := e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
		e.pass()
		e.gh.cancel("cut-watch/cut", runID)
		e.gh.queue("cut-watch/cut", Run{Private: true}, 0, "cut-mac") // the newer push, not yet with jobs
		for range 2 {
			e.clock.advance(15 * time.Second)
			e.pass()
		}
		if len(e.slots.withdrawn) != 1 || e.slots.live() != 0 {
			t.Fatalf("withdrawn %v, live %d", e.slots.withdrawn, e.slots.live())
		}
	})
}

func TestUnusedRegistrationRemoved(t *testing.T) {
	t.Run("two runners, one job left: the surplus runner is released, the other kept", func(t *testing.T) {
		e := newEnv(t, config(repoEntry("orca", 0)))
		_, jobs := e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
		r2, _ := e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
		e.pass()
		first := e.slots.take(0, "mac-studio-0-20261217120000")
		second := e.slots.take(1, "mac-studio-1-20261217120000")
		e.gh.start("ky1ejs/orca", jobs[0], first.RunnerName)
		e.gh.cancel("ky1ejs/orca", r2)
		for range 2 {
			e.clock.advance(15 * time.Second)
			e.pass()
		}
		if e.slots.releases[1] != second.ID || e.slots.releases[0] != "" {
			t.Fatalf("releases %v: want only slot 1's idle runner", e.slots.releases)
		}
	})
	t.Run("an orphaned runner in the list is deleted", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		target := cutEntry().target()
		// Every stamp comes from the fake clock in the machine's zone, as
		// mac/ci/runner's `date` writes them, so the test holds in any TZ.
		old := e.clock.Now().In(time.Local).Add(-time.Hour).Format(runnerTimeFmt)
		inUse := "mac-studio-1-" + e.clock.Now().In(time.Local).Add(-2*time.Hour).Format(runnerTimeFmt)
		recent := e.clock.Now().In(time.Local).Add(-5 * time.Minute).Format(runnerTimeFmt)
		e.gh.runners[target] = []Runner{
			{ID: 1, Name: "mac-studio-0-" + old},               // orphan
			{ID: 2, Name: "mac-studio-1-" + old, Online: true}, // online
			{ID: 3, Name: "mac-studio-1-" + old, Busy: true},   // busy
			{ID: 4, Name: "mac-studio-0-" + recent},            // mid-registration, maybe
			{ID: 5, Name: "someone-elses-runner"},              // not the Studio's
			{ID: 6, Name: "mac-studio-1-" + old + "x"},         // a name it cannot read
			{ID: 7, Name: inUse},                               // named in an assignment
		}
		e.slots.set(1, func(v *SlotView) {
			v.Phase, v.Taken = "registered", true
			v.Assignment = &Assignment{ID: "cut-0", Entry: "cut", RunnerName: inUse, Written: t0}
		})
		e.pass()
		if got := strings.Join(e.gh.deleted, ","); got != "mac-studio-0-"+old {
			t.Fatalf("deleted %q, want only the orphan", got)
		}
		// Not again until ten minutes have passed.
		e.gh.runners[target] = append(e.gh.runners[target], Runner{ID: 8, Name: "mac-studio-0-" + old})
		e.clock.advance(5 * time.Minute)
		e.pass()
		if len(e.gh.deleted) != 1 {
			t.Fatalf("cleaned up again after 5 minutes: %v", e.gh.deleted)
		}
		// Ten minutes on: the new orphan goes, and so does the runner that
		// was 5 minutes old and is now 15.
		e.clock.advance(5 * time.Minute)
		e.pass()
		if len(e.gh.deleted) != 3 || e.gh.deleted[1] != "mac-studio-0-"+recent {
			t.Fatalf("after 10 minutes: deleted %v", e.gh.deleted)
		}
	})
}

// Restart: state written before a crash is read back, and an assignment in
// flight is neither lost nor doubled. The scheduler is stopped between
// saving an assignment and writing its file, and after writing it.
func TestRestartNeitherLosesNorDoubles(t *testing.T) {
	t.Run("stopped between the save and the file", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
		e.restart(crashStore{FileStore{Path: e.path}})
		if !crashes(func() { e.pass() }) {
			t.Fatal("the pass did not reach the save")
		}
		if st := e.load(); len(st.Intents) != 1 || !st.Entries["cut"].LastServed.Equal(t0) {
			t.Fatalf("the intent was not on disk before the action: %+v", st)
		}
		if len(e.slots.assigns) != 0 {
			t.Fatal("the slot was written before the state")
		}

		e.clock.advance(time.Minute)
		e.restart(FileStore{Path: e.path})
		if st := e.load(); len(st.Intents) != 0 || !st.Entries["cut"].LastServed.IsZero() {
			t.Fatalf("restart did not drop the intent and give the turn back: %+v", st)
		}
		if got := len(e.pass().Assigned); got != 1 {
			t.Fatalf("after the restart: %d assignments, want 1 (the job was lost)", got)
		}
		e.clock.advance(15 * time.Second)
		if got := len(e.pass().Assigned); got != 0 || e.slots.live() != 1 {
			t.Fatalf("doubled: %d more, %d live", got, e.slots.live())
		}
	})

	t.Run("stopped after the file, runner had not taken it", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
		e.slots.crashAfterAssign = true
		if !crashes(func() { e.pass() }) {
			t.Fatal("the pass did not reach the slot")
		}
		e.slots.crashAfterAssign = false
		first := e.slots.assigns[0].ID

		e.restart(FileStore{Path: e.path})
		if len(e.slots.withdrawn) != 1 || e.slots.withdrawn[0] != first {
			t.Fatalf("the untaken assign- file was not withdrawn on start: %v", e.slots.withdrawn)
		}
		res := e.pass()
		if len(res.Assigned) != 1 || res.Assigned[0].ID == first {
			t.Fatalf("after the restart: %v, want one new assignment with a new ID", res.Assigned)
		}
		e.clock.advance(15 * time.Second)
		if got := len(e.pass().Assigned); got != 0 || e.slots.live() != 1 {
			t.Fatalf("doubled: %d more, %d live", got, e.slots.live())
		}
	})

	t.Run("stopped after the file, runner took it", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
		e.slots.crashAfterAssign = true
		crashes(func() { e.pass() })
		e.slots.crashAfterAssign = false
		e.slots.take(0, "mac-studio-0-20261217120000")

		e.restart(FileStore{Path: e.path})
		if len(e.slots.withdrawn) != 0 {
			t.Fatal("a taken assignment was withdrawn")
		}
		for range 3 {
			e.clock.advance(15 * time.Second)
			if got := len(e.pass().Assigned); got != 0 {
				t.Fatalf("doubled: %d more assignments for one job", got)
			}
		}
		if e.slots.live() != 1 || len(e.slots.assigns) != 1 {
			t.Fatalf("live %d, assigns %d", e.slots.live(), len(e.slots.assigns))
		}
	})

	t.Run("a hold and the backoff survive a restart until the entry's first poll", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		untrusted, _ := e.gh.queue("cut-watch/cut", Run{Private: true, Event: "pull_request_target"}, 1, "cut-mac")
		e.pass()
		if !e.slots.holds["cut-watch/cut"] {
			t.Fatal("no hold before the restart")
		}
		e.clock.advance(15 * time.Second)
		e.gh.failNext("cut-watch/cut", errors.New("502"))
		e.pass() // fails: backed off 30 seconds, and saved

		e.restart(FileStore{Path: e.path})
		e.gh.cancel("cut-watch/cut", untrusted)
		e.clock.advance(10 * time.Second)
		e.pass()
		if n := len(e.gh.queuedCalls("cut-watch/cut")); n != 2 {
			t.Fatalf("polled %d times; the saved backoff should have held it at 2", n)
		}
		if !e.slots.holds["cut-watch/cut"] {
			t.Fatal("the hold file went at the restart, before the entry's first poll: a booting runner would find none")
		}
		e.clock.advance(30 * time.Second)
		e.pass()
		if e.slots.holds["cut-watch/cut"] {
			t.Fatal("the hold stayed after a poll that found nothing untrusted")
		}
	})
}

// GitHub errors retry with bounded backoff, and a rate-limit answer waits
// until the reset.
func TestGitHubErrorsBackOffBounded(t *testing.T) {
	e := newEnv(t, config(cutEntry()))
	errs := make([]error, 9)
	for i := range errs {
		errs[i] = errors.New("502 Bad Gateway")
	}
	e.gh.failNext("cut-watch/cut", errs...)
	for range 2 * 3600 {
		e.pass()
		e.clock.advance(time.Second)
	}
	calls := e.gh.queuedCalls("cut-watch/cut")
	var gaps []time.Duration
	for i := 1; i < 10; i++ {
		gaps = append(gaps, calls[i].Sub(calls[i-1]))
	}
	want := []time.Duration{30, 60, 120, 240, 480, 900, 900, 900, 900}
	for i := range want {
		if gaps[i] != want[i]*time.Second {
			t.Fatalf("retry gaps %v, want %v seconds", gaps, want)
		}
	}
	if after := calls[10].Sub(calls[9]); after > 20*time.Second {
		t.Fatalf("after a success, the next poll waited %v", after)
	}

	// Success resets the count: the next failure waits 30 seconds, not 900.
	e.gh.failNext("cut-watch/cut", errors.New("502 Bad Gateway"))
	before := len(e.gh.queuedCalls("cut-watch/cut"))
	for len(e.gh.queuedCalls("cut-watch/cut")) < before+2 {
		e.pass()
		e.clock.advance(time.Second)
	}
	calls = e.gh.queuedCalls("cut-watch/cut")
	if gap := calls[before+1].Sub(calls[before]); gap != 30*time.Second {
		t.Fatalf("the first failure after a success waited %v, want 30s", gap)
	}
}

func TestRateLimitWaitsUntilReset(t *testing.T) {
	sibling := cutEntry()
	sibling.Name, sibling.Repo, sibling.Label, sibling.MaxSlots = "cut-web", "cut-web", "cut-web", 0
	e := newEnv(t, config(cutEntry(), sibling, repoEntry("orca", 0)))
	reset := t0.Add(7 * time.Minute)
	e.gh.failNext("cut-watch/cut", &RateLimitError{Until: reset})
	for e.clock.Now().Before(reset.Add(time.Minute)) {
		e.pass()
		e.clock.advance(15 * time.Second)
	}
	for _, repo := range []string{"cut-watch/cut", "cut-watch/cut-web"} {
		calls := e.gh.queuedCalls(repo)
		for _, at := range calls[1:] {
			if at.Before(reset) {
				t.Fatalf("%s polled at %v, before the reset %v", repo, at, reset)
			}
		}
		if len(calls) < 2 {
			t.Fatalf("%s not polled again after the reset", repo)
		}
	}
	// Another installation has its own limit (section 3).
	if n := len(e.gh.queuedCalls("ky1ejs/orca")); n < 30 {
		t.Fatalf("orca, on another installation, polled only %d times", n)
	}
}

// A drain request on a slot stops assignment to it.
func TestDrainStopsAssignment(t *testing.T) {
	e := newEnv(t, config(cutEntry(), repoEntry("orca", 0)))
	e.gh.queue("cut-watch/cut", Run{Private: true}, 5, "cut-mac")
	e.gh.queue("ky1ejs/orca", Run{Private: true}, 5, "orca")
	e.slots.set(0, func(v *SlotView) { v.Drain = true })
	res := e.pass()
	if v, _ := e.slots.Read(0); v.Assignment != nil {
		t.Fatal("a draining slot got an assignment")
	}
	if len(res.Assigned) != 1 {
		t.Fatalf("the other slot: %v", res.Assigned)
	}

	// A drain that arrives after an assignment, before the runner takes
	// it: withdrawn at the next pass.
	e.slots.set(1, func(v *SlotView) { v.Drain = true })
	e.clock.advance(15 * time.Second)
	e.pass()
	if e.slots.live() != 0 {
		t.Fatal("an untaken assignment stayed on a draining slot")
	}

	// Parked, failed and busy slots get nothing either.
	e.slots.set(0, func(v *SlotView) { v.Drain, v.Phase = false, "parked" })
	e.slots.set(1, func(v *SlotView) { v.Drain, v.Phase = false, "saving" })
	e.clock.advance(15 * time.Second)
	if got := e.pass().Assigned; len(got) != 0 {
		t.Fatalf("assigned %v to parked or busy slots", got)
	}
}

// --- the rules underneath ------------------------------------------------------

func TestRegistrationFailureBacksOffItsEntry(t *testing.T) {
	e := newEnv(t, config(cutEntry()))
	e.gh.queue("cut-watch/cut", Run{Private: true}, 5, "cut-mac")
	e.pass()
	e.slots.take(0, "mac-studio-0-20261217120000")
	e.slots.set(0, func(v *SlotView) { v.Phase = PhaseFailed })
	e.clock.advance(15 * time.Second)
	e.pass() // counts the failure; slot 1 stays free
	e.slots.end(0)
	for e.clock.Now().Before(t0.Add(2*time.Minute + 15*time.Second)) {
		if got := e.pass().Assigned; len(got) != 0 {
			t.Fatalf("assigned at %v, inside the 2-minute registration backoff", e.clock.Now().Sub(t0))
		}
		e.clock.advance(5 * time.Second)
	}
	e.clock.advance(5 * time.Second)
	if got := e.pass().Assigned; len(got) == 0 {
		t.Fatal("no assignment after the backoff")
	}
}

func TestPollInterval(t *testing.T) {
	cases := []struct {
		n, r int
		rate Rate
		want time.Duration
	}{
		{1, 0, Rate{}, 15 * time.Second},
		{1, 15, Rate{}, 26 * time.Second}, // section 3: one Cut push of 15 runs
		{5, 15, Rate{Remaining: 4000, Limit: 5000}, 38 * time.Second},
		{1, 15, Rate{Remaining: 1000, Limit: 5000}, 52 * time.Second},
	}
	for _, c := range cases {
		if got := pollInterval(c.n, c.r, c.rate); got != c.want {
			t.Errorf("pollInterval(%d, %d, %+v) = %v, want %v", c.n, c.r, c.rate, got, c.want)
		}
	}
}

func TestConfigValidate(t *testing.T) {
	ok := config(cutEntry(), repoEntry("orca", 0))
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []struct {
		name string
		edit func(c *Config)
		want string
	}{
		{"deployed repository", func(c *Config) { c.Entries[1].Repo = "homelab" }, "deployed as root"},
		{"bootstrap repository", func(c *Config) { c.Entries[1].Repo = "kylejs-macOS-bootstrap" }, "deployed as root"},
		{"duplicate label", func(c *Config) { c.Entries[1].Label = "Cut-Mac" }, "labels are unique"},
		{"org without group", func(c *Config) { c.Entries[0].Group = "" }, "needs a group"},
		{"repository scope not allowed", func(c *Config) { c.AllowRepositoryScope = false }, "allowRepositoryScope"},
		{"public without the flag", func(c *Config) { c.Entries[1].Public = true }, "must agree"},
		{"no slots", func(c *Config) { c.Slots = 0 }, "slots is 0"},
	}
	for _, b := range bad {
		c := config(cutEntry(), repoEntry("orca", 0))
		b.edit(&c)
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), b.want) {
			t.Errorf("%s: %v, want an error with %q", b.name, err, b.want)
		}
	}
}

func TestFileStoreRoundTrip(t *testing.T) {
	f := FileStore{Path: t.TempDir() + "/scheduler.json"}
	st, err := f.Load()
	if err != nil || st.Seq != 0 {
		t.Fatalf("empty load: %+v %v", st, err)
	}
	st.Seq = 7
	st.Entries = map[string]EntryState{"cut": {LastServed: t0, PollFailures: 2}}
	if err := f.Save(st); err != nil {
		t.Fatal(err)
	}
	back, err := f.Load()
	if err != nil || back.Seq != 7 || !back.Entries["cut"].LastServed.Equal(t0) {
		t.Fatalf("read back %+v %v", back, err)
	}
}

// maxSlots caps an entry while another has demand; alone it uses both.
func TestMaxSlotsCapsWhileAnotherHasDemand(t *testing.T) {
	t.Run("alone, an entry uses both slots", func(t *testing.T) {
		e := newEnv(t, config(cutEntry(), repoEntry("orca", 0)))
		e.gh.queue("ky1ejs/orca", Run{Private: true}, 3, "orca")
		if got := len(e.pass().Assigned); got != 2 {
			t.Fatalf("orca alone: %d slots, want both", got)
		}
	})
	t.Run("with another's demand, it keeps to its maxSlots", func(t *testing.T) {
		e := newEnv(t, config(cutEntry(), repoEntry("orca", 20)))
		_, orca := e.gh.queue("ky1ejs/orca", Run{Private: true}, 3, "orca")
		_, cut := e.gh.queue("cut-watch/cut", Run{Private: true}, 3, "cut-mac")
		res := e.pass()
		if len(res.Assigned) != 2 || res.Assigned[0].Entry != "orca" || res.Assigned[1].Entry != "cut" {
			t.Fatalf("assigned %v, want orca then cut", res.Assigned)
		}
		e.gh.start("ky1ejs/orca", orca[0], e.slots.take(0, "mac-studio-0-a").RunnerName)
		e.gh.start("cut-watch/cut", cut[0], e.slots.take(1, "mac-studio-1-a").RunnerName)

		// Cut's job ends. Orca was served before cut, so it has waited
		// longer, but it holds a slot already, its maxSlots while cut has
		// demand: cut gets the slot.
		e.gh.finish("cut-watch/cut", cut[0])
		e.slots.end(1)
		e.clock.advance(15 * time.Second)
		if got := e.pass().Assigned; len(got) != 1 || got[0].Entry != "cut" {
			t.Fatalf("assigned %v, want cut", got)
		}
	})
}

// A rate limit met in the actor check, or in cleanup, stops every call to
// that installation until the reset, as one met in a poll does.
func TestRateLimitInTrustAndCleanupWaitsUntilReset(t *testing.T) {
	t.Run("the actor check", func(t *testing.T) {
		public := repoEntry("pr-bar", 0)
		public.Public, public.AllowPublicRepositories = true, true
		e := newEnv(t, config(public, repoEntry("orca", 0)))
		e.gh.forkPolicy["ky1ejs/pr-bar"] = requiredForkApproval
		reset := t0.Add(5 * time.Minute)
		e.gh.permErr = &RateLimitError{Until: reset}
		e.gh.queue("ky1ejs/pr-bar", Run{}, 1, "pr-bar")

		if got := e.pass().Assigned; len(got) != 0 {
			t.Fatalf("assigned %v while the actor check was rate limited", got)
		}
		if !e.slots.holds["ky1ejs/pr-bar"] {
			t.Fatal("a rate-limited actor check did not hold the repository")
		}
		if e.gh.trustCalls != 2 {
			t.Fatalf("%d trust reads, want 2: the fork policy and the permission, then nothing", e.gh.trustCalls)
		}
		if n := len(e.gh.queuedCalls("ky1ejs/orca")); n != 0 {
			t.Fatalf("orca, on the same installation, was polled %d times after the rate limit", n)
		}
		for e.clock.Now().Before(reset) {
			e.clock.advance(15 * time.Second)
			if e.clock.Now().Before(reset) {
				e.pass()
			}
		}
		if n := len(e.gh.queuedCalls("ky1ejs/pr-bar")) + len(e.gh.queuedCalls("ky1ejs/orca")); n != 1 {
			t.Fatalf("%d polls of the installation before its reset, want only the first", n)
		}
		e.gh.permErr = nil
		e.gh.perms["ky1ejs/pr-bar\x00kyle"] = "admin"
		e.pass()
		if len(e.gh.queuedCalls("ky1ejs/orca")) != 1 || e.slots.holds["ky1ejs/pr-bar"] {
			t.Fatal("not polled again, or still held, after the reset")
		}
	})
	t.Run("cleanup", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		reset := t0.Add(20 * time.Minute)
		e.gh.runnersErr = &RateLimitError{Until: reset}
		e.pass() // polls, then cleanup meets the limit
		e.gh.runnersErr = nil
		for e.clock.Now().Before(reset.Add(-15 * time.Second)) {
			e.clock.advance(15 * time.Second)
			e.pass()
		}
		if n := len(e.gh.queuedCalls("cut-watch/cut")); n != 1 {
			t.Fatalf("polled %d times before the reset a cleanup call met, want 1", n)
		}
		e.clock.advance(15 * time.Second)
		e.pass()
		if n := len(e.gh.queuedCalls("cut-watch/cut")); n != 2 {
			t.Fatalf("not polled at the reset: %d", n)
		}
	})
}

// An assign- file the runner leaves untaken for 60 seconds is withdrawn
// and its job counted again (section 7, step 3).
func TestUntakenAssignmentWithdrawnAfterAMinute(t *testing.T) {
	e := newEnv(t, config(cutEntry()))
	e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
	first := e.pass().Assigned[0]
	e.clock.advance(59 * time.Second)
	e.pass()
	if len(e.slots.withdrawn) != 0 {
		t.Fatal("withdrawn before 60 seconds")
	}
	e.clock.advance(time.Second)
	got := e.pass().Assigned
	if len(e.slots.withdrawn) != 1 || e.slots.withdrawn[0] != first.ID {
		t.Fatalf("withdrawn %v at 60 seconds, want %s", e.slots.withdrawn, first.ID)
	}
	// Counted again in the same pass, and given the other slot.
	if len(got) != 1 || got[0].ID == first.ID || e.slots.live() != 1 {
		t.Fatalf("the job was not counted again: %v, %d live", got, e.slots.live())
	}
}

// A runner asked to release no longer counts as supply: a trusted job
// queued while it winds down gets a slot of its own.
func TestReleasedRunnerIsNotSupply(t *testing.T) {
	e := newEnv(t, config(repoEntry("orca", 0)))
	e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
	e.pass()
	e.slots.take(0, "mac-studio-0-a")
	untrusted, _ := e.gh.queue("ky1ejs/orca", Run{Private: true, Event: "issue_comment"}, 1, "orca")
	e.clock.advance(15 * time.Second)
	e.pass()
	if e.slots.releases[0] == "" {
		t.Fatal("the hold did not release slot 0's runner")
	}
	// The untrusted run goes; slot 0's runner is still winding down.
	e.gh.cancel("ky1ejs/orca", untrusted)
	e.clock.advance(15 * time.Second)
	got := e.pass().Assigned
	if len(got) != 1 {
		t.Fatalf("assigned %v: the released runner was counted as supply for the queued job", got)
	}
	if v, _ := e.slots.Read(1); v.Assignment == nil || v.Assignment.ID != got[0].ID {
		t.Fatal("the new assignment is not on slot 1")
	}
}

// Result.Interval is section 3's formula with R counted: each active run's
// jobs list and each trust read.
func TestIntervalCountsActiveRunsAndTrustReads(t *testing.T) {
	t.Run("15 active runs on one entry", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		for range 15 {
			e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
		}
		if got := e.pass().Interval; got != 26*time.Second {
			t.Fatalf("interval %v, want 26s (section 3's example)", got)
		}
	})
	t.Run("a public entry's actor checks count", func(t *testing.T) {
		public := repoEntry("pr-bar", 0)
		public.Public, public.AllowPublicRepositories = true, true
		e := newEnv(t, config(public))
		e.gh.forkPolicy["ky1ejs/pr-bar"] = requiredForkApproval
		for i := range 10 {
			user := fmt.Sprintf("member%d", i)
			e.gh.perms["ky1ejs/pr-bar\x00"+user] = "write"
			e.gh.queue("ky1ejs/pr-bar", Run{Actor: user, TriggeringActor: user}, 1, "pr-bar")
		}
		// R = 10 jobs lists + 1 fork-approval read + 10 permission reads.
		if got := e.pass().Interval; got != 35*time.Second {
			t.Fatalf("interval %v, want 35s: ceil(1.5 * (2 + 21))", got)
		}
	})
}
