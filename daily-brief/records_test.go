package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRecordRetentionVar(t *testing.T) {
	for raw, want := range map[string]int{"": 365, "0": 0, "30": 30, "0365": 365, "3650": 3650} {
		var errs []error
		got := recordRetentionVar(getenvFrom(map[string]string{"RECORD_RETENTION_DAYS": raw}), &errs)
		if len(errs) != 0 || got != want {
			t.Errorf("%q: got %d, %v", raw, got, errs)
		}
	}
	for _, raw := range []string{"1", "7", "29", "3651", "-30", "+365", "00000", "a year", "365d"} {
		var errs []error
		recordRetentionVar(getenvFrom(map[string]string{"RECORD_RETENTION_DAYS": raw}), &errs)
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "RECORD_RETENTION_DAYS") {
			t.Errorf("%q: accepted, or the error does not name the variable: %v", raw, errs)
		}
	}
	// The floor is what keeps a record inside every job's lookback.
	if minRecordRetentionDays <= maxLookbackDays+2 {
		t.Fatalf("minRecordRetentionDays %d must be well past maxLookbackDays %d", minRecordRetentionDays, maxLookbackDays)
	}
}

func TestBothConfigsReadRecordRetention(t *testing.T) {
	c, err := loadConfig(getenvFrom(goodEnv()))
	if err != nil || c.recordRetentionDays != 365 {
		t.Fatalf("publisher: %v %+v", err, c)
	}
	pc, err := loadPodConfig(getenvFrom(nil))
	if err != nil || pc.recordRetentionDays != 365 {
		t.Fatalf("podcast: %v %+v", err, pc)
	}
	e := goodEnv()
	e["RECORD_RETENTION_DAYS"] = "7"
	if _, err := loadConfig(getenvFrom(e)); err == nil || !strings.Contains(err.Error(), "RECORD_RETENTION_DAYS") {
		t.Errorf("publisher accepted 7: %v", err)
	}
	if _, err := loadPodConfig(getenvFrom(map[string]string{"RECORD_RETENTION_DAYS": "7"})); err == nil {
		t.Error("podcast job accepted 7")
	}
}

func TestRecordDate(t *testing.T) {
	for name, want := range map[string]string{
		"2025-01-31.json":                "2025-01-31",
		".2025-01-31.json.123456789.tmp": "2025-01-31",
		"2025-02-30.json":                "",
		"notes.json":                     "",
		".publish.lock":                  "",
		"2025-01-31.json.bak":            "",
		"2025-01-31":                     "",
		".2025-01-31.json":               "",
	} {
		got, ok := recordDate(name)
		if got != want || ok != (want != "") {
			t.Errorf("%q: got %q %v, want %q", name, got, ok, want)
		}
	}
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// --- The publisher -----------------------------------------------------------

func TestPublisherPrunesOnlyOldDaysWhoseIssueIsGone(t *testing.T) {
	r := newRig(t, false)
	r.p.cfg.recordRetentionDays = 30
	dir := filepath.Join(r.p.cfg.stateDir, "issues")
	put := func(name string) string {
		path := filepath.Join(dir, name)
		writeFile(t, path, []byte(`{"date":"x"}`))
		return path
	}
	oldGone := put("2026-10-01.json")
	oldTemp := put(".2026-10-01.json.42.tmp")
	oldStillThere := put("2026-10-02.json")
	r.publishIssue("2026-10-02", r.now)
	recentGone := put("2026-11-20.json") // older than LOOKBACK_DAYS, inside a month
	notADay := put("notes.json")

	r.tick()
	for path, want := range map[string]bool{
		oldGone: false, oldTemp: false, oldStillThere: true, recentGone: true, notADay: true,
		filepath.Join(r.p.cfg.stateDir, ".publish.lock"): true,
	} {
		if exists(t, path) != want {
			t.Errorf("%s: exists %v, want %v", filepath.Base(path), !want, want)
		}
	}

	r.p.cfg.recordRetentionDays = 0
	keep := put("2026-09-01.json")
	r.tick()
	if !exists(t, keep) {
		t.Error("RECORD_RETENTION_DAYS=0 deleted a record")
	}
}

// The one property that matters: deleting records never sends a day twice.
// A day is emailed, then time runs on past RECORD_RETENTION_DAYS with every
// tick, the writer deleting the issue at its cutoff or days after it. The
// record is there whenever the issue is, and nothing is sent again.
func TestPublisherPruningNeverResends(t *testing.T) {
	for _, tc := range []struct {
		name     string
		writeLag int // days the writer is late deleting the issue
		unknown  bool
	}{
		{"on time", 0, false},
		{"writer a week late", 7, false},
		{"writer three months late", 90, false},
		{"send outcome unknown", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, false)
			r.p.cfg.recordRetentionDays = minRecordRetentionDays
			r.p.cfg.lookbackDays = maxLookbackDays
			if tc.unknown {
				r.mail.err = errFake
			}
			base := r.now
			r.publishIssue(today, base)
			r.p.Tick(context.Background())
			sent := len(r.mail.sent)
			if sent != 1 && !tc.unknown {
				t.Fatalf("sent %d on the day", sent)
			}
			issue := filepath.Join(r.p.cfg.issuesDir, "published", today)
			record := r.p.statePath(today)
			for k := 0; k <= 200; k++ {
				r.now = base.AddDate(0, 0, k).Add(time.Duration(k%3) * 5 * time.Minute)
				if exists(t, issue) && today < recordCutoff(r.now.AddDate(0, 0, -tc.writeLag), r.p.cfg.recordRetentionDays) {
					if err := os.RemoveAll(issue); err != nil {
						t.Fatal(err)
					}
				}
				r.p.Tick(context.Background())
				if len(r.mail.sent) != sent {
					t.Fatalf("day %d: sent again", k)
				}
				if exists(t, issue) && !exists(t, record) {
					t.Fatalf("day %d: the record went while the issue is still there", k)
				}
			}
			if exists(t, record) {
				t.Fatal("the record was never deleted")
			}
		})
	}
}

