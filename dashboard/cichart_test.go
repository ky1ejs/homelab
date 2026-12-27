package main

import (
	"strings"
	"testing"
	"time"

	"github.com/ky1ejs/homelab/dashboard/cifeed"
)

func ptr[T any](v T) *T { return &v }

// A history as the Studio writes it: the queue sampled on the 26th and
// 28th, the runners' record from the 26th, results from the 27th, and
// GitHub's figures for Cut until the 27th.
func testHistory() *cifeed.History {
	return &cifeed.History{
		Queue: cifeed.QueueHistory{CollectedAt: testNow, State: cifeed.QueueHistoryStateOk, Days: []cifeed.QueueDay{
			{Date: "2026-11-26", Samples: 288, Entries: []cifeed.TrendEntry{
				{Name: "cut", Samples: 288, WaitingPct: 40, MaxQueued: 6, P90WaitMinutes: ptr(35)},
				{Name: "pillar", Samples: 288, WaitingPct: 0, MaxQueued: 0}}},
			{Date: "2026-11-28", Samples: 180, Entries: []cifeed.TrendEntry{
				{Name: "cut", Samples: 180, WaitingPct: 9, MaxQueued: 2, P90WaitMinutes: ptr(12)},
				{Name: "pillar<b>", Samples: 180, WaitingPct: 80, MaxQueued: 9, P90WaitMinutes: ptr(95)}}},
		}},
		Jobs: &cifeed.JobsHistory{CollectedAt: testNow.Add(-time.Hour), Days: []cifeed.JobsDay{
			{Date: "2026-11-25", ByRepository: []cifeed.RepositoryDay{}, CutByRunner: []cifeed.RunnerDay{
				{Runner: cifeed.RunnerDayRunnerMacStudio, Jobs: 30, Failed: ptr(4)}}, Github: true},
			{Date: "2026-11-26", RunnerRecord: true, Github: true,
				ByRepository: []cifeed.RepositoryDay{{Repository: "cut-watch/cut", Jobs: 20, JobMinutesMean: ptr(5.5)}},
				CutByRunner:  []cifeed.RunnerDay{{Runner: cifeed.RunnerDayRunnerMacStudio, Jobs: 20, Failed: ptr(1)}}},
			{Date: "2026-11-27", RunnerRecord: true, Results: true, Github: true,
				ByRepository: []cifeed.RepositoryDay{{Repository: "ky1ejs/pillar", Jobs: 12, JobMinutesMean: ptr(18.0),
					WithResult: ptr(5), Failed: ptr(2)}},
				CutByRunner: []cifeed.RunnerDay{{Runner: cifeed.RunnerDayRunnerMacStudio, Jobs: 0}}},
			{Date: "2026-11-28", RunnerRecord: true, Results: true,
				ByRepository: []cifeed.RepositoryDay{}, CutByRunner: []cifeed.RunnerDay{}},
		}},
	}
}

func chartNamed(t *testing.T, v *ciHistoryView, title string) ciChart {
	t.Helper()
	for _, c := range v.Charts {
		if c.Title == title {
			return c
		}
	}
	t.Fatalf("no chart %q", title)
	return ciChart{}
}

func rowFor(c ciChart, day string) []string {
	for _, r := range c.Rows {
		if r.Date == day {
			return r.Values
		}
	}
	return nil
}

func TestCIHistorySpansAWeekAtLeast(t *testing.T) {
	v := buildCIHistory(testHistory(), testNow)
	if v.Days != "Nov 22 to Nov 28" {
		t.Fatalf("days %q, want the week to the newest day", v.Days)
	}
	if len(v.Charts) != 4 {
		t.Fatalf("%d charts", len(v.Charts))
	}
	if buildCIHistory(nil, testNow) != nil {
		t.Fatal("a feed with no history should have no graphs")
	}
	if n := buildCIHistory(&cifeed.History{}, testNow).Note; n != "no days yet" {
		t.Fatalf("note %q", n)
	}
}

