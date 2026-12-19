package scheduler

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeVMs is Tart's home as a list of names.
type fakeVMs struct {
	names     []string
	deleted   []string
	deleteErr map[string]error
}

func (f *fakeVMs) List() ([]string, error) { return slices.Clone(f.names), nil }

func (f *fakeVMs) Delete(name string) error {
	if err := f.deleteErr[name]; err != nil {
		return err
	}
	f.deleted = append(f.deleted, name)
	f.names = slices.DeleteFunc(f.names, func(n string) bool { return n == name })
	return nil
}

// The start deletes the VMs no live slot owns, and only those: a slot
// past the count, or an idle slot with no assignment, owns none; a slot
// in any other phase, or holding an assignment, owns its own; and an
// image, its -new, -prev or -rollback, or another name is never touched.
func TestCleanVMsDeletesOnlyWhatNoSlotOwns(t *testing.T) {
	cfg := config(cutEntry(), repoEntry("orca", 0))
	cfg.Images = map[string]string{"ios": "cut-ci", "macos": "ci-macos"}
	slots := newFakeSlots(2)
	// Slot 1 (index 0) idle with nothing; slot 2 registered with a job.
	slots.set(1, func(v *SlotView) {
		v.Phase = "registered"
		v.Assignment, v.Taken = &Assignment{ID: "orca-1", Entry: "orca"}, true
	})
	vms := &fakeVMs{names: []string{
		"cut-ci", "cut-ci-new", "cut-ci-prev", "cut-ci-rollback", "ci-macos",
		"cut-ci-1", "ci-macos-1", "cut-services-1", // slot 1's, left by a crash
		"ci-macos-2", "cut-ci-2", "cut-services-2", // slot 2's: live
		"ci-macos-3", "cut-services-3", // a slot that went
		"other-1", "cut-ci-1x", "cut-ci-",
	}}
	deleted, err := CleanVMs(cfg, slots, vms, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"ci-macos-1", "ci-macos-3", "cut-ci-1", "cut-services-1", "cut-services-3"}
	if !slices.Equal(deleted, want) {
		t.Fatalf("deleted %v, want %v", deleted, want)
	}

	// An idle slot with an untaken assignment may boot at any moment: its
	// VMs are its own.
	slots.set(0, func(v *SlotView) { v.Assignment = &Assignment{ID: "cut-2", Entry: "cut"} })
	vms = &fakeVMs{names: []string{"cut-ci-1"}}
	if deleted, _ := CleanVMs(cfg, slots, vms, nil); len(deleted) != 0 {
		t.Fatalf("deleted %v of a slot with an assignment", deleted)
	}

	// A deletion that fails is logged, and the rest go on.
	slots.set(0, func(v *SlotView) { v.Assignment = nil })
	vms = &fakeVMs{names: []string{"ci-macos-1", "cut-ci-1"}, deleteErr: map[string]error{"ci-macos-1": errors.New("busy")}}
	if deleted, err := CleanVMs(cfg, slots, vms, nil); err != nil || !slices.Equal(deleted, []string{"cut-ci-1"}) {
		t.Fatalf("deleted %v %v, want cut-ci-1 after ci-macos-1 failed", deleted, err)
	}
}

// fakeSleep moves the fake clock, and ends the loop after n sleeps.
type fakeSleep struct {
	clock *fakeClock
	n     int
	waits []time.Duration
	// onSleep runs before each sleep, to change the world between passes.
	onSleep func(i int)
}

func (f *fakeSleep) sleep(_ context.Context, d time.Duration) error {
	if f.onSleep != nil {
		f.onSleep(len(f.waits))
	}
	f.waits = append(f.waits, d)
	if len(f.waits) > f.n {
		return context.Canceled
	}
	f.clock.advance(d)
	return nil
}

