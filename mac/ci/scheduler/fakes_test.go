package scheduler

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Stand-ins for GitHub, the slots, the clock and a crash. No test reaches
// the network or sleeps: time moves only when a test moves it.

// --- the clock ---------------------------------------------------------------

type fakeClock struct{ t time.Time }

func (c *fakeClock) Now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

var t0 = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

// --- GitHub ------------------------------------------------------------------

type fakeRun struct {
	Run
	jobs []*Job
}

type fakeRepo struct {
	runs    []*fakeRun
	version int // bumped on every change; the ETag is built from it
}

// fakeGitHub serves runs and jobs with ETags and 304s, as section 3 says
// GitHub does, and records every call.
type fakeGitHub struct {
	mu      sync.Mutex
	repos   map[string]*fakeRepo
	nextID  int64
	rate    Rate
	listErr map[string][]error // per repo, consumed one per ListRuns call

	forkPolicy map[string]string // repo -> policy
	perms      map[string]string // repo + "\x00" + user -> permission
	members    map[string]bool   // org + "\x00" + user
	// An error comes with the answer that would pass, so a test shows the
	// error alone fails the check.
	permErr    error // answers CollaboratorPermission and IsOrgMember
	memberErr  error // answers IsOrgMember alone
	forkErr    error // answers ForkApprovalPolicy
	runnersErr error // answers ListRunners and DeleteRunner
	trustCalls int   // fork-approval, permission and membership reads

	deleteErr   error // answers DeleteRunner alone
	runners     map[Target][]Runner
	deleted     []string
	deleteCalls int

	runsCalls    map[string][]time.Time // repo -> when ListRuns(queued) was called
	notModRuns   int                    // runs lists answered 304
	notModJobs   int                    // jobs lists answered 304
	runnersCalls int
	// crashOnRunners stops the scheduler in cleanup, after its slot writes.
	crashOnRunners bool
	// dupRuns lists a queued run in the in-progress list too, as a run that
	// starts between the two calls is.
	dupRuns bool
	clock   *fakeClock
}

func newFakeGitHub(c *fakeClock) *fakeGitHub {
	return &fakeGitHub{
		repos:      map[string]*fakeRepo{},
		listErr:    map[string][]error{},
		forkPolicy: map[string]string{},
		perms:      map[string]string{},
		members:    map[string]bool{},
		runners:    map[Target][]Runner{},
		runsCalls:  map[string][]time.Time{},
		clock:      c,
	}
}

func (g *fakeGitHub) repo(name string) *fakeRepo {
	key := strings.ToLower(name)
	r := g.repos[key]
	if r == nil {
		r = &fakeRepo{}
		g.repos[key] = r
	}
	return r
}

// queue adds a run of n queued jobs on labels, created now.
func (g *fakeGitHub) queue(repo string, run Run, n int, labels ...string) (runID int64, jobIDs []int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nextID++
	run.ID = g.nextID
	if run.Event == "" {
		run.Event = "push"
	}
	if run.HeadRepository == "" {
		run.HeadRepository = repo
	}
	if run.Actor == "" && run.TriggeringActor == "" {
		run.Actor, run.TriggeringActor = "kyle", "kyle"
	}
	fr := &fakeRun{Run: run}
	for range n {
		g.nextID++
		j := &Job{ID: g.nextID, RunID: run.ID, Status: StatusQueued, Labels: labels, CreatedAt: g.clock.Now()}
		fr.jobs = append(fr.jobs, j)
		jobIDs = append(jobIDs, j.ID)
	}
	r := g.repo(repo)
	r.runs = append(r.runs, fr)
	r.version++
	return run.ID, jobIDs
}

func (g *fakeGitHub) job(repo string, id int64) *Job {
	for _, r := range g.repo(repo).runs {
		for _, j := range r.jobs {
			if j.ID == id {
				return j
			}
		}
	}
	panic(fmt.Sprintf("no job %d in %s", id, repo))
}