// A day a source does not cover has no figure; a covered day a repository
// ran nothing on is zero.
func TestCIHistoryGapsAreNotZeros(t *testing.T) {
	v := buildCIHistory(testHistory(), testNow)
	wait := chartNamed(t, v, "p90 wait in the queue")
	if got := rowFor(wait, "Nov 27"); got != nil {
		t.Fatalf("the 27th was not sampled, but has a row: %v", got)
	}
	// Pillar on the 26th: sampled, nothing waited.
	if got := rowFor(wait, "Nov 26"); strings.Join(got, ",") != "35m,0m,\u2014" {
		t.Fatalf("the 26th's waits: %v", got)
	}
	jobs := chartNamed(t, v, "jobs a day")
	if got := rowFor(jobs, "Nov 25"); got != nil {
		t.Fatalf("the record had not begun on the 25th, but it has a row: %v", got)
	}
	if got := rowFor(jobs, "Nov 28, so far"); strings.Join(got, ",") != "0,0" {
		t.Fatalf("the 28th, covered with no jobs: %v", got)
	}
	length := chartNamed(t, v, "mean job length")
	if got := rowFor(length, "Nov 28, so far"); got != nil {
		t.Fatalf("no jobs on the 28th, so no length: %v", got)
	}
	failed := chartNamed(t, v, "failed jobs")
	if got := rowFor(failed, "Nov 26"); strings.Join(got, ",") != "\u2014,\u2014,1" {
		t.Fatalf("the 26th had no results, only GitHub's count: %v", got)
	}
	if got := rowFor(failed, "Nov 28, so far"); strings.Join(got, ",") != "0,0,\u2014" {
		t.Fatalf("the 28th: results, no GitHub fetch: %v", got)
	}
}

// cut is the same colour in every chart, whether it is the queue's entry
// or the repository cut-watch/cut.
func TestCIHistoryColoursFollowTheName(t *testing.T) {
	v := buildCIHistory(testHistory(), testNow)
	class := map[string]map[string]bool{}
	for _, c := range v.Charts {
		for _, s := range c.Series {
			key := repoKey(s.Name)
			if strings.HasPrefix(s.Name, "cut,") {
				key = "github"
			}
			if class[key] == nil {
				class[key] = map[string]bool{}
			}
			class[key][s.Class] = true
		}
	}
	if len(class["cut"]) != 1 || len(class["pillar"]) != 1 {
		t.Fatalf("colours by name: %v", class)
	}
	if class["cut"]["s1"] != true || class["github"]["s1"] {
		t.Fatalf("cut should be the first colour, and GitHub's count another: %v", class)
	}
}

func TestCIHistoryNotes(t *testing.T) {
	h := testHistory()
	h.Jobs = nil
	h.Queue.State = cifeed.QueueHistoryStateUnreadable
	v := buildCIHistory(h, testNow)
	if !strings.Contains(v.Charts[0].Note, "could not work out") {
		t.Fatalf("wait note: %q", v.Charts[0].Note)
	}
	if c := chartNamed(t, v, "jobs a day"); !c.Empty || !strings.Contains(c.Note, "no figures yet") {
		t.Fatalf("jobs chart with no jobs history: %+v", c)
	}
	h = testHistory()
	for i := range h.Jobs.Days {
		h.Jobs.Days[i].Results = false
	}
	if c := chartNamed(t, buildCIHistory(h, testNow), "failed jobs"); !strings.Contains(c.Note, "no results yet") {
		t.Fatalf("failed note: %q", c.Note)
	}
	if !buildCIHistory(testHistory(), testNow.Add(4*time.Hour)).Stale {
		t.Fatal("jobs collected 5 hours before should read as stale")
	}
}

func TestCIHistoryDrawsGapsAndLonePoints(t *testing.T) {
	wait := chartNamed(t, buildCIHistory(testHistory(), testNow), "p90 wait in the queue")
	for _, s := range wait.Series {
		// Each entry has two days with a gap between: two lone points, no line.
		if len(s.Lines) != 0 && s.Name != "pillar" {
			t.Errorf("%s: a line across the gap: %v", s.Name, s.Lines)
		}
	}
	if len(wait.Columns) != 7 || wait.Columns[0].Title != "Nov 22: no figures" {
		t.Fatalf("hover columns: %+v", wait.Columns)
	}
}

func TestNiceMax(t *testing.T) {
	for in, want := range map[float64]float64{0: 1, 0.4: 0.5, 3: 5, 12: 20, 95: 100, 100: 100, 101: 200} {
		if got := niceMax(in); got != want {
			t.Errorf("niceMax(%v) = %v, want %v", in, got, want)
		}
	}
}

func TestPageRendersCIHistory(t *testing.T) {
	tmpl := mustTemplate(t)
	v := buildCIView(&cifeed.CIFeed{GeneratedAt: testNow, Slots: cifeed.Slots{CollectedAt: testNow},
		Queue: cifeed.Queue{CollectedAt: testNow, State: cifeed.QueueStateOk},
		Trend: cifeed.Trend{CollectedAt: testNow, State: cifeed.TrendStateOk}, History: testHistory()}, "", testNow)
	var sb strings.Builder
	if err := tmpl.Execute(&sb, pageData{Now: testNow, CI: v}); err != nil {
		t.Fatal(err)
	}
	page := sb.String()
	for _, want := range []string{"<svg viewBox=\"0 0 320 150\"", "p90 wait in the queue", "<polyline class=\"line s",
		"<title>Nov 26: cut 35m, pillar 0m</title>", "<summary>table</summary>"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page has no %q", want)
		}
	}
	if strings.Contains(page, "<b>") {
		t.Error("an entry name reached the page unescaped")
	}
}

