package main

// The archive format: one agent session, or one export of a loop run, as an
// age-encrypted, gzipped tar. export/agent-run-export writes it on the machine
// the agent ran on; backfill writes the same format from an old copy of the
// transcripts. Only this file reads or writes it.
//
//	meta.json                 always, and always the first entry, so reading
//	                          an archive's meta stops after one entry
//	transcript.jsonl          the session's transcript, when there was one
//	subagents/<name>.jsonl    its subagents' transcripts
//	run/<name>                the loop run's files: run-id, run-id.<old>,
//	                          events.jsonl, events.<old>.jsonl, GOAL.md
//
// Anything else in the tar is skipped, so a later exporter can add a file
// without breaking an older reader. A name with a slash in the wrong place,
// "..", or a character outside [A-Za-z0-9._-] is skipped too, though nothing
// here ever writes an entry to disk: the names only label rows.

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"filippo.io/age"
)

// FormatVersion is the meta.json "format" this reader understands.
const FormatVersion = 1

// Bounds on what one archive may make this process read. A transcript of a
// long run is tens of MB; these are far above that and far below the NAS's
// memory, and the reader streams, so only one transcript line (maxLineBytes) is held
// at once.
const (
	maxMetaBytes  = 64 << 10
	maxEntryBytes = 2 << 30
)

// Meta is meta.json.
type Meta struct {
	Format     int    `json:"format"`
	SessionID  string `json:"session_id,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Harness    string `json:"harness,omitempty"`
	Repo       string `json:"repo,omitempty"`
	Source     string `json:"source,omitempty"`
	ExportedAt string `json:"exported_at"`
	Exporter   string `json:"exporter,omitempty"`
	Transcript bool   `json:"transcript"`
	Run        bool   `json:"run"`
}

// exportedAt is ExportedAt as a time, zero when it does not parse instead of
// failing the archive. derive then goes by when the bucket received the
// archive (archiveInfo.exportedAt).
func (m Meta) exportedAt() time.Time {
	t, err := time.Parse(time.RFC3339, m.ExportedAt)
	if err != nil {
		return time.Time{}
	}
	return t
}

var (
	safeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	// An id names a session or a run in the tables and in labels.csv.
	safeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
)

// Entry kinds a reader is handed.
const (
	kindTranscript = "transcript"
	kindSubagent   = "subagent"
	kindRun        = "run"
)

// classify names an entry: its kind and, for a subagent or run file, its
// name. ok is false for anything this reader skips.
func classify(name string) (kind, base string, ok bool) {
	name = strings.TrimPrefix(name, "./")
	switch {
	case name == "transcript.jsonl":
		return kindTranscript, "", true
	case strings.HasPrefix(name, "subagents/"):
		base = strings.TrimPrefix(name, "subagents/")
		if safeName.MatchString(base) && strings.HasSuffix(base, ".jsonl") {
			return kindSubagent, strings.TrimSuffix(base, ".jsonl"), true
		}
	case strings.HasPrefix(name, "run/"):
		base = strings.TrimPrefix(name, "run/")
		if safeName.MatchString(base) {
			return kindRun, base, true
		}
	}
	return "", "", false
}

// openArchive decrypts r and returns its meta and a tar reader positioned
// after meta.json. A caller that wants only the meta stops there.
func openArchive(r io.Reader, ids []age.Identity) (Meta, *tar.Reader, error) {
	var m Meta
	dec, err := age.Decrypt(r, ids...)
	if err != nil {
		return m, nil, fmt.Errorf("decrypt: %w", err)
	}
	gz, err := gzip.NewReader(bufio.NewReader(dec))
	if err != nil {
		return m, nil, fmt.Errorf("gzip: %w", err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err != nil {
			return m, nil, fmt.Errorf("no meta.json: %w", err)
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		if strings.TrimPrefix(h.Name, "./") != "meta.json" {
			return m, nil, errors.New("meta.json is not the first file")
		}
		break
	}
	b, err := io.ReadAll(io.LimitReader(tr, maxMetaBytes+1))
	if err != nil {
		return m, nil, fmt.Errorf("meta.json: %w", err)
	}
	if len(b) > maxMetaBytes {
		return m, nil, errors.New("meta.json is too large")
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, nil, fmt.Errorf("meta.json: %w", err)
	}
	if m.Format != FormatVersion {
		return m, nil, fmt.Errorf("meta.json: format %d, this reader knows %d", m.Format, FormatVersion)
	}
	if m.SessionID != "" && !safeID.MatchString(m.SessionID) {
		return m, nil, errors.New("meta.json: session_id has characters an id may not")
	}
	if m.RunID != "" && !safeID.MatchString(m.RunID) {
		return m, nil, errors.New("meta.json: run_id has characters an id may not")
	}
	return m, tr, nil
}

// walkArchive hands each entry this reader understands to fn, in tar order,
// as a reader bounded by maxEntryBytes.
func walkArchive(tr *tar.Reader, fn func(kind, name string, r io.Reader) error) error {
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		kind, name, ok := classify(h.Name)
		if !ok {
			continue
		}
		if h.Size > maxEntryBytes {
			return fmt.Errorf("%s: %d bytes, over the %d limit", h.Name, h.Size, int64(maxEntryBytes))
		}
		if err := fn(kind, name, io.LimitReader(tr, maxEntryBytes)); err != nil {
			return fmt.Errorf("%s: %w", h.Name, err)
		}
	}
}

// archiveFile is one file for writeArchive.
type archiveFile struct {
	Name string // its path in the tar, as the format above names it
	Open func() (io.ReadCloser, int64, error)
}

// writeArchive writes meta and files as the format above, encrypted to
// recipients. backfill uses it; the exporter writes the same layout with tar
// and age, and the tests check one reads the other.
func writeArchive(w io.Writer, m Meta, files []archiveFile, recipients []age.Recipient) error {
	enc, err := age.Encrypt(w, recipients...)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(enc)
	tw := tar.NewWriter(gz)
	mb, err := json.Marshal(m)
	if err != nil {
		return err
	}
	mtime, _ := time.Parse(time.RFC3339, m.ExportedAt)
	if err := tw.WriteHeader(&tar.Header{Name: "meta.json", Mode: 0o600, Size: int64(len(mb)), ModTime: mtime, Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	if _, err := tw.Write(mb); err != nil {
		return err
	}
	for _, f := range files {
		if _, _, ok := classify(f.Name); !ok {
			return fmt.Errorf("%s: not a name the format has", f.Name)
		}
		rc, size, err := f.Open()
		if err != nil {
			return err
		}
		err = tw.WriteHeader(&tar.Header{Name: f.Name, Mode: 0o600, Size: size, ModTime: mtime, Typeflag: tar.TypeReg})
		if err == nil {
			var n int64
			n, err = io.Copy(tw, rc)
			if err == nil && n != size {
				err = fmt.Errorf("%s: read %d bytes, expected %d", f.Name, n, size)
			}
		}
		rc.Close()
		if err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	return enc.Close()
}