// Serve: the start removes orphans (VMs and, in its first pass's cleanup,
// runners no live slot owns), passes repeat at their interval, and a pass
// that ends on an error is followed by a rebuild from the files.
func TestServeStartCleanupAndRebuild(t *testing.T) {
	e := newEnv(t, config(cutEntry()))
	e.cfg.Images = map[string]string{"ios": "cut-ci"}
	old := e.clock.Now().In(time.Local).Add(-time.Hour).Format(runnerTimeFmt)
	e.gh.runners[cutEntry().target()] = []Runner{
		{ID: 1, Name: "mac-studio-1-" + old},               // offline, nobody's: an orphan
		{ID: 2, Name: "mac-studio-2-" + old, Online: true}, // a live slot's
		{ID: 3, Name: "someone-elses-runner"},
	}
	vms := &fakeVMs{names: []string{"cut-ci", "cut-ci-1", "cut-services-2"}}
	e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
	// Slot 1 takes its assignment after the first pass. The second pass
	// cannot read the slots; the third, after the rebuild, works again.
	sl := &fakeSleep{clock: e.clock, n: 4, onSleep: func(i int) {
		switch i {
		case 0:
			e.slots.take(0, "mac-studio-1-"+e.clock.Now().In(time.Local).Format(runnerTimeFmt))
			e.slots.readErr, e.slots.readFails = errors.New("unreadable"), true
		case 1:
			e.slots.readErr, e.slots.readFails = nil, false
		}
	}}
	store := &countingStore{FileStore: FileStore{Path: e.path}}
	d := Deps{GitHub: e.gh, Remover: e.gh, Slots: e.slots, Store: store, Now: e.clock.Now}
	if err := Serve(context.Background(), e.cfg, d, vms, sl.sleep); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(vms.deleted, []string{"cut-ci-1", "cut-services-2"}) {
		t.Fatalf("VMs deleted %v, want both idle slots' leftovers", vms.deleted)
	}
	if !slices.Equal(e.gh.deleted, []string{"mac-studio-1-" + old}) {
		t.Fatalf("runners deleted %v, want the orphan alone", e.gh.deleted)
	}
	if len(e.slots.assigns) != 1 {
		t.Fatalf("assigned %v, want the one job once across the rebuild", e.slots.assigns)
	}
	// Pass, the error's wait, then passes again after the rebuild.
	if sl.waits[0] != 15*time.Second || sl.waits[1] != errorWait {
		t.Fatalf("waits %v, want a pass's interval then the error's", sl.waits)
	}
	if store.loads != 2 {
		t.Fatalf("the state was read %d times, want twice: the start and the rebuild", store.loads)
	}
}

// A start that cannot build the scheduler returns its error, so launchd's
// log shows it and its restart tries again.
func TestServeReturnsTheStartsError(t *testing.T) {
	e := newEnv(t, config(cutEntry()))
	bad := e.cfg
	bad.Slots = 3
	d := Deps{GitHub: e.gh, Remover: e.gh, Slots: e.slots, Store: FileStore{Path: e.path}, Now: e.clock.Now}
	if err := Serve(context.Background(), bad, d, &fakeVMs{}, (&fakeSleep{clock: e.clock}).sleep); err == nil {
		t.Fatal("three slots started")
	}
}

// healthLog keeps every health file Serve writes.
type healthLog struct{ written []Health }

func (h *healthLog) Write(x Health) error {
	x.Polls, x.Wants = maps.Clone(x.Polls), maps.Clone(x.Wants)
	h.written = append(h.written, x)
	return nil
}

// Serve writes the health file after every pass: each entry's poll time
// moves only when its poll succeeds, another entry's failure leaves it,
// and a pass that ends on an error is written with that error and the
// error's wait. A rebuild that keeps failing writes nothing, so the file
// ages (mac/ci/heartbeat fails on that). Through the key holder: what
// stops Cut's poll is the key holder failing or refusing, which the file
// reports, and which ages Cut's poll line until the heartbeat sends Cut's
// jobs to GitHub's runners (mac/ci/test-heartbeat).
func TestServeWritesHealthAfterEveryPass(t *testing.T) {
	e := newKeyHolderEnv(t, config(cutEntry(), repoEntry("orca", 5)))
	start := e.clock.Now()
	sl := &fakeSleep{clock: e.clock, n: 4, onSleep: func(i int) {
		switch i {
		case 0:
			// Cut cannot be polled, as with no key in the key holder's
			// folder: orca still is.
			e.gh.failNext("cut-watch/cut", errors.New("no key installed"))
		case 1:
			e.slots.readErr, e.slots.readFails = errors.New("unreadable"), true
		}
	}}
	h := &healthLog{}
	gh, rm := e.github()
	d := Deps{GitHub: gh, Remover: rm, Slots: e.slots, Store: FileStore{Path: e.path}, Now: e.clock.Now, Health: h}
	if err := Serve(context.Background(), e.cfg, d, &fakeVMs{}, sl.sleep); err != nil {
		t.Fatal(err)
	}
	if len(h.written) != 3 {
		t.Fatalf("written %d times, want each of 3 passes, none in the failing rebuilds: %+v", len(h.written), h.written)
	}
	first, second, third := h.written[0], h.written[1], h.written[2]
	if !first.Pass.Equal(start) || first.Interval != 15*time.Second || first.Err != "" ||
		!first.Polls["cut"].Equal(start) || !first.Polls["orca"].Equal(start) {
		t.Fatalf("first pass: %+v", first)
	}
	if !second.Pass.After(start) || !second.Polls["cut"].Equal(start) || !second.Polls["orca"].Equal(second.Pass) ||
		!strings.Contains(second.Err, "the key holder failed runs cut-watch/cut: exit 1") {
		t.Fatalf("second pass, the key holder failing Cut's poll: %+v", second)
	}
	if strings.Contains(second.Err, "no key") {
		t.Fatalf("the key holder's stderr reached the health file: %q", second.Err)
	}
	if third.Interval != errorWait || !strings.Contains(third.Err, "unreadable") {
		t.Fatalf("a pass that ended on an error: %+v", third)
	}
}