// Today, the last day, is drawn dashed and called "so far": its counts
// are not a whole day's.
func TestCIHistoryTodayIsSoFar(t *testing.T) {
	jobs := chartNamed(t, buildCIHistory(testHistory(), testNow), "jobs a day")
	if last := jobs.XLabels[len(jobs.XLabels)-1].Label; last != "Nov 28, so far" {
		t.Fatalf("last day's label %q", last)
	}
	for _, s := range jobs.Series {
		if s.Partial == "" {
			t.Errorf("%s: no dashed line into today", s.Name)
		}
	}
	if c := jobs.Columns[len(jobs.Columns)-1]; !strings.HasPrefix(c.Title, "Nov 28, so far: ") {
		t.Fatalf("today's hover %q", c.Title)
	}
}

// Two repositories with one name under different owners stay two lines,
// each named in full.
func TestCIHistoryRepositoriesWithOneName(t *testing.T) {
	h := testHistory()
	h.Jobs.Days[3].ByRepository = []cifeed.RepositoryDay{
		{Repository: "a/app", Jobs: 1, JobMinutesMean: ptr(2.0)}, {Repository: "b/app", Jobs: 5, JobMinutesMean: ptr(9.0)}}
	jobs := chartNamed(t, buildCIHistory(h, testNow), "jobs a day")
	classes := map[string]string{}
	for _, s := range jobs.Series {
		classes[s.Name] = s.Class
	}
	if classes["a/app"] == "" || classes["b/app"] == "" || classes["a/app"] == classes["b/app"] {
		t.Fatalf("two repositories named app: %v", classes)
	}
	if got := rowFor(jobs, "Nov 28, so far"); strings.Join(got, ",") != "1,5,0,0" {
		t.Fatalf("their jobs on the 28th: %v", got)
	}
}

func TestCIHistoryLegendWhenALineIsNotNamed(t *testing.T) {
	h := testHistory()
	h.Jobs = nil
	h.Queue.Days = h.Queue.Days[:1]
	h.Queue.Days[0].Entries = h.Queue.Days[0].Entries[:1]
	h.Queue.Days = append(h.Queue.Days, cifeed.QueueDay{Date: "2026-11-28", Samples: 1, Entries: []cifeed.TrendEntry{}})
	wait := chartNamed(t, buildCIHistory(h, testNow), "p90 wait in the queue")
	if len(wait.Series) != 1 || wait.Series[0].EndLabel != "" || !wait.Legend {
		t.Fatalf("one line that stops before today needs the legend: %+v", wait)
	}
}

// A repository's day with a job of no result is a gap in the failures,
// not a count of the ones that had one.
func TestCIHistoryFailuresWithAJobOfNoResult(t *testing.T) {
	failed := chartNamed(t, buildCIHistory(testHistory(), testNow), "failed jobs")
	// Pillar on the 27th: 12 jobs, 5 with a result.
	if got := rowFor(failed, "Nov 27"); strings.Join(got, ",") != "0,\u2014,0" {
		t.Fatalf("the 27th: %v", got)
	}
	h := testHistory()
	h.Jobs.Days[2].ByRepository[0].WithResult = ptr(12)
	failed = chartNamed(t, buildCIHistory(h, testNow), "failed jobs")
	if got := rowFor(failed, "Nov 27"); strings.Join(got, ",") != "0,2,0" {
		t.Fatalf("the 27th, every job with a result: %v", got)
	}
}

// A source that covered earlier days but not today has stopped, and the
// graphs say so.
func TestCIHistoryStaleWhenASourceStops(t *testing.T) {
	h := testHistory()
	h.Jobs.Days[3].Github = true
	if buildCIHistory(h, testNow).Stale {
		t.Fatal("every source covers today: not stale")
	}
	h.Jobs.Days[3].RunnerRecord, h.Jobs.Days[3].Results = false, false
	if !buildCIHistory(h, testNow).Stale {
		t.Fatal("the runners' record stopped before today: stale")
	}
	if !buildCIHistory(testHistory(), testNow).Stale {
		t.Fatal("GitHub's figures stopped before today: stale")
	}
}
