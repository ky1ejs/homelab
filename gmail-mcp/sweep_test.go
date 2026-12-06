package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var sweepNow = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

type sweepMsg struct {
	labels []string
	age    time.Duration
	thread string
}

// fakeSweepGmail stands in for the labels, message list, message read and
// trash endpoints. Its list returns every message it holds, whatever the
// query says, so the sweep's own re-check is what decides.
type fakeSweepGmail struct {
	*httptest.Server
	mu         sync.Mutex
	labels     []map[string]string
	msgs       map[string]sweepMsg
	order      []string
	trashed    []string
	queries    []string
	labelIDs   []string
	getStatus  int // non-zero: message reads answer with this
	trashCode  int // non-zero: trash answers with this
	listStatus int
	threadCode int    // non-zero: thread reads answer with this
	reason     string // error.errors[0].reason on error answers
	calls      []string
}

func newFakeSweepGmail(t *testing.T) *fakeSweepGmail {
	t.Helper()
	f := &fakeSweepGmail{
		labels: []map[string]string{
			{"id": "INBOX", "name": "INBOX", "type": "system"},
			{"id": "Label_7", "name": "Digest", "type": "user"},
			{"id": "Label_8", "name": "Receipts", "type": "user"},
		},
		msgs: map[string]sweepMsg{},
	}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		status := func(code int) {
			w.WriteHeader(code)
			e := map[string]any{"message": http.StatusText(code)}
			if f.reason != "" {
				e["errors"] = []map[string]string{{"reason": f.reason}}
			}
			write(map[string]any{"error": e})
		}
		switch {
		case r.URL.Path == "/labels" && r.Method == http.MethodGet:
			write(map[string]any{"labels": f.labels})
		case r.URL.Path == "/messages" && r.Method == http.MethodGet:
			if f.listStatus != 0 {
				status(f.listStatus)
				return
			}
			q := r.URL.Query()
			f.queries = append(f.queries, q.Get("q"))
			f.labelIDs = append(f.labelIDs, q.Get("labelIds"))
			size, _ := strconv.Atoi(q.Get("maxResults"))
			start, _ := strconv.Atoi(q.Get("pageToken"))
			end := min(start+size, len(f.order))
			var page []map[string]string
			for _, id := range f.order[start:end] {
				page = append(page, map[string]string{"id": id})
			}
			out := map[string]any{"messages": page}
			if end < len(f.order) {
				out["nextPageToken"] = strconv.Itoa(end)
			}
			write(out)
		case strings.HasSuffix(r.URL.Path, "/trash") && r.Method == http.MethodPost:
			if f.trashCode != 0 {
				status(f.trashCode)
				return
			}
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/messages/"), "/trash")
			f.trashed = append(f.trashed, id)
			write(map[string]any{"id": id})
		case strings.HasPrefix(r.URL.Path, "/messages/") && r.Method == http.MethodGet:
			if f.getStatus != 0 {
				status(f.getStatus)
				return
			}
			if r.URL.Query().Get("format") != "minimal" {
				status(http.StatusBadRequest)
				return
			}
			id := strings.TrimPrefix(r.URL.Path, "/messages/")
			m, ok := f.msgs[id]
			if !ok {
				status(http.StatusNotFound)
				return
			}
			write(map[string]any{"id": id, "threadId": m.thread, "labelIds": m.labels, "internalDate": strconv.FormatInt(sweepNow.Add(-m.age).UnixMilli(), 10)})
		case strings.HasPrefix(r.URL.Path, "/threads/") && r.Method == http.MethodGet:
			if f.threadCode != 0 {
				status(f.threadCode)
				return
			}
			if r.URL.Query().Get("format") != "minimal" {
				status(http.StatusBadRequest)
				return
			}
			tid := strings.TrimPrefix(r.URL.Path, "/threads/")
			var msgs []map[string]any
			for _, id := range f.order {
				if m, ok := f.msgs[id]; ok && m.thread == tid {
					labels := m.labels
					if slices.Contains(f.trashed, id) {
						labels = append(slices.Clone(labels), "TRASH")
					}
					msgs = append(msgs, map[string]any{"id": id, "labelIds": labels})
				}
			}
			if len(msgs) == 0 {
				status(http.StatusNotFound)
				return
			}
			write(map[string]any{"id": tid, "messages": msgs})
		default:
			status(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeSweepGmail) add(id string, age time.Duration, labels ...string) {
	f.addIn(id, id, age, labels...)
}

// addIn adds a message to a conversation shared with other messages.
func (f *fakeSweepGmail) addIn(thread, id string, age time.Duration, labels ...string) {
	f.msgs[id] = sweepMsg{labels: labels, age: age, thread: thread}
	f.order = append(f.order, id)
}

func (f *fakeSweepGmail) count(prefix string) int {
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (f *fakeSweepGmail) sweeper() *sweeper {
	return &sweeper{
		gmail:     &gmailClient{base: f.URL, http: f.Client(), tokens: staticTokens{}},
		label:     "Digest",
		afterDays: 30,
		now:       func() time.Time { return sweepNow },
		log:       quietLogger(),
	}
}

const day = 24 * time.Hour

func TestSweepTrashesOnlyWhatPassesTheCheck(t *testing.T) {
	f := newFakeSweepGmail(t)
	f.add("old", 40*day, "Label_7", "UNREAD")
	f.add("old2", 31*day, "Label_7", "CATEGORY_PROMOTIONS")
	f.add("young", 10*day, "Label_7")
	f.add("edge", 29*day+23*time.Hour, "Label_7")
	f.add("starred", 90*day, "Label_7", "STARRED")
	f.add("inbox", 90*day, "Label_7", "INBOX")
	f.add("sent", 90*day, "Label_7", "SENT")
	f.add("draft", 90*day, "Label_7", "DRAFT")
	f.add("trash", 90*day, "Label_7", "TRASH")
	f.add("otherlabel", 90*day, "Label_8")
	f.add("nolabel", 90*day)
	f.order = append(f.order, "gone", "../bad")

	r := f.sweeper().run(context.Background())
	if want := []string{"old", "old2"}; !slices.Equal(f.trashed, want) {
		t.Errorf("trashed %v, want %v", f.trashed, want)
	}
	if r.Trashed != 2 || r.Skipped != 11 || r.Errors != 0 || r.Stopped != "" {
		t.Errorf("result = %+v", r)
	}
	if len(f.labelIDs) != 1 || f.labelIDs[0] != "Label_7" {
		t.Errorf("listed by label ids %v", f.labelIDs)
	}
	if q := f.queries[0]; q != "older_than:30d -in:inbox -is:starred -in:sent -in:drafts" {
		t.Errorf("query = %q", q)
	}
	for _, c := range f.calls {
		if strings.Contains(c, "delete") || strings.Contains(c, "batch") || strings.Contains(c, "modify") {
			t.Errorf("called %s", c)
		}
		if c == "POST /messages/../bad/trash" {
			t.Error("trashed an id that is not a Gmail id")
		}
	}
}

// Gmail stars, replies and moves to the inbox per message, so a conversation
// is kept when any of its messages is.
func TestSweepKeepsWholeConversations(t *testing.T) {
	f := newFakeSweepGmail(t)
	// Starred in conversation view: only the newest message is starred.
	f.addIn("t1", "t1old", 60*day, "Label_7")
	f.addIn("t1", "t1older", 90*day, "Label_7")
	f.addIn("t1", "t1new", 40*day, "Label_7", "STARRED")
	// Replied to: only the reply carries SENT.
	f.addIn("t2", "t2news", 60*day, "Label_7")
	f.addIn("t2", "t2reply", 59*day, "SENT")
	// A new message in the thread landed in the inbox.
	f.addIn("t3", "t3old", 60*day, "Label_7")
	f.addIn("t3", "t3new", 2*day, "Label_7", "INBOX")
	// A draft reply.
	f.addIn("t4", "t4old", 60*day, "Label_7")
	f.addIn("t4", "t4draft", 1*day, "DRAFT")
	// All digest mail and old: goes, both messages, with one thread read.
	f.addIn("t5", "t5a", 60*day, "Label_7")
	f.addIn("t5", "t5b", 50*day, "Label_7")
	// A young message does not keep its old neighbour.
	f.addIn("t6", "t6old", 60*day, "Label_7")
	f.addIn("t6", "t6young", 3*day, "Label_7")

	r := f.sweeper().run(context.Background())
	if want := []string{"t5a", "t5b", "t6old"}; !slices.Equal(f.trashed, want) {
		t.Errorf("trashed %v, want %v", f.trashed, want)
	}
	if r.Trashed != 3 || r.Errors != 0 || r.Stopped != "" {
		t.Errorf("result = %+v", r)
	}
	if n := f.count("GET /threads/t5"); n != 1 {
		t.Errorf("read thread t5 %d times, want 1 (cached)", n)
	}
	if n := f.count("GET /threads/t1"); n != 1 {
		t.Errorf("read thread t1 %d times, want 1 (cached)", n)
	}
}

func TestSweepKeepsMessagesWithoutAThread(t *testing.T) {
	f := newFakeSweepGmail(t)
	f.addIn("", "nothread", 60*day, "Label_7")
	f.addIn("../x", "badthread", 60*day, "Label_7")
	r := f.sweeper().run(context.Background())
	if len(f.trashed) != 0 || r.Skipped != 2 || f.count("GET /threads/") != 0 {
		t.Errorf("trashed %v, result %+v", f.trashed, r)
	}
}

func TestSweepCapsEachRun(t *testing.T) {
	f := newFakeSweepGmail(t)
	for i := range maxSweepPerRun + 150 {
		f.add(fmt.Sprintf("m%d", i), 60*day, "Label_7")
	}
	r := f.sweeper().run(context.Background())
	if r.Trashed != maxSweepPerRun || len(f.trashed) != maxSweepPerRun {
		t.Errorf("trashed %d (%d calls), want %d", r.Trashed, len(f.trashed), maxSweepPerRun)
	}
	if len(f.queries) != maxSweepPerRun/sweepPageSize {
		t.Errorf("%d list pages", len(f.queries))
	}
}

func TestSweepSkipsWithoutAUserLabel(t *testing.T) {
	cases := map[string][]map[string]string{
		"missing":    {{"id": "Label_8", "name": "Receipts", "type": "user"}},
		"system":     {{"id": "Label_7", "name": "Digest", "type": "system"}},
		"other case": {{"id": "Label_7", "name": "digest", "type": "user"}},
		"bad id":     {{"id": "../x", "name": "Digest", "type": "user"}},
	}
	for name, labels := range cases {
		f := newFakeSweepGmail(t)
		f.labels = labels
		f.add("old", 60*day, "Label_7")
		r := f.sweeper().run(context.Background())
		if len(f.trashed) != 0 || r.Stopped == "" || len(f.queries) != 0 {
			t.Errorf("%s: trashed %v, result %+v, %d searches", name, f.trashed, r, len(f.queries))
		}
	}
}

func TestSweepStopsOnErrors(t *testing.T) {
	cases := map[string]struct {
		set       func(*fakeSweepGmail)
		errors    int
		stoppedOn string
	}{
		"forbidden trash": {func(f *fakeSweepGmail) { f.trashCode = http.StatusForbidden }, 1, "-login"},
		"server errors":   {func(f *fakeSweepGmail) { f.getStatus = http.StatusInternalServerError }, maxSweepErrors, "in a row"},
		"list refused":    {func(f *fakeSweepGmail) { f.listStatus = http.StatusForbidden }, 1, "gmail.modify"},
		"thread errors":   {func(f *fakeSweepGmail) { f.threadCode = http.StatusInternalServerError }, maxSweepErrors, "in a row"},
		"rate limited":    {func(f *fakeSweepGmail) { f.trashCode = http.StatusTooManyRequests }, maxSweepErrors, "rate limiting"},
		"rate limit 403":  {func(f *fakeSweepGmail) { f.trashCode = http.StatusForbidden; f.reason = "userRateLimitExceeded" }, maxSweepErrors, "rate limiting"},
	}
	for name, c := range cases {
		f := newFakeSweepGmail(t)
		for i := range 10 {
			f.add(fmt.Sprintf("m%d", i), 60*day, "Label_7")
		}
		c.set(f)
		r := f.sweeper().run(context.Background())
		if r.Errors != c.errors || !strings.Contains(r.Stopped, c.stoppedOn) || len(f.trashed) != 0 {
			t.Errorf("%s: result %+v, trashed %v", name, r, f.trashed)
		}
	}
}

// loop skips a run when the token lacks gmail.modify, and stops with ctx.
func TestSweepLoopWaitsForTheScope(t *testing.T) {
	f := newFakeSweepGmail(t)
	f.add("old", 60*day, "Label_7")
	sw := f.sweeper()
	var ready sync.Mutex
	ok := false
	sw.ready = func() bool { ready.Lock(); defer ready.Unlock(); return ok }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { sw.loop(ctx, time.Millisecond, 20*time.Millisecond); close(done) }()
	time.Sleep(15 * time.Millisecond)
	f.mu.Lock()
	n := len(f.calls)
	f.mu.Unlock()
	if n != 0 {
		t.Fatalf("ran without the scope: %d calls", n)
	}
	ready.Lock()
	ok = true
	ready.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for {
		f.mu.Lock()
		got := len(f.trashed)
		f.mu.Unlock()
		if got == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the sweep never ran once the scope was there")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("loop did not stop with its context")
	}
}

func TestSweepConfig(t *testing.T) {
	good := map[string]string{"Digest": "", "News/Digest": "", "my digest.2026-12": ""}
	for label := range good {
		setGoodEnv(t)
		t.Setenv("SWEEP_LABEL", label)
		c, err := loadConfig(false)
		if err != nil {
			t.Errorf("%q refused: %v", label, err)
			continue
		}
		if c.sweepLabel != label || c.sweepAfterDays != 30 {
			t.Errorf("%q: config %q %d", label, c.sweepLabel, c.sweepAfterDays)
		}
	}
	bad := []string{"INBOX", "inbox", "Starred", "IMPORTANT", "sent", "DRAFT", "spam", "Trash", "unread", "chat",
		"CATEGORY_PROMOTIONS", "category_updates", "a\"b", "a:b", "label:x OR in:inbox", strings.Repeat("x", 65), "Dïgest"}
	for _, label := range bad {
		setGoodEnv(t)
		t.Setenv("SWEEP_LABEL", label)
		if _, err := loadConfig(false); err == nil {
			t.Errorf("label %q accepted", label)
		}
		if _, err := loadConfig(true); err == nil {
			t.Errorf("label %q accepted by -login", label)
		}
	}
	days := map[string]int{"": 30, "7": 7, "365": 365, " 45 ": 45}
	for raw, want := range days {
		setGoodEnv(t)
		t.Setenv("SWEEP_AFTER_DAYS", raw)
		c, err := loadConfig(false)
		if err != nil || c.sweepAfterDays != want {
			t.Errorf("SWEEP_AFTER_DAYS %q: %v", raw, err)
		}
	}
	for _, raw := range []string{"6", "366", "0", "-30", "30d", "1.5", "x"} {
		setGoodEnv(t)
		t.Setenv("SWEEP_AFTER_DAYS", raw)
		if _, err := loadConfig(false); err == nil {
			t.Errorf("SWEEP_AFTER_DAYS %q accepted", raw)
		}
	}
	setGoodEnv(t)
	c, err := loadConfig(false)
	if err != nil || c.sweepLabel != "" {
		t.Errorf("default: %v", err)
	}
}

// -login asks for gmail.modify only with the sweep on, requires it then, and
// refuses it otherwise.
func TestLoginScopesFollowTheSweep(t *testing.T) {
	g := newFakeGoogle(t)
	l, _ := testLogin(t, g)
	if strings.Contains(l.authURL(), "gmail.modify") {
		t.Error("asked for gmail.modify with the sweep off")
	}
	g.scope = strings.Join(googleScopes, " ") + " " + modifyScope
	if err := l.finish(context.Background(), "code"); err == nil || !strings.Contains(err.Error(), "gmail.modify") {
		t.Errorf("sweep off, modify granted: %v", err)
	}

	g = newFakeGoogle(t)
	l, _ = testLogin(t, g)
	l.scopes = scopesFor(true)
	if !strings.Contains(l.authURL(), "gmail.modify") {
		t.Error("did not ask for gmail.modify with the sweep on")
	}
	if err := l.finish(context.Background(), "code"); err == nil || !strings.Contains(err.Error(), "gmail.modify") {
		t.Errorf("sweep on, modify unticked: %v", err)
	}

	g = newFakeGoogle(t)
	l, _ = testLogin(t, g)
	l.scopes = scopesFor(true)
	g.scope = strings.Join(googleScopes, " ") + " " + modifyScope
	if err := l.finish(context.Background(), "code"); err != nil {
		t.Fatalf("sweep on, modify granted: %v", err)
	}
	scope, err := l.store.Scope()
	if err != nil || !hasScope(scope, modifyScope) {
		t.Errorf("stored scope %q, %v", scope, err)
	}
	if len(googleScopes) != 4 || slices.Contains(googleScopes, modifyScope) {
		t.Errorf("scopesFor changed the default list: %v", googleScopes)
	}
}
