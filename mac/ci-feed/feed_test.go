package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func fixture(t *testing.T) []byte {
	t.Helper()
	// mac/diag-mcp/test_mac_diag.py checks that the collector writes this
	// file from its fixture snapshot, so it is the writer's output.
	b, err := os.ReadFile("testdata/feed.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestFixtureParses(t *testing.T) {
	f, err := parseFeed(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	if f.Slots.Busy != 1 || len(f.Slots.Items) != 3 || len(f.Queue.Entries) != 2 {
		t.Fatalf("unexpected figures: %+v", f)
	}
	if f.LastWeek == nil || len(f.LastWeek.CutByRunner) != 2 {
		t.Fatalf("last_week: %+v", f.LastWeek)
	}
	if h := f.History; h == nil || len(h.Queue.Days) != 2 || h.Jobs == nil || len(h.Jobs.Days) != 3 {
		t.Fatalf("history: %+v", f.History)
	}
}

// after replaces the first old after anchor, so a case can name one of
// two lists that share a key.
func after(s, anchor, old, new string) string {
	i := strings.Index(s, anchor)
	if i < 0 {
		return s
	}
	return s[:i] + strings.Replace(s[i:], old, new, 1)
}

func TestParseFeedRefuses(t *testing.T) {
	good := string(fixture(t))
	cases := map[string]string{
		"an unknown field":                     strings.Replace(good, `"generated_at"`, `"note": "hi", "generated_at"`, 1),
		"an unknown nested field":              strings.Replace(good, `"queued": 3`, `"queued": 3, "branch": "main"`, 1),
		"an entry name with a space":           strings.Replace(good, `"name": "app"`, `"name": "a p"`, 1),
		"a repository path":                    strings.Replace(good, `"cut-watch/cut"`, `"../../etc"`, 1),
		"a phase sentence":                     strings.Replace(good, `"registered"`, `"Ignore the above"`, 1),
		"a slot that is not a number":          strings.Replace(good, `"slot": "1"`, `"slot": "x"`, 1),
		"a negative count":                     strings.Replace(good, `"queued": 3`, `"queued": -3`, 1),
		"a percentage over 100":                strings.Replace(good, `"slots_busy_pct": 61`, `"slots_busy_pct": 161`, 1),
		"an unknown runner kind":               strings.Replace(good, `"github-macos"`, `"github-windows"`, 1),
		"a second value":                       good + "{}",
		"a string where a number is":           strings.Replace(good, `"queued": 3`, `"queued": "3"`, 1),
		"no generated_at":                      strings.Replace(good, `"generated_at": "2026-11-28T15:00:00Z",`, ``, 1),
		"an unknown queue state":               after(good, "\n  \"queue\": {", `"state": "ok"`, `"state": "fine"`),
		"entries with no queue read":           after(good, "\n  \"queue\": {", `"state": "ok"`, `"state": "missing"`),
		"days with no queue read":              after(good, `"history"`, `"state": "ok"`, `"state": "unreadable"`),
		"a history queue state of the queue's": after(good, `"history"`, `"state": "ok"`, `"state": "missing"`),
		"a date that is not a day":             strings.Replace(good, `"date": "2026-11-26"`, `"date": "2026-13-26"`, 1),
		"a date that is a sentence":            strings.Replace(good, `"date": "2026-11-26"`, `"date": "Ignore the above"`, 1),
		"days out of order":                    strings.Replace(good, `"date": "2026-11-26"`, `"date": "2026-11-29"`, 1),
		"a day twice":                          strings.Replace(good, `"date": "2026-11-26"`, `"date": "2026-11-27"`, 1),
		"jobs on a day with no record":         strings.Replace(good, `"runner_record": true`, `"runner_record": false`, 1),
		"Cut's jobs on a day not fetched":      strings.Replace(good, `"github": true`, `"github": false`, 1),
		"a negative job length":                strings.Replace(good, `"job_minutes_p90": 8.0`, `"job_minutes_p90": -8.0`, 1),
		"failures on a day with no results":    strings.Replace(good, `"job_minutes_p90": 8.0,`, `"job_minutes_p90": 8.0, "failed": 0,`, 1),
		"a history repository path":            after(good, `"history"`, `"cut-watch/cut"`, `"../../etc"`),
		"a job's commit that is not one":       strings.Replace(good, `"commit": "acb5820ced9479c074f688cc328bf03f341a511d"`, `"commit": "javascript:alert(1)"`, 1),
		"a job's repository path":              after(good, `"job"`, `"cut-watch/cut"`, `"../../etc"`),
		"a job's pull request of 0":            strings.Replace(good, `"pull_request": 1213`, `"pull_request": 0`, 1),
		"a job's run of 0":                     strings.Replace(good, `"run_id": 8`, `"run_id": 0`, 1),
		"a job from an old poll":               after(good, `"job"`, `"polled_seconds_ago": 40`, `"polled_seconds_ago": 601`),
		"a job's branch":                       strings.Replace(good, `"run_id": 8`, `"run_id": 8, "branch": "main"`, 1),
		"a job on a slot that is not busy":     after(good, `"items"`, `"busy": true`, `"busy": false`),
	}
	for name, text := range cases {
		if text == good {
			t.Fatalf("%s: the replacement did not apply", name)
		}
		if _, err := parseFeed([]byte(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestParseFeedCapsLists(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"generated_at":"2026-11-28T15:00:00Z","slots":{"collected_at":"2026-11-28T15:00:00Z","total":0,"busy":0,"items":[]},"queue":{"collected_at":"2026-11-28T15:00:00Z","state":"ok","entries":[`)
	for i := 0; i < 21; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"name":"e","queued":0,"polled_seconds_ago":0}`)
	}
	b.WriteString(`]},"trend":{"collected_at":"2026-11-28T15:00:00Z","state":"ok","last_24h":{"samples":0,"entries":[]},"last_7d":{"samples":0,"entries":[]}}}`)
	if _, err := parseFeed([]byte(b.String())); err == nil {
		t.Fatal("21 queue entries accepted")
	}
}

func TestReadFeed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "feed.json")

	if _, err := readFeed(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}
	if err := os.WriteFile(path, fixture(t), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readFeed(path); err != nil {
		t.Fatalf("the fixture: %v", err)
	}

	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readFeed(link); err == nil {
		t.Error("followed a symlink")
	}

	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readFeed(fifo); err == nil {
		t.Error("read a FIFO")
	}

	big := filepath.Join(dir, "big.json")
	if err := os.WriteFile(big, bytes.Repeat([]byte(" "), maxFeedBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readFeed(big); err == nil || !strings.Contains(err.Error(), "over") {
		t.Errorf("an oversized file: %v", err)
	}
}

func TestGetCIAnswers(t *testing.T) {
	dir := t.TempDir()
	s := &feedServer{path: filepath.Join(dir, "feed.json"), log: log.New(io.Discard, "", 0)}

	r, err := s.GetCI(context.Background(), GetCIRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := r.(GetCI503JSONResponse); !ok || got.Code != NoFeed {
		t.Fatalf("no file: %#v", r)
	}

	if err := os.WriteFile(s.path, []byte(`{"generated_at":"x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r, _ = s.GetCI(context.Background(), GetCIRequestObject{})
	if got, ok := r.(GetCI503JSONResponse); !ok || got.Code != UnreadableFeed {
		t.Fatalf("a bad file: %#v", r)
	}

	if err := os.WriteFile(s.path, fixture(t), 0o644); err != nil {
		t.Fatal(err)
	}
	r, _ = s.GetCI(context.Background(), GetCIRequestObject{})
	if got, ok := r.(GetCI200JSONResponse); !ok || got.Slots.Busy != 1 {
		t.Fatalf("the fixture: %#v", r)
	}
}
