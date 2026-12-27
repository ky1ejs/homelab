// Package scheduler decides which repository each of the Mac Studio's CI
// slots serves next. It is the core of mac/ci/DESIGN.md section 7: it polls
// the configured repositories for queued jobs it may serve (section 3),
// counts demand rather than tying runners to jobs (section 4), refuses
// untrusted runs (section 6), shares the slots fairly (section 7), and
// keeps its state across restarts.
//
// GitHub, the slots' files and the clock are passed in, so every rule here
// is tested against fakes without the network or a sleep. The real ones
// are beside it: keyholder.go asks the key holder, which alone talks to
// GitHub (DESIGN.md section 1), files.go is the slots' file
// protocol, vms.go the start's cleanup of VMs no slot owns, and run.go the
// loop. cmd/ci-scheduler is the program, which mac/ci/default.nix runs as
// worker's launchd agent dev.kylejs.ci-scheduler, the only way a slot
// gets a job (DESIGN.md section 11). health.go is what it tells
// mac/ci/heartbeat after each pass.
//
// What it never does: boot a VM, register a runner (the slot's runner does
// that, from the assignment), remove a runner or a VM a slot owns, or hold
// the App's key or a token (section 1: the key holder, Orca HOMELAB-D9).
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"
)

// The record's numbers (section 7, and section 3 for the interval).
const (
	pollBackoffBase = 30 * time.Second
	pollBackoffMax  = 15 * time.Minute
	regBackoffBase  = 2 * time.Minute
	regBackoffMax   = 30 * time.Minute

	// An assign- file the runner has not taken in this long is withdrawn
	// and its demand counted again (step 3).
	untakenLimit = 60 * time.Second

	// Registered runners above demand for this many polls in a row are
	// released (section 4).
	surplusPolls = 2

	cleanupEvery  = 10 * time.Minute
	orphanMinAge  = 10 * time.Minute
	runnerPrefix  = "mac-studio-"
	runnerTimeFmt = "20060102150405" // mac/ci/runner: date +%Y%m%d%H%M%S

	minInterval = 15 * time.Second
)

// Deps are the scheduler's outside world.
type Deps struct {
	GitHub  GitHub
	Remover Remover
	Slots   Slots
	Store   Store
	Now     func() time.Time
	Log     *slog.Logger
	// Health, if set, is where Serve writes scheduler.health after each
	// pass (health.go).
	Health HealthWriter
	// Queue, if set, is where Serve writes scheduler.queue after each
	// pass (queue.go).
	Queue QueueWriter
	// Running, if set, is where Serve writes scheduler.running after each
	// pass (running.go).
	Running RunningWriter
}

// Scheduler is not safe for concurrent use: one loop calls Pass.
type Scheduler struct {
	cfg Config
	d   Deps
	st  State

	caches map[string]*pollCache
	inst   map[Installation]*instState
	// held is what each entry's hold file is known to be, "on" or "off";
	// an entry not in it is unknown, as every entry is after a start.
	held    map[string]string
	surplus map[string]int
	// released are assignments asked to release; they no longer count as
	// supply for their entry's demand.
	released map[string]bool
	// failed and worked are assignments whose failed or working
	// registration has been counted.
	failed      map[string]bool
	worked      map[string]bool
	lastCleanup time.Time
}

type pollCache struct {
	runsETag map[string]string
	runs     map[string][]Run
	jobsETag map[int64]string
	jobs     map[int64][]Job
}

type instState struct {
	retryAt time.Time
	rate    Rate
}

// Result is what one pass did.
type Result struct {
	// Interval is how long to wait before the next pass (section 3).
	Interval time.Duration
	Assigned []Assignment
	// Polled are the entries whose poll succeeded this pass.
	Polled []string
	// Wanting are the polled entries on hold, and those with more trusted
	// queued jobs on their label than runners of theirs waiting for one,
	// whether or not a backoff or another entry kept a slot from them.
	// Serve times how long each stays here (health.go).
	Wanting []string
	// Queues are the polled entries' queued jobs: the count and the
	// oldest's creation time of those the demand count counts (queue.go).
	Queues map[string]Queue
	// Running is each slot the pass saw, counted from 1: the job its
	// runner holds, or nil when it holds none. A slot whose entry was not
	// polled this pass is not in it (running.go).
	Running map[int]*Running
	// Errors are what failed this pass without ending it: polls, hold,
	// withdraw, release and slot writes, and cleanup's reads and
	// deletions, each naming its entry or slot. Pass says what follows
	// each.
	Errors []error
}

