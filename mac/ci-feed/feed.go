package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"regexp"
	"syscall"
	"time"
)

// maxFeedBytes caps the file the collector writes. A whole feed is a few
// kilobytes: the schema caps every list.
const maxFeedBytes = 256 << 10

var (
	entryRE      = regexp.MustCompile(`^[A-Za-z0-9._-]{1,40}$`)
	slotRE       = regexp.MustCompile(`^[0-9]{1,3}$`)
	phaseRE      = regexp.MustCompile(`^[a-z-]{1,24}$`)
	repositoryRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,40}/[A-Za-z0-9._-]{1,100}$`)
	commitRE     = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// feedServer serves the file mac/diag-mcp's collector writes. It reads it
// on every request, so a call sees the collector's last write, and passes
// on only what the schema's types hold: the file is decoded strictly into
// them, checked, and encoded again, so a field the schema does not name, or
// a name it does not allow, never reaches a caller.
type feedServer struct {
	path string
	log  *log.Logger
}

var _ StrictServerInterface = (*feedServer)(nil)

func (s *feedServer) GetCI(_ context.Context, _ GetCIRequestObject) (GetCIResponseObject, error) {
	f, err := readFeed(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return GetCI503JSONResponse{Code: NoFeed}, nil
	case err != nil:
		s.log.Printf("the feed could not be served: %v", err)
		return GetCI503JSONResponse{Code: UnreadableFeed}, nil
	}
	return GetCI200JSONResponse(*f), nil
}

// readFeed opens the file without following a link, reads no more than
// maxFeedBytes and takes nothing but a regular file.
func readFeed(path string) (*CIFeed, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	st, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	b, err := io.ReadAll(io.LimitReader(file, maxFeedBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxFeedBytes {
		return nil, fmt.Errorf("%s is over %d bytes", path, maxFeedBytes)
	}
	return parseFeed(b)
}

func parseFeed(b []byte) (*CIFeed, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var f CIFeed
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("the feed does not match the schema: %w", err)
	}
	if dec.More() {
		return nil, errors.New("the feed holds more than one value")
	}
	if err := validate(&f); err != nil {
		return nil, err
	}
	return &f, nil
}

// validate checks what the schema says and the types cannot: the patterns,
// the limits on each list and the ranges. The collector writes nothing
// else, so a failure here is a bug or a file someone else wrote.
func validate(f *CIFeed) error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	nonneg := func(what string, v int) {
		if v < 0 {
			bad("%s is negative", what)
		}
	}
	nonnegPtr := func(what string, v *int) {
		if v != nil {
			nonneg(what, *v)
		}
	}
	pct := func(what string, v *int) {
		if v != nil && (*v < 0 || *v > 100) {
			bad("%s is not a percentage", what)
		}
	}
	number := func(what string, v *float64) {
		if v != nil && !(*v >= 0) {
			bad("%s is not a non-negative number", what)
		}
	}
	trendEntries := func(name string, entries []TrendEntry) {
		if len(entries) > 20 {
			bad("%s.entries has %d entries", name, len(entries))
		}
		for i, e := range entries {
			at := fmt.Sprintf("%s.entries[%d]", name, i)
			if !entryRE.MatchString(e.Name) {
				bad("%s.name is not an entry name", at)
			}
			nonneg(at+".samples", e.Samples)
			pct(at+".waiting_pct", &e.WaitingPct)
			nonneg(at+".max_queued", e.MaxQueued)
			nonnegPtr(at+".max_wait_minutes", e.MaxWaitMinutes)
			nonnegPtr(at+".p90_wait_minutes", e.P90WaitMinutes)
		}
	}
	day := func(at string, d Day) time.Time {
		t, err := time.Parse(time.DateOnly, d)
		if err != nil {
			bad("%s.date is not a day", at)
		}
		return t
	}
	// A list of days: at most 31, oldest first, none twice.
	days := func(name string, dates []time.Time) {
		if len(dates) > 31 {
			bad("%s has %d days", name, len(dates))
		}
		for i := 1; i < len(dates); i++ {
			if !dates[i].After(dates[i-1]) {
				bad("%s[%d] is not after the day before it", name, i)
			}
		}
	}

	if f.GeneratedAt.IsZero() {
		bad("generated_at is missing")
	}
	s := f.Slots
	if s.CollectedAt.IsZero() {
		bad("slots.collected_at is missing")
	}
	nonneg("slots.total", s.Total)
	nonneg("slots.busy", s.Busy)
	if s.Items == nil {
		bad("slots.items is missing")
	}
	if len(s.Items) > 16 {
		bad("slots.items has %d slots", len(s.Items))
	}
	for i, it := range s.Items {
		if !slotRE.MatchString(it.Slot) {
			bad("slots.items[%d].slot is not a slot number", i)
		}
		if it.Phase != nil && !phaseRE.MatchString(*it.Phase) {
			bad("slots.items[%d].phase is not a phase word", i)
		}
		nonnegPtr(fmt.Sprintf("slots.items[%d].phase_minutes", i), it.PhaseMinutes)
		if j := it.Job; j != nil {
			// The dashboard builds links from these: each its pattern.
			if !it.Busy {
				bad("slots.items[%d].job is on a slot that is not busy", i)
			}
			if !repositoryRE.MatchString(j.Repository) {
				bad("slots.items[%d].job.repository is not owner/name", i)
			}
			if j.RunId < 1 {
				bad("slots.items[%d].job.run_id is not a run", i)
			}
			if j.Commit != nil && !commitRE.MatchString(*j.Commit) {
				bad("slots.items[%d].job.commit is not a commit", i)
			}
			if j.PullRequest != nil && (*j.PullRequest < 1 || *j.PullRequest > 999999999) {
				bad("slots.items[%d].job.pull_request is not a pull request number", i)
			}
			if j.PolledSecondsAgo < 0 || j.PolledSecondsAgo > 600 {
				bad("slots.items[%d].job.polled_seconds_ago is not under 10 minutes", i)
			}
		}
	}

	q := f.Queue
	if q.CollectedAt.IsZero() {
		bad("queue.collected_at is missing")
	}
	if !q.State.Valid() {
		bad("queue.state is not a state")
	}
	if q.Entries == nil {
		bad("queue.entries is missing")
	}
	if q.State != QueueStateOk && len(q.Entries) > 0 {
		bad("queue.entries is not empty while queue.state is %s", q.State)
	}
	if len(q.Entries) > 20 {
		bad("queue.entries has %d entries", len(q.Entries))
	}
	for i, e := range q.Entries {
		if !entryRE.MatchString(e.Name) {
			bad("queue.entries[%d].name is not an entry name", i)
		}
		nonneg(fmt.Sprintf("queue.entries[%d].queued", i), e.Queued)
		nonneg(fmt.Sprintf("queue.entries[%d].polled_seconds_ago", i), e.PolledSecondsAgo)
		nonnegPtr(fmt.Sprintf("queue.entries[%d].oldest_wait_minutes", i), e.OldestWaitMinutes)
	}

	if f.Trend.CollectedAt.IsZero() {
		bad("trend.collected_at is missing")
	}
	if !f.Trend.State.Valid() {
		bad("trend.state is not a state")
	}
	for _, tw := range []struct {
		name string
		w    TrendWindow
	}{{"trend.last_24h", f.Trend.Last24h}, {"trend.last_7d", f.Trend.Last7d}} {
		name, w := tw.name, tw.w
		nonneg(name+".samples", w.Samples)
		pct(name+".slots_busy_pct", w.SlotsBusyPct)
		pct(name+".all_slots_busy_pct", w.AllSlotsBusyPct)
		if w.Entries == nil {
			bad("%s.entries is missing", name)
		}
		trendEntries(name, w.Entries)
	}

	if w := f.LastWeek; w != nil {
		if w.CollectedAt.IsZero() {
			bad("last_week.collected_at is missing")
		}
		number("last_week.cut_data_age_hours", w.CutDataAgeHours)
		if w.CutByRunner == nil || w.ByRepository == nil {
			bad("last_week's lists are missing")
		}
		if len(w.CutByRunner) > 3 {
			bad("last_week.cut_by_runner has %d rows", len(w.CutByRunner))
		}
		for i, r := range w.CutByRunner {
			at := fmt.Sprintf("last_week.cut_by_runner[%d]", i)
			if !r.Runner.Valid() {
				bad("%s.runner is not a runner kind", at)
			}
			nonnegPtr(at+".jobs", r.Jobs)
			nonnegPtr(at+".failed", r.Failed)
			nonnegPtr(at+".never_ran", r.NeverRan)
			number(at+".minutes", r.Minutes)
			number(at+".wait_median_s", r.WaitMedianS)
			number(at+".wait_p90_s", r.WaitP90S)
			number(at+".wait_max_s", r.WaitMaxS)
		}
		if len(w.ByRepository) > 20 {
			bad("last_week.by_repository has %d rows", len(w.ByRepository))
		}
		for i, r := range w.ByRepository {
			at := fmt.Sprintf("last_week.by_repository[%d]", i)
			if !repositoryRE.MatchString(r.Repository) {
				bad("%s.repository is not a repository name", at)
			}
			nonnegPtr(at+".jobs", r.Jobs)
			number(at+".minutes", r.Minutes)
			number(at+".job_minutes_mean", r.JobMinutesMean)
			number(at+".provision_minutes_mean", r.ProvisionMinutesMean)
			nonnegPtr(at+".with_result", r.WithResult)
			nonnegPtr(at+".failed", r.Failed)
		}
	}

	if h := f.History; h != nil {
		q := h.Queue
		if q.CollectedAt.IsZero() {
			bad("history.queue.collected_at is missing")
		}
		if !q.State.Valid() {
			bad("history.queue.state is not a state")
		}
		if q.Days == nil {
			bad("history.queue.days is missing")
		}
		if q.State != QueueHistoryStateOk && len(q.Days) > 0 {
			bad("history.queue.days is not empty while its state is %s", q.State)
		}
		dates := make([]time.Time, len(q.Days))
		for i, d := range q.Days {
			at := fmt.Sprintf("history.queue.days[%d]", i)
			dates[i] = day(at, d.Date)
			nonneg(at+".samples", d.Samples)
			pct(at+".slots_busy_pct", d.SlotsBusyPct)
			pct(at+".all_slots_busy_pct", d.AllSlotsBusyPct)
			if d.Entries == nil {
				bad("%s.entries is missing", at)
			}
			trendEntries(at, d.Entries)
		}
		days("history.queue.days", dates)

		j := h.Jobs
		if j == nil {
			j = &JobsHistory{CollectedAt: f.GeneratedAt, Days: []JobsDay{}}
		}
		if j.CollectedAt.IsZero() {
			bad("history.jobs.collected_at is missing")
		}
		if j.Days == nil {
			bad("history.jobs.days is missing")
		}
		dates = make([]time.Time, len(j.Days))
		for i, d := range j.Days {
			at := fmt.Sprintf("history.jobs.days[%d]", i)
			dates[i] = day(at, d.Date)
			if d.ByRepository == nil || d.CutByRunner == nil {
				bad("%s's lists are missing", at)
			}
			if len(d.ByRepository) > 20 {
				bad("%s.by_repository has %d rows", at, len(d.ByRepository))
			}
			if !d.RunnerRecord && len(d.ByRepository) > 0 {
				bad("%s.by_repository is not empty on a day the record does not cover", at)
			}
			for k, r := range d.ByRepository {
				rat := fmt.Sprintf("%s.by_repository[%d]", at, k)
				if !repositoryRE.MatchString(r.Repository) {
					bad("%s.repository is not a repository name", rat)
				}
				nonneg(rat+".jobs", r.Jobs)
				number(rat+".job_minutes_mean", r.JobMinutesMean)
				number(rat+".job_minutes_p90", r.JobMinutesP90)
				nonnegPtr(rat+".with_result", r.WithResult)
				nonnegPtr(rat+".failed", r.Failed)
				if !d.Results && (r.WithResult != nil || r.Failed != nil) {
					bad("%s has failures on a day results do not cover", rat)
				}
			}
			if len(d.CutByRunner) > 3 {
				bad("%s.cut_by_runner has %d rows", at, len(d.CutByRunner))
			}
			if !d.Github && len(d.CutByRunner) > 0 {
				bad("%s.cut_by_runner is not empty on a day GitHub's figures do not cover", at)
			}
			for k, r := range d.CutByRunner {
				rat := fmt.Sprintf("%s.cut_by_runner[%d]", at, k)
				if !r.Runner.Valid() {
					bad("%s.runner is not a runner kind", rat)
				}
				nonneg(rat+".jobs", r.Jobs)
				nonnegPtr(rat+".failed", r.Failed)
				number(rat+".wait_p90_s", r.WaitP90S)
				number(rat+".wait_max_s", r.WaitMaxS)
			}
		}
		days("history.jobs.days", dates)
	}
	return errors.Join(errs...)
}
