package scheduler

import (
	"context"
	"errors"
	"slices"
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
