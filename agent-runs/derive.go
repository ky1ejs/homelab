package main

// derive rebuilds <data>/tables/ from every archive in <data>/raw/: plain
// JSON-lines tables of counts, times, models and tool names that DuckDB reads
// through views.sql. It decrypts in memory and writes no transcript text,
// prompt, tool input or tool output anywhere: the raw archives stay the only
// copy of those, encrypted.
//
// It starts from nothing every time and swaps the new folder in whole, so the
// tables always match raw/ and an archive that arrives late is simply counted
// on the next run.
//
// Which copy counts: an agent session can be exported many times (each stop
// of a loop run, each time the session ends, from kstack's hook and from a
// plain session-end hook). A transcript only grows, so for each session the
// archive with the latest exported_at that has a transcript is the one read.
// exported_at is the uploader's word, so it is capped at the time the bucket
// received the archive (the file's mtime, which pull sets): a copy that claims
// a later time than it arrived cannot win by lying about it. An archive named
// in ignore.txt is left out altogether, which is how a false copy is removed,
// since neither the bucket nor raw/ ever deletes one.
//
// A message is counted once across sessions, by its API message id, for the
// session that started first: a resumed session's transcript can repeat the
// conversation it resumed.
// A loop run's event logs only grow too, and an old run's are moved aside
// rather than cut, so events are read from every archive and kept once each.

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"filippo.io/age"
)

//go:embed views.sql
var viewsSQL []byte

// maxLineBytes bounds one transcript line. A line holds one message, and a
// tool result can be large (a file read in full), but not this large; a
// longer line is counted in the session's skipped_lines and not parsed.
const maxLineBytes = 64 << 20

type archiveInfo struct {
	Key      string
	Path     string
	Size     int64
	Received time.Time // the file's mtime: when the bucket got it, for pulled archives
	Ignored  bool
	Meta     Meta
	Err      error
}

type deriveResult struct {
	Archives, Unreadable, Sessions, Runs int
}

