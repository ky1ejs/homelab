package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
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
	bothWays(t, func(t *testing.T, newEnv func(*testing.T, Config) *env) {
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
		if e.gh.notModRuns == 0 || e.gh.notModJobs == 0 {
			t.Fatalf("runs lists answered 304: %d, jobs lists: %d; an ETag was not sent back", e.gh.notModRuns, e.gh.notModJobs)
		}
	})
}

// Only jobs from configured, enabled repositories whose labels match the
// entry's are eligible. The config has no per-entry switch (mac/ci/
// settings.nix): an entry is enabled by being listed, and removed to stop
// it.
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
		{name: "public, outsider, the membership read errs", entry: public, run: Run{Actor: "outsider", TriggeringActor: "outsider"},
			setup: func(g *fakeGitHub) { g.memberErr = errors.New("502") }},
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

	// A held entry wants a runner, so a hold that lasts on Cut takes the
	// Mac CI check down (health.go) rather than leave its jobs queued.
	t.Run("a held entry is wanting", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		e.gh.queue("cut-watch/cut", Run{Private: true, Event: "issue_comment"}, 1, "cut-mac")
		if got := e.pass().Wanting; !slices.Equal(got, []string{"cut"}) {
			t.Fatalf("wanting %v during a hold, want cut", got)
		}
	})

	t.Run("mixed queue, a slot free: the trusted job gets no runner", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
		e.gh.queue("cut-watch/cut", Run{Private: true, Event: "issue_comment"}, 1, "cut-mac")
		if got := e.pass().Assigned; len(got) != 0 {
			t.Fatalf("assigned %v during a hold, with both slots free", got)
		}
		if !e.slots.holds["cut-watch/cut"] {
			t.Fatal("no hold file written")
		}
	})

	t.Run("a hold that starts after a clear poll writes the hold file", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
		e.pass()
		if e.slots.holds["cut-watch/cut"] {
			t.Fatal("held with only a trusted run queued")
		}
		e.clock.advance(15 * time.Second)
		e.gh.queue("cut-watch/cut", Run{Private: true, Event: "pull_request_target"}, 1, "cut-mac")
		e.pass()
		if !e.slots.holds["cut-watch/cut"] {
			t.Fatal("no hold file after the entry was first seen clear: a booting runner would register")
		}
	})

	t.Run("mixed queue: an idle runner is released at once, an untaken one withdrawn", func(t *testing.T) {
		e := newEnv(t, config(unflagged))
		e.gh.queue("ky1ejs/pr-bar", Run{Private: true}, 2, "pr-bar")
		if got := len(e.pass().Assigned); got != 2 {
			t.Fatalf("trusted jobs: %d assignments, want 2", got)
		}
		e.slots.take(0, "mac-studio-0-20261217120000")
		e.clock.advance(15 * time.Second)
		e.gh.queue("ky1ejs/pr-bar", Run{Private: true, Event: "pull_request_target"}, 1, "pr-bar")
		e.pass()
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
		bothWays(t, func(t *testing.T, newEnv func(*testing.T, Config) *env) {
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
	})
	// At organisation scope the runner list is the whole organisation's,
	// every group's, so one group's cleanup deletes another's orphans,
	// and the other's then finds none: each orphan is deleted once.
	t.Run("two groups of one organisation", func(t *testing.T) {
		bothWays(t, func(t *testing.T, newEnv func(*testing.T, Config) *env) {
			docs := Entry{
				Name: "cut-docs", Owner: "cut-watch", Repo: "cut-docs", App: "cut-mac-runners",
				Scope: ScopeOrganization, Group: "cut-docs", Label: "cut-docs", Profile: "ios", Priority: 5, MaxSlots: 1,
			}
			e := newEnv(t, config(cutEntry(), docs))
			old := e.clock.Now().In(time.Local).Add(-time.Hour).Format(runnerTimeFmt)
			e.gh.runners[cutEntry().target()] = []Runner{{ID: 1, Name: "mac-studio-1-" + old}}
			e.gh.runners[docs.target()] = []Runner{{ID: 2, Name: "mac-studio-2-" + old}}
			res := e.pass()
			if len(res.Errors) != 0 {
				t.Fatalf("errors %v", res.Errors)
			}
			if got := strings.Join(slices.Sorted(slices.Values(e.gh.deleted)), ","); got != "mac-studio-1-"+old+",mac-studio-2-"+old {
				t.Fatalf("deleted %q, want both orphans once", got)
			}
			if e.gh.deleteCalls != 2 || e.gh.runnersCalls != 2 {
				t.Fatalf("%d deletes and %d lists, want 2 of each", e.gh.deleteCalls, e.gh.runnersCalls)
			}
			if at := e.gh.deletedAt; at[0] != at[1] {
				t.Fatalf("deleted through %v: want both by the first group's cleanup", at)
			}
		})
	})
	// Two entries of one organisation's group, the first's repository not
	// in the App's installation: the list is asked again with the second,
	// and the orphan is still removed (HOMELAB-66). Through the key holder
	// alone: the fake GitHub has no installations.
	t.Run("an organisation group whose first entry is not installed", func(t *testing.T) {
		docs := Entry{
			Name: "cut-docs", Owner: "cut-watch", Repo: "cut-docs", App: "cut-mac-runners",
			Scope: ScopeOrganization, Group: "cut-mac", Label: "cut-docs", Profile: "ios", Priority: 5, MaxSlots: 1,
		}
		e := newKeyHolderEnv(t, config(docs, cutEntry()))
		e.gh.notInstalled["cut-watch/cut-docs"] = true
		old := e.clock.Now().In(time.Local).Add(-time.Hour).Format(runnerTimeFmt)
		e.gh.runners[cutEntry().target()] = []Runner{{ID: 1, Name: "mac-studio-0-" + old}}
		res := e.pass()
		if len(res.Errors) != 0 {
			t.Fatalf("errors %v", res.Errors)
		}
		if got := strings.Join(e.gh.deleted, ","); got != "mac-studio-0-"+old {
			t.Fatalf("deleted %q, want the orphan", got)
		}
		if e.gh.runnersCalls != 1 || e.gh.deleteCalls != 1 {
			t.Fatalf("%d lists and %d deletes, want 1 of each", e.gh.runnersCalls, e.gh.deleteCalls)
		}
	})
	// A runner that became busy after the list is left, an error for the
	// next cleanup; one deleted by someone else after the list is gone,
	// which is removed and no error.
	t.Run("busy and gone between the list and the delete", func(t *testing.T) {
		bothWays(t, func(t *testing.T, newEnv func(*testing.T, Config) *env) {
			e := newEnv(t, config(cutEntry()))
			target := cutEntry().target()
			old := e.clock.Now().In(time.Local).Add(-time.Hour).Format(runnerTimeFmt)
			e.gh.runners[target] = []Runner{{ID: 1, Name: "mac-studio-1-" + old}, {ID: 2, Name: "mac-studio-2-" + old}}
			e.gh.afterList = func(rs map[Target][]Runner) {
				rs[target] = []Runner{{ID: 1, Name: "mac-studio-1-" + old, Busy: true}}
			}
			res := e.pass()
			if len(res.Errors) != 1 || !strings.Contains(res.Errors[0].Error(), "busy") {
				t.Fatalf("errors %v, want one, for the busy runner", res.Errors)
			}
			if e.gh.deleteCalls != 2 || len(e.gh.deleted) != 0 || len(e.gh.runners[target]) != 1 {
				t.Fatalf("%d deletes, deleted %v, left %v", e.gh.deleteCalls, e.gh.deleted, e.gh.runners[target])
			}
		})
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
		if st := e.load(); len(st.Intents) != 0 || !st.Entries["cut"].LastServed.IsZero() || st.Entries["cut"].ServedSeq != 0 {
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
		if st := e.load().Entries["cut"]; st.ServedSeq != 1 {
			t.Fatalf("the kept assignment's turn was given back: %+v", st)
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

	t.Run("a hold no configured entry names is removed at start", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		e.slots.holds["ky1ejs/gone"] = true       // its entry was removed
		e.slots.holds["cut-watch/cut-web"] = true // another repository of the same owner
		e.slots.holds["Cut-Watch/CUT"] = true     // the configured one, spelled otherwise
		e.restart(FileStore{Path: e.path})
		if e.slots.holds["ky1ejs/gone"] || e.slots.holds["cut-watch/cut-web"] {
			t.Fatalf("holds %v: a repository no entry names kept its hold", e.slots.holds)
		}
		if !e.slots.holds["Cut-Watch/CUT"] {
			t.Fatal("a configured entry's hold went at the restart, before its first poll")
		}
	})

	t.Run("a rate-limit wait survives a restart", func(t *testing.T) {
		sibling := cutEntry()
		sibling.Name, sibling.Repo, sibling.Label = "cut-web", "cut-web", "cut-web"
		e := newEnv(t, config(cutEntry(), sibling, repoEntry("orca", 0)))
		e.pass() // a clear pass, which runs the cleanup
		e.clock.advance(15 * time.Second)
		// Met in a pass with no cleanup, so the poll's own save keeps it.
		reset := e.clock.Now().Add(30 * time.Minute)
		e.gh.failNext("cut-watch/cut", &RateLimitError{Until: reset})
		e.pass()
		if st := e.load(); len(st.RateLimits) != 1 || !st.RateLimits[0].Until.Equal(reset) ||
			st.RateLimits[0].App != "cut-mac-runners" || st.RateLimits[0].Owner != "cut-watch" {
			t.Fatalf("the wait was not saved: %+v", st.RateLimits)
		}
		// Restarts inside the wait, as a crash loop would.
		for e.clock.Now().Before(reset) {
			e.clock.advance(time.Minute)
			e.restart(FileStore{Path: e.path})
			if e.clock.Now().Before(reset) {
				e.pass()
			}
		}
		if c, w := len(e.gh.queuedCalls("cut-watch/cut")), len(e.gh.queuedCalls("cut-watch/cut-web")); c != 2 || w != 1 {
			t.Fatalf("cut polled %d times and cut-web %d before the reset, across restarts; want 2 and 1", c, w)
		}
		if n := len(e.gh.queuedCalls("ky1ejs/orca")); n < 30 {
			t.Fatalf("orca, on another installation, polled %d times", n)
		}
		e.pass()
		if len(e.gh.queuedCalls("cut-watch/cut")) != 3 || len(e.gh.queuedCalls("cut-watch/cut-web")) != 2 {
			t.Fatal("not polled at the reset")
		}
		if st := e.load(); len(st.RateLimits) != 0 {
			t.Fatalf("a wait that is over is still saved: %+v", st.RateLimits)
		}
	})

	t.Run("a rate-limit wait met in cleanup survives a restart", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		reset := t0.Add(20 * time.Minute)
		e.gh.runnersErr = &RateLimitError{Until: reset}
		e.pass() // polls, then cleanup meets the limit
		e.gh.runnersErr = nil
		e.restart(FileStore{Path: e.path})
		e.clock.advance(15 * time.Second)
		e.pass()
		if n := len(e.gh.queuedCalls("cut-watch/cut")); n != 1 {
			t.Fatalf("polled %d times inside the wait cleanup met, across a restart; want 1", n)
		}
	})

	t.Run("the runner takes the file as the restart withdraws it: kept, and its turn stays charged", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
		e.slots.crashAfterAssign = true
		crashes(func() { e.pass() })
		e.slots.crashAfterAssign = false
		e.slots.takenAtWithdraw = true

		e.restart(FileStore{Path: e.path})
		e.slots.takenAtWithdraw = false
		if len(e.slots.withdrawn) != 0 || e.slots.live() != 1 {
			t.Fatalf("withdrawn %v, live %d: the runner had it", e.slots.withdrawn, e.slots.live())
		}
		if st := e.load().Entries["cut"]; st.ServedSeq != 1 || !st.LastServed.Equal(t0) {
			t.Fatalf("the kept assignment's turn was given back: %+v", st)
		}
	})

	t.Run("an intent for a slot that holds another assignment gives the turn back", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		e.slots.set(0, func(v *SlotView) {
			v.Phase, v.Taken = "registered", true
			v.Assignment = &Assignment{ID: "cut-1", Entry: "cut", RunnerName: "mac-studio-0-a", Written: t0}
		})
		// The second assignment was saved, but its file was never written:
		// the slot was not free.
		err := FileStore{Path: e.path}.Save(State{
			Seq:     2,
			Entries: map[string]EntryState{"cut": {LastServed: t0.Add(time.Minute), ServedSeq: 2}},
			Intents: map[int]Intent{0: {
				Assignment: Assignment{ID: "cut-2", Entry: "cut"},
				Prev:       EntryState{LastServed: t0, ServedSeq: 1},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		e.restart(FileStore{Path: e.path})
		if st := e.load(); len(st.Intents) != 0 || st.Entries["cut"].ServedSeq != 1 || !st.Entries["cut"].LastServed.Equal(t0) {
			t.Fatalf("the unwritten assignment's turn was not given back: %+v", st)
		}
	})

	t.Run("a registration backoff is not reset by a runner busy before the restart", func(t *testing.T) {
		e := newEnv(t, config(repoEntry("orca", 0)))
		_, jobs := e.gh.queue("ky1ejs/orca", Run{Private: true}, 5, "orca")
		e.pass()
		e.slots.take(0, "mac-studio-0-a")
		e.slots.take(1, "mac-studio-1-a")
		e.gh.start("ky1ejs/orca", jobs[0], "mac-studio-1-a")
		e.clock.advance(15 * time.Second)
		e.pass() // slot 1's registration worked
		e.slots.set(0, func(v *SlotView) { v.Phase = PhaseFailed })
		e.clock.advance(15 * time.Second)
		e.pass() // slot 0's failed
		e.slots.end(0)
		e.restart(FileStore{Path: e.path})
		e.clock.advance(15 * time.Second)
		e.pass()
		if st := e.load().Entries["orca"]; st.RegFailures != 1 || st.RegRetryAt.IsZero() {
			t.Fatalf("a runner busy since before the restart reset the backoff: %+v", st)
		}
	})

	t.Run("a stop after the file leaves no intent on disk", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
		e.gh.crashOnRunners = true // cleanup comes after the slot writes
		if !crashes(func() { e.pass() }) {
			t.Fatal("the pass did not reach cleanup")
		}
		if st := e.load(); len(st.Intents) != 0 || st.Seq != 1 {
			t.Fatalf("after the file was written: %+v, want the assignment saved without its intent", st)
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

// Section 7: "Successes reset both". A runner of the entry's that GitHub
// gives a job ends its registration backoff.
func TestRegistrationSuccessResetsItsBackoff(t *testing.T) {
	e := newEnv(t, config(repoEntry("orca", 0)))
	_, jobs := e.gh.queue("ky1ejs/orca", Run{Private: true}, 5, "orca")
	if got := len(e.pass().Assigned); got != 2 {
		t.Fatalf("%d assignments, want 2", got)
	}
	e.slots.take(0, "mac-studio-0-a")
	e.slots.take(1, "mac-studio-1-a")
	e.slots.set(0, func(v *SlotView) { v.Phase = PhaseFailed })
	e.clock.advance(15 * time.Second)
	e.pass()
	if st := e.load().Entries["orca"]; st.RegFailures != 1 {
		t.Fatalf("registration failures %d, want 1", st.RegFailures)
	}

	// Slot 1's runner gets a job: a registration that worked.
	e.gh.start("ky1ejs/orca", jobs[0], "mac-studio-1-a")
	e.clock.advance(15 * time.Second)
	e.pass()
	if st := e.load().Entries["orca"]; st.RegFailures != 0 || !st.RegRetryAt.IsZero() {
		t.Fatalf("after a success: %+v, want the backoff reset", st)
	}
	// So the failed slot, once free, is served at once.
	e.slots.end(0)
	e.clock.advance(15 * time.Second)
	if got := e.pass().Assigned; len(got) != 1 {
		t.Fatalf("assigned %v inside a backoff a success should have ended", got)
	}
	// And the next failure starts again at 2 minutes, and stands though
	// slot 1's runner is still busy: one success resets once.
	e.slots.take(0, "mac-studio-0-b")
	e.slots.set(0, func(v *SlotView) { v.Phase = PhaseFailed })
	e.clock.advance(15 * time.Second)
	e.pass()
	if st := e.load().Entries["orca"]; st.RegFailures != 1 || st.RegRetryAt.Sub(e.clock.Now()) != regBackoffBase {
		t.Fatalf("the failure after a success: %+v, want 1 failure and 2 minutes", st)
	}
	e.clock.advance(15 * time.Second)
	e.pass()
	if st := e.load().Entries["orca"]; st.RegFailures != 1 || st.RegRetryAt.IsZero() {
		t.Fatalf("a pass later, slot 1's runner still busy: %+v, want the failure to stand", st)
	}
}

// Only a queued job is demand: one with no runner in another status, such
// as a job waiting on an environment's approval, is not.
func TestOnlyQueuedJobsAreDemand(t *testing.T) {
	e := newEnv(t, config(repoEntry("orca", 0)))
	_, jobs := e.gh.queue("ky1ejs/orca", Run{Private: true}, 3, "orca")
	e.gh.start("ky1ejs/orca", jobs[0], "someone-elses-runner")
	e.gh.setStatus("ky1ejs/orca", jobs[1], "waiting")
	e.gh.setStatus("ky1ejs/orca", jobs[2], "pending")
	if got := e.pass().Assigned; len(got) != 0 {
		t.Fatalf("assigned %v for jobs that are not queued", got)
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
		{1, 15, Rate{Remaining: 1250, Limit: 5000}, 26 * time.Second}, // a quarter left: not fewer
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
		// A second run by someone else: its actor check would be a new read.
		e.gh.queue("ky1ejs/pr-bar", Run{Actor: "other", TriggeringActor: "other"}, 1, "pr-bar")

		if got := e.pass().Assigned; len(got) != 0 {
			t.Fatalf("assigned %v while the actor check was rate limited", got)
		}
		if !e.slots.holds["ky1ejs/pr-bar"] {
			t.Fatal("a rate-limited actor check did not hold the repository")
		}
		if e.gh.trustCalls != 2 {
			t.Fatalf("%d trust reads, want 2: the fork policy and the first permission, then nothing", e.gh.trustCalls)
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
		e.gh.perms["ky1ejs/pr-bar\x00other"] = "write"
		e.pass()
		if len(e.gh.queuedCalls("ky1ejs/orca")) != 1 || e.slots.holds["ky1ejs/pr-bar"] {
			t.Fatal("not polled again, or still held, after the reset")
		}
	})
	t.Run("cleanup", func(t *testing.T) {
		bothWays(t, func(t *testing.T, newEnv func(*testing.T, Config) *env) {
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
	})
	orphans := func(e *env, n int) {
		old := e.clock.Now().In(time.Local).Add(-time.Hour).Format(runnerTimeFmt)
		for i := range n {
			e.gh.runners[cutEntry().target()] = append(e.gh.runners[cutEntry().target()],
				Runner{ID: int64(i + 1), Name: fmt.Sprintf("mac-studio-%d-%s", i, old)})
		}
	}
	t.Run("a poll limited in the pass cleanup is due: cleanup sends nothing", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		orphans(e, 2)
		e.gh.failNext("cut-watch/cut", &RateLimitError{Until: t0.Add(time.Hour)})
		e.pass()
		if e.gh.deleteCalls != 0 {
			t.Fatalf("%d delete requests to a rate-limited installation", e.gh.deleteCalls)
		}
	})
	t.Run("a rate-limited delete stops the rest", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		orphans(e, 3)
		reset := t0.Add(20 * time.Minute)
		e.gh.deleteErr = &RateLimitError{Until: reset}
		e.pass()
		if e.gh.deleteCalls != 1 {
			t.Fatalf("%d delete requests, want 1: the rest wait for the reset", e.gh.deleteCalls)
		}
		e.gh.deleteErr = nil
		e.clock.advance(15 * time.Second)
		e.pass()
		if n := len(e.gh.queuedCalls("cut-watch/cut")); n != 1 {
			t.Fatalf("polled %d times inside the wait a delete met, want 1", n)
		}
	})
	t.Run("a delete that fails otherwise goes on to the next", func(t *testing.T) {
		bothWays(t, func(t *testing.T, newEnv func(*testing.T, Config) *env) {
			e := newEnv(t, config(cutEntry()))
			orphans(e, 3)
			e.gh.deleteErr = errors.New("502")
			res := e.pass()
			if e.gh.deleteCalls != 3 || len(res.Errors) != 3 {
				t.Fatalf("%d delete requests and errors %v, want 3 of each", e.gh.deleteCalls, res.Errors)
			}
			e.gh.deleteErr = nil
			e.clock.advance(15 * time.Second)
			e.pass()
			if n := len(e.gh.queuedCalls("cut-watch/cut")); n != 2 {
				t.Fatalf("a failed delete stopped the polls: %d", n)
			}
		})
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

// --- rules the mutation runs found untested ------------------------------------
//
// Each test below fails under a one-line change to scheduler.go or trust.go
// that the tests above let through.

// Two registration results seen in one pass: the success is counted first,
// so the failure stands.
func TestRegistrationFailureAndSuccessInOnePass(t *testing.T) {
	e := newEnv(t, config(repoEntry("orca", 0)))
	_, jobs := e.gh.queue("ky1ejs/orca", Run{Private: true}, 5, "orca")
	e.pass()
	e.slots.take(0, "mac-studio-0-a")
	e.slots.take(1, "mac-studio-1-a")
	e.slots.set(0, func(v *SlotView) { v.Phase = PhaseFailed })
	e.gh.start("ky1ejs/orca", jobs[0], "mac-studio-1-a")
	e.clock.advance(15 * time.Second)
	e.pass()
	if st := e.load().Entries["orca"]; st.RegFailures != 1 || st.RegRetryAt.IsZero() {
		t.Fatalf("%+v: the success wiped the failure seen with it", st)
	}
}

// The registration backoff doubles from 2 minutes and stops at 30.
func TestRegistrationBackoffDoublesToThirtyMinutes(t *testing.T) {
	e := newEnv(t, config(cutEntry()))
	e.gh.queue("cut-watch/cut", Run{Private: true}, 20, "cut-mac")
	e.slots.set(1, func(v *SlotView) { v.Drain = true })
	for i, want := range []time.Duration{2, 4, 8, 16, 30, 30} {
		for v, _ := e.slots.Read(0); v.Assignment == nil; v, _ = e.slots.Read(0) {
			e.clock.advance(15 * time.Second)
			e.pass()
		}
		e.slots.take(0, fmt.Sprintf("mac-studio-0-%d", i))
		e.slots.set(0, func(v *SlotView) { v.Phase = PhaseFailed })
		e.pass()
		if st := e.load().Entries["cut"]; st.RegRetryAt.Sub(e.clock.Now()) != want*time.Minute {
			t.Fatalf("failure %d: waits %v, want %v", i+1, st.RegRetryAt.Sub(e.clock.Now()), want*time.Minute)
		}
		e.slots.end(0)
	}
}

// An entry not polled this pass is left alone: its runner is neither
// released nor read.
func TestUnpolledEntrysRunnerLeftAlone(t *testing.T) {
	e := newEnv(t, config(cutEntry()))
	e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
	e.pass()
	e.slots.take(0, "mac-studio-0-a")
	e.gh.failNext("cut-watch/cut", errors.New("502"), errors.New("502"))
	for range 3 {
		e.clock.advance(30 * time.Second)
		e.pass()
	}
	if len(e.slots.releases) != 0 || len(e.slots.withdrawn) != 0 {
		t.Fatalf("released %v, withdrew %v while the entry could not be polled", e.slots.releases, e.slots.withdrawn)
	}
}

// Surplus runners (section 4): untaken files go first, then the newest
// runners; as many as the surplus; after two polls in a row, counted
// afresh after each release.
func TestSurplusRelease(t *testing.T) {
	// two assigns at t0 and t0+15s, both taken and idle, one run each.
	twoIdle := func(t *testing.T) (*env, []int64) {
		e := newEnv(t, config(repoEntry("orca", 0)))
		r1, _ := e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
		e.pass()
		e.slots.take(0, "mac-studio-0-a")
		e.clock.advance(15 * time.Second)
		r2, _ := e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
		e.pass()
		e.slots.take(1, "mac-studio-1-a")
		return e, []int64{r1, r2}
	}
	polls := func(e *env, n int) {
		for range n {
			e.clock.advance(15 * time.Second)
			e.pass()
		}
	}

	t.Run("an untaken file goes before a taken runner", func(t *testing.T) {
		e := newEnv(t, config(repoEntry("orca", 0)))
		r1, _ := e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
		e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
		e.pass()
		e.slots.take(0, "mac-studio-0-a")
		e.gh.cancel("ky1ejs/orca", r1)
		polls(e, 2)
		if len(e.slots.withdrawn) != 1 || len(e.slots.releases) != 0 {
			t.Fatalf("withdrew %v, released %v: want slot 1's untaken file withdrawn, slot 0 kept", e.slots.withdrawn, e.slots.releases)
		}
	})
	t.Run("the newest runner goes first", func(t *testing.T) {
		e, runs := twoIdle(t)
		e.gh.cancel("ky1ejs/orca", runs[0])
		polls(e, 2)
		if e.slots.releases[1] == "" || e.slots.releases[0] != "" {
			t.Fatalf("released %v, want slot 1's, the newer", e.slots.releases)
		}
	})
	t.Run("every surplus runner goes", func(t *testing.T) {
		e, runs := twoIdle(t)
		e.gh.cancel("ky1ejs/orca", runs[0])
		e.gh.cancel("ky1ejs/orca", runs[1])
		polls(e, 2)
		if e.slots.releases[0] == "" || e.slots.releases[1] == "" {
			t.Fatalf("released %v, want both", e.slots.releases)
		}
	})
	t.Run("after a release, the next surplus waits two polls again", func(t *testing.T) {
		e, runs := twoIdle(t)
		e.gh.cancel("ky1ejs/orca", runs[0])
		polls(e, 2)
		e.gh.cancel("ky1ejs/orca", runs[1])
		polls(e, 1)
		if e.slots.releases[0] != "" {
			t.Fatal("slot 0 released after one poll of its own surplus")
		}
		polls(e, 1)
		if e.slots.releases[0] == "" {
			t.Fatal("slot 0 not released after two")
		}
	})
	t.Run("two polls in a row, not two in all", func(t *testing.T) {
		e := newEnv(t, config(repoEntry("orca", 0)))
		r1, _ := e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
		e.pass()
		e.slots.take(0, "mac-studio-0-a")
		e.gh.cancel("ky1ejs/orca", r1)
		polls(e, 1) // surplus
		r2, _ := e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
		polls(e, 1) // matched again
		e.gh.cancel("ky1ejs/orca", r2)
		polls(e, 1) // surplus, the first in a row
		if len(e.slots.releases) != 0 {
			t.Fatalf("released %v after polls that were not in a row", e.slots.releases)
		}
	})
}

// Fairness's later tie-breaks (section 7): between entries served alike and
// of one priority, the oldest queued job goes first, whatever order GitHub
// lists the runs in; then the name.
func TestFairnessTieBreaks(t *testing.T) {
	t.Run("the oldest queued job", func(t *testing.T) {
		e := newEnv(t, config(repoEntry("beta", 0), repoEntry("alpha", 0)))
		e.slots.set(1, func(v *SlotView) { v.Drain = true })
		// alpha's oldest job is in a run already in progress, listed after
		// its newer queued run.
		_, old := e.gh.queue("ky1ejs/alpha", Run{Private: true}, 2, "alpha")
		e.gh.start("ky1ejs/alpha", old[0], "someone-elses-runner")
		e.clock.advance(30 * time.Second)
		e.gh.queue("ky1ejs/beta", Run{Private: true}, 1, "beta")
		e.clock.advance(30 * time.Second)
		e.gh.queue("ky1ejs/alpha", Run{Private: true}, 1, "alpha")
		if got := e.pass().Assigned; len(got) != 1 || got[0].Entry != "alpha" {
			t.Fatalf("assigned %v, want alpha, whose job has waited longest", got)
		}
	})
	t.Run("then the name", func(t *testing.T) {
		e := newEnv(t, config(repoEntry("beta", 0), repoEntry("alpha", 0)))
		e.slots.set(1, func(v *SlotView) { v.Drain = true })
		e.gh.queue("ky1ejs/beta", Run{Private: true}, 1, "beta")
		e.gh.queue("ky1ejs/alpha", Run{Private: true}, 1, "alpha")
		if got := e.pass().Assigned; len(got) != 1 || got[0].Entry != "alpha" {
			t.Fatalf("assigned %v, want alpha", got)
		}
	})
}

// A slot whose file the runner has not taken yet is not free, whichever
// entry has demand.
func TestUntakenSlotIsNotWrittenOver(t *testing.T) {
	e := newEnv(t, config(cutEntry(), repoEntry("orca", 0)))
	e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
	e.pass() // slot 0, not yet taken
	e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
	e.clock.advance(15 * time.Second)
	got := e.pass().Assigned
	if v, _ := e.slots.Read(1); len(got) != 1 || v.Assignment == nil || v.Assignment.ID != got[0].ID {
		t.Fatalf("assigned %v, want cut's on slot 1", got)
	}
}

// A slot write that fails leaves the state as if it was never tried.
func TestFailedSlotWriteChargesNothing(t *testing.T) {
	e := newEnv(t, config(cutEntry()))
	e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
	e.slots.assignErr = errors.New("disk full")
	if res := e.pass(); len(res.Errors) == 0 {
		t.Fatal("a failed slot write was not reported")
	}
	if st := e.load(); len(st.Intents) != 0 || st.Entries["cut"].ServedSeq != 0 || !st.Entries["cut"].LastServed.IsZero() {
		t.Fatalf("after a failed write: %+v, want no intent and no turn charged", st)
	}
	e.slots.assignErr = nil
	e.clock.advance(15 * time.Second)
	if got := e.pass().Assigned; len(got) != 1 {
		t.Fatalf("assigned %v once the slot could be written", got)
	}
}

// An untrusted job that a runner registered for the entry could be given
// starts a hold, and nothing is assigned for the entry while it is queued,
// though such a job is never demand. A runner registered for the entry has
// the entry's label, and may have GitHub's default labels (self-hosted,
// macOS, ARM64): section 4 leaves that unverified, so they are assumed. It
// can be given any job whose labels are all among those, in any case. A
// job with a label no such runner has starts no hold.
func TestUntrustedJobWithDefaultLabelsHolds(t *testing.T) {
	held := [][]string{
		{"cut-mac", "self-hosted"},
		{"cut-mac", "macOS"},
		{"cut-mac", "ARM64"},
		{"self-hosted", "cut-mac", "macOS", "ARM64"},
		{"CUT-MAC", "Self-Hosted", "MACOS", "arm64"},
		{"self-hosted"},
		{"macOS", "ARM64"},
		{"cut-mac"},
		{},
	}
	for _, labels := range held {
		t.Run(fmt.Sprintf("held %q", labels), func(t *testing.T) {
			e := newEnv(t, config(cutEntry()))
			e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
			e.gh.queue("cut-watch/cut", Run{Private: true, Event: "pull_request_target"}, 1, labels...)
			for i := range 3 {
				if got := e.pass().Assigned; len(got) != 0 {
					t.Fatalf("pass %d: assigned %v with an untrusted job on %q queued", i, got, labels)
				}
				if !e.slots.holds["cut-watch/cut"] {
					t.Fatalf("pass %d: no hold file written", i)
				}
				e.clock.advance(time.Minute)
			}
		})
	}

	notHeld := [][]string{
		{"cut-mac", "gpu"},
		{"self-hosted", "linux"},
		{"macos-latest"},
		{"orca"},
	}
	for _, labels := range notHeld {
		t.Run(fmt.Sprintf("not held %q", labels), func(t *testing.T) {
			e := newEnv(t, config(cutEntry()))
			e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
			e.gh.queue("cut-watch/cut", Run{Private: true, Event: "pull_request_target"}, 1, labels...)
			if got := e.pass().Assigned; len(got) != 1 {
				t.Fatalf("assigned %v, want the trusted job's: no runner of the entry can take a job on %q", got, labels)
			}
			if e.slots.holds["cut-watch/cut"] {
				t.Fatal("held for a job no runner of the entry can take")
			}
		})
	}

	// Eligibility stays as strict as before: on a trusted run, only a job
	// whose every label is the entry's is demand.
	t.Run("the same labels on a trusted run are not demand", func(t *testing.T) {
		e := newEnv(t, config(cutEntry()))
		for _, labels := range held {
			if len(labels) == 1 && labels[0] == "cut-mac" {
				continue
			}
			e.gh.queue("cut-watch/cut", Run{Private: true}, 1, labels...)
		}
		if got := e.pass().Assigned; len(got) != 0 {
			t.Fatalf("assigned %v", got)
		}
		if e.slots.holds["cut-watch/cut"] {
			t.Fatal("held with only trusted runs queued")
		}
	})
}

// A failed slot write is reported in Result.Errors and ends nothing else:
// the other slot is still assigned, cleanup still runs, and the interval
// is the normal one.
func TestFailedSlotWriteKeepsThePassGoing(t *testing.T) {
	orca := repoEntry("orca", 0)
	e := newEnv(t, config(orca))
	old := e.clock.Now().In(time.Local).Add(-time.Hour).Format(runnerTimeFmt)
	e.gh.runners[orca.target()] = []Runner{{ID: 7, Name: "mac-studio-1-" + old}}
	e.gh.queue("ky1ejs/orca", Run{Private: true}, 2, "orca")
	e.slots.slotErr = map[int]error{0: errors.New("disk full")}

	res, err := e.s.Pass(context.Background())
	if err != nil {
		t.Fatalf("the pass ended on a failed slot write: %v", err)
	}
	if len(res.Errors) != 1 || !strings.Contains(res.Errors[0].Error(), "slot 0") || !strings.Contains(res.Errors[0].Error(), "disk full") {
		t.Fatalf("errors %v, want slot 0's write", res.Errors)
	}
	v0, _ := e.slots.Read(0)
	v1, _ := e.slots.Read(1)
	if len(res.Assigned) != 1 || v0.Assignment != nil || v1.Assignment == nil || v1.Assignment.ID != res.Assigned[0].ID {
		t.Fatalf("assigned %v, slot 0 %v, slot 1 %v: want slot 1 alone", res.Assigned, v0.Assignment, v1.Assignment)
	}
	if res.Interval != 15*time.Second {
		t.Fatalf("interval %v, want the normal 15s", res.Interval)
	}
	if len(e.gh.deleted) != 1 {
		t.Fatalf("deleted %v: cleanup did not run", e.gh.deleted)
	}
	if st := e.load(); len(st.Intents) != 0 || st.Entries["orca"].ServedSeq == 0 {
		t.Fatalf("state %+v: want slot 1's turn charged and no intent left", st)
	}

	e.slots.slotErr = nil
	e.clock.advance(15 * time.Second)
	got := e.pass().Assigned
	if v0, _ := e.slots.Read(0); len(got) != 1 || v0.Assignment == nil || v0.Assignment.ID != got[0].ID {
		t.Fatalf("assigned %v once slot 0 could be written, want the second job on it", got)
	}
}

// A write that fails without landing leaves the job's demand for the next
// free slot in the same pass: one job, slot 0's write fails, slot 1 gets it.
func TestFailedSlotWriteLeavesItsDemand(t *testing.T) {
	e := newEnv(t, config(repoEntry("orca", 0)))
	e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
	e.slots.slotErr = map[int]error{0: errors.New("disk full")}
	res := e.pass()
	v1, _ := e.slots.Read(1)
	if len(res.Errors) != 1 || len(res.Assigned) != 1 || v1.Assignment == nil || v1.Assignment.ID != res.Assigned[0].ID {
		t.Fatalf("errors %v, assigned %v, slot 1 %v: want the one job on slot 1 in the same pass", res.Errors, res.Assigned, v1.Assignment)
	}
}

// A failed slot write never leaves the state file and the slots' files
// disagreeing past the next pass or start, whichever step failed.
func TestFailedSlotWriteLeavesNoMismatch(t *testing.T) {
	t.Run("the file landed though the write failed", func(t *testing.T) {
		e := newEnv(t, config(repoEntry("orca", 0)))
		e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
		e.slots.slotErr = map[int]error{0: errors.New("sync failed")}
		e.slots.landed = true
		if res := e.pass(); len(res.Errors) != 1 || len(res.Assigned) != 0 {
			t.Fatalf("errors %v, assigned %v", res.Errors, res.Assigned)
		}
		// The entry holds the slot, so its turn stays charged.
		if st := e.load(); len(st.Intents) != 0 || st.Entries["orca"].ServedSeq != 1 || !st.Entries["orca"].LastServed.Equal(t0) {
			t.Fatalf("state %+v after a failed write that landed: want no intent and the turn charged", st)
		}
		// The slot's file is the truth: the job has its runner already.
		e.slots.slotErr = nil
		e.clock.advance(15 * time.Second)
		if got := e.pass().Assigned; len(got) != 0 || e.slots.live() != 1 {
			t.Fatalf("assigned %v with the landed file there: the job has two", got)
		}
		// A start finds an untaken file and no intent: withdrawn, and the
		// job assigned once again.
		e.restart(FileStore{Path: e.path})
		if e.slots.live() != 0 {
			t.Fatal("the landed file outlived a start untaken")
		}
		e.clock.advance(15 * time.Second)
		if got := e.pass().Assigned; len(got) != 1 || e.slots.live() != 1 {
			t.Fatalf("assigned %v after the start, want one", got)
		}
	})
	// The landed file is cut's turn and its one slot. Its turn alone sends
	// the next slot to orca: a fresh charge is the newest, so with two
	// slots the cap never decides after a landed write.
	t.Run("a landed file is its entry's turn", func(t *testing.T) {
		e := newEnv(t, config(cutEntry(), repoEntry("orca", 0)))
		e.gh.queue("cut-watch/cut", Run{Private: true}, 2, "cut-mac")
		e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
		e.slots.slotErr = map[int]error{0: errors.New("sync failed")}
		e.slots.landed = true
		res := e.pass()
		if len(res.Assigned) != 1 || res.Assigned[0].Entry != "orca" {
			t.Fatalf("assigned %v, want orca's on slot 1: cut was just served", res.Assigned)
		}
	})
	t.Run("the slot cannot be read back", func(t *testing.T) {
		e := newEnv(t, config(repoEntry("orca", 0)))
		e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
		e.slots.slotErr = map[int]error{0: errors.New("sync failed")}
		e.slots.readErr = errors.New("unreadable")
		res, err := e.s.Pass(context.Background())
		if err == nil || !strings.Contains(err.Error(), "unreadable") || !strings.Contains(err.Error(), "sync failed") {
			t.Fatalf("err %v, want the read's and the write's", err)
		}
		if len(res.Assigned) != 0 {
			t.Fatalf("assigned %v while slot 0's file is unknown", res.Assigned)
		}
		// The scheduler runs on: its next save keeps no intent and no turn.
		e.slots.slotErr, e.slots.readErr, e.slots.readFails = nil, nil, false
		e.gh.cancel("ky1ejs/orca", 1)
		e.clock.advance(15 * time.Second)
		e.pass()
		if st := e.load(); len(st.Intents) != 0 || st.Entries["orca"].ServedSeq != 0 {
			t.Fatalf("state %+v, want no intent and no turn charged", st)
		}
	})
	t.Run("the save after the failed write failed too", func(t *testing.T) {
		e := newEnv(t, config(repoEntry("orca", 0)))
		e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
		e.slots.slotErr = map[int]error{0: errors.New("disk full")}
		e.restart(&undoFailStore{FileStore: FileStore{Path: e.path}})
		if _, err := e.s.Pass(context.Background()); err == nil {
			t.Fatal("a failed save was not returned")
		}
		// The state file still has the intent, the slot no file: a start
		// drops the intent and gives the turn back.
		if st := e.load(); len(st.Intents) != 1 || e.slots.live() != 0 {
			t.Fatalf("intents %v, live %d: not the case under test", st.Intents, e.slots.live())
		}
		e.slots.slotErr = nil
		e.restart(FileStore{Path: e.path})
		if st := e.load(); len(st.Intents) != 0 || st.Entries["orca"].ServedSeq != 0 {
			t.Fatalf("state %+v after the start, want no intent and no turn charged", st)
		}
		e.clock.advance(15 * time.Second)
		if got := e.pass().Assigned; len(got) != 1 {
			t.Fatalf("assigned %v, want one", got)
		}
	})
}

// undoFailStore fails the one save after the first that carries an intent:
// the save that would undo a failed slot write. Later saves work, so a
// pass that went on past the failure would save its state without the
// intent.
type undoFailStore struct {
	FileStore
	intentSaved, failed bool
}

func (s *undoFailStore) Save(st State) error {
	if s.intentSaved && !s.failed {
		s.failed = true
		return errors.New("disk full")
	}
	if len(st.Intents) > 0 {
		s.intentSaved = true
	}
	return s.FileStore.Save(st)
}

// A withdraw or a release that fails changes nothing the scheduler counts:
// the file may still be there, so its runner is still the job's.
func TestFailedWithdrawOrReleaseKeepsTheRunner(t *testing.T) {
	t.Run("withdraw", func(t *testing.T) {
		e := newEnv(t, config(repoEntry("orca", 0)))
		e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
		e.pass()
		e.slots.withdrawErr = errors.New("rename failed")
		e.clock.advance(time.Minute)
		res := e.pass()
		if len(res.Assigned) != 0 || len(res.Errors) == 0 {
			t.Fatalf("assigned %v, errors %v: the job may have two runners", res.Assigned, res.Errors)
		}
	})
	t.Run("release", func(t *testing.T) {
		e := newEnv(t, config(repoEntry("orca", 0)))
		e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
		e.pass()
		e.slots.take(0, "mac-studio-0-a")
		untrusted, _ := e.gh.queue("ky1ejs/orca", Run{Private: true, Event: "issue_comment"}, 1, "orca")
		e.slots.releaseErr = errors.New("write failed")
		e.clock.advance(15 * time.Second)
		if res := e.pass(); len(res.Errors) == 0 {
			t.Fatal("a failed release was not reported")
		}
		e.slots.releaseErr = nil
		e.gh.cancel("ky1ejs/orca", untrusted)
		e.clock.advance(15 * time.Second)
		if got := e.pass().Assigned; len(got) != 0 {
			t.Fatalf("assigned %v: the runner never told to release was not counted", got)
		}
	})
}

func TestCleanupDetails(t *testing.T) {
	bothWays(t, func(t *testing.T, newEnv func(*testing.T, Config) *env) {
		t.Run("a target shared by two entries is listed once", func(t *testing.T) {
			sibling := cutEntry()
			sibling.Name, sibling.Repo, sibling.Label = "cut-web", "cut-web", "cut-web"
			e := newEnv(t, config(cutEntry(), sibling))
			e.pass()
			if e.gh.runnersCalls != 1 {
				t.Fatalf("listed the runner group %d times", e.gh.runnersCalls)
			}
		})
		t.Run("a runner exactly 10 minutes old is kept", func(t *testing.T) {
			e := newEnv(t, config(cutEntry()))
			stamp := e.clock.Now().In(time.Local).Add(-orphanMinAge).Format(runnerTimeFmt)
			e.gh.runners[cutEntry().target()] = []Runner{{ID: 1, Name: "mac-studio-0-" + stamp}}
			e.pass()
			if len(e.gh.deleted) != 0 {
				t.Fatalf("deleted %v: not over 10 minutes old", e.gh.deleted)
			}
		})
	})
}

func TestRateDetails(t *testing.T) {
	bothWays(t, func(t *testing.T, newEnv func(*testing.T, Config) *env) {
		t.Run("a page without rate headers keeps the known rate", func(t *testing.T) {
			e := newEnv(t, config(cutEntry()))
			e.gh.rate = Rate{Remaining: 1000, Limit: 5000}
			if got := e.pass().Interval; got != 30*time.Second {
				t.Fatalf("interval %v, want 30s, doubled", got)
			}
			e.gh.rate = Rate{}
			e.clock.advance(30 * time.Second)
			if got := e.pass().Interval; got != 30*time.Second {
				t.Fatalf("interval %v after a page with no rate: the known rate was lost", got)
			}
		})
		t.Run("a short rate-limit wait is not stretched by the poll backoff", func(t *testing.T) {
			e := newEnv(t, config(cutEntry()))
			e.gh.failNext("cut-watch/cut", &RateLimitError{Until: t0.Add(5 * time.Second)})
			e.pass()
			e.clock.advance(15 * time.Second)
			e.pass()
			if n := len(e.gh.queuedCalls("cut-watch/cut")); n != 2 {
				t.Fatalf("polled %d times; the reset had passed", n)
			}
			if st := e.load().Entries["cut"]; st.PollFailures != 0 {
				t.Fatalf("a rate limit counted as a poll failure: %+v", st)
			}
		})
		t.Run("a rate limit on the fork-approval read stops the installation", func(t *testing.T) {
			public := repoEntry("pr-bar", 0)
			public.Public, public.AllowPublicRepositories = true, true
			e := newEnv(t, config(public, repoEntry("orca", 0)))
			e.gh.forkErr = &RateLimitError{Until: t0.Add(time.Hour)}
			e.gh.queue("ky1ejs/pr-bar", Run{}, 1, "pr-bar")
			e.pass()
			if n := len(e.gh.queuedCalls("ky1ejs/orca")); n != 0 || e.gh.trustCalls != 1 {
				t.Fatalf("after a rate-limited fork read: orca polled %d times, %d trust reads", n, e.gh.trustCalls)
			}
		})
		t.Run("a rate limit on the membership read stops the installation", func(t *testing.T) {
			public := repoEntry("pr-bar", 0)
			public.Public, public.AllowPublicRepositories = true, true
			e := newEnv(t, config(public, repoEntry("orca", 0)))
			e.gh.forkPolicy["ky1ejs/pr-bar"] = requiredForkApproval
			e.gh.memberErr = &RateLimitError{Until: t0.Add(time.Hour)}
			e.gh.queue("ky1ejs/pr-bar", Run{Actor: "outsider", TriggeringActor: "outsider"}, 1, "pr-bar")
			e.gh.queue("ky1ejs/pr-bar", Run{Actor: "other", TriggeringActor: "other"}, 1, "pr-bar")
			e.pass()
			if n := len(e.gh.queuedCalls("ky1ejs/orca")); n != 0 || e.gh.trustCalls != 3 {
				t.Fatalf("after a rate-limited membership read: orca polled %d times, %d trust reads, want 0 and 3", n, e.gh.trustCalls)
			}
		})
	})
}

func TestPollDetails(t *testing.T) {
	bothWays(t, func(t *testing.T, newEnv func(*testing.T, Config) *env) {
		t.Run("a run in both lists counts once", func(t *testing.T) {
			e := newEnv(t, config(repoEntry("orca", 0)))
			e.gh.dupRuns = true
			e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
			if got := e.pass().Assigned; len(got) != 1 {
				t.Fatalf("assigned %v for one job", got)
			}
		})
		t.Run("an actor is read once a pass, whatever the case of the login", func(t *testing.T) {
			public := repoEntry("pr-bar", 0)
			public.Public, public.AllowPublicRepositories = true, true
			e := newEnv(t, config(public))
			e.gh.forkPolicy["ky1ejs/pr-bar"] = requiredForkApproval
			e.gh.perms["ky1ejs/pr-bar\x00kyle"] = "admin"
			e.gh.queue("ky1ejs/pr-bar", Run{Actor: "kyle", TriggeringActor: "kyle"}, 1, "pr-bar")
			e.gh.queue("ky1ejs/pr-bar", Run{Actor: "Kyle", TriggeringActor: "KYLE"}, 1, "pr-bar")
			if got := e.pass().Assigned; len(got) != 2 || e.gh.trustCalls != 2 {
				t.Fatalf("assigned %v with %d trust reads, want 2 and 2", got, e.gh.trustCalls)
			}
		})
		t.Run("membership reads count in R", func(t *testing.T) {
			public := repoEntry("pr-bar", 0)
			public.Public, public.AllowPublicRepositories = true, true
			e := newEnv(t, config(public))
			e.gh.forkPolicy["ky1ejs/pr-bar"] = requiredForkApproval
			for i := range 10 {
				user := fmt.Sprintf("member%d", i)
				e.gh.members["ky1ejs\x00"+user] = true
				e.gh.queue("ky1ejs/pr-bar", Run{Actor: user, TriggeringActor: user}, 1, "pr-bar")
			}
			// R = 10 jobs lists + 1 fork-approval read + 10 permission reads +
			// 10 membership reads.
			if got := e.pass().Interval; got != 50*time.Second {
				t.Fatalf("interval %v, want 50s: ceil(1.5 * (2 + 31))", got)
			}
		})
	})
}