// A key holder that refuses Cut's reads: Cut is never polled, and the
// file says why.
func TestServeHealthWhenTheKeyHolderRefuses(t *testing.T) {
	e := newKeyHolderEnv(t, config(cutEntry(), repoEntry("orca", 5)))
	e.kh.Run.(*fakeKeyHolder).refuse = map[string]bool{"cut-watch/cut": true}
	h := &healthLog{}
	gh, rm := e.github()
	d := Deps{GitHub: gh, Remover: rm, Slots: e.slots, Store: FileStore{Path: e.path}, Now: e.clock.Now, Health: h}
	if err := Serve(context.Background(), e.cfg, d, &fakeVMs{}, (&fakeSleep{clock: e.clock, n: 1}).sleep); err != nil {
		t.Fatal(err)
	}
	if len(h.written) != 2 || !strings.Contains(h.written[0].Err, "the key holder refused ") || !strings.Contains(h.written[0].Err, " cut-watch/cut") {
		t.Fatalf("the key holder refusing Cut's reads: %+v", h.written)
	}
	for i, w := range h.written {
		if _, ok := w.Polls["cut"]; ok || !w.Polls["orca"].Equal(w.Pass) {
			t.Fatalf("pass %d: Cut polled, or orca not: %+v", i, w)
		}
	}
}

// Serve times each entry's unmet demand for the heartbeat's "stops
// assigning" rule: the want line starts at the first pass that finds more
// queued jobs than runners waiting, holds through passes that cannot serve
// it and through a failed poll, and goes once a runner waits for the job.
func TestServeTimesUnmetDemand(t *testing.T) {
	e := newEnv(t, config(cutEntry()))
	start := e.clock.Now()
	e.gh.queue("cut-watch/cut", Run{Private: true}, 1, "cut-mac")
	// Both slots drain, so nothing can be assigned, until the third pass.
	// The second pass's poll fails, which backs Cut off 30 seconds, so the
	// fourth does not poll it, and the fifth assigns the job.
	for i := range 2 {
		e.slots.set(i, func(v *SlotView) { v.Drain = true })
	}
	sl := &fakeSleep{clock: e.clock, n: 5, onSleep: func(i int) {
		switch i {
		case 1:
			e.gh.failNext("cut-watch/cut", errors.New("a 502"))
		case 2:
			for i := range 2 {
				e.slots.set(i, func(v *SlotView) { v.Drain = false })
			}
		}
	}}
	h := &healthLog{}
	d := Deps{GitHub: e.gh, Remover: e.gh, Slots: e.slots, Store: FileStore{Path: e.path}, Now: e.clock.Now, Health: h}
	if err := Serve(context.Background(), e.cfg, d, &fakeVMs{}, sl.sleep); err != nil {
		t.Fatal(err)
	}
	if len(h.written) != 6 {
		t.Fatalf("written %d times, want 6", len(h.written))
	}
	for i, w := range h.written[:5] {
		if got, ok := w.Wants["cut"]; !ok || !got.Equal(start) {
			t.Fatalf("pass %d: want line %v %v, want cut since the first pass, %v", i, got, ok, start)
		}
	}
	if len(e.slots.assigns) != 1 {
		t.Fatalf("assigned %v, want one, in the fifth pass", e.slots.assigns)
	}
	if _, ok := h.written[5].Wants["cut"]; ok {
		t.Fatalf("a runner waits for Cut's job and the want line stays: %+v", h.written[5])
	}
	if !strings.Contains(string(h.written[0].Format()), fmt.Sprintf("want cut %d\n", start.Unix())) {
		t.Fatalf("the file: %q", h.written[0].Format())
	}
}

// The file as mac/ci/heartbeat reads it: one line a fact, the error on
// one line and bounded.
func TestHealthFormat(t *testing.T) {
	at := time.Unix(1_800_000_000, 0)
	h := Health{
		Pass: at, Interval: 15 * time.Second,
		Polls: map[string]time.Time{"orca": at.Add(-time.Minute), "cut": at},
		Wants: map[string]time.Time{"cut": at.Add(-2 * time.Minute)},
		Err:   "cut: a\nbroken\n\tanswer " + strings.Repeat("x", 400),
	}
	got := string(h.Format())
	want := "pass 1800000000 15\npoll cut 1800000000\npoll orca 1799999940\nwant cut 1799999880\nerror cut: a broken answer " +
		strings.Repeat("x", maxHealthErr-len("cut: a broken answer ")) + "\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := string(Health{Pass: at}.Format()); got != "pass 1800000000 0\n" {
		t.Fatalf("no polls, no error: %q", got)
	}

	path := filepath.Join(t.TempDir(), "scheduler.health")
	if err := (HealthFile{Path: path}).Write(h); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != want {
		t.Fatalf("the file holds %q %v", b, err)
	}
}

type countingStore struct {
	FileStore
	loads int
}

func (c *countingStore) Load() (State, error) {
	c.loads++
	return c.FileStore.Load()
}

// Sleep returns at once once its context ends.
func TestSleepEndsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Sleep(ctx, time.Hour); err == nil {
		t.Fatal("slept through a cancelled context")
	}
	if err := Sleep(context.Background(), time.Millisecond); err != nil {
		t.Fatal(err)
	}
}
