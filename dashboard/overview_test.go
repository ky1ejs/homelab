package main

import (
	"strings"
	"testing"

	"github.com/ky1ejs/homelab/dashboard/cifeed"
)

func TestStackSummary(t *testing.T) {
	run := Container{State: "running"}
	for name, c := range map[string]struct {
		s                 Stack
		state, class, why string
	}{
		"all up":        {Stack{EnvPresent: true, EnvMode: "600", Containers: []Container{run, run}}, "2 up", "ok", ""},
		"one stopped":   {Stack{EnvPresent: true, EnvMode: "600", Containers: []Container{run, {State: "exited"}}}, "1 of 2 up", "bad", "1 not running"},
		"unhealthy":     {Stack{EnvPresent: true, EnvMode: "600", Containers: []Container{{State: "running", Health: "unhealthy"}}}, "1 up", "bad", "1 unhealthy"},
		"no containers": {Stack{EnvPresent: true, EnvMode: "600"}, "no containers", "muted", ""},
		"no .env":       {Stack{Containers: []Container{run}}, "1 up", "ok", "no .env"},
		"loose .env":    {Stack{EnvPresent: true, EnvMode: "644", Containers: []Container{run}}, "1 up", "ok", ".env is 0644"},
	} {
		got := stackSummary(c.s)
		if got.State != c.state || got.Class != c.class || got.Why != c.why {
			t.Errorf("%s: %+v, want %q %q %q", name, got, c.state, c.class, c.why)
		}
	}
	stacks := []Stack{{EnvPresent: true, EnvMode: "600"}, {}, {EnvPresent: true, EnvMode: "600", Containers: []Container{{State: "exited"}}}}
	if n := stacksNeedingLook(stacks, nil); n != 2 {
		t.Fatalf("stacks needing a look: %d, want 2", n)
	}
	// The containers not in this repo count as one more when one is down.
	unmanaged := []Container{{State: "running"}, {State: "running", Health: "unhealthy"}}
	if got := unmanagedSummary(unmanaged); got.State != "2 up" || got.Why != "1 unhealthy" {
		t.Fatalf("not in this repo: %+v", got)
	}
	if n := stacksNeedingLook(stacks, unmanaged); n != 3 {
		t.Fatalf("with the unhealthy container not in this repo: %d, want 3", n)
	}
}

func TestCILookWhy(t *testing.T) {
	feed := &cifeed.CIFeed{}
	short := []ciQueueRow{{Name: "cut", Queued: 1, OldestMinutes: 9}}
	ok := &ciView{Configured: true, Feed: feed, Queue: short}
	if why := ciLookWhy(ok); why != "" {
		t.Fatalf("a short queue needs no look: %q", why)
	}
	for name, v := range map[string]*ciView{
		"not set up":  {ConfigErr: "x"},
		"no figures":  {Configured: true},
		"stale":       {Configured: true, Feed: feed, Stale: true},
		"long wait":   {Configured: true, Feed: feed, Queue: []ciQueueRow{{Name: "pillar", Queued: 2, OldestMinutes: 31}}},
		"many queued": {Configured: true, Feed: feed, Queue: []ciQueueRow{{Name: "pillar", Queued: 8}}},
		// The heartbeat adds the entries up: 4 and 4 is the alert's 8.
		"many queued in all": {Configured: true, Feed: feed, Queue: []ciQueueRow{{Name: "cut", Queued: 4}, {Name: "pillar", Queued: 4}}},
		"no queue figures":   {Configured: true, Feed: feed, QueueNote: "no queue figures"},
		"a runner down":      {Configured: true, Feed: feed, Slots: []ciSlotRow{{Slot: "2", RunnerDown: true}}},
		"week stale":         {Configured: true, Feed: feed, WeekStale: true},
		"graphs stale":       {Configured: true, Feed: feed, History: &ciHistoryView{Stale: true}},
		"no trend figures":   {Configured: true, Feed: feed, TrendNote: "no trend figures"},
		"a count gone old":   {Configured: true, Feed: feed, Queue: []ciQueueRow{{Name: "cut", Stale: true, PollAge: "15m ago"}}},
	} {
		if !ciNeedsLook(v) {
			t.Errorf("%s: should need a look", name)
		}
	}
	// Left out of the total, as the heartbeat leaves it: its own note says so.
	// Built from a feed, so the age reads as the page writes it.
	old := buildCIView(&cifeed.CIFeed{
		Slots: cifeed.Slots{CollectedAt: testNow},
		Queue: cifeed.Queue{State: cifeed.QueueStateOk, CollectedAt: testNow, Entries: []cifeed.QueueEntry{
			{Name: "cut", Queued: 6, PolledSecondsAgo: 15 * 60}, {Name: "pillar", Queued: 2}}}}, "", testNow)
	old.Stale, old.TrendNote = false, ""
	if why := ciLookWhy(old); why != "cut's queue was last counted 15m ago" {
		t.Fatalf("an old count: %q", why)
	}
	// Built from a feed: the rows carry the oldest wait.
	built := buildCIView(&cifeed.CIFeed{Queue: cifeed.Queue{State: cifeed.QueueStateOk, Entries: []cifeed.QueueEntry{
		{Name: "pillar", Queued: 2, OldestWaitMinutes: ptr(31)}}}}, "", testNow)
	if len(built.Queue) != 1 || built.Queue[0].OldestMinutes != 31 {
		t.Fatalf("built from a feed: %+v", built.Queue)
	}
	if ciNeedsLook(nil) {
		t.Fatal("no CI section needs no look")
	}
}