// New validates the config, reads the state back, and reconciles it with
// the slots: an assign- file the runner never took is withdrawn and its
// demand counted again (section 7, "State"), and an assigned- file the
// runner took is kept, so its job is neither lost nor doubled.
//
// It also reads back each installation's rate-limit wait, so a restart
// sends nothing to an installation before its reset.
//
// Hold and release files of configured entries are kept (section 7 step
// 5). An entry's first poll after a start can wait out a saved backoff of
// up to 15 minutes, and a runner booting meanwhile checks for the hold
// just before it registers (section 6). So every entry's hold starts
// unknown: its hold file stays as it was until the entry's first
// successful poll writes or removes it. A hold file that names no
// configured entry's repository is never polled again, so it is removed
// here; no assignment can name that repository. A release- file
// names one assignment and is deleted by the runner when its run ends, or
// by Assign before the slot's next assignment, so keeping it releases
// nothing the scheduler had not already released. Both readings serve
// fewer jobs than clearing.
func New(cfg Config, d Deps) (*Scheduler, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	st, err := d.Store.Load()
	if err != nil {
		return nil, fmt.Errorf("reading the state: %w", err)
	}
	if st.Entries == nil {
		st.Entries = map[string]EntryState{}
	}
	s := &Scheduler{
		cfg:      cfg,
		d:        d,
		st:       st,
		caches:   map[string]*pollCache{},
		inst:     map[Installation]*instState{},
		held:     map[string]string{},
		surplus:  map[string]int{},
		released: map[string]bool{},
		failed:   map[string]bool{},
		worked:   map[string]bool{},
	}
	for _, rl := range st.RateLimits {
		s.limit(Installation{App: rl.App, Owner: rl.Owner}, rl.Until)
	}
	holds, err := d.Slots.Holds()
	if err != nil {
		return nil, fmt.Errorf("listing the hold files: %w", err)
	}
	for _, repo := range holds {
		configured := slices.ContainsFunc(cfg.Entries, func(e Entry) bool { return e.repo().Is(repo.String()) })
		if configured {
			continue
		}
		if err := d.Slots.SetHold(repo, false); err != nil {
			return nil, fmt.Errorf("removing the hold of %s, which no entry names: %w", repo, err)
		}
		d.Log.Info("removed the hold of a repository no entry names", "repo", repo.String())
	}
	for slot := range cfg.Slots {
		v, err := d.Slots.Read(slot)
		if err != nil {
			return nil, fmt.Errorf("slot %d: %w", slot, err)
		}
		intent, hadIntent := st.Intents[slot]
		kept := false
		if a := v.Assignment; a != nil {
			kept = v.Taken
			if !v.Taken {
				withdrawn, err := d.Slots.Withdraw(slot, a.ID)
				if err != nil {
					return nil, fmt.Errorf("slot %d: withdrawing %s: %w", slot, a.ID, err)
				}
				kept = !withdrawn
				if withdrawn {
					d.Log.Info("withdrew an assignment left from before the restart", "slot", slot, "assignment", a.ID)
				}
			}
			if kept {
				// Whether it registered before the restart is unknown, so it
				// never resets a backoff the state carried across: the reading
				// that serves fewer jobs. For the same reason a slot still
				// failed at start is counted again, whether or not it was
				// counted before the stop.
				s.worked[a.ID] = true
			}
			if kept && hadIntent && a.ID == intent.Assignment.ID {
				d.Log.Info("kept an assignment the runner took before the restart", "slot", slot, "assignment", a.ID)
			}
		}
		// An intent whose assignment did not survive gives its entry back
		// the turn it was charged.
		if hadIntent && !(kept && v.Assignment.ID == intent.Assignment.ID) {
			name := intent.Assignment.Entry
			es := s.st.Entries[name]
			es.LastServed, es.ServedSeq = intent.Prev.LastServed, intent.Prev.ServedSeq
			s.st.Entries[name] = es
			d.Log.Info("dropped an assignment saved but not handed over", "slot", slot, "assignment", intent.Assignment.ID)
		}
	}
	s.st.Intents = nil
	if err := d.Store.Save(s.st); err != nil {
		return nil, fmt.Errorf("saving the state: %w", err)
	}
	return s, nil
}

