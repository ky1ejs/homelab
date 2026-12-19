package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The real slots' files (files.go), in a temporary folder, played against
// what mac/ci/runner does with them: mac/ci/test-runner checks the runner's
// side of the same files.

func newFileSlots(t *testing.T) (FileSlots, *fakeClock) {
	t.Helper()
	c := &fakeClock{t: t0}
	return FileSlots{Dir: t.TempDir(), Now: c.Now}, c
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// runnerTakes is the runner's take: a rename of assign-n.json.
func runnerTakes(t *testing.T, f FileSlots, n int) {
	t.Helper()
	if err := os.Rename(f.path("assign-%d.json", n), f.path("assigned-%d.json", n)); err != nil {
		t.Fatal(err)
	}
}

func files(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestFileSlotsRead(t *testing.T) {
	f, c := newFileSlots(t)
	if v, err := f.Read(0); err != nil || v != (SlotView{}) {
		t.Fatalf("an empty folder: %+v %v, want no phase, no drain, no assignment", v, err)
	}
	write(t, f.path("runner-%d.phase", 1), "idle 1765972800\n")
	write(t, f.path("runner-%d.phase", 2), "registered 1765972800\n")
	if v, _ := f.Read(0); v.Phase != PhaseIdle {
		t.Fatalf("slot 1's phase %q, want idle from runner-1.phase", v.Phase)
	}
	if v, _ := f.Read(1); v.Phase != "registered" {
		t.Fatalf("slot 2's phase %q, want runner-2.phase's", v.Phase)
	}

	// Drain requests, as mac/ci/drain writes them: live until their epoch.
	ahead, behind := c.t.Add(time.Minute).Unix(), c.t.Add(-time.Minute).Unix()
	write(t, f.path("drain-%d", 1), fmt.Sprint(behind))
	if v, _ := f.Read(0); v.Drain {
		t.Fatal("a drain request past its deadline still counts")
	}
	write(t, filepath.Join(f.Dir, "drain-1.build-image"), fmt.Sprintln(ahead))
	if v, _ := f.Read(0); !v.Drain {
		t.Fatal("a holder's live drain request does not count")
	}
	if v, _ := f.Read(1); v.Drain {
		t.Fatal("slot 1's request counts for slot 2")
	}
	write(t, f.path("drain-%d", 2), "not a number")
	if v, _ := f.Read(1); v.Drain {
		t.Fatal("a request that holds no number counts")
	}

	// An assignment, then the runner's take.
	a := Assignment{ID: "cut-1", Entry: "cut", Owner: "cut-watch", Repo: "cut", Labels: []string{"cut-mac"}, Written: t0}
	if err := f.Assign(0, a); err != nil {
		t.Fatal(err)
	}
	v, _ := f.Read(0)
	if v.Assignment == nil || v.Assignment.ID != "cut-1" || v.Taken {
		t.Fatalf("after Assign: %+v, want cut-1 untaken", v)
	}
	runnerTakes(t, f, 1)
	v, _ = f.Read(0)
	if v.Assignment == nil || v.Assignment.ID != "cut-1" || !v.Taken {
		t.Fatalf("after the take: %+v, want cut-1 taken", v)
	}

	// A taken file the runner could not have written is an error, never an
	// empty slot that could be handed a second job.
	for _, body := range []string{"", "{", `{"entry": "cut"}`, "[]"} {
		write(t, f.path("assigned-%d.json", 1), body)
		if _, err := f.Read(0); err == nil {
			t.Fatalf("assigned-1.json of %q read as a slot", body)
		}
	}
}

// Assign writes through a temporary name: the folder never holds a half
// assign- file, and no temporary file is left.
func TestFileSlotsAssignWritesWhole(t *testing.T) {
	f, _ := newFileSlots(t)
	write(t, f.path("release-%d", 2), "cut-0\n")
	a := Assignment{ID: "cut-7", Entry: "cut", Owner: "cut-watch", Repo: "cut", Scope: ScopeOrganization,
		Group: "cut-mac", Labels: []string{"cut-mac"}, Profile: "ios", Docker: true, Written: t0}
	if err := f.Assign(1, a); err != nil {
		t.Fatal(err)
	}
	if got := files(t, f.Dir); !slices.Equal(got, []string{"assign-2.json"}) {
		t.Fatalf("files %v, want assign-2.json alone: the old release- deleted, no temporary left", got)
	}
	b, err := os.ReadFile(f.path("assign-%d.json", 2))
	if err != nil {
		t.Fatal(err)
	}
	// The fields mac/ci/runner reads, under the names it reads them by.
	for _, want := range []string{`"id":"cut-7"`, `"entry":"cut"`, `"owner":"cut-watch"`, `"repo":"cut"`, `"labels":["cut-mac"]`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("assign-2.json %s has no %s", b, want)
		}
	}
	if info, _ := os.Stat(f.path("assign-%d.json", 2)); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 600", info.Mode().Perm())
	}
}