func derive(dataDir string, ids []age.Identity, lg *log.Logger) (deriveResult, error) {
	var res deriveResult
	unlock, err := lockDerive(dataDir)
	if err != nil {
		return res, err
	}
	defer unlock()
	labels, err := readLabels(filepath.Join(dataDir, "labels.csv"))
	if err != nil {
		return res, err
	}
	ignored, err := readIgnore(filepath.Join(dataDir, "ignore.txt"))
	if err != nil {
		return res, err
	}
	archives, err := listArchives(filepath.Join(dataDir, "raw"))
	if err != nil {
		return res, err
	}
	for i := range archives {
		a := &archives[i]
		if ignored[a.Key] {
			a.Ignored = true
			a.Err = errIgnored
			continue
		}
		a.Meta, a.Err = readMeta(a.Path, ids)
		if a.Err != nil {
			lg.Printf("derive: %s: %v", a.Key, a.Err)
			res.Unreadable++
		}
	}
	res.Archives = len(archives)

	// The archive each session is read from, and the archive that names its
	// run: the newest of each.
	chosen := map[string]*archiveInfo{}
	runFrom := map[string]*archiveInfo{}
	for i := range archives {
		a := &archives[i]
		if a.Err != nil || a.Meta.SessionID == "" {
			continue
		}
		if a.Meta.RunID != "" && newer(a, runFrom[a.Meta.SessionID]) {
			runFrom[a.Meta.SessionID] = a
		}
		if a.Meta.Transcript && newer(a, chosen[a.Meta.SessionID]) {
			chosen[a.Meta.SessionID] = a
		}
	}

	out := filepath.Join(dataDir, "tables.new")
	if err := os.RemoveAll(out); err != nil {
		return res, err
	}
	if err := os.MkdirAll(out, 0o750); err != nil {
		return res, err
	}
	t, err := openTables(out)
	if err != nil {
		return res, err
	}

	used := map[string]bool{}
	for _, a := range chosen {
		used[a.Key] = true
	}
	for _, a := range archives {
		row := archiveRow{Key: a.Key, Bytes: a.Size, Used: used[a.Key], Received: stamp(a.Received)}
		if a.Err != nil {
			row.Error = a.Err.Error()
		} else {
			m := a.Meta
			row.SessionID, row.RunID, row.Reason, row.Harness = m.SessionID, m.RunID, m.Reason, m.Harness
			row.Repo, row.Source, row.ExportedAt, row.Exporter = m.Repo, m.Source, stamp(m.exportedAt()), m.Exporter
			row.Transcript, row.Run = m.Transcript, m.Run
		}
		t.write("archives", row)
	}

	// Two passes over the sessions, so memory does not grow with the
	// history: the first keeps only each session's row, to put them in
	// order; the second reads each again in that order and writes it, with
	// a set of message id hashes to count each response once. Event lines
	// are counted once by hash the same way. TestDeriveMemoryDoesNotHoldTheHistory
	// checks it.
	sessionIDs := make([]string, 0, len(chosen))
	for id := range chosen {
		sessionIDs = append(sessionIDs, id)
	}
	sort.Strings(sessionIDs)
	var order []queuedSession
	for _, id := range sessionIDs {
		a := chosen[id]
		runID := ""
		if r := runFrom[id]; r != nil {
			runID = r.Meta.RunID
		}
		s, err := readSession(a, ids, runID, labels)
		if err != nil {
			lg.Printf("derive: session %s from %s: %v", id, a.Key, err)
			res.Unreadable++
			continue
		}
		order = append(order, queuedSession{a: a, runID: runID, row: s.row})
	}
	sortSessions(order)
	counted := newCounted()
	for _, q := range order {
		s, err := readSession(q.a, ids, q.runID, labels)
		if err != nil {
			lg.Printf("derive: session %s from %s: %v", q.row.SessionID, q.a.Key, err)
			res.Unreadable++
			continue
		}
		writeSession(s, counted, t)
		res.Sessions++
	}

	runs := map[string]*runRow{}
	seen := newCounted()
	for i := range archives {
		a := &archives[i]
		if a.Err != nil || !a.Meta.Run {
			continue
		}
		if err := readEvents(a, ids, runs, seen, t); err != nil {
			lg.Printf("derive: events from %s: %v", a.Key, err)
			res.Unreadable++
		}
	}
	runIDs := make([]string, 0, len(runs))
	for id := range runs {
		runIDs = append(runIDs, id)
	}
	sort.Strings(runIDs)
	for _, id := range runIDs {
		r := runs[id]
		r.Label = labels[id]
		r.Sessions = len(r.sessions)
		t.write("runs", r)
	}
	res.Runs = len(runIDs)

	if err := t.close(); err != nil {
		return res, err
	}
	if err := os.WriteFile(filepath.Join(out, "views.sql"), viewsSQL, 0o640); err != nil {
		return res, err
	}
	return res, swapIn(dataDir, out)
}

var errIgnored = errors.New("named in ignore.txt")

// lockDerive waits for any other derive on dataDir to finish, as when one is
// run by hand during the loop's pass: both build in tables.new, so two at
// once could publish a half-written tables/. The lock goes with the process.
func lockDerive(dataDir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dataDir, "derive.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, fmt.Errorf("derive: lock: %w", err)
	}
	return func() { f.Close() }, nil
}

// newer reports whether a was exported after b, with the key breaking ties
// so the choice never depends on the order archives were listed.
func newer(a, b *archiveInfo) bool {
	if b == nil {
		return true
	}
	ta, tb := a.exportedAt(), b.exportedAt()
	if !ta.Equal(tb) {
		return ta.After(tb)
	}
	return a.Key > b.Key
}

// exportedAt is the archive's exported_at, but never later than the time it
// was received. The uploader writes exported_at; the bucket sets the time it
// received the object, and pull copies that to the file's mtime.
func (a *archiveInfo) exportedAt() time.Time {
	t := a.Meta.exportedAt()
	if !a.Received.IsZero() && (t.IsZero() || t.After(a.Received)) {
		return a.Received
	}
	return t
}

// stampLayout writes every time in the tables in UTC with a fixed number of
// digits, so that times compare correctly as text and DuckDB reads each one.
const stampLayout = "2006-01-02T15:04:05.000000Z"

// stamp is t in stampLayout, or "" for the zero time. A row leaves an empty
// time out, which DuckDB reads as NULL.
func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(stampLayout)
}

// stampText is s, a time from a transcript or an event log, in stampLayout,
// or "" when it is not an RFC 3339 time.
func stampText(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return ""
	}
	return stamp(t)
}

// readIgnore reads ignore.txt: one archive key per line (as the archives
// table names it), # starts a comment. Like labels.csv it is the owner's
// file, kept in the data folder.
func readIgnore(path string) (map[string]bool, error) {
	keys := map[string]bool{}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return keys, nil
	}
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		if line = strings.TrimSpace(line); line != "" {
			keys[line] = true
		}
	}
	return keys, nil
}

