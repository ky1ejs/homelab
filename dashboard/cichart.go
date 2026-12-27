// The CI card's graphs: the feed's history, day by day, drawn as small
// line charts on the server, so the page needs no script for them.
//
// Each chart has one measure on one axis. A series keeps its colour in
// every chart, by its name (a queue entry's, or a repository's last part),
// so cut is the same colour in the wait chart and the jobs chart. A day a
// source does not cover is a gap in the line, never a zero: zero is a day
// with nothing, which the feed says apart. Every value is also in each
// chart's table, under its details, for a reader who cannot hover or
// cannot tell the colours apart.
package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ky1ejs/homelab/dashboard/cifeed"
)

const (
	// The drawing's own units: the SVG scales to the card.
	chartW, chartH = 320.0, 150.0
	plotL, plotR   = 34.0, chartW - 70.0
	plotT, plotB   = 10.0, chartH - 22.0
	// The fewest days a chart spans, so three days of history read as
	// three days, not as a full chart.
	chartMinDays = 7
	// The series colours, ui.html's --s1 to --s8, in this order.
	chartSlots = 8
)

type ciChart struct {
	Title string
	// Note says what the chart counts, or why it has no figures.
	Note  string
	Empty bool
	// Legend is shown for two series or more, or for one whose line is
	// not named at its end.
	Legend  bool
	Series  []ciSeries
	Grid    []ciGridLine
	XLabels []ciXLabel
	Columns []ciColumn
	// Table is the same figures as text: a header of series names, then a
	// row a day.
	Head []string
	Rows []ciTableRow
	W, H float64
}

type ciSeries struct {
	Name  string
	Class string
	// Lines are the runs of days with figures; a gap ends one.
	Lines []string
	// Partial is the line into the last day, dashed: that day is today,
	// so far, and its counts are not a day's yet.
	Partial string
	// Dots mark a day with figures on neither side, which no line shows.
	Dots     []ciPoint
	End      ciPoint
	EndLabel string
	// Label is where EndLabel starts: just right of the last point.
	Label  ciPoint
	HasEnd bool
}

type ciPoint struct{ X, Y float64 }

type ciGridLine struct {
	Y     float64
	Label string
}

type ciXLabel struct {
	X      float64
	Label  string
	Anchor string
}

// ciColumn is one day's hover area, across the whole plot's height: the
// reader aims at a date, not at a 2px line, and its title lists every
// series that day.
type ciColumn struct {
	X, W  float64
	Title string
}

type ciTableRow struct {
	Date   string
	Values []string
}

// chartSeries is a series before drawing: a value for each day, nil where
// there is none.
type chartSeries struct {
	// key tells series apart in a chart, colour picks their colour across
	// charts, short names one at its line's end.
	key, colour, name, short string
	values                   map[string]float64
}

// ciHistoryView is the graphs, or the note that says why there are none.
type ciHistoryView struct {
	Charts []ciChart
	Note   string
	// Stale says the jobs' days are older than the weekly report's limit.
	Stale bool
	Days  string
}

