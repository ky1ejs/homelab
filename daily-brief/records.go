package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Old days' records: RECORD_RETENTION_DAYS.
//
// Every job here acts on a day only while issues/published/<date>/ exists:
// the voice job renders it, the podcast job uploads it, the publisher emails
// it. Each job's own record of a day is what stops it doing that day twice.
// So the order of deletion is the whole safety argument:
//
//  1. write.sh, the only writer of issues/, deletes published/<date>/ once
//     it is older than RECORD_RETENTION_DAYS. A day with no issue is a day
//     no job touches.
//  2. Each other job deletes its own record of a day only once that day is
//     older than RECORD_RETENTION_DAYS AND its issue is already gone.
//
// A record never goes while its issue is there, so no job can find an issue
// with no record of what it already did for it. The one way to meet a pruned
// day again is a clock that goes back past the cutoff and has the writer
// write it anew; write.sh refuses a scheduled run when an issue dated after
// today exists, which is the sign of that. The jobs' own lookbacks
// (LOOKBACK_DAYS, at most maxLookbackDays) and the writer's two earlier
// issues sit well inside minRecordRetentionDays, so an issue a job still
// looks at is never the one deleted either.
//
// Each job decides from its own volume and the issues volume, which every job
// mounts. No job can delete another's records: compose gives each write
// access to its own volume only.

const (
	// LOOKBACK_DAYS' upper bound.
	maxLookbackDays = 7
	// The smallest RECORD_RETENTION_DAYS other than 0. Over four times
	// maxLookbackDays, so a typo cannot reach into the days the jobs still
	// work on.
	minRecordRetentionDays = 30
	maxRecordRetentionDays = 3650
	// Days kept when RECORD_RETENTION_DAYS is not set.
	defaultRecordRetentionDays = "365"
)

// recordRetentionVar reads RECORD_RETENTION_DAYS: 0 keeps every record, and
// anything else must be from minRecordRetentionDays to maxRecordRetentionDays.
func recordRetentionVar(getenv func(string, string) string, errs *[]error) int {
	const name = "RECORD_RETENTION_DAYS"
	// One to four digits, as voice.py and write.sh read it, so all four
	// containers agree on what a value means.
	raw := strings.TrimSpace(getenv(name, defaultRecordRetentionDays))
	n, err := strconv.Atoi(raw)
	if err != nil || len(raw) > 4 || strings.ContainsAny(raw, "+-") ||
		(n != 0 && (n < minRecordRetentionDays || n > maxRecordRetentionDays)) {
		*errs = append(*errs, fmt.Errorf("%s must be 0, to keep every record, or a whole number from %d to %d",
			name, minRecordRetentionDays, maxRecordRetentionDays))
	}
	return n
}

// recordCutoff is the first date kept: anything dated before it may go.
func recordCutoff(now time.Time, days int) string {
	return now.AddDate(0, 0, -days).Format(time.DateOnly)
}

// issueGone reports that issues/published/<date>/ is certainly not there.
// Any error but "does not exist" counts as there, so a day is kept when the
// issues volume cannot be read.
func issueGone(issuesDir, date string) bool {
	_, err := os.Lstat(filepath.Join(issuesDir, "published", date))
	return errors.Is(err, os.ErrNotExist)
}

// recordDate returns the date a file in a records directory belongs to: d
// for "<d>.json", and for writeFileAtomic's temp copy ".<d>.json.<n>.tmp",
// which a process killed mid-write leaves behind.
func recordDate(name string) (string, bool) {
	if d, ok := strings.CutSuffix(name, ".json"); ok && validDate(d) {
		return d, true
	}
	if rest, ok := strings.CutPrefix(name, "."); ok && strings.HasSuffix(name, ".tmp") {
		if d, _, ok := strings.Cut(rest, ".json."); ok && validDate(d) {
			return d, true
		}
	}
	return "", false
}

// pruneRecords deletes the files in dir that belong to a date before cutoff
// whose issue is gone, unless keep says that date's record is still needed.
// It deletes only regular files and links, never a directory, and returns
// how many it deleted.
func pruneRecords(dir, issuesDir, cutoff string, keep func(date string) bool) (int, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var errs []error
	n := 0
	for _, e := range entries {
		date, ok := recordDate(e.Name())
		if !ok || date >= cutoff || e.IsDir() || !issueGone(issuesDir, date) {
			continue
		}
		if keep != nil && keep(date) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		n++
	}
	if len(errs) > 0 {
		return n, fmt.Errorf("deleting old records: %w", errors.Join(errs...))
	}
	return n, nil
}