func TestFileSlotsWithdraw(t *testing.T) {
	f, _ := newFileSlots(t)
	a := Assignment{ID: "cut-1", Entry: "cut"}
	if ok, err := f.Withdraw(0, "cut-1"); ok || err != nil {
		t.Fatalf("withdrew %v %v with no file", ok, err)
	}
	if err := f.Assign(0, a); err != nil {
		t.Fatal(err)
	}
	if ok, _ := f.Withdraw(0, "cut-2"); ok {
		t.Fatal("withdrew an assignment by another ID")
	}
	if ok, err := f.Withdraw(0, "cut-1"); !ok || err != nil {
		t.Fatalf("withdraw %v %v", ok, err)
	}
	if got := files(t, f.Dir); len(got) != 0 {
		t.Fatalf("files %v after a withdrawal, want none", got)
	}
	// Taken first: the rename decides, and the runner keeps it.
	if err := f.Assign(0, a); err != nil {
		t.Fatal(err)
	}
	runnerTakes(t, f, 1)
	if ok, err := f.Withdraw(0, "cut-1"); ok || err != nil {
		t.Fatalf("withdrew %v %v a taken assignment", ok, err)
	}
	if _, err := os.Stat(f.path("assigned-%d.json", 1)); err != nil {
		t.Fatalf("the runner's file went: %v", err)
	}
}

func TestFileSlotsReleaseAndHolds(t *testing.T) {
	f, _ := newFileSlots(t)
	if err := f.Release(1, "cut-3"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(f.path("release-%d", 2)); string(b) != "cut-3\n" {
		t.Fatalf("release-2 holds %q, want the ID on a line", b)
	}
	orca := Repo{Owner: "ky1ejs", Name: "orca--app"}
	if err := f.SetHold(orca, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.Dir, "hold-ky1ejs--orca--app")); err != nil {
		t.Fatalf("no hold file under the name the runner checks: %v", err)
	}
	holds, err := f.Holds()
	if err != nil || len(holds) != 1 || holds[0] != orca {
		t.Fatalf("holds %v %v, want %v", holds, err, orca)
	}
	if err := f.SetHold(orca, false); err != nil {
		t.Fatal(err)
	}
	if err := f.SetHold(orca, false); err != nil {
		t.Fatalf("removing a hold that is not there: %v", err)
	}
	if holds, _ := f.Holds(); len(holds) != 0 {
		t.Fatalf("holds %v after removal", holds)
	}
}

// The scheduler over the real files: a restart in the middle of a job
// touches nothing the slot's runner holds, so it kills no job, and an
// untaken assignment left from before it is withdrawn and the job handed
// out once again (DESIGN.md section 7, "State").
func TestRestartOverRealFilesKillsNoJob(t *testing.T) {
	f, c := newFileSlots(t)
	write(t, f.path("runner-%d.phase", 1), "idle 1\n")
	write(t, f.path("runner-%d.phase", 2), "idle 1\n")
	gh := newFakeGitHub(c)
	cfg := config(cutEntry(), repoEntry("orca", 0))
	gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
	gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
	store := FileStore{Path: filepath.Join(f.Dir, "scheduler.json")}
	deps := Deps{GitHub: gh, Remover: gh, Slots: f, Store: store, Now: c.Now}

	s, err := New(cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Pass(context.Background())
	if err != nil || len(res.Assigned) != 2 {
		t.Fatalf("assigned %v %v, want both", res.Assigned, err)
	}
	// Slot 1's runner takes its assignment, names its runner and registers;
	// slot 2's has not taken its yet when the scheduler stops.
	runnerTakes(t, f, 1)
	write(t, f.path("runner-%d.phase", 1), "registered 2\n")
	taken, err := os.ReadFile(f.path("assigned-%d.json", 1))
	if err != nil {
		t.Fatal(err)
	}

	c.advance(time.Minute)
	if _, err := New(cfg, deps); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(f.path("assigned-%d.json", 1))
	if err != nil || string(after) != string(taken) {
		t.Fatalf("the restart changed slot 1's taken file: %q, %v", after, err)
	}
	for _, name := range files(t, f.Dir) {
		if strings.HasPrefix(name, "release-") {
			t.Fatalf("the restart released a runner: %s", name)
		}
	}
	if _, err := os.Stat(f.path("assign-%d.json", 2)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("slot 2's untaken file outlived the start: %v", err)
	}
}

// A failed first save, the one that records the intent, leaves nothing in
// memory for a later save to write: no intent, and no turn charged.
func TestFailedFirstSaveLeavesNoIntent(t *testing.T) {
	e := newEnv(t, config(repoEntry("orca", 0)))
	e.gh.queue("ky1ejs/orca", Run{Private: true}, 1, "orca")
	e.restart(&intentFailStore{FileStore: FileStore{Path: e.path}})
	if _, err := e.s.Pass(context.Background()); err == nil || !strings.Contains(err.Error(), "before writing it") {
		t.Fatalf("err %v, want the failed first save", err)
	}
	if e.slots.live() != 0 {
		t.Fatal("the slot was written after the intent could not be saved")
	}
	// The same scheduler runs on: the next pass saves no stale intent and
	// charges the turn once, for the assignment it does hand out.
	e.gh.cancel("ky1ejs/orca", 1)
	e.clock.advance(15 * time.Second)
	e.pass()
	if st := e.load(); len(st.Intents) != 0 || st.Entries["orca"].ServedSeq != 0 || !st.Entries["orca"].LastServed.IsZero() {
		t.Fatalf("state %+v after the next pass, want no intent and no turn charged", st)
	}
}

// intentFailStore fails the first save that carries an intent.
type intentFailStore struct {
	FileStore
	failed bool
}

func (s *intentFailStore) Save(st State) error {
	if len(st.Intents) > 0 && !s.failed {
		s.failed = true
		return errors.New("disk full")
	}
	return s.FileStore.Save(st)
}