// start gives the job to a runner, as GitHub does when one picks it up.
func (g *fakeGitHub) start(repo string, id int64, runner string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	j := g.job(repo, id)
	j.Status, j.RunnerName = StatusInProgress, runner
	g.repo(repo).version++
}

// setStatus gives a job a status of GitHub's without a runner, such as
// "waiting" or "pending".
func (g *fakeGitHub) setStatus(repo string, id int64, status string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.job(repo, id).Status = status
	g.repo(repo).version++
}

func (g *fakeGitHub) finish(repo string, id int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.job(repo, id).Status = "completed"
	g.repo(repo).version++
}

// cancel ends every job of a run: a cancelled run, or one a newer push
// superseded with cancel-in-progress.
func (g *fakeGitHub) cancel(repo string, runID int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, r := range g.repo(repo).runs {
		if r.ID == runID {
			for _, j := range r.jobs {
				j.Status = "completed"
			}
		}
	}
	g.repo(repo).version++
}

func (g *fakeGitHub) failNext(repo string, errs ...error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	key := strings.ToLower(repo)
	g.listErr[key] = append(g.listErr[key], errs...)
}

func (g *fakeGitHub) queuedCalls(repo string) []time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.runsCalls[strings.ToLower(repo)]
}

func runStatus(r *fakeRun) string {
	queued, active := false, false
	for _, j := range r.jobs {
		switch j.Status {
		case StatusQueued:
			queued = true
		case StatusInProgress:
			active = true
		}
	}
	switch {
	case active || (queued && r.started()):
		return StatusInProgress
	case queued:
		return StatusQueued
	}
	return "completed"
}

func (r *fakeRun) started() bool {
	for _, j := range r.jobs {
		if j.Status != StatusQueued {
			return true
		}
	}
	return false
}

func (g *fakeGitHub) ListRuns(_ context.Context, _ Installation, repo Repo, status, etag string) (Page[Run], error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	key := strings.ToLower(repo.String())
	if status == StatusQueued {
		g.runsCalls[key] = append(g.runsCalls[key], g.clock.Now())
	}
	if errs := g.listErr[key]; len(errs) > 0 {
		g.listErr[key] = errs[1:]
		if errs[0] != nil {
			return Page[Run]{}, errs[0]
		}
	}
	r := g.repo(repo.String())
	tag := fmt.Sprintf("%q", fmt.Sprintf("runs-%s-%d", status, r.version))
	if etag == tag {
		g.notModRuns++
		return Page[Run]{NotModified: true, Rate: g.rate}, nil
	}
	var out []Run
	for _, fr := range r.runs {
		if st := runStatus(fr); st == status || (g.dupRuns && status == StatusInProgress && st == StatusQueued) {
			out = append(out, fr.Run)
		}
	}
	return Page[Run]{Items: out, ETag: tag, Rate: g.rate}, nil
}

func (g *fakeGitHub) ListJobs(_ context.Context, _ Installation, repo Repo, runID int64, etag string) (Page[Job], error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := g.repo(repo.String())
	tag := fmt.Sprintf("%q", fmt.Sprintf("jobs-%d-%d", runID, r.version))
	if etag == tag {
		g.notModJobs++
		return Page[Job]{NotModified: true, Rate: g.rate}, nil
	}
	var out []Job
	for _, fr := range r.runs {
		if fr.ID == runID {
			for _, j := range fr.jobs {
				out = append(out, *j)
			}
		}
	}
	return Page[Job]{Items: out, ETag: tag, Rate: g.rate}, nil
}

func (g *fakeGitHub) ForkApprovalPolicy(_ context.Context, _ Installation, repo Repo) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.trustCalls++
	if g.forkErr != nil {
		return requiredForkApproval, g.forkErr
	}
	return g.forkPolicy[strings.ToLower(repo.String())], nil
}

func (g *fakeGitHub) CollaboratorPermission(_ context.Context, _ Installation, repo Repo, user string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.trustCalls++
	if g.permErr != nil {
		return "admin", g.permErr
	}
	if p, ok := g.perms[strings.ToLower(repo.String())+"\x00"+user]; ok {
		return p, nil
	}
	return "none", nil
}