// entryPoll is one entry's answer for this pass.
type entryPoll struct {
	queued []Job           // queued jobs on the entry's label, trusted
	hold   string          // why the entry is on hold, or ""
	taken  map[string]bool // runner names that have a job
	// running is the run of each runner name that has a job (running.go).
	running map[string]Run
	calls   int // jobs lists and trust checks: the interval's R
}

// Pass polls every entry that is due, hands free slots out, then cleans up
// when cleanup is due. It returns an error only when it cannot read the
// slots or save its state, and then at once, with Result as far as it got
// and Interval zero: the caller waits its own way. Anything else that fails
// is reported in Result.Errors and the pass goes on: a failed poll backs
// that entry off; a failed hold, withdraw or release file changes nothing
// the scheduler counts, so the step comes up again in a later pass; a
// failed slot write gives the entry its turn back and leaves its demand
// for the next free slot, this pass or the next, unless its file landed
// anyway, which counts as written (assign has the details); and a failed
// cleanup read or deletion waits for the next cleanup.
func (s *Scheduler) Pass(ctx context.Context) (Result, error) {
	now := s.d.Now()
	var res Result

	views := make([]SlotView, s.cfg.Slots)
	for i := range views {
		v, err := s.d.Slots.Read(i)
		if err != nil {
			return res, fmt.Errorf("slot %d: %w", i, err)
		}
		views[i] = v
	}

	polls := map[string]*entryPoll{}
	calls := map[Installation]int{}
	trust := newTrustChecks()
	for _, e := range s.cfg.Entries {
		in := e.installation()
		es := s.st.Entries[e.Name]
		if now.Before(s.instState(in).retryAt) || now.Before(es.PollRetryAt) {
			continue
		}
		p, err := s.poll(ctx, e, trust)
		// A rate limit met in the trust test stops the installation too.
		for limited, until := range trust.limited {
			s.limit(limited, until)
		}
		if err != nil {
			if !s.limitOn(in, err) {
				es.PollFailures++
				es.PollRetryAt = now.Add(backoff(pollBackoffBase, pollBackoffMax, es.PollFailures))
			}
			s.st.Entries[e.Name] = es
			res.Errors = append(res.Errors, fmt.Errorf("%s: %w", e.Name, err))
			s.d.Log.Warn("poll failed", "entry", e.Name, "err", err)
			continue
		}
		es.PollFailures, es.PollRetryAt = 0, time.Time{}
		s.st.Entries[e.Name] = es
		res.Polled = append(res.Polled, e.Name)
		q := Queue{Polled: now, Jobs: len(p.queued)}
		if len(p.queued) > 0 {
			q.Oldest = p.queued[0].CreatedAt
		}
		if res.Queues == nil {
			res.Queues = map[string]Queue{}
		}
		res.Queues[e.Name] = q
		calls[in] += p.calls
		polls[e.Name] = p
	}
	// Saved with the next save, the intent's included.
	s.keepRateLimits(now)

	res.Running = running(views, polls, s.cfg.Entries, now)

	// Each slot's assignment, by entry, and what has become of it.
	occupied := map[string]int{}
	supply := map[string][]int{} // slots whose runner waits for a job
	live := map[string]bool{}
	var worked, failed []*Assignment
	for i, v := range views {
		a := v.Assignment
		if a == nil {
			continue
		}
		live[a.ID] = true
		occupied[a.Entry]++
		p := polls[a.Entry]
		switch {
		case v.Phase == PhaseFailed:
			if !s.failed[a.ID] {
				s.failed[a.ID] = true
				failed = append(failed, a)
				s.d.Log.Warn("a slot failed a registration", "slot", i, "entry", a.Entry)
			}
		case !v.Taken && (v.Drain || now.Sub(a.Written) >= untakenLimit) && s.withdraw(i, a, &res):
			// Untaken too long, or the slot is draining: withdrawn, and its
			// demand counted again. If the runner took it first, it falls
			// through and counts as the slot's runner.
		case p == nil:
			// Not polled this pass: what it holds is unknown, so it is
			// neither released nor counted.
		case a.RunnerName != "" && p.taken[a.RunnerName]:
			if !s.worked[a.ID] {
				s.worked[a.ID] = true
				worked = append(worked, a)
			}
		case !s.released[a.ID]:
			supply[a.Entry] = append(supply[a.Entry], i)
		}
	}
	// A registration that worked resets its entry's backoff, and one that
	// failed backs it off (section 7, "Backoff"). Each counts once, when it
	// is first seen, so a runner busy for an hour does not wipe a failure
	// on the other slot; and successes go first, so a failure seen in the
	// same pass stands.
	for _, a := range worked {
		es := s.st.Entries[a.Entry]
		es.RegFailures, es.RegRetryAt = 0, time.Time{}
		s.st.Entries[a.Entry] = es
	}
	for _, a := range failed {
		es := s.st.Entries[a.Entry]
		es.RegFailures++
		es.RegRetryAt = now.Add(backoff(regBackoffBase, regBackoffMax, es.RegFailures))
		s.st.Entries[a.Entry] = es
	}
	for _, seen := range []map[string]bool{s.released, s.failed, s.worked} {
		for id := range seen {
			if !live[id] {
				delete(seen, id)
			}
		}
	}

	// Holds and surplus, then demand.
	demand := map[string]int{}
	oldest := map[string]time.Time{}
	for _, e := range s.cfg.Entries {
		p := polls[e.Name]
		if p == nil {
			continue
		}
		if p.hold != "" {
			// A held entry's queued jobs wait for no runner, so it wants
			// one: for Cut, a hold that lasts takes the Mac CI check
			// down and its jobs go to GitHub's runners (health.go).
			res.Wanting = append(res.Wanting, e.Name)
			if s.held[e.Name] != "on" {
				s.d.Log.Warn("entry on hold", "entry", e.Name, "why", p.hold)
				if err := s.d.Slots.SetHold(e.repo(), true); err != nil {
					res.Errors = append(res.Errors, fmt.Errorf("%s: hold: %w", e.Name, err))
				} else {
					s.held[e.Name] = "on"
				}
			}
			// Release every idle runner at once, without waiting for
			// section 4's two polls (section 6).
			for _, i := range supply[e.Name] {
				s.release(i, views[i], &res)
			}
			s.surplus[e.Name] = 0
			continue
		}
		if s.held[e.Name] != "off" {
			if err := s.d.Slots.SetHold(e.repo(), false); err != nil {
				res.Errors = append(res.Errors, fmt.Errorf("%s: hold: %w", e.Name, err))
			} else {
				s.held[e.Name] = "off"
			}
		}
		waiting := supply[e.Name]
		if len(waiting) > len(p.queued) {
			s.surplus[e.Name]++
			if s.surplus[e.Name] >= surplusPolls {
				// Untaken assignments go first, then the newest runners.
				slices.SortStableFunc(waiting, func(x, y int) int {
					if views[x].Taken != views[y].Taken {
						if !views[x].Taken {
							return -1
						}
						return 1
					}
					return views[y].Assignment.Written.Compare(views[x].Assignment.Written)
				})
				for _, i := range waiting[:len(waiting)-len(p.queued)] {
					s.release(i, views[i], &res)
				}
				s.surplus[e.Name] = 0
			}
			continue
		}
		s.surplus[e.Name] = 0
		if len(p.queued) > len(waiting) {
			res.Wanting = append(res.Wanting, e.Name)
		}
		if now.Before(s.st.Entries[e.Name].RegRetryAt) {
			continue
		}
		if d := len(p.queued) - len(waiting); d > 0 {
			demand[e.Name] = d
			oldest[e.Name] = p.queued[0].CreatedAt
		}
	}

	// Free slots, lowest first, each to the entry fairness picks.
	for i, v := range views {
		if v.Phase != PhaseIdle || v.Drain || v.Assignment != nil {
			continue
		}
		e, ok := s.pick(demand, occupied, oldest)
		if !ok {
			break
		}
		a, written, writeErr, err := s.assign(i, e, now)
		if err != nil {
			return res, err
		}
		if writeErr != nil {
			res.Errors = append(res.Errors, fmt.Errorf("%s: %w", e.Name, writeErr))
			s.d.Log.Warn("slot write failed", "slot", i, "entry", e.Name, "err", writeErr, "landed", written)
		} else {
			res.Assigned = append(res.Assigned, a)
		}
		// A failed write leaves the entry its demand, so the next free slot
		// may serve it, unless its file landed after all: then it counts as
		// written, or the job would get a second runner.
		if written {
			demand[e.Name]--
			occupied[e.Name]++
		}
	}

	if now.Sub(s.lastCleanup) >= cleanupEvery {
		s.cleanup(ctx, views, now, &res)
		s.lastCleanup = now
		s.keepRateLimits(now)
	}

	res.Interval = s.interval(calls)
	if err := s.d.Store.Save(s.st); err != nil {
		return res, fmt.Errorf("saving the state: %w", err)
	}
	return res, nil
}