func TestCIQueueText(t *testing.T) {
	v := buildCIView(&cifeed.CIFeed{Queue: cifeed.Queue{State: cifeed.QueueStateOk, Entries: []cifeed.QueueEntry{
		{Name: "cut", Queued: 0}, {Name: "pillar", Queued: 7, OldestWaitMinutes: ptr(64)}}}}, "", testNow)
	if got := ciQueueText(v); got != "pillar 7 queued, oldest 1h 4m" {
		t.Fatalf("queue text %q", got)
	}
	v.Queue = v.Queue[:1]
	v.Queue[0].Queued = 0
	if got := ciQueueText(v); got != "nothing queued" {
		t.Fatalf("empty queue %q", got)
	}
	v.QueueNote = "no queue figures"
	if got := ciQueueText(v); got != "no queue figures" {
		t.Fatalf("no figures %q", got)
	}
}

// The page is three views, picked by the address's #part: each stack's
// card can be linked to, and the overview links to each.
func TestPageHasItsViews(t *testing.T) {
	tmpl := mustTemplate(t)
	data := pageData{Now: testNow, CI: buildCIView(&cifeed.CIFeed{GeneratedAt: testNow,
		Slots: cifeed.Slots{CollectedAt: testNow}, Queue: cifeed.Queue{CollectedAt: testNow, State: cifeed.QueueStateOk},
		Trend: cifeed.Trend{CollectedAt: testNow, State: cifeed.TrendStateOk}}, "", testNow),
		State: State{Stacks: []Stack{{Name: "mailer", EnvPresent: true, EnvMode: "600", Containers: []Container{{State: "exited"}}}},
			Unmanaged: []Container{{Name: "esphome", State: "running"}}}}
	// A flagged CI line gives its reason on the first screen.
	data.CI.Slots = append(data.CI.Slots, ciSlotRow{Slot: "2", RunnerDown: true})
	var sb strings.Builder
	if err := tmpl.Execute(&sb, data); err != nil {
		t.Fatal(err)
	}
	page := sb.String()
	for _, want := range []string{
		`<nav class="tabs"`, `href="#overview"`, `href="#ci"`, `href="#stacks"`,
		`class="view" id="overview"`, `class="view" id="ci"`, `class="view" id="stacks"`,
		`id="stack-mailer"`, `href="#stack-mailer"`, `id="unmanaged"`, `href="#unmanaged"`,
		`1 to check`, `1 not running`,
		`<td class="why warn">slot 2&#39;s runner is down</td>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page has no %s", want)
		}
	}
	// The views' CSS: no #part shows the overview, a #part shows its view.
	for _, want := range []string{
		`main:not(:has(.view:target, .view :target)) .view:not(#overview) { display: none; }`,
		`main:has(.view:target, .view :target) .view:not(:target):not(:has(:target)) { display: none; }`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page's CSS has no %s", want)
		}
	}
}