func (g *fakeGitHub) IsOrgMember(_ context.Context, _ Installation, org, user string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.trustCalls++
	if g.permErr != nil {
		return true, g.permErr
	}
	if g.memberErr != nil {
		return true, g.memberErr
	}
	return g.members[org+"\x00"+user], nil
}

func (g *fakeGitHub) ListRunners(_ context.Context, _ Installation, t Target) ([]Runner, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.runnersCalls++
	if g.crashOnRunners {
		panic(errCrash)
	}
	if g.runnersErr != nil {
		return nil, g.runnersErr
	}
	return g.runners[t], nil
}

func (g *fakeGitHub) DeleteRunner(_ context.Context, _ Installation, t Target, id int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.deleteCalls++
	if g.runnersErr != nil {
		return g.runnersErr
	}
	if g.deleteErr != nil {
		return g.deleteErr
	}
	for i, r := range g.runners[t] {
		if r.ID == id {
			g.deleted = append(g.deleted, r.Name)
			g.runners[t] = append(g.runners[t][:i], g.runners[t][i+1:]...)
			return nil
		}
	}
	return errors.New("no such runner")
}

// --- the slots ---------------------------------------------------------------

// fakeSlots keeps each slot's files in memory and plays the runner's part
// when a test tells it to.
type fakeSlots struct {
	mu        sync.Mutex
	views     []SlotView
	assigns   []Assignment // every Assign, in order
	withdrawn []string
	releases  map[int]string
	holds     map[string]bool
	// crashAfterAssign stops the scheduler once the file is written.
	crashAfterAssign bool
	assignErr        error
	// slotErr fails Assign on one slot alone. With landed set, the file is
	// written before the error, as a write whose file reached the disk but
	// whose last step (a sync, say) failed.
	slotErr map[int]error
	landed  bool
	// readErr fails every Read once a slotErr has been returned: a slot
	// that cannot be read back after its write failed.
	readErr     error
	readFails   bool
	withdrawErr error
	releaseErr  error
	// takenAtWithdraw is the runner taking the file just before a
	// Withdraw's rename, which then finds it gone.
	takenAtWithdraw bool
}

func newFakeSlots(n int) *fakeSlots {
	f := &fakeSlots{releases: map[int]string{}, holds: map[string]bool{}}
	for range n {
		f.views = append(f.views, SlotView{Phase: PhaseIdle})
	}
	return f
}

func (f *fakeSlots) Read(slot int) (SlotView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readFails {
		return SlotView{}, f.readErr
	}
	v := f.views[slot]
	if v.Assignment != nil {
		a := *v.Assignment
		v.Assignment = &a
	}
	return v, nil
}

func (f *fakeSlots) Assign(slot int, a Assignment) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.assignErr != nil {
		return f.assignErr
	}
	v := &f.views[slot]
	if v.Phase != PhaseIdle || v.Assignment != nil {
		return fmt.Errorf("slot %d is %s with %v: not free", slot, v.Phase, v.Assignment)
	}
	err := f.slotErr[slot]
	f.readFails = err != nil && f.readErr != nil
	if err != nil && !f.landed {
		return err
	}
	delete(f.releases, slot)
	v.Assignment = &a
	v.Taken = false
	if err != nil {
		return err
	}
	f.assigns = append(f.assigns, a)
	if f.crashAfterAssign {
		panic(errCrash)
	}
	return nil
}

func (f *fakeSlots) Withdraw(slot int, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.withdrawErr != nil {
		return false, f.withdrawErr
	}
	v := &f.views[slot]
	if f.takenAtWithdraw && v.Assignment != nil {
		v.Taken = true
	}
	if v.Assignment == nil || v.Assignment.ID != id || v.Taken {
		return false, nil
	}
	v.Assignment = nil
	f.withdrawn = append(f.withdrawn, id)
	return true, nil
}

