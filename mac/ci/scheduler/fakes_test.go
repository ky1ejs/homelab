package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Stand-ins for GitHub, the key holder's command, the slots, the clock and
// a crash. No test reaches the network or sleeps: time moves only when a
// test moves it.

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
	// afterList changes the runners after each list, under the lock.
	afterList func(map[Target][]Runner)
	// notInstalled are repositories the App is not installed on: a member
	// read through one fails, and fakeKeyHolder answers a member or runners
	// request naming one not_installed.
	notInstalled map[string]bool
	deletedAt    []Target // the target each delete named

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
		repos:        map[string]*fakeRepo{},
		listErr:      map[string][]error{},
		forkPolicy:   map[string]string{},
		perms:        map[string]string{},
		members:      map[string]bool{},
		runners:      map[Target][]Runner{},
		notInstalled: map[string]bool{},
		runsCalls:    map[string][]time.Time{},
		clock:        c,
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
	// Letters and digits alone, as the key holder passes an ETag on.
	tag := fmt.Sprintf("%q", fmt.Sprintf("runs%sv%d", strings.ReplaceAll(status, "_", ""), r.version))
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
	tag := fmt.Sprintf("%q", fmt.Sprintf("jobs%dv%d", runID, r.version))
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

func (g *fakeGitHub) IsOrgMember(_ context.Context, _ Installation, repo Repo, user string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.trustCalls++
	if g.permErr != nil {
		return true, g.permErr
	}
	if g.memberErr != nil {
		return true, g.memberErr
	}
	if g.notInstalled[strings.ToLower(repo.String())] {
		return false, errors.New("the App is not installed there")
	}
	return g.members[repo.Owner+"\x00"+user], nil
}

// inScope is every target a Target's runner list and deletes reach, as
// the key holder has them: a repository's own, or at organisation scope
// every group's of that organisation, since GitHub's organisation runner
// list and delete paths have no group.
func (g *fakeGitHub) inScope(t Target) []Target {
	if t.Repo != "" {
		return []Target{t}
	}
	var out []Target
	for at := range g.runners {
		if at.Repo == "" && strings.EqualFold(at.Owner, t.Owner) {
			out = append(out, at)
		}
	}
	slices.SortFunc(out, func(a, b Target) int { return strings.Compare(a.Group, b.Group) })
	return out
}

// ListRunners is the runners at the target's scope (inScope). afterList,
// if set, then changes them, as a job or another cleanup would between
// the list and a delete.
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
	var out []Runner
	for _, at := range g.inScope(t) {
		out = append(out, g.runners[at]...)
	}
	if g.afterList != nil {
		g.afterList(g.runners)
	}
	return out, nil
}

// deleteAt is the key holder's delete over these runners: gone when the
// runner is not at the target's scope, busy when it is busy, and
// otherwise deleted.
func (g *fakeGitHub) deleteAt(t Target, id int64) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.deleteCalls++
	g.deletedAt = append(g.deletedAt, t)
	if g.runnersErr != nil {
		return "", g.runnersErr
	}
	if g.deleteErr != nil {
		return "", g.deleteErr
	}
	for _, at := range g.inScope(t) {
		for i, r := range g.runners[at] {
			if r.ID != id {
				continue
			}
			if r.Busy {
				return "busy", nil
			}
			g.deleted = append(g.deleted, r.Name)
			g.runners[at] = append(g.runners[at][:i:i], g.runners[at][i+1:]...)
			return "deleted", nil
		}
	}
	return "gone", nil
}

// DeleteRunner is deleteAt as the Remover reads it: deleted and gone are
// removed, busy an error.
func (g *fakeGitHub) DeleteRunner(_ context.Context, _ Installation, t Target, id int64) error {
	answer, err := g.deleteAt(t, id)
	if err != nil {
		return err
	}
	if answer == "busy" {
		return fmt.Errorf("runner %d is busy", id)
	}
	return nil
}

// --- the key holder's command -------------------------------------------------

// keyHolderPath is worker's command for the key holder, as
// mac/ci/default.nix sets CI_KEY_HOLDER.
const keyHolderPath = "/run/current-system/sw/bin/ci-key-holder"

// scriptedCommand answers every call with what a test set, and records
// each call's command, arguments and the time its context left it.
type scriptedCommand struct {
	stdout, stderr string
	exit           int
	err            error
	// hang waits for the call's context to end, as a key holder that
	// never answers; flood writes to stdout until the write fails, then
	// waits for the context to end, as one that writes without end.
	hang, flood bool
	calls       [][]string
	left        []time.Duration
	// cancelled is whether the context had ended when flood's write
	// failed: the KeyHolder stops the process the moment it has too much.
	cancelled bool
}