func buildCIHistory(h *cifeed.History, now time.Time) *ciHistoryView {
	if h == nil {
		return nil
	}
	v := &ciHistoryView{}
	var queue, jobs []string
	for _, d := range h.Queue.Days {
		queue = append(queue, d.Date)
	}
	if h.Jobs != nil {
		for _, d := range h.Jobs.Days {
			jobs = append(jobs, d.Date)
		}
		v.Stale = now.Sub(h.Jobs.CollectedAt) > ciWeekStaleAfter
		// A source that covered earlier days but not today stopped: the
		// runners' record was last copied, or GitHub's figures last
		// fetched, before today.
		if n := len(h.Jobs.Days); n > 0 {
			last := h.Jobs.Days[n-1]
			for _, d := range h.Jobs.Days[:n-1] {
				if (d.RunnerRecord && !last.RunnerRecord) || (d.Github && !last.Github) {
					v.Stale = true
				}
			}
		}
	}
	days := chartDays(append(append([]string{}, queue...), jobs...))
	if len(days) == 0 {
		v.Note = "no days yet"
		return v
	}
	v.Days = shortDay(days[0]) + " to " + shortDay(days[len(days)-1])
	// The last day is today on the Studio, so far, when it is the jobs'
	// last: mac-usage lists every day to today. With no jobs' days, the
	// queue's last sampled day is taken as today.
	today := ""
	if len(jobs) > 0 {
		today = jobs[len(jobs)-1]
	} else if len(queue) > 0 {
		today = queue[len(queue)-1]
	}
	partial := today == days[len(days)-1]

	// The wait: each entry's 90th-percentile oldest wait on the days it
	// was sampled, 0 on a sampled day when nothing waited.
	wait := map[string]*chartSeries{}
	for _, d := range h.Queue.Days {
		for _, e := range d.Entries {
			s := seriesFor(wait, e.Name, e.Name)
			s.values[d.Date] = float64(intOr(e.P90WaitMinutes, 0))
		}
	}
	waitChart := ciChart{Title: "p90 wait in the queue",
		Note: "the oldest queued job's wait, sampled every 5 minutes"}
	if h.Queue.State != cifeed.QueueHistoryStateOk {
		waitChart.Note = "no figures: the Studio could not work out the queue's days"
	}

	jobsN := map[string]*chartSeries{}
	length := map[string]*chartSeries{}
	failed := map[string]*chartSeries{}
	var cutGitHub *chartSeries
	results := false
	unknown := map[string]bool{}
	if h.Jobs != nil {
		for _, d := range h.Jobs.Days {
			if d.RunnerRecord {
				for _, r := range d.ByRepository {
					seriesFor(jobsN, r.Repository, r.Repository).values[d.Date] = float64(r.Jobs)
					if r.JobMinutesMean != nil && r.Jobs > 0 {
						seriesFor(length, r.Repository, r.Repository).values[d.Date] = *r.JobMinutesMean
					}
				}
			}
			if d.Results {
				results = true
				for _, r := range d.ByRepository {
					fs := seriesFor(failed, r.Repository, r.Repository)
					// A day with a job of no result is a gap: that job may
					// have failed, so the day's count is not known.
					if r.WithResult == nil || *r.WithResult < r.Jobs {
						unknown[r.Repository+"\x00"+d.Date] = true
						continue
					}
					fs.values[d.Date] = float64(intOr(r.Failed, 0))
				}
			}
			if d.Github {
				for _, k := range d.CutByRunner {
					if k.Runner == cifeed.RunnerDayRunnerMacStudio {
						if cutGitHub == nil {
							cutGitHub = &chartSeries{key: "\x00github", colour: "\x00github", name: "cut, as GitHub counts it",
								short: "cut, GitHub", values: map[string]float64{}}
						}
						cutGitHub.values[d.Date] = float64(intOr(k.Failed, 0))
					}
				}
			}
		}
		// Every repository with jobs has a failures line once results
		// begin, though it ran none since. A covered day with no row for
		// a repository is a day it ran none: zero jobs and zero failures,
		// but no length.
		if results {
			for key, s := range jobsN {
				seriesFor(failed, key, s.name)
			}
		}
		for _, d := range h.Jobs.Days {
			for _, set := range []struct {
				m  map[string]*chartSeries
				on bool
			}{{jobsN, d.RunnerRecord}, {failed, d.Results}} {
				if !set.on {
					continue
				}
				for _, s := range set.m {
					if _, ok := s.values[d.Date]; !ok && !unknown[s.key+"\x00"+d.Date] {
						s.values[d.Date] = 0
					}
				}
			}
		}
	}

	// Two repositories with one name under different owners keep their
	// whole names, for their colours and their labels both.
	owners := map[string]map[string]bool{}
	for _, m := range []map[string]*chartSeries{jobsN, length, failed} {
		for _, s := range m {
			if owners[s.short] == nil {
				owners[s.short] = map[string]bool{}
			}
			owners[s.short][s.name] = true
		}
	}
	for _, m := range []map[string]*chartSeries{jobsN, length, failed} {
		for _, s := range m {
			if len(owners[s.short]) > 1 {
				s.colour, s.short = s.name, s.name
			}
		}
	}
	// Colours by name across every chart, then GitHub's line after them.
	keys := map[string]bool{}
	for _, m := range []map[string]*chartSeries{wait, jobsN, length, failed} {
		for _, s := range m {
			keys[s.colour] = true
		}
	}
	order := make([]string, 0, len(keys))
	for k := range keys {
		order = append(order, k)
	}
	sort.Strings(order)
	slot := map[string]int{}
	for i, k := range order {
		slot[k] = i
	}
	if cutGitHub != nil {
		slot[cutGitHub.colour] = len(order)
	}

	minutes := func(v float64) string { return durationText(time.Duration(v * float64(time.Minute))) }
	count := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

	v.Charts = append(v.Charts, drawChart(waitChart, days, sorted(wait), slot, partial, minutes))
	jobsNote := "Studio jobs a day, from its runners' own record"
	lengthNote := "the mean Studio job's length"
	failNote := "failed or stopped Studio jobs a day, not counting cancelled ones; a day with a job of no result is a gap"
	if h.Jobs == nil {
		jobsNote = "no figures yet: the Studio's hourly report has no days in it"
		lengthNote, failNote = jobsNote, jobsNote
	} else if !results {
		failNote = "the Studio's runners have recorded no results yet"
		if cutGitHub != nil {
			failNote += "; Cut's Studio jobs that failed, as GitHub counts them"
		}
	} else if cutGitHub != nil {
		failNote += "; Cut's as GitHub counts them too"
	}
	v.Charts = append(v.Charts, drawChart(ciChart{Title: "jobs a day", Note: jobsNote}, days, sorted(jobsN), slot, partial, count))
	v.Charts = append(v.Charts, drawChart(ciChart{Title: "mean job length", Note: lengthNote}, days, sorted(length), slot, partial, minutes))
	fs := sorted(failed)
	if cutGitHub != nil {
		fs = append(fs, cutGitHub)
	}
	v.Charts = append(v.Charts, drawChart(ciChart{Title: "failed jobs", Note: failNote}, days, fs, slot, partial, count))
	return v
}