func (f *fakeSlots) Release(slot int, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.releaseErr != nil {
		return f.releaseErr
	}
	f.releases[slot] = id
	return nil
}

func (f *fakeSlots) SetHold(repo Repo, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if on {
		f.holds[repo.String()] = true
	} else {
		delete(f.holds, repo.String())
	}
	return nil
}

func (f *fakeSlots) Holds() ([]Repo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Repo
	for name := range f.holds {
		owner, repo, _ := strings.Cut(name, "/")
		out = append(out, Repo{Owner: owner, Name: repo})
	}
	return out, nil
}

// take is the runner taking its assignment and naming its runner, before
// it registers (section 7, step 3).
func (f *fakeSlots) take(slot int, runner string) *Assignment {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := &f.views[slot]
	v.Taken = true
	v.Assignment.RunnerName = runner
	v.Phase = "registered"
	a := *v.Assignment
	return &a
}

// end is the slot's run ending: the runner deletes its files and the next
// run starts idle.
func (f *fakeSlots) end(slot int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.views[slot] = SlotView{Phase: PhaseIdle}
	delete(f.releases, slot)
}

func (f *fakeSlots) set(slot int, fn func(v *SlotView)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(&f.views[slot])
}

func (f *fakeSlots) live() (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, v := range f.views {
		if v.Assignment != nil {
			n++
		}
	}
	return n
}

// --- a crash -----------------------------------------------------------------

var errCrash = errors.New("crash")

// crashStore stops the scheduler right after it saves an intent, before
// the action the intent records.
type crashStore struct {
	FileStore
}

func (c crashStore) Save(st State) error {
	if err := c.FileStore.Save(st); err != nil {
		return err
	}
	if len(st.Intents) > 0 {
		panic(errCrash)
	}
	return nil
}

// crashes runs fn and reports whether it stopped with errCrash.
func crashes(fn func()) (crashed bool) {
	defer func() {
		if r := recover(); r != nil {
			if r != errCrash {
				panic(r)
			}
			crashed = true
		}
	}()
	fn()
	return false
}

// --- the config and a scheduler ------------------------------------------------

func cutEntry() Entry {
	return Entry{
		Name: "cut", Owner: "cut-watch", Repo: "cut", App: "cut-mac-runners",
		Scope: ScopeOrganization, Group: "cut-mac", Label: "cut-mac",
		Profile: "ios", Priority: 10, MaxSlots: 1, Docker: true,
	}
}

func repoEntry(name string, priority int) Entry {
	return Entry{
		Name: name, Owner: "ky1ejs", Repo: name, App: "ky1ejs-mac-runners",
		Scope: ScopeRepository, Label: name, Profile: "macos", Priority: priority,
	}
}

func config(entries ...Entry) Config {
	return Config{Slots: 2, AllowRepositoryScope: true, Entries: entries}
}

type env struct {
	t     *testing.T
	cfg   Config
	clock *fakeClock
	gh    *fakeGitHub
	slots *fakeSlots
	path  string
	s     *Scheduler
}

func newEnv(t *testing.T, cfg Config) *env {
	t.Helper()
	c := &fakeClock{t: t0}
	e := &env{
		t: t, cfg: cfg, clock: c,
		gh:    newFakeGitHub(c),
		slots: newFakeSlots(cfg.Slots),
		path:  filepath.Join(t.TempDir(), "scheduler.json"),
	}
	e.restart(FileStore{Path: e.path})
	return e
}

// restart builds a new scheduler over the same GitHub, slots and state
// file, as launchd would after the process stopped.
func (e *env) restart(store Store) {
	e.t.Helper()
	s, err := New(e.cfg, Deps{GitHub: e.gh, Remover: e.gh, Slots: e.slots, Store: store, Now: e.clock.Now})
	if err != nil {
		e.t.Fatal(err)
	}
	e.s = s
}

func (e *env) pass() Result {
	e.t.Helper()
	res, err := e.s.Pass(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func (e *env) load() State {
	e.t.Helper()
	st, err := FileStore{Path: e.path}.Load()
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}