func (c *scriptedCommand) Run(ctx context.Context, path string, args []string, stdout, stderr io.Writer) (int, error) {
	c.calls = append(c.calls, append([]string{path}, args...))
	if d, ok := ctx.Deadline(); ok {
		c.left = append(c.left, time.Until(d))
	}
	switch {
	case c.hang:
		<-ctx.Done()
		return -1, ctx.Err()
	case c.flood:
		chunk := bytes.Repeat([]byte("x"), 1000)
		for {
			if _, err := stdout.Write(chunk); err != nil {
				c.cancelled = ctx.Err() != nil
				<-ctx.Done()
				return -1, ctx.Err()
			}
		}
	}
	io.WriteString(stdout, c.stdout)
	io.WriteString(stderr, c.stderr)
	return c.exit, c.err
}

// fakeKeyHolder is mac/ci/key-holder over a fakeGitHub: it takes the
// requests the key holder takes, for the config's entries, and answers as
// its header says, a rate limit and not_installed included. At
// organisation scope it lists the whole organisation's runners, every
// group's, and deletes at the organisation's path; it lists only runners
// named as the Studio's; delete answers deleted, busy or gone. It checks
// no pattern: the KeyHolder's own tests and mac/ci/test-key-holder do.
type fakeKeyHolder struct {
	gh    *fakeGitHub
	cfg   Config
	calls []string
	// refuse refuses every request for these entries, as for one off the
	// allowlist.
	refuse map[string]bool
}

func (f *fakeKeyHolder) Run(ctx context.Context, _ string, args []string, stdout, stderr io.Writer) (int, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	var e Entry
	found := false
	for _, c := range f.cfg.Entries {
		if c.repo().Is(args[1]) {
			e, found = c, true
		}
	}
	if !found || f.refuse[args[1]] {
		fmt.Fprintf(stderr, "key-holder: refused: %s is not on the allowlist\n", args[1])
		return 2, nil
	}
	in, repo := e.installation(), e.repo()
	rate := func(r Rate) map[string]int { return map[string]int{"remaining": r.Remaining, "limit": r.Limit} }
	var out map[string]any
	var err error
	switch args[0] {
	case "runs", "jobs":
		etag := ""
		if len(args) == 4 {
			etag = args[3]
		}
		var items any
		var p Page[Run]
		var pj Page[Job]
		if args[0] == "runs" {
			p, err = f.gh.ListRuns(ctx, in, repo, args[2], etag)
			runs := []map[string]any{}
			for _, r := range p.Items {
				runs = append(runs, map[string]any{"id": r.ID, "event": r.Event, "head_repository": r.HeadRepository,
					"actor": r.Actor, "triggering_actor": r.TriggeringActor, "private": r.Private,
					"head_sha": r.HeadSHA, "pull_request": r.PullRequest})
			}
			items = runs
		} else {
			id, _ := strconv.ParseInt(args[2], 10, 64)
			pj, err = f.gh.ListJobs(ctx, in, repo, id, etag)
			p = Page[Run]{ETag: pj.ETag, NotModified: pj.NotModified, Rate: pj.Rate}
			jobs := []map[string]any{}
			for _, j := range pj.Items {
				jobs = append(jobs, map[string]any{"id": j.ID, "run_id": j.RunID, "status": j.Status, "labels": j.Labels,
					"created_at": j.CreatedAt.UTC().Format(time.RFC3339), "runner_name": j.RunnerName})
			}
			items = jobs
		}
		if p.NotModified {
			out = map[string]any{"answer": "not_modified", "etag": etag, "rate": rate(p.Rate)}
		} else {
			out = map[string]any{"answer": "ok", args[0]: items, "etag": p.ETag, "rate": rate(p.Rate)}
		}
	case "fork-approval":
		var v string
		v, err = f.gh.ForkApprovalPolicy(ctx, in, repo)
		out = map[string]any{"answer": "ok", "approval_policy": v, "etag": "", "rate": rate(Rate{})}
	case "permission":
		var v string
		v, err = f.gh.CollaboratorPermission(ctx, in, repo, args[2])
		out = map[string]any{"answer": "ok", "permission": v, "etag": "", "rate": rate(Rate{})}
	case "member":
		var v bool
		v, err = f.gh.IsOrgMember(ctx, in, repo, args[2])
		if err != nil && f.gh.notInstalled[strings.ToLower(repo.String())] {
			out, err = map[string]any{"answer": "not_installed"}, nil
			break
		}
		out = map[string]any{"answer": "ok", "member": v, "etag": "", "rate": rate(Rate{})}
	case "runners":
		// The key holder finds a list's installation from the entry's
		// repository, at organisation scope too.
		if f.gh.notInstalled[strings.ToLower(repo.String())] {
			out = map[string]any{"answer": "not_installed"}
			break
		}
		var rs []Runner
		rs, err = f.gh.ListRunners(ctx, in, e.target())
		runners := []map[string]any{}
		for _, r := range rs {
			if !strings.HasPrefix(r.Name, runnerPrefix) {
				continue
			}
			runners = append(runners, map[string]any{"id": r.ID, "name": r.Name, "online": r.Online, "busy": r.Busy})
		}
		out = map[string]any{"answer": "ok", "runners": runners, "etag": "", "rate": rate(Rate{})}
	case "delete":
		id, _ := strconv.ParseInt(args[2], 10, 64)
		// A rate limit to a delete is a failure (key-holder's header).
		answer, err := f.gh.deleteAt(e.target(), id)
		if err != nil {
			fmt.Fprintf(stderr, "key-holder: GitHub refused to delete runner %d: %v\n", id, err)
			return 1, nil
		}
		io.WriteString(stdout, answer+"\n")
		return 0, nil
	default:
		fmt.Fprintf(stderr, "key-holder: refused: unknown request '%s'\n", args[0])
		return 2, nil
	}
	var rl *RateLimitError
	switch {
	case errors.As(err, &rl):
		out = map[string]any{"answer": "rate_limited", "until": rl.Until.Unix()}
	case err != nil:
		fmt.Fprintf(stderr, "key-holder: could not read the %s of %s: %v\n", args[0], args[1], err)
		return 1, nil
	}
	b, _ := json.Marshal(out)
	stdout.Write(append(b, '\n'))
	return 0, nil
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
		Name: "cut", Owner: "cut-watch", Repo: "cut",
		Scope: ScopeOrganization, Group: "cut-mac", Label: "cut-mac",
		Profile: "ios", Priority: 10, MaxSlots: 1, Docker: true,
	}
}