func (s *Scheduler) instState(in Installation) *instState {
	st := s.inst[in]
	if st == nil {
		st = &instState{}
		s.inst[in] = st
	}
	return st
}

// limit sends nothing more to the installation until the reset (section 3).
func (s *Scheduler) limit(in Installation, until time.Time) {
	st := s.instState(in)
	if until.After(st.retryAt) {
		st.retryAt = until
	}
}

// keepRateLimits copies the waits not yet over into the state, in a fixed
// order, for the next save.
func (s *Scheduler) keepRateLimits(now time.Time) {
	s.st.RateLimits = nil
	for in, st := range s.inst {
		if now.Before(st.retryAt) {
			s.st.RateLimits = append(s.st.RateLimits, RateLimit{App: in.App, Owner: in.Owner, Until: st.retryAt})
		}
	}
	slices.SortFunc(s.st.RateLimits, func(a, b RateLimit) int {
		return strings.Compare(a.App+"\x00"+a.Owner, b.App+"\x00"+b.Owner)
	})
}

func (s *Scheduler) noteRate(in Installation, r Rate) {
	if r.Limit > 0 {
		s.instState(in).rate = r
	}
}

// poll lists the entry's queued and in-progress runs and their jobs, with
// ETags, tests each queued job a runner of the entry could be given, and
// counts those that match the entry's label (sections 3, 4 and 6).
func (s *Scheduler) poll(ctx context.Context, e Entry, trust *trustChecks) (*entryPoll, error) {
	in, repo := e.installation(), e.repo()
	c := s.caches[e.Name]
	if c == nil {
		c = &pollCache{runsETag: map[string]string{}, runs: map[string][]Run{}, jobsETag: map[int64]string{}, jobs: map[int64][]Job{}}
		s.caches[e.Name] = c
	}
	var runs []Run
	seen := map[int64]bool{}
	for _, status := range []string{StatusQueued, StatusInProgress} {
		page, err := s.d.GitHub.ListRuns(ctx, in, repo, status, c.runsETag[status])
		if err != nil {
			return nil, err
		}
		s.noteRate(in, page.Rate)
		if !page.NotModified {
			c.runs[status], c.runsETag[status] = page.Items, page.ETag
		}
		for _, r := range c.runs[status] {
			if !seen[r.ID] {
				seen[r.ID] = true
				runs = append(runs, r)
			}
		}
	}
	p := &entryPoll{taken: map[string]bool{}, running: map[string]Run{}}
	type candidate struct {
		job Job
		run Run
	}
	var cands []candidate
	for _, r := range runs {
		page, err := s.d.GitHub.ListJobs(ctx, in, repo, r.ID, c.jobsETag[r.ID])
		if err != nil {
			return nil, err
		}
		p.calls++
		s.noteRate(in, page.Rate)
		if !page.NotModified {
			c.jobs[r.ID], c.jobsETag[r.ID] = page.Items, page.ETag
		}
		for _, j := range c.jobs[r.ID] {
			if j.RunnerName != "" {
				// A runner has it, whatever the status says.
				p.taken[j.RunnerName] = true
				if j.Status == StatusInProgress {
					p.running[j.RunnerName] = r
				}
				continue
			}
			// Tested: every job the entry's runner could be given. Counted:
			// only those of them that match.
			if j.Status == StatusQueued && reachable(e, j.Labels) {
				cands = append(cands, candidate{j, r})
			}
		}
	}
	for id := range c.jobs {
		if !seen[id] {
			delete(c.jobs, id)
			delete(c.jobsETag, id)
		}
	}
	before := trust.calls
	for _, cd := range cands {
		if why := trust.trusted(ctx, s.d.GitHub, e, cd.run); why != "" {
			if p.hold == "" {
				p.hold = why
			}
			continue
		}
		if matches(e, cd.job.Labels) {
			p.queued = append(p.queued, cd.job)
		}
	}
	p.calls += trust.calls - before
	// Inside an entry, jobs go oldest first (section 7).
	slices.SortStableFunc(p.queued, func(a, b Job) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return p, nil
}

// matches is true when a runner with only the entry's label could take the
// job: GitHub gives a job to a runner that has all of its labels (section
// 4). Whether a JIT runner also carries the default labels (self-hosted,
// macOS, ARM64) is unverified, so a job that names one of those is not
// counted: the reading that serves fewer jobs. It decides what is demand;
// reachable decides what the trust test sees.
func matches(e Entry, labels []string) bool {
	if len(labels) == 0 {
		return false
	}
	for _, l := range labels {
		if !strings.EqualFold(l, e.Label) {
			return false
		}
	}
	return true
}

// defaultLabels are the labels GitHub gives a self-hosted runner besides
// its own: self-hosted, its system and its architecture, the Studio's
// macOS and ARM64 (section 4).
var defaultLabels = []string{"self-hosted", "macOS", "ARM64"}

// reachable is true when a runner registered for the entry could be given
// the job: every label of the job is the entry's or a default label,
// compared without case, as GitHub compares them. Section 4 leaves
// unverified whether a JIT runner carries the default labels, so this
// takes the cautious reading and assumes it does, the reverse of matches:
// here a wrong guess would let an untrusted job onto a runner registered
// for a trusted one, so the trust test sees every job either reading lets
// the runner take. A job with no labels at all is reachable too: a runner
// has every label of an empty list. Wider than matches on purpose, and
// only for the trust test: a reachable job that does not match starts a
// hold if its run fails the test, and is never demand.
func reachable(e Entry, labels []string) bool {
	for _, l := range labels {
		if strings.EqualFold(l, e.Label) {
			continue
		}
		if !slices.ContainsFunc(defaultLabels, func(d string) bool { return strings.EqualFold(l, d) }) {
			return false
		}
	}
	return true
}

// pick chooses the entry a free slot serves (section 7, "Fairness"): among
// entries with demand and under their cap, the one that has waited longest
// since it was last served, by the order of assignments; then the higher priority; then the oldest
// queued job; then the name, so the choice never depends on map order. An
// entry's cap is its maxSlots while another entry has demand, and every
// slot when it is alone.
func (s *Scheduler) pick(demand, occupied map[string]int, oldest map[string]time.Time) (Entry, bool) {
	var best Entry
	found := false
	for _, e := range s.cfg.Entries {
		if demand[e.Name] <= 0 {
			continue
		}
		others := false
		for name, d := range demand {
			if name != e.Name && d > 0 {
				others = true
			}
		}
		limit := s.cfg.Slots
		if others {
			limit = s.cfg.maxSlots(e)
		}
		if occupied[e.Name] >= limit {
			continue
		}
		if !found || s.before(e, best, oldest) {
			best, found = e, true
		}
	}
	return best, found
}

func (s *Scheduler) before(a, b Entry, oldest map[string]time.Time) bool {
	if sa, sb := s.st.Entries[a.Name].ServedSeq, s.st.Entries[b.Name].ServedSeq; sa != sb {
		return sa < sb
	}
	if a.Priority != b.Priority {
		return a.Priority > b.Priority
	}
	if oa, ob := oldest[a.Name], oldest[b.Name]; !oa.Equal(ob) {
		return oa.Before(ob)
	}
	return a.Name < b.Name
}

// assign saves the intent, writes the slot's file, then saves again
// without the intent (state.go has why). written says the slot now holds a
// file, so it counts against the entry's demand and cap.
//
// A failed first save, the one that records the intent, writes nothing to
// the slot and is undone in memory: the intent dropped and the entry's
// turn given back, so no later save records an assignment the slots never
// got. Whether the failed save reached the disk does not matter: a start
// drops an intent whose slot has no file (New), and the next save that
// works replaces it.
//
// writeErr is a failed write of the slot's file. assign then reads the
// slot back, and decides by what it reads:
//   - no file there: the state is saved as if the write was never tried,
//     no intent and the entry's turn given back;
//   - a file there, though the write failed (a failed sync, say): it counts
//     as written and the turn stays charged, since the entry holds the
//     slot, but no intent is kept either. The next pass reads that file
//     like any other, so the job has that runner and no second, and a
//     start withdraws it untaken;
//   - the slot cannot be read back: undone as if no file were there, in
//     memory only, the turn given back, and nothing saved; err ends the
//     pass, and the next pass reads the slot.
//
// Either way the state file never records an assignment the slots lack.
//
// err is a failed save, the undoing one included, or a slot that cannot be
// read back: Pass ends on it.
func (s *Scheduler) assign(slot int, e Entry, now time.Time) (a Assignment, written bool, writeErr, err error) {
	s.st.Seq++
	a = Assignment{
		ID:      fmt.Sprintf("%s-%d", e.Name, s.st.Seq),
		Entry:   e.Name,
		Owner:   e.Owner,
		Repo:    e.Repo,
		Scope:   e.Scope,
		Group:   e.Group,
		Labels:  []string{e.Label},
		Profile: e.Profile,
		Docker:  e.Docker,
		Written: now,
	}
	es := s.st.Entries[e.Name]
	if s.st.Intents == nil {
		s.st.Intents = map[int]Intent{}
	}
	s.st.Intents[slot] = Intent{Assignment: a, Prev: es}
	es.LastServed, es.ServedSeq = now, s.st.Seq
	s.st.Entries[e.Name] = es
	if err := s.d.Store.Save(s.st); err != nil {
		prev := s.st.Intents[slot].Prev
		es.LastServed, es.ServedSeq = prev.LastServed, prev.ServedSeq
		s.st.Entries[e.Name] = es
		delete(s.st.Intents, slot)
		return a, false, nil, fmt.Errorf("saving the assignment before writing it: %w", err)
	}
	if werr := s.d.Slots.Assign(slot, a); werr != nil {
		writeErr = fmt.Errorf("slot %d: writing the assignment: %w", slot, werr)
		// A slot that cannot be read back is undone as one with no file, in
		// memory only, then ends the pass: the next pass reads the slot.
		v, rerr := s.d.Slots.Read(slot)
		written = rerr == nil && v.Assignment != nil
		if !written {
			prev := s.st.Intents[slot].Prev
			es.LastServed, es.ServedSeq = prev.LastServed, prev.ServedSeq
			s.st.Entries[e.Name] = es
		}
		delete(s.st.Intents, slot)
		if rerr != nil {
			return a, false, writeErr, fmt.Errorf("slot %d: reading it back after a failed write: %w", slot, errors.Join(writeErr, rerr))
		}
		if err := s.d.Store.Save(s.st); err != nil {
			return a, written, writeErr, fmt.Errorf("saving the state after a failed slot write: %w", errors.Join(writeErr, err))
		}
		return a, written, writeErr, nil
	}
	delete(s.st.Intents, slot)
	if err := s.d.Store.Save(s.st); err != nil {
		return a, true, nil, fmt.Errorf("saving the assignment after writing it: %w", err)
	}
	s.d.Log.Info("assigned", "slot", slot, "entry", e.Name, "assignment", a.ID)
	return a, true, nil, nil
}

// withdraw returns true when the assign- file is gone; false when the
// runner took it first, or the rename failed and the file may still be there.
func (s *Scheduler) withdraw(slot int, a *Assignment, res *Result) bool {
	ok, err := s.d.Slots.Withdraw(slot, a.ID)
	if err != nil {
		res.Errors = append(res.Errors, fmt.Errorf("slot %d: withdrawing %s: %w", slot, a.ID, err))
		return false
	}
	if ok {
		s.d.Log.Info("withdrew", "slot", slot, "assignment", a.ID)
	}
	return ok
}

// release ends an assignment whose demand went away: withdrawn if the
// runner has not taken it, otherwise a release- file the runner obeys once
// GitHub says its runner is not busy (section 7, step 4).
func (s *Scheduler) release(slot int, v SlotView, res *Result) {
	a := v.Assignment
	if !v.Taken && s.withdraw(slot, a, res) {
		return
	}
	// Taken, or taken while we tried to withdraw it: the runner obeys a
	// release that names its assignment, and ignores one that does not.
	if err := s.d.Slots.Release(slot, a.ID); err != nil {
		res.Errors = append(res.Errors, fmt.Errorf("slot %d: releasing %s: %w", slot, a.ID, err))
		return
	}
	s.released[a.ID] = true
	s.d.Log.Info("released", "slot", slot, "assignment", a.ID)
}

// cleanup deletes runners the Studio registered and nothing owns any more:
// named mac-studio-, offline, not busy, named in no assignment, and over 10
// minutes old by their name (section 7, "Cleanup").
func (s *Scheduler) cleanup(ctx context.Context, views []SlotView, now time.Time, res *Result) {
	named := map[string]bool{}
	for _, v := range views {
		if v.Assignment != nil && v.Assignment.RunnerName != "" {
			named[v.Assignment.RunnerName] = true
		}
	}
	done := map[Target]bool{}
	for _, e := range s.cfg.Entries {
		t, in := e.target(), e.installation()
		if done[t] || now.Before(s.instState(in).retryAt) {
			continue
		}
		done[t] = true
		runners, err := s.d.GitHub.ListRunners(ctx, in, t)
		if err != nil {
			s.limitOn(in, err)
			res.Errors = append(res.Errors, fmt.Errorf("%s: listing runners: %w", e.Name, err))
			continue
		}
		for _, r := range runners {
			if r.Online || r.Busy || named[r.Name] {
				continue
			}
			born, ok := runnerBorn(r.Name)
			if !ok || now.Sub(born) <= orphanMinAge {
				continue
			}
			if err := s.d.Remover.DeleteRunner(ctx, in, t, r.ID); err != nil {
				res.Errors = append(res.Errors, fmt.Errorf("%s: deleting runner %s: %w", e.Name, r.Name, err))
				if s.limitOn(in, err) {
					break
				}
				continue
			}
			s.d.Log.Info("deleted an orphaned runner", "entry", e.Name, "runner", r.Name)
		}
	}
}

// limitOn applies a rate limit, if err is one, and says whether it was.
func (s *Scheduler) limitOn(in Installation, err error) bool {
	var rl *RateLimitError
	if errors.As(err, &rl) {
		s.limit(in, rl.Until)
		return true
	}
	return false
}

// runnerBorn reads the time from mac/ci/runner's names,
// mac-studio-<slot>-<YYYYmmddHHMMSS>, in the Mac's local time as `date`
// writes it. A name it cannot read is never deleted.
func runnerBorn(name string) (time.Time, bool) {
	rest, ok := strings.CutPrefix(name, runnerPrefix)
	if !ok {
		return time.Time{}, false
	}
	_, stamp, ok := strings.Cut(rest, "-")
	if !ok {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(runnerTimeFmt, stamp, time.Local)
	return t, err == nil
}

// interval is section 3's: per installation, max(15, ceil(1.5 * (2N + R)))
// seconds for N entries and R jobs lists and trust checks, doubled while
// fewer than a quarter of its requests remain; the longest of them.
func (s *Scheduler) interval(calls map[Installation]int) time.Duration {
	n := map[Installation]int{}
	for _, e := range s.cfg.Entries {
		n[e.installation()]++
	}
	longest := minInterval
	for in, entries := range n {
		longest = max(longest, pollInterval(entries, calls[in], s.instState(in).rate))
	}
	return longest
}

func pollInterval(n, r int, rate Rate) time.Duration {
	sec := max(15, int(math.Ceil(1.5*float64(2*n+r))))
	if rate.Limit > 0 && rate.Remaining*4 < rate.Limit {
		sec *= 2
	}
	return time.Duration(sec) * time.Second
}

// backoff is base after the first failure, doubling, never above most.
func backoff(base, most time.Duration, failures int) time.Duration {
	d := base
	for i := 1; i < failures && d < most; i++ {
		d *= 2
	}
	return min(d, most)
}
