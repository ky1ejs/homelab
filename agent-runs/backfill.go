package main

// backfill turns transcripts saved before the exporter existed into archives
// in <data>/raw/backfill/, one per session, in the exporter's format and
// encrypted to the same key, so derive treats them like any other.
//
// The input is a copy of an agent's transcript folder (Claude Code's
// ~/.claude/projects), as a .tgz or a folder:
//
//	<anything>/<session>.jsonl                    a session's transcript
//	<anything>/<session>/subagents/<name>.jsonl   its subagents'
//
// where <session> is a UUID, as Claude Code names sessions. Other files are
// ignored, so a stray .jsonl elsewhere in the folder is not taken for a
// session. An archive already in raw/backfill/ is left as it
// is, so running it again, or over a second copy that overlaps the first,
// adds only the sessions that are new.
//
// A .tgz is unpacked into a private temporary folder in the data folder,
// because a session's subagent files can come before its transcript in the
// tar. That folder is removed when backfill ends, and the .tgz itself is
// plaintext already: README says to delete it once the archives exist.

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"filippo.io/age"
)

type sessionFiles struct {
	transcript string
	subagents  map[string]string // name -> path
}

type backfillResult struct {
	Written, Present int
}

func backfill(in, dataDir, source string, recipients []age.Recipient, ids []age.Identity, lg *log.Logger) (backfillResult, error) {
	var res backfillResult
	if !safeName.MatchString(source) {
		return res, errors.New("backfill: -source must be letters, digits, '.', '_' or '-'")
	}
	fi, err := os.Stat(in)
	if err != nil {
		return res, err
	}
	sessions := map[string]*sessionFiles{}
	if fi.IsDir() {
		err = filepath.WalkDir(in, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.Type().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(in, path)
			if err != nil {
				return err
			}
			return addSessionFile(sessions, filepath.ToSlash(rel), path)
		})
	} else {
		tmp, terr := os.MkdirTemp(dataDir, ".backfill-")
		if terr != nil {
			return res, terr
		}
		defer os.RemoveAll(tmp)
		err = unpack(in, tmp, sessions)
	}
	if err != nil {
		return res, err
	}

	outDir := filepath.Join(dataDir, "raw", "backfill")
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return res, err
	}
	order := make([]string, 0, len(sessions))
	for id := range sessions {
		order = append(order, id)
	}
	sort.Strings(order)
	for _, id := range order {
		s := sessions[id]
		dst := filepath.Join(outDir, id+".tar.age")
		if _, err := os.Stat(dst); err == nil {
			res.Present++
			continue
		}
		if s.transcript == "" {
			lg.Printf("backfill: %s: subagent transcripts but no session transcript; skipped", id)
			continue
		}
		if err := writeBackfill(dst, id, source, s, recipients); err != nil {
			return res, fmt.Errorf("backfill: %s: %w", id, err)
		}
		// An archive nothing here can open is worse than none: the .tgz might
		// be deleted on the strength of it. So each one is read back with the
		// identity derive uses, and removed if that fails.
		if _, err := readMeta(dst, ids); err != nil {
			os.Remove(dst)
			return res, fmt.Errorf("backfill: %s: the archive does not open with AGENT_RUNS_IDENTITY (is AGENT_RUNS_RECIPIENT its public key?): %w", id, err)
		}
		res.Written++
	}
	return res, nil
}

// matchSessionFile reports whether rel is one of the two shapes above, and
// whose: the session, and for a subagent's file its name. Each name is
// checked, so a path built from them stays inside the folders backfill made.
var sessionUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func matchSessionFile(rel string) (id, subagent string, ok bool) {
	parts := strings.Split(rel, "/")
	n := len(parts)
	name := parts[n-1]
	if !strings.HasSuffix(name, ".jsonl") || !safeName.MatchString(name) {
		return "", "", false
	}
	stem := strings.TrimSuffix(name, ".jsonl")
	switch {
	case n >= 3 && parts[n-2] == "subagents":
		id = parts[n-3]
		if sessionUUID.MatchString(id) {
			return id, stem, true
		}
	case n >= 2 && sessionUUID.MatchString(stem):
		return stem, "", true
	}
	return "", "", false
}

func addSessionFile(sessions map[string]*sessionFiles, rel, path string) error {
	id, sub, ok := matchSessionFile(rel)
	if !ok {
		return nil
	}
	s := sessions[id]
	if s == nil {
		s = &sessionFiles{subagents: map[string]string{}}
		sessions[id] = s
	}
	if sub != "" {
		if _, dup := s.subagents[sub]; dup {
			return fmt.Errorf("%s: subagent %s appears twice", id, sub)
		}
		s.subagents[sub] = path
		return nil
	}
	if s.transcript != "" {
		return fmt.Errorf("session %s appears twice", id)
	}
	s.transcript = path
	return nil
}

// unpack copies the tar's session files into tmp under names it makes itself,
// never the tar's own paths.
func unpack(in, tmp string, sessions map[string]*sessionFiles) error {
	f, err := os.Open(in)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("%s: %w", in, err)
	}
	tr := tar.NewReader(gz)
	for n := 0; ; n++ {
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
		if h.Size > maxEntryBytes {
			return fmt.Errorf("%s: %d bytes, over the %d limit", h.Name, h.Size, int64(maxEntryBytes))
		}
		rel := strings.TrimPrefix(h.Name, "./")
		dst := filepath.Join(tmp, fmt.Sprintf("%06d.jsonl", n))
		if _, _, ok := matchSessionFile(rel); !ok {
			continue
		}
		if err := copyTo(dst, io.LimitReader(tr, maxEntryBytes)); err != nil {
			return err
		}
		if err := addSessionFile(sessions, rel, dst); err != nil {
			return err
		}
	}
}

func copyTo(dst string, r io.Reader) error {
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, r)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

func writeBackfill(dst, id, source string, s *sessionFiles, recipients []age.Recipient) error {
	// The session's own times say when it was "exported", so a backfilled
	// copy never wins over a later export of the same session (derive: Which
	// copy counts).
	at, err := lastTimestamp(s.transcript)
	if err != nil {
		return err
	}
	m := Meta{
		Format: FormatVersion, SessionID: id, Reason: "backfill", Source: source,
		ExportedAt: at, Exporter: "agent-runs backfill " + version, Transcript: true,
	}
	files := []archiveFile{fileEntry("transcript.jsonl", s.transcript)}
	names := make([]string, 0, len(s.subagents))
	for name := range s.subagents {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		files = append(files, fileEntry("subagents/"+name+".jsonl", s.subagents[name]))
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".backfill-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = writeArchive(tmp, m, files, recipients)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

func fileEntry(name, path string) archiveFile {
	return archiveFile{Name: name, Open: func() (io.ReadCloser, int64, error) {
		f, err := os.Open(path)
		if err != nil {
			return nil, 0, err
		}
		fi, err := f.Stat()
		if err != nil {
			f.Close()
			return nil, 0, err
		}
		return f, fi.Size(), nil
	}}
}

// lastTimestamp is the latest timestamp in a transcript, as RFC 3339 in
// UTC, or the file's modification time when no line has one.
func lastTimestamp(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	p, err := parseTranscript(f, "", "")
	if err != nil {
		return "", err
	}
	if t, err := time.Parse(time.RFC3339Nano, p.last); err == nil {
		return t.UTC().Format(time.RFC3339), nil
	}
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	return fi.ModTime().UTC().Format(time.RFC3339), nil
}
