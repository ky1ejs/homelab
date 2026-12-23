package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"filippo.io/age"
)

func TestArchiveRoundTrip(t *testing.T) {
	_, ids, rs := newKey(t)
	m := Meta{Format: 1, SessionID: "s-1", RunID: "r:1", Source: "mac", ExportedAt: "2026-12-18T10:00:00Z", Transcript: true, Run: true}
	b := makeArchive(t, m, []file{
		{"transcript.jsonl", "t\n"},
		{"subagents/agent-a.jsonl", "a\n"},
		{"run/events.jsonl", "e\n"},
	}, rs)
	got, tr, err := openArchive(bytes.NewReader(b), ids)
	if err != nil {
		t.Fatal(err)
	}
	if got != m {
		t.Errorf("meta %+v, want %+v", got, m)
	}
	var seen []string
	err = walkArchive(tr, func(kind, name string, r io.Reader) error {
		body, _ := io.ReadAll(r)
		seen = append(seen, kind+":"+name+":"+string(body))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "transcript::t\n|subagent:agent-a:a\n|run:events.jsonl:e\n"
	if strings.Join(seen, "|") != want {
		t.Errorf("entries %q, want %q", strings.Join(seen, "|"), want)
	}
}

func TestOpenArchiveWithTheWrongKey(t *testing.T) {
	_, _, rs := newKey(t)
	_, other, _ := newKey(t)
	b := makeArchive(t, Meta{Format: 1, ExportedAt: "2026-12-18T10:00:00Z"}, nil, rs)
	if _, _, err := openArchive(bytes.NewReader(b), other); err == nil || !strings.Contains(err.Error(), "decrypt") {
		t.Errorf("error: %v", err)
	}
}

// rawArchive builds a tar as given, without writeArchive's checks, so the
// reader's own checks can be tested.
func rawArchive(t *testing.T, rs []age.Recipient, entries ...file) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc, err := age.Encrypt(&buf, rs...)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(enc)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		if strings.HasSuffix(e.name, "/") {
			if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o700, Typeflag: tar.TypeDir}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o600, Size: int64(len(e.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		io.WriteString(tw, e.body)
	}
	tw.Close()
	gz.Close()
	enc.Close()
	return buf.Bytes()
}

func metaJSON(t *testing.T, m Meta) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestOpenArchiveChecksMeta(t *testing.T) {
	_, ids, rs := newKey(t)
	ok := Meta{Format: 1, SessionID: "s", ExportedAt: "2026-12-18T10:00:00Z"}
	cases := map[string]struct {
		entries []file
		err     string
	}{
		"meta not first":   {[]file{{"transcript.jsonl", "x"}, {"meta.json", metaJSON(t, ok)}}, "not the first"},
		"no files":         {nil, "no meta.json"},
		"other format":     {[]file{{"meta.json", metaJSON(t, Meta{Format: 2})}}, "format 2"},
		"bad session id":   {[]file{{"meta.json", metaJSON(t, Meta{Format: 1, SessionID: "../x"})}}, "session_id"},
		"bad run id":       {[]file{{"meta.json", metaJSON(t, Meta{Format: 1, RunID: "a b"})}}, "run_id"},
		"not json":         {[]file{{"meta.json", "{"}}, "meta.json"},
		"meta too large":   {[]file{{"meta.json", strings.Repeat(" ", maxMetaBytes+1)}}, "too large"},
		"dirs before meta": {[]file{{"./", ""}, {"./meta.json", metaJSON(t, ok)}}, ""},
	}
	for name, c := range cases {
		_, _, err := openArchive(bytes.NewReader(rawArchive(t, rs, c.entries...)), ids)
		switch {
		case c.err == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%s: error %v, want %q", name, err, c.err)
		}
	}
}

func TestWalkArchiveSkipsWhatItDoesNotKnow(t *testing.T) {
	_, ids, rs := newKey(t)
	b := rawArchive(t, rs,
		file{"meta.json", metaJSON(t, Meta{Format: 1, ExportedAt: "2026-12-18T10:00:00Z"})},
		file{"run/", ""},
		file{"run/events.jsonl", "e"},
		file{"run/../escape", "x"},
		file{"work/scratch", "x"},
		file{"subagents/notes.txt", "x"},
		file{"./transcript.jsonl", "t"},
	)
	_, tr, err := openArchive(bytes.NewReader(b), ids)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	walkArchive(tr, func(kind, name string, r io.Reader) error {
		got = append(got, kind+":"+name)
		return nil
	})
	if strings.Join(got, ",") != "run:events.jsonl,transcript:" {
		t.Errorf("entries %v", got)
	}
}

func TestClassify(t *testing.T) {
	cases := map[string]string{
		"transcript.jsonl":          "transcript:",
		"./transcript.jsonl":        "transcript:",
		"subagents/agent-1.jsonl":   "subagent:agent-1",
		"subagents/.hidden.jsonl":   "",
		"subagents/a/b.jsonl":       "",
		"run/run-id.20261201":       "run:run-id.20261201",
		"run/GOAL.md":               "run:GOAL.md",
		"run/..":                    "",
		"run/a/b":                   "",
		"meta.json":                 "",
		"other.jsonl":               "",
		"subagents/agent-1.jsonl.x": "",
	}
	for in, want := range cases {
		kind, base, ok := classify(in)
		got := ""
		if ok {
			got = kind + ":" + base
		}
		if got != want {
			t.Errorf("classify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWriteArchiveRefusesNamesOutsideTheFormat(t *testing.T) {
	_, _, rs := newKey(t)
	err := writeArchive(io.Discard, Meta{Format: 1}, []archiveFile{{Name: "work/x", Open: func() (io.ReadCloser, int64, error) {
		return io.NopCloser(strings.NewReader("")), 0, nil
	}}}, rs)
	if err == nil {
		t.Error("no error")
	}
}
