package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// msg is an assistant transcript line, as Claude Code writes one per
// content block.
func msg(id, at, model string, out int64, blocks ...map[string]any) map[string]any {
	if blocks == nil {
		blocks = []map[string]any{{"type": "text", "text": "hi"}}
	}
	return map[string]any{
		"type": "assistant", "timestamp": at, "requestId": "req-" + id,
		"cwd": "/Users/k/dev/cut", "gitBranch": "main", "version": "2.1.0",
		"message": map[string]any{
			"id": id, "model": model, "content": blocks,
			"usage": map[string]any{
				"input_tokens": 10, "output_tokens": out, "cache_read_input_tokens": 100,
				"cache_creation_input_tokens": 50, "service_tier": "standard",
				"cache_creation": map[string]any{"ephemeral_5m_input_tokens": 20, "ephemeral_1h_input_tokens": 30},
			},
		},
	}
}

func toolUse(id, name string) map[string]any {
	return map[string]any{"type": "tool_use", "id": id, "name": name, "input": map[string]any{"subagent_type": "reviewer", "command": "secret"}}
}

func userText(at string) map[string]any {
	return map[string]any{"type": "user", "timestamp": at, "message": map[string]any{"role": "user", "content": "do the thing"}}
}

func toolResult(at, id string, isErr bool) map[string]any {
	return map[string]any{"type": "user", "timestamp": at, "message": map[string]any{"role": "user",
		"content": []map[string]any{{"type": "tool_result", "tool_use_id": id, "is_error": isErr, "content": "tool-output-text"}}}}
}