// swapIn replaces <data>/tables with out. A reader that opened the old files
// keeps them until it closes them.
func swapIn(dataDir, out string) error {
	cur := filepath.Join(dataDir, "tables")
	old := filepath.Join(dataDir, "tables.old")
	if err := os.RemoveAll(old); err != nil {
		return err
	}
	if err := os.Rename(cur, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(out, cur); err != nil {
		return err
	}
	return os.RemoveAll(old)
}

func listArchives(raw string) ([]archiveInfo, error) {
	var out []archiveInfo
	err := filepath.WalkDir(raw, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && path == raw {
				return filepath.SkipDir
			}
			return err
		}
		// WalkDir never follows a symlink; a link here is skipped, not read.
		if !d.Type().IsRegular() || !strings.HasSuffix(d.Name(), ".tar.age") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(raw, path)
		if err != nil {
			return err
		}
		out = append(out, archiveInfo{Key: filepath.ToSlash(rel), Path: path, Size: info.Size(), Received: info.ModTime()})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, err
}

func readMeta(path string, ids []age.Identity) (Meta, error) {
	f, err := os.Open(path)
	if err != nil {
		return Meta{}, err
	}
	defer f.Close()
	m, _, err := openArchive(f, ids)
	return m, err
}

// readLabels reads labels.csv: id,label per line, where the id is a session
// id or a run id, and # starts a comment. It is Kyle's file, kept in the data
// folder and never in git: which session was which run is his to say.
func readLabels(path string) (map[string]string, error) {
	labels := map[string]string{}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return labels, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.Comment = '#'
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	for {
		rec, err := r.Read()
		if err == io.EOF {
			return labels, nil
		}
		if err != nil {
			return nil, fmt.Errorf("labels.csv: %w", err)
		}
		if len(rec) != 2 {
			line, _ := r.FieldPos(0)
			return nil, fmt.Errorf("labels.csv line %d: want id,label", line)
		}
		id, label := strings.TrimSpace(rec[0]), strings.TrimSpace(rec[1])
		if id == "id" && label == "label" {
			continue // a header row
		}
		labels[id] = label
	}
}

// ---------------------------------------------------------------- tables

type tables struct {
	files map[string]*os.File
	bufs  map[string]*bufio.Writer
	err   error
}

// The table names, which views.sql reads as <name>.jsonl. Each exists even
// when empty, so every view works on a new install.
var tableNames = []string{"archives", "sessions", "messages", "tool_calls", "events", "runs"}

func openTables(dir string) (*tables, error) {
	t := &tables{files: map[string]*os.File{}, bufs: map[string]*bufio.Writer{}}
	for _, n := range tableNames {
		f, err := os.OpenFile(filepath.Join(dir, n+".jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
		if err != nil {
			t.close()
			return nil, err
		}
		t.files[n] = f
		t.bufs[n] = bufio.NewWriter(f)
	}
	return t, nil
}

func (t *tables) write(name string, row any) {
	if t.err != nil {
		return
	}
	b, err := json.Marshal(row)
	if err == nil {
		b = append(b, '\n')
		_, err = t.bufs[name].Write(b)
	}
	if err != nil {
		t.err = fmt.Errorf("%s: %w", name, err)
	}
}

func (t *tables) close() error {
	err := t.err
	for _, n := range tableNames {
		if b := t.bufs[n]; b != nil {
			if e := b.Flush(); err == nil && e != nil {
				err = e
			}
		}
		if f := t.files[n]; f != nil {
			if e := f.Close(); err == nil && e != nil {
				err = e
			}
		}
	}
	return err
}

// ---------------------------------------------------------------- rows
//
// The JSON names here are views.sql's columns: change both together.

type archiveRow struct {
	Key        string `json:"key"`
	Bytes      int64  `json:"bytes"`
	Used       bool   `json:"used"`
	SessionID  string `json:"session_id"`
	RunID      string `json:"run_id"`
	Reason     string `json:"reason"`
	Harness    string `json:"harness"`
	Repo       string `json:"repo"`
	Source     string `json:"source"`
	ExportedAt string `json:"exported_at,omitempty"`
	Received   string `json:"received,omitempty"`
	Exporter   string `json:"exporter"`
	Transcript bool   `json:"transcript"`
	Run        bool   `json:"run"`
	Error      string `json:"error"`
}

type sessionRow struct {
	SessionID         string `json:"session_id"`
	RunID             string `json:"run_id"`
	Label             string `json:"label"`
	Source            string `json:"source"`
	Repo              string `json:"repo"`
	Folder            string `json:"folder"`
	GitBranch         string `json:"git_branch"`
	ClaudeVersion     string `json:"claude_version"`
	FirstAt           string `json:"first_at,omitempty"`
	LastAt            string `json:"last_at,omitempty"`
	UserMessages      int    `json:"user_messages"`
	AssistantMessages int    `json:"assistant_messages"`
	Subagents         int    `json:"subagents"`
	SkippedLines      int    `json:"skipped_lines"`
	Archive           string `json:"archive"`
}

type messageRow struct {
	SessionID       string `json:"session_id"`
	Agent           string `json:"agent"`
	MessageID       string `json:"message_id"`
	RequestID       string `json:"request_id"`
	At              string `json:"ts,omitempty"`
	Model           string `json:"model"`
	StopReason      string `json:"stop_reason"`
	ServiceTier     string `json:"service_tier"`
	InputTokens     int64  `json:"input_tokens"`
	OutputTokens    int64  `json:"output_tokens"`
	CacheWrite      int64  `json:"cache_creation_input_tokens"`
	CacheWrite5m    int64  `json:"cache_creation_5m_tokens"`
	CacheWrite1h    int64  `json:"cache_creation_1h_tokens"`
	CacheRead       int64  `json:"cache_read_input_tokens"`
	WebSearches     int64  `json:"web_search_requests"`
	WebFetches      int64  `json:"web_fetch_requests"`
	ToolUses        int    `json:"tool_uses"`
	TranscriptLines int    `json:"transcript_lines"`
}

type toolCallRow struct {
	SessionID    string `json:"session_id"`
	Agent        string `json:"agent"`
	MessageID    string `json:"message_id"`
	ToolUseID    string `json:"tool_use_id"`
	At           string `json:"ts,omitempty"`
	Name         string `json:"name"`
	SubagentType string `json:"subagent_type"`
	IsError      *bool  `json:"is_error"`
}

type eventRow struct {
	RunID   string          `json:"run_id"`
	At      string          `json:"ts,omitempty"`
	Event   string          `json:"event"`
	Script  string          `json:"script"`
	Harness string          `json:"harness"`
	File    string          `json:"file"`
	Archive string          `json:"archive"`
	Data    json.RawMessage `json:"data"`
}

type runRow struct {
	RunID    string `json:"run_id"`
	Label    string `json:"label"`
	Repo     string `json:"repo"`
	Source   string `json:"source"`
	Harness  string `json:"harness"`
	FirstAt  string `json:"first_at,omitempty"`
	LastAt   string `json:"last_at,omitempty"`
	Events   int    `json:"events"`
	Sessions int    `json:"sessions"`

	sessions map[string]bool
}

// ---------------------------------------------------------------- transcripts

// The parts of a transcript line derive reads. Everything else in the line,
// the message text and tool inputs and results above all, is parsed past and
// never kept.
type tline struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Cwd       string `json:"cwd"`
	GitBranch string `json:"gitBranch"`
	Version   string `json:"version"`
	RequestID string `json:"requestId"`
	Message   *struct {
		ID         string          `json:"id"`
		Model      string          `json:"model"`
		StopReason string          `json:"stop_reason"`
		Usage      *tusage         `json:"usage"`
		Content    json.RawMessage `json:"content"`
	} `json:"message"`
}

type tusage struct {
	Input         int64  `json:"input_tokens"`
	Output        int64  `json:"output_tokens"`
	CacheWrite    int64  `json:"cache_creation_input_tokens"`
	CacheRead     int64  `json:"cache_read_input_tokens"`
	ServiceTier   string `json:"service_tier"`
	CacheCreation *struct {
		E5m int64 `json:"ephemeral_5m_input_tokens"`
		E1h int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
	ServerToolUse *struct {
		WebSearch int64 `json:"web_search_requests"`
		WebFetch  int64 `json:"web_fetch_requests"`
	} `json:"server_tool_use"`
}

type tblock struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	ToolUseID string `json:"tool_use_id"`
	IsError   bool   `json:"is_error"`
	Input     *struct {
		SubagentType string `json:"subagent_type"`
	} `json:"input"`
}

// transcript is what one transcript file adds up to.
type transcript struct {
	session, agent string
	first, last    string
	folder         string
	branch         string
	version        string
	userMessages   int
	skipped        int
	order          []string // message ids in first-seen order
	messages       map[string]*messageRow
	lines          map[string]int
	calls          []*toolCallRow
	callByID       map[string]*toolCallRow
	results        map[string]bool
}

// session is one session as read from its chosen archive, before its rows
// are written.
type session struct {
	row   sessionRow
	parts []*transcript
}

func readSession(a *archiveInfo, ids []age.Identity, runID string, labels map[string]string) (*session, error) {
	f, err := os.Open(a.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	_, tr, err := openArchive(f, ids)
	if err != nil {
		return nil, err
	}
	s := &session{row: sessionRow{
		SessionID: a.Meta.SessionID, RunID: runID, Source: a.Meta.Source,
		Repo: a.Meta.Repo, Archive: a.Key,
	}}
	row := &s.row
	row.Label = labels[row.SessionID]
	if row.Label == "" && row.RunID != "" {
		row.Label = labels[row.RunID]
	}
	err = walkArchive(tr, func(kind, name string, r io.Reader) error {
		switch kind {
		case kindTranscript:
			p, err := parseTranscript(r, a.Meta.SessionID, "")
			if err != nil {
				return err
			}
			s.parts = append(s.parts, p)
			row.Folder, row.GitBranch, row.ClaudeVersion = p.folder, p.branch, p.version
			row.UserMessages = p.userMessages
		case kindSubagent:
			p, err := parseTranscript(r, a.Meta.SessionID, name)
			if err != nil {
				return err
			}
			s.parts = append(s.parts, p)
			row.Subagents++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, p := range s.parts {
		if p.first != "" && (row.FirstAt == "" || p.first < row.FirstAt) {
			row.FirstAt = p.first
		}
		if p.last > row.LastAt {
			row.LastAt = p.last
		}
		row.SkippedLines += p.skipped
	}
	return s, nil
}

// queuedSession is what derive keeps of a session between its two passes.
type queuedSession struct {
	a     *archiveInfo
	runID string
	row   sessionRow
}

// sortSessions puts sessions oldest first, the order writeSession credits
// responses in: a response another session already carried, as a resumed
// session's copied history does, is left out of the later one, with its
// tool calls. A resumed session starts at the same time as the one it
// copied, so of two that start together the one that ends first goes first.
func sortSessions(q []queuedSession) {
	sort.SliceStable(q, func(i, j int) bool {
		a, b := q[i].row, q[j].row
		if (a.FirstAt == "") != (b.FirstAt == "") {
			return a.FirstAt != "" // a session with no time goes last
		}
		if a.FirstAt != b.FirstAt {
			return a.FirstAt < b.FirstAt
		}
		if a.LastAt != b.LastAt {
			return a.LastAt < b.LastAt
		}
		return a.SessionID < b.SessionID
	})
}

// counted is the set of message ids, or event lines, already written, kept
// as 64-bit hashes so it costs a few bytes each however long they are.
type counted struct {
	seed maphash.Seed
	seen map[uint64]struct{}
}

func newCounted() *counted {
	return &counted{seed: maphash.MakeSeed(), seen: map[uint64]struct{}{}}
}

// add reports whether id is new, and records it.
func (c *counted) add(id string) bool {
	h := maphash.String(c.seed, id)
	if _, ok := c.seen[h]; ok {
		return false
	}
	c.seen[h] = struct{}{}
	return true
}

// writeSession writes one session's row, responses and tool calls, leaving
// out any response counted already.
func writeSession(s *session, c *counted, t *tables) {
	row := s.row
	for _, p := range s.parts {
		kept := map[string]bool{}
		for _, id := range p.order {
			if !c.add(id) {
				continue
			}
			kept[id] = true
			m := p.messages[id]
			m.TranscriptLines = p.lines[id]
			t.write("messages", m)
		}
		if p.agent == "" {
			row.AssistantMessages = len(kept)
		}
		for _, cl := range p.calls {
			if !kept[cl.MessageID] {
				continue
			}
			if e, ok := p.results[cl.ToolUseID]; ok {
				cl.IsError = &e
			}
			t.write("tool_calls", cl)
		}
	}
	t.write("sessions", row)
}

// parseTranscript reads one transcript. Claude Code writes an API response
// as one line per content block, each repeating the message's usage, and the
// first lines of a streamed response can carry an output count that is not
// yet final. So each message's figures are the largest any of its lines
// gives, and its tool calls are counted once each.
func parseTranscript(r io.Reader, session, agent string) (*transcript, error) {
	p := &transcript{
		session: session, agent: agent,
		messages: map[string]*messageRow{}, lines: map[string]int{},
		callByID: map[string]*toolCallRow{}, results: map[string]bool{},
	}
	br := bufio.NewReaderSize(r, 1<<20)
	for {
		line, tooLong, err := readLine(br, maxLineBytes)
		if len(line) > 0 || tooLong {
			if tooLong {
				p.skipped++
			} else {
				p.add(line)
			}
		}
		if err == io.EOF {
			return p, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func (p *transcript) add(line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	var l tline
	if err := json.Unmarshal(line, &l); err != nil {
		p.skipped++
		return
	}
	l.Timestamp = stampText(l.Timestamp)
	if l.Timestamp != "" {
		if p.first == "" || l.Timestamp < p.first {
			p.first = l.Timestamp
		}
		if l.Timestamp > p.last {
			p.last = l.Timestamp
		}
	}
	if p.folder == "" && l.Cwd != "" {
		p.folder = filepath.Base(filepath.FromSlash(l.Cwd))
	}
	if p.branch == "" && l.GitBranch != "" {
		p.branch = l.GitBranch
	}
	if l.Version != "" {
		p.version = l.Version
	}
	if l.Message == nil {
		return
	}
	blocks, isText := contentBlocks(l.Message.Content)
	switch l.Type {
	case "user":
		hasResult := false
		for _, b := range blocks {
			if b.Type == "tool_result" && b.ToolUseID != "" {
				hasResult = true
				p.results[b.ToolUseID] = p.results[b.ToolUseID] || b.IsError
			}
		}
		if isText || !hasResult {
			p.userMessages++
		}
	case "assistant":
		m := l.Message
		if m.ID == "" || m.Model == "<synthetic>" {
			return
		}
		row := p.messages[m.ID]
		if row == nil {
			row = &messageRow{SessionID: p.session, Agent: p.agent, MessageID: m.ID, At: l.Timestamp}
			p.messages[m.ID] = row
			p.order = append(p.order, m.ID)
		}
		p.lines[m.ID]++
		if row.Model == "" {
			row.Model = m.Model
		}
		if row.RequestID == "" {
			row.RequestID = l.RequestID
		}
		if m.StopReason != "" {
			row.StopReason = m.StopReason
		}
		if u := m.Usage; u != nil {
			row.InputTokens = max(row.InputTokens, u.Input)
			row.OutputTokens = max(row.OutputTokens, u.Output)
			row.CacheWrite = max(row.CacheWrite, u.CacheWrite)
			row.CacheRead = max(row.CacheRead, u.CacheRead)
			if u.ServiceTier != "" {
				row.ServiceTier = u.ServiceTier
			}
			if c := u.CacheCreation; c != nil {
				row.CacheWrite5m = max(row.CacheWrite5m, c.E5m)
				row.CacheWrite1h = max(row.CacheWrite1h, c.E1h)
			}
			if s := u.ServerToolUse; s != nil {
				row.WebSearches = max(row.WebSearches, s.WebSearch)
				row.WebFetches = max(row.WebFetches, s.WebFetch)
			}
		}
		for _, b := range blocks {
			if b.Type != "tool_use" || b.ID == "" || p.callByID[b.ID] != nil {
				continue
			}
			c := &toolCallRow{SessionID: p.session, Agent: p.agent, MessageID: m.ID,
				ToolUseID: b.ID, At: l.Timestamp, Name: b.Name}
			if b.Input != nil {
				c.SubagentType = b.Input.SubagentType
			}
			p.callByID[b.ID] = c
			p.calls = append(p.calls, c)
			row.ToolUses++
		}
	}
}

// contentBlocks reads a message's content: a list of blocks, or a plain
// string (isText).
func contentBlocks(raw json.RawMessage) (blocks []tblock, isText bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, false
	}
	if raw[0] == '"' {
		return nil, true
	}
	if raw[0] != '[' {
		return nil, false
	}
	if err := json.Unmarshal(raw, &blocks); err != nil {
		// One block in an unexpected shape loses the line's blocks, not the
		// line: its usage was already read.
		return nil, false
	}
	for _, b := range blocks {
		if b.Type == "text" {
			isText = true
		}
	}
	return blocks, isText
}

// readLine returns the next line without its newline. A line over limit is
// read past and returned empty with tooLong set.
func readLine(br *bufio.Reader, limit int) ([]byte, bool, error) {
	var buf []byte
	tooLong := false
	for {
		chunk, err := br.ReadSlice('\n')
		if !tooLong {
			if len(buf)+len(chunk) > limit {
				tooLong, buf = true, nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if tooLong {
			return nil, true, err
		}
		return bytes.TrimSuffix(buf, []byte("\n")), false, err
	}
}

// ---------------------------------------------------------------- events

// eventValue is the shape of a string eventData keeps: an id, a name, a
// number or a time. A command, a message or a path has a space or a slash.
var eventValue = regexp.MustCompile(`^[A-Za-z0-9._:+-]{0,128}$`)

// eventData is an event line with only its numbers, booleans and short
// id-like strings kept. kstack's event lines can carry the text of a command
// the agent ran or of its output, and the tables hold no such text.
func eventData(line []byte) json.RawMessage {
	var m map[string]any
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	if d.Decode(&m) != nil {
		return json.RawMessage("{}")
	}
	for k, v := range m {
		switch v := v.(type) {
		case bool, json.Number:
		case string:
			if !eventValue.MatchString(v) {
				delete(m, k)
			}
		default:
			delete(m, k)
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}

// readEvents reads a run archive's event logs: events.jsonl and the
// events.<old>.jsonl files an earlier run's log was moved aside to. A line
// is kept once however many archives carry it, keyed by its run, its place
// in its file and its text: a log moved aside keeps both, under a new name.
func readEvents(a *archiveInfo, ids []age.Identity, runs map[string]*runRow, seen *counted, t *tables) error {
	f, err := os.Open(a.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, tr, err := openArchive(f, ids)
	if err != nil {
		return err
	}
	return walkArchive(tr, func(kind, name string, r io.Reader) error {
		if kind != kindRun || !strings.HasPrefix(name, "events") || !strings.HasSuffix(name, ".jsonl") {
			return nil
		}
		br := bufio.NewReaderSize(r, 64<<10)
		for n := 0; ; n++ {
			line, tooLong, err := readLine(br, 1<<20)
			line = bytes.TrimSpace(line)
			if !tooLong && len(line) > 0 {
				addEvent(a, name, n, line, runs, seen, t)
			}
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
		}
	})
}

func addEvent(a *archiveInfo, file string, n int, line []byte, runs map[string]*runRow, seen *counted, t *tables) {
	var e struct {
		TS      string `json:"ts"`
		RunID   string `json:"run_id"`
		Harness string `json:"harness"`
		Script  string `json:"script"`
		Event   string `json:"event"`
		Session string `json:"session"`
	}
	if json.Unmarshal(line, &e) != nil {
		return
	}
	run := e.RunID
	if run == "" || !safeID.MatchString(run) {
		run = a.Meta.RunID
	}
	if run == "" {
		return
	}
	r := runs[run]
	if r == nil {
		r = &runRow{RunID: run, sessions: map[string]bool{}}
		runs[run] = r
	}
	// An archive of this run's names its session even when every line it
	// carries was seen in an earlier archive.
	if a.Meta.RunID == run {
		if a.Meta.Repo != "" {
			r.Repo = a.Meta.Repo
		}
		if a.Meta.Source != "" {
			r.Source = a.Meta.Source
		}
		if a.Meta.SessionID != "" {
			r.sessions[a.Meta.SessionID] = true
		}
	}
	if !seen.add(fmt.Sprintf("%s\x00%d\x00%s", run, n, line)) {
		return
	}
	at := stampText(e.TS)
	t.write("events", eventRow{RunID: run, At: at, Event: e.Event, Script: e.Script,
		Harness: e.Harness, File: file, Archive: a.Key, Data: eventData(line)})
	r.Events++
	if at != "" && (r.FirstAt == "" || at < r.FirstAt) {
		r.FirstAt = at
	}
	if at > r.LastAt {
		r.LastAt = at
	}
	if e.Harness != "" {
		r.Harness = e.Harness
	}
	if e.Session != "" && safeID.MatchString(e.Session) {
		r.sessions[e.Session] = true
	}
}