func repoEntry(name string, priority int) Entry {
	return Entry{
		Name: name, Owner: "ky1ejs", Repo: name,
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
	kh    *KeyHolder // set by newKeyHolderEnv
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

// newKeyHolderEnv is newEnv with the scheduler's GitHub and Remover the
// real KeyHolder, over fakeKeyHolder, which answers from the same fake
// GitHub as the key holder would: what reaches the scheduler has been
// through the key holder's arguments and answers and back.
func newKeyHolderEnv(t *testing.T, cfg Config) *env {
	t.Helper()
	c := &fakeClock{t: t0}
	e := &env{
		t: t, cfg: cfg, clock: c,
		gh:    newFakeGitHub(c),
		slots: newFakeSlots(cfg.Slots),
		path:  filepath.Join(t.TempDir(), "scheduler.json"),
	}
	e.kh = &KeyHolder{
		Path: keyHolderPath, Run: &fakeKeyHolder{gh: e.gh, cfg: cfg}, Entries: cfg.Entries,
		Timeout: keyHolderTimeout, RunnersTimeout: keyHolderRunnersTimeout,
	}
	e.restart(FileStore{Path: e.path})
	return e
}

// bothWays runs a test with newEnv, the fake GitHub as the scheduler's,
// and again with newKeyHolderEnv, through the KeyHolder.
func bothWays(t *testing.T, test func(t *testing.T, newEnv func(*testing.T, Config) *env)) {
	t.Run("with the fake GitHub", func(t *testing.T) { test(t, newEnv) })
	t.Run("through the key holder", func(t *testing.T) { test(t, newKeyHolderEnv) })
}

// github is the scheduler's GitHub and Remover: the KeyHolder in an env
// newKeyHolderEnv made, else the fake GitHub.
func (e *env) github() (GitHub, Remover) {
	if e.kh != nil {
		return e.kh, e.kh
	}
	return e.gh, e.gh
}

// restart builds a new scheduler over the same GitHub, slots and state
// file, as launchd would after the process stopped.
func (e *env) restart(store Store) {
	e.t.Helper()
	gh, rm := e.github()
	s, err := New(e.cfg, Deps{GitHub: gh, Remover: rm, Slots: e.slots, Store: store, Now: e.clock.Now})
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
