package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestViewsLoadInDuckDB opens views.sql in DuckDB over tables that hold
// awkward rows (times that are missing or not times, a forged copy, events
// with dropped fields) and reads every view. It runs when
// AGENT_RUNS_DUCKDB_PYTHON names a Python that has the duckdb package, as
// CI's test job sets it; otherwise it is skipped.
func TestViewsLoadInDuckDB(t *testing.T) {
	py := os.Getenv("AGENT_RUNS_DUCKDB_PYTHON")
	if py == "" {
		t.Skip("AGENT_RUNS_DUCKDB_PYTHON is not set")
	}
	data := t.TempDir()
	_, ids, rs := newKey(t)
	bash := map[string]any{"type": "tool_use", "id": "tu-1", "name": "Bash", "input": map[string]any{}}
	putArchive(t, data, "v1/2026-12-18/a.tar.age", makeArchive(t,
		Meta{Format: 1, SessionID: "s1", RunID: "run-1", ExportedAt: "2026-12-18T10:00:00Z", Transcript: true, Run: true},
		[]file{
			{"transcript.jsonl", lines(t, msg("m1", "2026-12-18T09:00:00.123Z", "x", 5, bash), msg("m2", "not a time", "x", 7))},
			{"run/events.jsonl", lines(t,
				map[string]any{"ts": "2026-12-18T09:00:00+01:00", "run_id": "run-1", "event": "start", "pr": 1, "cmd": "rm -rf /"},
				map[string]any{"run_id": "run-1", "event": "no time"})},
		}, rs))
	putArchive(t, data, "v1/2026-12-18/b.tar.age", makeArchive(t,
		Meta{Format: 1, SessionID: "s2", ExportedAt: "yesterday", Transcript: true},
		[]file{{"transcript.jsonl", lines(t, `{"type":"summary","summary":"x"}`)}}, rs))
	putArchive(t, data, "v1/2026-12-18/c.tar.age", []byte("not an archive"))
	if err := os.WriteFile(filepath.Join(data, "labels.csv"), []byte("run-1,first run\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lg, _ := newLogger()
	if _, err := derive(data, ids, lg); err != nil {
		t.Fatal(err)
	}
	script := `
import duckdb, sys
con = duckdb.connect()
con.execute(open("views.sql").read())
for v in ["archives", "sessions", "messages", "tool_calls", "events", "runs", "session_tokens", "label_tokens"]:
    rows = con.execute("SELECT * FROM " + v).fetchall()
    print(v, len(rows))
print("null_at", con.execute("SELECT count(*) FROM messages WHERE ts IS NULL").fetchone()[0])
print("event_pr", con.execute("SELECT data->>'pr' FROM events WHERE event = 'start'").fetchone()[0])
`
	cmd := exec.Command(py, "-I", "-c", script)
	cmd.Dir = filepath.Join(data, "tables")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("duckdb: %v\n%s", err, out)
	}
	for _, want := range []string{"archives 3", "sessions 2", "messages 2", "tool_calls 1", "events 2",
		"runs 1", "null_at 1", "event_pr 1"} {
		if !strings.Contains(string(out), want+"\n") {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
}
