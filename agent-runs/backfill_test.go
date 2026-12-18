package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	sessA = "0b9c1f2e-1111-4a2b-8c3d-0123456789ab"
	sessB = "7d6e5f4a-2222-4b3c-9d4e-abcdef012345"
)

// transcriptsFolder lays out a copy of ~/.claude/projects.
func transcriptsFolder(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{
		"projects/-Users-k-dev-cut/" + sessA + ".jsonl":                                           lines(t, msg("m1", "2026-11-22T10:00:00Z", "x", 1), msg("m2", "2026-11-23T08:30:00.123Z", "x", 2)),
		"projects/-Users-k-dev-cut/" + sessA + "/subagents/agent-a1.jsonl":                        lines(t, msg("s1", "2026-11-22T11:00:00Z", "y", 3)),
		"projects/-Users-k-dev-orca/" + sessB + ".jsonl":                                          lines(t, msg("m3", "2026-12-01T10:00:00Z", "x", 4)),
		"projects/-Users-k-dev-orca/memory/notes.jsonl":                                           "not a session\n",
		"projects/-Users-k-dev-orca/" + sessB + "/tool-results/big.txt":                           "ignored",
		"projects/-Users-k-dev-orca/7d6e5f4a-3333-4b3c-9d4e-abcdef012345/subagents/agent-z.jsonl": lines(t, msg("z", "2026-12-01T10:00:00Z", "x", 1)),
	}
}

func writeFolder(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func writeTgz(t *testing.T, path string, files map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	// Subagent files first, as a tar of the folder can order them.
	var names []string
	for name := range files {
		if strings.Contains(name, "/subagents/") {
			names = append([]string{name}, names...)
		} else {
			names = append(names, name)
		}
	}
	tw.WriteHeader(&tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o700})
	tw.WriteHeader(&tar.Header{Name: "./link.jsonl", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"})
	for _, name := range names {
		body := files[name]
		tw.WriteHeader(&tar.Header{Name: "./" + name, Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(body))})
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestBackfillFromATgzAndAFolder(t *testing.T) {
	for _, kind := range []string{"tgz", "folder"} {
		t.Run(kind, func(t *testing.T) {
			data := t.TempDir()
			src := t.TempDir()
			_, ids, rs := newKey(t)
			in := filepath.Join(src, "copy.tgz")
			if kind == "tgz" {
				writeTgz(t, in, transcriptsFolder(t))
			} else {
				in = filepath.Join(src, "copy")
				writeFolder(t, in, transcriptsFolder(t))
			}
			lg, tl := newLogger()

			r, err := backfill(in, data, "mac-studio", rs, ids, lg)
			if err != nil {
				t.Fatal(err)
			}
			if r != (backfillResult{Written: 2}) {
				t.Errorf("result %+v", r)
			}
			if !strings.Contains(tl.String(), "no session transcript") {
				t.Errorf("log: %s", tl.String())
			}
			m, err := readMeta(filepath.Join(data, "raw", "backfill", sessA+".tar.age"), ids)
			if err != nil {
				t.Fatal(err)
			}
			if m.SessionID != sessA || m.Reason != "backfill" || m.Source != "mac-studio" ||
				m.ExportedAt != "2026-11-23T08:30:00Z" || !m.Transcript || m.Run {
				t.Errorf("meta %+v", m)
			}

			// Derive reads them like any export, subagents included.
			if _, err := derive(data, ids, lg); err != nil {
				t.Fatal(err)
			}
			s := readTable[sessionRow](t, data, "sessions")
			if len(s) != 2 || s[0].SessionID != sessA || s[0].Subagents != 1 || s[0].Source != "mac-studio" {
				t.Errorf("sessions %+v", s)
			}

			// Again: nothing new, and no temporary folder left behind.
			r, err = backfill(in, data, "mac-studio", rs, ids, lg)
			if err != nil || r != (backfillResult{Present: 2}) {
				t.Errorf("second run %+v %v", r, err)
			}
			entries, _ := os.ReadDir(data)
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".backfill-") {
					t.Errorf("%s left behind", e.Name())
				}
			}
		})
	}
}

func TestBackfillRemovesAnArchiveItCannotOpen(t *testing.T) {
	data := t.TempDir()
	in := filepath.Join(t.TempDir(), "copy")
	writeFolder(t, in, map[string]string{"p/" + sessA + ".jsonl": lines(t, msg("m", "2026-11-22T10:00:00Z", "x", 1))})
	_, _, rs := newKey(t)
	_, otherIDs, _ := newKey(t)
	lg, _ := newLogger()
	_, err := backfill(in, data, "mac", rs, otherIDs, lg)
	if err == nil || !strings.Contains(err.Error(), "AGENT_RUNS_RECIPIENT") {
		t.Errorf("error %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "raw", "backfill", sessA+".tar.age")); !os.IsNotExist(err) {
		t.Error("the archive that does not open is still there")
	}
}

func TestBackfillRefusesDuplicatesAndBadSources(t *testing.T) {
	_, ids, rs := newKey(t)
	lg, _ := newLogger()
	in := filepath.Join(t.TempDir(), "copy")
	body := lines(t, msg("m", "2026-11-22T10:00:00Z", "x", 1))
	writeFolder(t, in, map[string]string{"a/" + sessA + ".jsonl": body, "b/" + sessA + ".jsonl": body})
	if _, err := backfill(in, t.TempDir(), "mac", rs, ids, lg); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("duplicate: %v", err)
	}
	if _, err := backfill(in, t.TempDir(), "../x", rs, ids, lg); err == nil {
		t.Error("a bad source was taken")
	}
}

func TestMatchSessionFile(t *testing.T) {
	cases := map[string]string{
		"p/" + sessA + ".jsonl":                      sessA + ":",
		"a/b/c/p/" + sessA + ".jsonl":                sessA + ":",
		"p/" + sessA + "/subagents/agent-1.jsonl":    sessA + ":agent-1",
		sessA + ".jsonl":                             "",
		"p/notes.jsonl":                              "",
		"p/" + sessA + "/other/agent-1.jsonl":        "",
		"p/" + sessA + "/subagents/.x.jsonl":         "",
		"p/" + strings.ToUpper(sessA) + ".jsonl":     "",
		"p/" + sessA + ".json":                       "",
		"p/../" + sessA + "/subagents/agent-1.jsonl": sessA + ":agent-1",
		"p/x/subagents/agent-1.jsonl":                "",
	}
	for in, want := range cases {
		id, sub, ok := matchSessionFile(in)
		got := ""
		if ok {
			got = id + ":" + sub
		}
		if got != want {
			t.Errorf("matchSessionFile(%q) = %q, want %q", in, got, want)
		}
	}
}