func seriesFor(m map[string]*chartSeries, key, name string) *chartSeries {
	s, ok := m[key]
	if !ok {
		short := repoKey(name)
		s = &chartSeries{key: key, colour: short, name: name, short: short, values: map[string]float64{}}
		m[key] = s
	}
	return s
}

func sorted(m map[string]*chartSeries) []*chartSeries {
	out := make([]*chartSeries, 0, len(m))
	for _, s := range m {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	return out
}

// repoKey is a repository's colour key: its name after the owner, so
// cut-watch/cut matches the queue's cut.
func repoKey(repo string) string {
	if i := strings.LastIndex(repo, "/"); i >= 0 {
		return repo[i+1:]
	}
	return repo
}

func intOr(v *int, or int) int {
	if v == nil {
		return or
	}
	return *v
}

// chartDays is every day from the earliest with figures to the latest, at
// least chartMinDays, as YYYY-MM-DD. Dates that do not parse are skipped:
// the server has already refused a feed with one.
func chartDays(dates []string) []string {
	var first, last time.Time
	for _, d := range dates {
		t, err := time.Parse(time.DateOnly, d)
		if err != nil {
			continue
		}
		if first.IsZero() || t.Before(first) {
			first = t
		}
		if t.After(last) {
			last = t
		}
	}
	if first.IsZero() {
		return nil
	}
	if span := last.AddDate(0, 0, -(chartMinDays - 1)); span.Before(first) {
		first = span
	}
	var out []string
	for t := first; !t.After(last) && len(out) < 62; t = t.AddDate(0, 0, 1) {
		out = append(out, t.Format(time.DateOnly))
	}
	return out
}

func shortDay(d string) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return d
	}
	return t.Format("Jan 2")
}

// niceMax is the top of the axis: the smallest of 1, 2 or 5 times a power
// of ten at or above the largest value, so the gridlines fall on round
// numbers.
func niceMax(v float64) float64 {
	if v <= 0 {
		return 1
	}
	p := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 2, 5, 10} {
		if m*p >= v {
			return m * p
		}
	}
	return 10 * p
}

