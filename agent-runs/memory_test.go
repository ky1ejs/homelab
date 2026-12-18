package main

import (
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestDeriveMemoryDoesNotHoldTheHistory derives 50,000 responses and 11,000
// loop event lines (2,000 distinct, of 20 KB each), and checks the live heap
// stays far under what holding them took (about 0.9 KB a response, some 45
// MB, and each distinct event line's text, some 40 MB). derive holds one
// session at a time and a few bytes per response and per event line, so it
// stays a few MB.
func TestDeriveMemoryDoesNotHoldTheHistory(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("slow under -short and -race; CI runs it in its own step")
	}
	const sessions, responses = 100, 500
	data := t.TempDir()
	_, ids, rs := newKey(t)
	for s := 0; s < sessions; s++ {
		var b strings.Builder
		for i := 0; i < responses; i++ {
			at := fmt.Sprintf("2026-12-%02dT10:%02d:%02dZ", 1+s%28, i/60%60, i%60)
			b.WriteString(lines(t, msg(fmt.Sprintf("msg_%03d_%04d_padding_to_a_real_length", s, i), at, "claude-x", 200,
				toolUse(fmt.Sprintf("toolu_%03d_%04d", s, i), "Bash"))))
		}
		// Each session is a stop of one of ten runs, and carries that run's
		// event log so far, as kstack's exports do.
		run := fmt.Sprintf("run-%d", s%10)
		var ev strings.Builder
		for i := 0; i < 20*(s/10+1); i++ {
			ev.WriteString(lines(t, map[string]any{"ts": "2026-12-18T10:00:00Z", "run_id": run, "event": "step",
				"n": i, "note": strings.Repeat("x", 20000)}))
		}
		putArchive(t, data, fmt.Sprintf("v1/2026-12-18/s%03d.tar.age", s), makeArchive(t,
			Meta{Format: 1, SessionID: fmt.Sprintf("session-%03d", s), RunID: run, ExportedAt: "2026-12-18T10:00:00Z", Transcript: true, Run: true},
			[]file{{"transcript.jsonl", b.String()}, {"run/events.jsonl", ev.String()}}, rs))
	}
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)

	var peak atomic.Uint64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		var m runtime.MemStats
		for {
			select {
			case <-stop:
				return
			case <-time.After(25 * time.Millisecond):
			}
			runtime.GC()
			runtime.ReadMemStats(&m)
			if m.HeapAlloc > base.HeapAlloc && m.HeapAlloc-base.HeapAlloc > peak.Load() {
				peak.Store(m.HeapAlloc - base.HeapAlloc)
			}
		}
	}()
	lg, _ := newLogger()
	r, err := derive(data, ids, lg)
	close(stop)
	<-done
	if err != nil || r.Sessions != sessions {
		t.Fatalf("%+v %v", r, err)
	}
	if n := len(readTable[messageRow](t, data, "messages")); n != sessions*responses {
		t.Fatalf("%d messages", n)
	}
	if n := len(readTable[eventRow](t, data, "events")); n != 10*200 {
		t.Fatalf("%d events", n)
	}
	t.Logf("peak live heap during derive: %.1f MB", float64(peak.Load())/(1<<20))
	if peak.Load() > 20<<20 {
		t.Errorf("derive held %.1f MB live: it is holding the history again", float64(peak.Load())/(1<<20))
	}
}