// --- The podcast job -----------------------------------------------------------

func TestPodcastPrunesOnlyRecordsWithNothingOnTheShow(t *testing.T) {
	r := newPodRig(t)
	r.p.cfg.recordRetentionDays = 30
	r.p.cfg.retentionDays = 0 // episodes kept: their records must be too
	if err := os.MkdirAll(r.p.daysDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	put := func(st *podDay) string {
		t.Helper()
		if err := r.p.saveState(st); err != nil {
			t.Fatal(err)
		}
		return r.p.statePath(st.Date)
	}
	deleted := put(&podDay{Date: "2026-09-01", EpisodeURI: "spotify:episode:OLDEPISODE01", Deleted: true})
	gaveUp := put(&podDay{Date: "2026-09-02", GaveUp: gaveUpVoice})
	onShow := put(&podDay{Date: "2026-09-03", EpisodeURI: "spotify:episode:OLDEPISODE03", Ready: true})
	deleteGaveUp := put(&podDay{Date: "2026-09-04", EpisodeURI: "spotify:episode:OLDEPISODE04", DeleteAttempts: maxDeleteAttempts})
	issueThere := put(&podDay{Date: "2026-09-05", GaveUp: gaveUpVoice})
	r.publish("2026-09-05")
	recent := put(&podDay{Date: "2026-11-20", GaveUp: gaveUpVoice})
	damaged := filepath.Join(r.p.daysDir(), "2026-09-06.json")
	writeFile(t, damaged, []byte("{"))
	temp := filepath.Join(r.p.daysDir(), ".2026-09-01.json.99.tmp")
	writeFile(t, temp, []byte("{"))
	dirLikeADay := filepath.Join(r.p.daysDir(), "2026-09-07.json")
	if err := os.Mkdir(dirLikeADay, 0o700); err != nil {
		t.Fatal(err)
	}

	r.mustTick()
	for path, want := range map[string]bool{
		deleted: false, gaveUp: false, temp: false,
		onShow: true, deleteGaveUp: true, issueThere: true, recent: true, damaged: true, dirLikeADay: true,
	} {
		if exists(t, path) != want {
			t.Errorf("%s: exists %v, want %v", filepath.Base(path), !want, want)
		}
	}
}

// Retention deletes the episode and the same tick's prune can then take its
// record, never the other way round.
func TestPodcastRetentionRunsBeforeThePrune(t *testing.T) {
	r := newPodRig(t)
	r.p.cfg.recordRetentionDays = 30
	if err := os.MkdirAll(r.p.daysDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := r.p.saveState(&podDay{Date: "2026-09-01", EpisodeURI: "spotify:episode:OLDEPISODE01", Ready: true}); err != nil {
		t.Fatal(err)
	}
	r.mustTick()
	if strings.Join(r.sp.deleted, ",") != "spotify:episode:OLDEPISODE01" {
		t.Fatalf("deleted %q", r.sp.deleted)
	}
	if exists(t, r.p.statePath("2026-09-01")) {
		t.Fatal("the record of a deleted episode was kept")
	}
}

// As for the publisher: a day is uploaded, then time runs on past both
// retentions. One upload, the episode deleted once, and the record there
// whenever the issue is.
func TestPodcastPruningNeverReuploads(t *testing.T) {
	for _, lag := range []int{0, 7, 90} {
		r := newPodRig(t)
		r.p.cfg.recordRetentionDays = minRecordRetentionDays
		r.p.cfg.lookbackDays = maxLookbackDays
		base := r.p.now()
		now := base
		r.p.now = func() time.Time { return now }
		r.publish(today)
		r.render(today)
		r.mustTick()
		r.mustTick()
		if r.sp.uploadCalls != 1 || !r.state(today).Ready {
			t.Fatalf("lag %d: the day did not upload: %+v", lag, r.sp)
		}
		issue := filepath.Join(r.p.cfg.issuesDir, "published", today)
		record := r.p.statePath(today)
		for k := 0; k <= 200; k++ {
			now = base.AddDate(0, 0, k)
			if exists(t, issue) && today < recordCutoff(now.AddDate(0, 0, -lag), r.p.cfg.recordRetentionDays) {
				if err := os.RemoveAll(issue); err != nil {
					t.Fatal(err)
				}
			}
			r.mustTick()
			if r.sp.uploadCalls != 1 {
				t.Fatalf("lag %d, day %d: uploaded again", lag, k)
			}
			if exists(t, issue) && !exists(t, record) {
				t.Fatalf("lag %d, day %d: the record went while the issue is still there", lag, k)
			}
		}
		if r.sp.deleteCalls != 1 || exists(t, record) {
			t.Fatalf("lag %d: %d delete calls, record kept %v", lag, r.sp.deleteCalls, exists(t, record))
		}
	}
}