func drawChart(c ciChart, days []string, series []*chartSeries, slot map[string]int, partial bool,
	format func(float64) string) ciChart {
	c.W, c.H = chartW, chartH
	top := 0.0
	any := false
	for _, s := range series {
		for _, v := range s.values {
			any = true
			top = math.Max(top, v)
		}
	}
	if !any {
		c.Empty = true
		return c
	}
	top = niceMax(top)
	step := (plotR - plotL) / math.Max(1, float64(len(days)-1))
	x := func(i int) float64 { return plotL + float64(i)*step }
	y := func(v float64) float64 { return plotB - (v/top)*(plotB-plotT) }
	for _, f := range []float64{0, 0.5, 1} {
		c.Grid = append(c.Grid, ciGridLine{Y: y(top * f), Label: format(top * f)})
	}
	last := len(days) - 1
	lastLabel := shortDay(days[last])
	if partial {
		lastLabel += ", so far"
	}
	c.XLabels = []ciXLabel{{X: x(0), Label: shortDay(days[0]), Anchor: "start"},
		{X: x(last), Label: lastLabel, Anchor: "end"}}

	for _, s := range series {
		cs := ciSeries{Name: s.name, Class: fmt.Sprintf("s%d", slot[s.colour]%chartSlots+1)}
		var run []string
		flush := func() {
			if len(run) > 1 {
				cs.Lines = append(cs.Lines, strings.Join(run, " "))
			}
			run = nil
		}
		for i, d := range days {
			v, ok := s.values[d]
			if !ok {
				flush()
				continue
			}
			px, py := x(i), y(v)
			pt := fmt.Sprintf("%.1f,%.1f", px, py)
			if partial && i == last && len(run) > 0 {
				cs.Partial = run[len(run)-1] + " " + pt
				flush()
			} else {
				run = append(run, pt)
			}
			_, before := s.values[dayAt(days, i-1)]
			_, after := s.values[dayAt(days, i+1)]
			if !before && !after {
				cs.Dots = append(cs.Dots, ciPoint{px, py})
			}
			cs.End, cs.EndLabel, cs.HasEnd = ciPoint{px, py}, s.short+" "+format(v), true
			cs.Label = ciPoint{px + 6, py + 3}
		}
		flush()
		// A line that stops before the last day is named in the legend,
		// which then shows, not beside its last point inside the plot.
		if _, ok := s.values[days[last]]; !ok {
			cs.EndLabel = ""
		}
		c.Series = append(c.Series, cs)
	}
	// End labels only where they stand apart; the legend and the table
	// carry the names either way.
	for i := range c.Series {
		for j := range c.Series {
			if i != j && c.Series[i].HasEnd && c.Series[j].HasEnd &&
				math.Abs(c.Series[i].End.Y-c.Series[j].End.Y) < 11 {
				c.Series[i].EndLabel = ""
			}
		}
	}

	c.Legend = len(c.Series) > 1
	for _, s := range c.Series {
		if s.EndLabel == "" {
			c.Legend = true
		}
	}
	for _, s := range series {
		c.Head = append(c.Head, s.name)
	}
	for i, d := range days {
		row := ciTableRow{Date: shortDay(d)}
		var parts []string
		have := false
		for _, s := range series {
			if v, ok := s.values[d]; ok {
				have = true
				row.Values = append(row.Values, format(v))
				parts = append(parts, s.name+" "+format(v))
			} else {
				row.Values = append(row.Values, "\u2014")
			}
		}
		day := shortDay(d)
		if partial && i == last {
			day += ", so far"
		}
		row.Date = day
		title := day + ": no figures"
		if have {
			c.Rows = append(c.Rows, row)
			title = day + ": " + strings.Join(parts, ", ")
		}
		c.Columns = append(c.Columns, ciColumn{X: x(i) - step/2, W: step, Title: title})
	}
	return c
}

func dayAt(days []string, i int) string {
	if i < 0 || i >= len(days) {
		return ""
	}
	return days[i]
}