func TestDeriveReadsTranscripts(t *testing.T) {
	data := t.TempDir()
	_, ids, rs := newKey(t)
	main := lines(t,
		userText("2026-12-18T10:00:00Z"),
		// One response in three lines: the first output count is partial.
		msg("m1", "2026-12-18T10:00:01Z", "claude-x", 3),
		msg("m1", "2026-12-18T10:00:02Z", "claude-x", 40, toolUse("tu1", "Bash")),
		msg("m1", "2026-12-18T10:00:02Z", "claude-x", 40, toolUse("tu1", "Bash")),
		toolResult("2026-12-18T10:00:03Z", "tu1", true),
		msg("m2", "2026-12-18T10:00:04Z", "claude-x", 7, toolUse("tu2", "Agent")),
		toolResult("2026-12-18T10:00:05Z", "tu2", false),
		msg("m3", "2026-12-18T10:00:06Z", "<synthetic>", 0),
		"not json",
	)
	sub := lines(t, msg("s1", "2026-12-18T10:00:04Z", "claude-y", 5))
	putArchive(t, data, "v1/2026-12-18/a.tar.age", makeArchive(t,
		Meta{Format: 1, SessionID: "sess-1", Source: "mac", Repo: "https://github.com/o/cut", ExportedAt: "2026-12-18T11:00:00Z", Transcript: true},
		[]file{{"transcript.jsonl", main}, {"subagents/agent-1.jsonl", sub}}, rs))
	lg, _ := newLogger()

	r, err := derive(data, ids, lg)
	if err != nil {
		t.Fatal(err)
	}
	if r != (deriveResult{Archives: 1, Sessions: 1}) {
		t.Errorf("result %+v", r)
	}

	sessions := readTable[sessionRow](t, data, "sessions")
	if len(sessions) != 1 {
		t.Fatalf("sessions %+v", sessions)
	}
	s := sessions[0]
	want := sessionRow{SessionID: "sess-1", Source: "mac", Repo: "https://github.com/o/cut", Folder: "cut", GitBranch: "main",
		ClaudeVersion: "2.1.0", FirstAt: "2026-12-18T10:00:00.000000Z", LastAt: "2026-12-18T10:00:06.000000Z", UserMessages: 1,
		AssistantMessages: 2, Subagents: 1, SkippedLines: 1, Archive: "v1/2026-12-18/a.tar.age"}
	if s != want {
		t.Errorf("session\n got %+v\nwant %+v", s, want)
	}

	msgs := readTable[messageRow](t, data, "messages")
	if len(msgs) != 3 {
		t.Fatalf("messages %+v", msgs)
	}
	m1 := msgs[0]
	if m1.MessageID != "m1" || m1.OutputTokens != 40 || m1.InputTokens != 10 || m1.CacheRead != 100 ||
		m1.CacheWrite1h != 30 || m1.ToolUses != 1 || m1.TranscriptLines != 3 || m1.RequestID != "req-m1" ||
		m1.At != "2026-12-18T10:00:01.000000Z" {
		t.Errorf("m1 %+v", m1)
	}
	if msgs[2].Agent != "agent-1" || msgs[2].Model != "claude-y" {
		t.Errorf("subagent message %+v", msgs[2])
	}

	calls := readTable[toolCallRow](t, data, "tool_calls")
	if len(calls) != 2 || calls[0].Name != "Bash" || calls[0].IsError == nil || !*calls[0].IsError ||
		calls[1].IsError == nil || *calls[1].IsError || calls[1].SubagentType != "reviewer" {
		t.Errorf("tool calls %+v", calls)
	}

	// No text from the transcript reaches the tables.
	for _, name := range tableNames {
		b, _ := os.ReadFile(filepath.Join(data, "tables", name+".jsonl"))
		for _, secret := range []string{"do the thing", "secret", "tool-output-text"} {
			if strings.Contains(string(b), secret) {
				t.Errorf("%s.jsonl holds %q", name, secret)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(data, "tables", "views.sql")); err != nil {
		t.Error(err)
	}
}

func TestDeriveKeepsTheNewestCopyOfASession(t *testing.T) {
	data := t.TempDir()
	_, ids, rs := newKey(t)
	put := func(key, at, model string, transcript bool, runID string) {
		var files []file
		if transcript {
			files = append(files, file{"transcript.jsonl", lines(t, msg("m", at, model, 1))})
		}
		putArchive(t, data, key, makeArchive(t, Meta{Format: 1, SessionID: "s", RunID: runID, ExportedAt: at, Transcript: transcript}, files, rs))
	}
	put("backfill/s.tar.age", "2026-12-18T09:00:00Z", "old", true, "")
	put("v1/2026-12-18/b.tar.age", "2026-12-18T10:00:00Z", "new", true, "")
	// A later archive with no transcript names the run but is not read for messages.
	put("v1/2026-12-18/c.tar.age", "2026-12-18T11:00:00Z", "", false, "run-7")
	lg, _ := newLogger()
	if _, err := derive(data, ids, lg); err != nil {
		t.Fatal(err)
	}
	s := readTable[sessionRow](t, data, "sessions")
	if len(s) != 1 || s[0].Archive != "v1/2026-12-18/b.tar.age" || s[0].RunID != "run-7" {
		t.Errorf("sessions %+v", s)
	}
	m := readTable[messageRow](t, data, "messages")
	if len(m) != 1 || m[0].Model != "new" {
		t.Errorf("messages %+v", m)
	}
	used := 0
	for _, a := range readTable[archiveRow](t, data, "archives") {
		if a.Used {
			used++
			if a.Key != "v1/2026-12-18/b.tar.age" {
				t.Errorf("used %s", a.Key)
			}
		}
	}
	if used != 1 {
		t.Errorf("%d archives used", used)
	}
}

func TestDeriveCountsEachEventOnce(t *testing.T) {
	data := t.TempDir()
	_, ids, rs := newKey(t)
	ev := func(ts, run, event string) map[string]any {
		return map[string]any{"ts": ts, "run_id": run, "harness": "claude-code", "script": "loop", "event": event}
	}
	first := lines(t, ev("2026-12-18T10:00:00Z", "run-1", "start"))
	later := lines(t, ev("2026-12-18T10:00:00Z", "run-1", "start"), ev("2026-12-18T12:00:00Z", "run-1", "stop"))
	put := func(key, session, run, at string, files []file) {
		putArchive(t, data, key, makeArchive(t, Meta{Format: 1, SessionID: session, RunID: run, Source: "mac",
			Repo: "https://github.com/o/r", ExportedAt: at, Run: true}, files, rs))
	}
	put("v1/2026-12-18/a.tar.age", "sess-a", "run-1", "2026-12-18T10:30:00Z", []file{{"run/events.jsonl", first}})
	put("v1/2026-12-18/b.tar.age", "sess-b", "run-1", "2026-12-18T12:30:00Z", []file{{"run/events.jsonl", later}})
	// A third session of run-1 that added no lines still counts.
	put("v1/2026-12-18/b2.tar.age", "sess-b2", "run-1", "2026-12-18T12:40:00Z", []file{{"run/events.jsonl", later}})
	// The next run moved run-1's log aside; it is the same lines.
	put("v1/2026-12-19/c.tar.age", "sess-c", "run-2", "2026-12-19T09:00:00Z", []file{
		{"run/events.20261218.jsonl", later},
		{"run/events.jsonl", lines(t, ev("2026-12-19T08:00:00Z", "run-2", "start"), "broken")},
	})
	lg, _ := newLogger()
	r, err := derive(data, ids, lg)
	if err != nil {
		t.Fatal(err)
	}
	if r.Runs != 2 {
		t.Errorf("result %+v", r)
	}
	events := readTable[eventRow](t, data, "events")
	if len(events) != 3 {
		t.Errorf("events %+v", events)
	}
	runs := readTable[runRow](t, data, "runs")
	r1 := runs[0]
	if r1.RunID != "run-1" || r1.Events != 2 || r1.FirstAt != "2026-12-18T10:00:00.000000Z" || r1.LastAt != "2026-12-18T12:00:00.000000Z" ||
		r1.Harness != "claude-code" || r1.Repo != "https://github.com/o/r" || r1.Source != "mac" {
		t.Errorf("run-1 %+v", r1)
	}
	if r1.Sessions != 3 {
		t.Errorf("run-1 sessions %d", r1.Sessions)
	}
	if r2 := runs[1]; r2.RunID != "run-2" || r2.Events != 1 || r2.Sessions != 1 {
		t.Errorf("run-2 %+v", r2)
	}
}

func TestDeriveLabels(t *testing.T) {
	data := t.TempDir()
	_, ids, rs := newKey(t)
	putArchive(t, data, "v1/2026-12-18/a.tar.age", makeArchive(t,
		Meta{Format: 1, SessionID: "s-1", RunID: "run-1", ExportedAt: "2026-12-18T10:00:00Z", Transcript: true, Run: true},
		[]file{{"transcript.jsonl", lines(t, msg("m", "2026-12-18T10:00:00Z", "x", 1))},
			{"run/events.jsonl", lines(t, map[string]any{"ts": "2026-12-18T10:00:00Z", "run_id": "run-1", "event": "start"})}}, rs))
	putArchive(t, data, "v1/2026-12-18/b.tar.age", makeArchive(t,
		Meta{Format: 1, SessionID: "s-2", ExportedAt: "2026-12-18T10:00:00Z", Transcript: true},
		[]file{{"transcript.jsonl", lines(t, msg("m", "2026-12-18T10:00:00Z", "x", 1))}}, rs))
	os.WriteFile(filepath.Join(data, "labels.csv"), []byte("id,label\n# runs\nrun-1, Cut App Store\ns-2,\"Run 0, by hand\"\n"), 0o600)
	lg, _ := newLogger()
	if _, err := derive(data, ids, lg); err != nil {
		t.Fatal(err)
	}
	s := readTable[sessionRow](t, data, "sessions")
	if s[0].Label != "Cut App Store" || s[1].Label != "Run 0, by hand" {
		t.Errorf("session labels %q %q", s[0].Label, s[1].Label)
	}
	if r := readTable[runRow](t, data, "runs"); r[0].Label != "Cut App Store" {
		t.Errorf("run label %q", r[0].Label)
	}

	os.WriteFile(filepath.Join(data, "labels.csv"), []byte("only-one-field\n"), 0o600)
	if _, err := derive(data, ids, lg); err == nil || !strings.Contains(err.Error(), "labels.csv line 1") {
		t.Errorf("bad labels: %v", err)
	}
}

func TestDeriveReplacesTablesAndListsUnreadableArchives(t *testing.T) {
	data := t.TempDir()
	_, ids, rs := newKey(t)
	_, _, otherRs := newKey(t)
	putArchive(t, data, "v1/2026-12-18/a.tar.age", makeArchive(t,
		Meta{Format: 1, SessionID: "s", ExportedAt: "2026-12-18T10:00:00Z", Transcript: true},
		[]file{{"transcript.jsonl", lines(t, msg("m", "2026-12-18T10:00:00Z", "x", 1))}}, rs))
	putArchive(t, data, "v1/2026-12-18/other-key.tar.age", makeArchive(t, Meta{Format: 1, SessionID: "z", ExportedAt: "2026-12-18T10:00:00Z"}, nil, otherRs))
	putArchive(t, data, "v1/2026-12-18/notes.txt", []byte("ignored"))
	os.MkdirAll(filepath.Join(data, "tables"), 0o750)
	os.WriteFile(filepath.Join(data, "tables", "stale.jsonl"), []byte("old"), 0o600)
	if err := os.Symlink(filepath.Join(data, "raw", "v1", "2026-12-18", "a.tar.age"), filepath.Join(data, "raw", "v1", "link.tar.age")); err != nil {
		t.Fatal(err)
	}
	lg, tl := newLogger()
	r, err := derive(data, ids, lg)
	if err != nil {
		t.Fatal(err)
	}
	if r != (deriveResult{Archives: 2, Sessions: 1, Unreadable: 1}) {
		t.Errorf("result %+v", r)
	}
	if !strings.Contains(tl.String(), "other-key.tar.age") {
		t.Errorf("log: %s", tl.String())
	}
	a := readTable[archiveRow](t, data, "archives")
	if len(a) != 2 || a[1].Error == "" {
		t.Errorf("archives %+v", a)
	}
	for _, gone := range []string{"tables/stale.jsonl", "tables.new", "tables.old"} {
		if _, err := os.Stat(filepath.Join(data, gone)); !os.IsNotExist(err) {
			t.Errorf("%s still there", gone)
		}
	}
}

func TestDeriveWithNoArchives(t *testing.T) {
	data := t.TempDir()
	_, ids, _ := newKey(t)
	lg, _ := newLogger()
	r, err := derive(data, ids, lg)
	if err != nil || r != (deriveResult{}) {
		t.Errorf("%+v %v", r, err)
	}
	for _, name := range tableNames {
		if _, err := os.Stat(filepath.Join(data, "tables", name+".jsonl")); err != nil {
			t.Error(err)
		}
	}
}

func TestReadLineSkipsLongLines(t *testing.T) {
	in := "short\n" + strings.Repeat("x", 100) + "\nend"
	br := bufio.NewReaderSize(strings.NewReader(in), 16)
	var got []string
	for {
		line, tooLong, err := readLine(br, 50)
		if tooLong {
			got = append(got, "<long>")
		} else if len(line) > 0 {
			got = append(got, string(line))
		}
		if err != nil {
			break
		}
	}
	if strings.Join(got, ",") != "short,<long>,end" {
		t.Errorf("lines %v", got)
	}
}

func TestViewsMatchTheRows(t *testing.T) {
	// Each table's columns in views.sql name the JSON fields its rows write.
	b, err := os.ReadFile("views.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(b)
	for _, f := range []string{"session_id", "claude_version", "cache_creation_1h_tokens", "web_fetch_requests",
		"transcript_lines", "subagent_type", "is_error", "exported_at", "skipped_lines", "tool_use_id"} {
		if !strings.Contains(sql, f) {
			t.Errorf("views.sql has no %s", f)
		}
	}
}

// Anyone with the runners' token can upload an archive that claims any
// exported_at. The time the bucket received it caps that claim, and
// ignore.txt removes an archive that still gets through.
func TestDeriveCapsExportedAtAtReceivedAndHonoursIgnore(t *testing.T) {
	data := t.TempDir()
	_, ids, rs := newKey(t)
	put := func(key, at, model string, received time.Time) {
		putArchive(t, data, key, makeArchive(t, Meta{Format: 1, SessionID: "s", ExportedAt: at, Transcript: true},
			[]file{{"transcript.jsonl", lines(t, msg("m-"+model, "2026-12-18T09:00:00Z", model, 1))}}, rs))
		setReceived(t, data, key, received)
	}
	put("v1/2026-12-18/real.tar.age", "2026-12-18T10:00:00Z", "real", time.Date(2026, 12, 18, 10, 0, 5, 0, time.UTC))
	put("v1/2026-12-18/forged.tar.age", "2099-01-01T00:00:00Z", "forged", time.Date(2026, 12, 18, 9, 30, 0, 0, time.UTC))
	lg, _ := newLogger()
	if _, err := derive(data, ids, lg); err != nil {
		t.Fatal(err)
	}
	if m := readTable[messageRow](t, data, "messages"); len(m) != 1 || m[0].Model != "real" {
		t.Errorf("a future exported_at won: %+v", m)
	}

	// A forgery received later does win, until it is named in ignore.txt.
	setReceived(t, data, "v1/2026-12-18/forged.tar.age", time.Date(2026, 12, 18, 11, 0, 0, 0, time.UTC))
	if _, err := derive(data, ids, lg); err != nil {
		t.Fatal(err)
	}
	if m := readTable[messageRow](t, data, "messages"); len(m) != 1 || m[0].Model != "forged" {
		t.Fatalf("messages %+v", m)
	}
	ignore := "# a forged copy\nv1/2026-12-18/forged.tar.age  # see the log\n"
	if err := os.WriteFile(filepath.Join(data, "ignore.txt"), []byte(ignore), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := derive(data, ids, lg); err != nil {
		t.Fatal(err)
	}
	if m := readTable[messageRow](t, data, "messages"); len(m) != 1 || m[0].Model != "real" {
		t.Errorf("ignore.txt: %+v", m)
	}
	for _, a := range readTable[archiveRow](t, data, "archives") {
		if a.Key == "v1/2026-12-18/forged.tar.age" && (a.Used || a.Error != errIgnored.Error()) {
			t.Errorf("ignored archive %+v", a)
		}
		if a.Key == "v1/2026-12-18/real.tar.age" && a.Received != "2026-12-18T10:00:05.000000Z" {
			t.Errorf("received %+v", a)
		}
	}
}

// A time that is missing or not RFC 3339 is left out of the row, so DuckDB
// reads NULL rather than failing on the whole view.
func TestDeriveLeavesBadTimesOut(t *testing.T) {
	data := t.TempDir()
	_, ids, rs := newKey(t)
	summary := `{"type":"summary","summary":"x"}`
	putArchive(t, data, "v1/2026-12-18/a.tar.age", makeArchive(t,
		Meta{Format: 1, SessionID: "s", RunID: "run-1", ExportedAt: "yesterday", Transcript: true, Run: true},
		[]file{
			{"transcript.jsonl", lines(t, summary, msg("m", "not a time", "x", 1))},
			{"run/events.jsonl", lines(t, map[string]any{"run_id": "run-1", "event": "start"})},
		}, rs))
	lg, _ := newLogger()
	if _, err := derive(data, ids, lg); err != nil {
		t.Fatal(err)
	}
	for _, name := range tableNames {
		b, _ := os.ReadFile(filepath.Join(data, "tables", name+".jsonl"))
		for _, bad := range []string{"yesterday", "not a time"} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s.jsonl holds %s", name, bad)
			}
		}
		for _, col := range []string{`"ts":""`, `"first_at":""`, `"last_at":""`, `"exported_at":""`} {
			if strings.Contains(string(b), col) {
				t.Errorf("%s.jsonl holds %s", name, col)
			}
		}
	}
}

// A resumed session can carry the responses of the session it resumed. Each
// response counts once, for the session that started first.
func TestDeriveCountsAResponseOnceAcrossSessions(t *testing.T) {
	data := t.TempDir()
	_, ids, rs := newKey(t)
	bash := map[string]any{"type": "tool_use", "id": "tu-1", "name": "Bash", "input": map[string]any{}}
	first := lines(t, msg("m1", "2026-12-18T10:00:00Z", "x", 5, bash), msg("m2", "2026-12-18T10:01:00Z", "x", 7))
	resumed := lines(t, msg("m1", "2026-12-18T10:00:00Z", "x", 5, bash), msg("m2", "2026-12-18T10:01:00Z", "x", 7),
		msg("m3", "2026-12-18T11:00:00Z", "x", 9))
	put := func(key, session, body string) {
		putArchive(t, data, key, makeArchive(t, Meta{Format: 1, SessionID: session, ExportedAt: "2026-12-18T12:00:00Z", Transcript: true},
			[]file{{"transcript.jsonl", body}}, rs))
	}
	// The resumed session's id sorts first, so order by id would credit it.
	put("v1/2026-12-18/a.tar.age", "b-original", first)
	put("v1/2026-12-18/b.tar.age", "a-resumed", resumed)
	lg, _ := newLogger()
	if _, err := derive(data, ids, lg); err != nil {
		t.Fatal(err)
	}
	m := readTable[messageRow](t, data, "messages")
	if len(m) != 3 || m[0].SessionID != "b-original" || m[1].SessionID != "b-original" || m[2].SessionID != "a-resumed" {
		t.Errorf("messages %+v", m)
	}
	if c := readTable[toolCallRow](t, data, "tool_calls"); len(c) != 1 || c[0].SessionID != "b-original" {
		t.Errorf("tool calls %+v", c)
	}
	for _, s := range readTable[sessionRow](t, data, "sessions") {
		if want := map[string]int{"b-original": 2, "a-resumed": 1}[s.SessionID]; s.AssistantMessages != want {
			t.Errorf("%s: %d assistant messages", s.SessionID, s.AssistantMessages)
		}
	}
}

// An event line keeps its numbers, booleans and id-like strings, never a
// command, a message or a path.
func TestDeriveKeepsNoTextFromEvents(t *testing.T) {
	data := t.TempDir()
	_, ids, rs := newKey(t)
	ev := map[string]any{"ts": "2026-12-18T10:00:00Z", "run_id": "run-1", "event": "export", "pr": 140,
		"ok": true, "cmd": "curl -H secret-header https://x", "out": "/Users/k/.ssh/id", "nested": map[string]any{"a": 1}}
	putArchive(t, data, "v1/2026-12-18/a.tar.age", makeArchive(t,
		Meta{Format: 1, SessionID: "s", RunID: "run-1", ExportedAt: "2026-12-18T10:00:00Z", Run: true},
		[]file{{"run/events.jsonl", lines(t, ev)}}, rs))
	lg, _ := newLogger()
	if _, err := derive(data, ids, lg); err != nil {
		t.Fatal(err)
	}
	e := readTable[eventRow](t, data, "events")
	want := `{"event":"export","ok":true,"pr":140,"run_id":"run-1","ts":"2026-12-18T10:00:00Z"}`
	if len(e) != 1 || string(e[0].Data) != want {
		t.Errorf("events %+v", e)
	}
}

// A derive run by hand during the loop's pass waits for it.
func TestDeriveWaitsForAnother(t *testing.T) {
	data := t.TempDir()
	_, ids, _ := newKey(t)
	unlock, err := lockDerive(data)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		lg, _ := newLogger()
		_, err := derive(data, ids, lg)
		done <- err
	}()
	select {
	case <-done:
		t.Fatal("derive did not wait for the lock")
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("derive did not finish after the lock was released")
	}
	if _, err := os.Stat(filepath.Join(data, "tables", "views.sql")); err != nil {
		t.Error(err)
	}
}
