package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var labelNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

type labelMsg struct {
	thread string
	labels []string
	from   string
	unsub  string
}

type modifyCall struct {
	ID     string
	Add    []string `json:"addLabelIds"`
	Remove []string `json:"removeLabelIds"`
}

// fakeLabelGmail stands in for labels, message list and read, thread read and
// modify. Its list answers a search of the sent mail from wrote, a search by
// label with the inbox mail carrying that label, and any other search with
// every message it holds, so the labeller's own checks are what decide.
type fakeLabelGmail struct {
	*httptest.Server
	mu          sync.Mutex
	msgs        map[string]*labelMsg
	order       []string
	wrote       map[string]bool
	modified    []modifyCall
	queries     []string
	sentQueries []string
	modifyCode  int
	listCode    int
	calls       []string
}

func newFakeLabelGmail(t *testing.T) *fakeLabelGmail {
	t.Helper()
	f := &fakeLabelGmail{msgs: map[string]*labelMsg{}, wrote: map[string]bool{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		status := func(code int) {
			w.WriteHeader(code)
			write(map[string]any{"error": map[string]any{"message": http.StatusText(code)}})
		}
		ids := func(list []string) map[string]any {
			var page []map[string]string
			for _, id := range list {
				page = append(page, map[string]string{"id": id})
			}
			return map[string]any{"messages": page}
		}
		switch {
		case r.URL.Path == "/labels":
			write(map[string]any{"labels": []map[string]string{
				{"id": "INBOX", "name": "INBOX", "type": "system"},
				{"id": "Label_7", "name": "Digest", "type": "user"},
			}})
		case r.URL.Path == "/messages" && r.Method == http.MethodGet:
			q := r.URL.Query()
			if strings.HasPrefix(q.Get("q"), "in:sent") {
				f.sentQueries = append(f.sentQueries, q.Get("q"))
				for addr, ok := range f.wrote {
					if ok && strings.Contains(q.Get("q"), "to:"+addr+" ") {
						write(ids([]string{"s1"}))
						return
					}
				}
				write(map[string]any{})
				return
			}
			if f.listCode != 0 {
				status(f.listCode)
				return
			}
			f.queries = append(f.queries, q.Get("labelIds")+"|"+q.Get("q"))
			var out []string
			for _, id := range f.order {
				m := f.msgs[id]
				if l := q.Get("labelIds"); l != "" && (m == nil || !slices.Contains(m.labels, l) || !slices.Contains(m.labels, "INBOX")) {
					continue
				}
				out = append(out, id)
			}
			size, _ := strconv.Atoi(q.Get("maxResults"))
			start, _ := strconv.Atoi(q.Get("pageToken"))
			end := min(start+size, len(out))
			res := ids(out[start:end])
			if end < len(out) {
				res["nextPageToken"] = strconv.Itoa(end)
			}
			write(res)
		case strings.HasSuffix(r.URL.Path, "/modify") && r.Method == http.MethodPost:
			if f.modifyCode != 0 {
				status(f.modifyCode)
				return
			}
			var c modifyCall
			_ = json.NewDecoder(r.Body).Decode(&c)
			c.ID = strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/messages/"), "/modify")
			f.modified = append(f.modified, c)
			if m := f.msgs[c.ID]; m != nil {
				m.labels = append(m.labels, c.Add...)
				m.labels = slices.DeleteFunc(m.labels, func(l string) bool { return slices.Contains(c.Remove, l) })
			}
			write(map[string]any{"id": c.ID})
		case strings.HasPrefix(r.URL.Path, "/messages/") && r.Method == http.MethodGet:
			q := r.URL.Query()
			if q.Get("format") != "metadata" || !slices.Equal(q["metadataHeaders"], []string{"From", "List-Unsubscribe"}) {
				status(http.StatusBadRequest)
				return
			}
			id := strings.TrimPrefix(r.URL.Path, "/messages/")
			m, ok := f.msgs[id]
			if !ok {
				status(http.StatusNotFound)
				return
			}
			headers := []map[string]string{{"name": "From", "value": m.from}}
			if m.unsub != "" {
				headers = append(headers, map[string]string{"name": "List-Unsubscribe", "value": m.unsub})
			}
			write(map[string]any{"id": id, "threadId": m.thread, "labelIds": m.labels, "payload": map[string]any{"headers": headers}})
		case strings.HasPrefix(r.URL.Path, "/threads/") && r.Method == http.MethodGet:
			tid := strings.TrimPrefix(r.URL.Path, "/threads/")
			var msgs []map[string]any
			for _, id := range f.order {
				if m := f.msgs[id]; m != nil && m.thread == tid {
					msgs = append(msgs, map[string]any{"id": id, "labelIds": m.labels})
				}
			}
			write(map[string]any{"id": tid, "messages": msgs})
		default:
			status(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

var promo = []string{"INBOX", "CATEGORY_PROMOTIONS", "UNREAD"}

// add puts a promotion in its own conversation, from news@shop.com with an
// unsubscribe header unless the labels or from say otherwise.
func (f *fakeLabelGmail) add(id string, from string, labels ...string) *labelMsg {
	if labels == nil {
		labels = slices.Clone(promo)
	}
	if from == "" {
		from = "Shop <news@shop.com>"
	}
	m := &labelMsg{thread: "t" + id, labels: labels, from: from, unsub: "<mailto:unsub@shop.com>"}
	f.msgs[id] = m
	f.order = append(f.order, id)
	return m
}

// labeller makes a labeller whose state is in dir and whose keep list is
// dir/keep/Keep.md, holding keep; "-" leaves the keep list as it is.
func (f *fakeLabelGmail) labeller(t *testing.T, dir, keep string) *labeller {
	t.Helper()
	keepDir := filepath.Join(dir, "keep")
	if err := os.MkdirAll(keepDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if keep != "-" {
		if err := os.WriteFile(filepath.Join(keepDir, "Keep.md"), []byte(keep), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &labeller{
		gmail:     &gmailClient{base: f.URL, http: f.Client(), tokens: staticTokens{}},
		label:     "Digest",
		account:   "me@gmail.com",
		trialDays: 7,
		keepFile:  filepath.Join(keepDir, "Keep.md"),
		statePath: filepath.Join(dir, labelStateName),
		now:       func() time.Time { return labelNow },
		log:       quietLogger(),
	}
}

func (f *fakeLabelGmail) modifiedIDs() []string {
	var out []string
	for _, c := range f.modified {
		out = append(out, c.ID)
	}
	return out
}

func readLabelState(t *testing.T, l *labeller) labelState {
	t.Helper()
	b, err := os.ReadFile(l.statePath)
	if err != nil {
		t.Fatal(err)
	}
	var st labelState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

const keepNote = `Senders whose mail stays in the inbox.

- friends@club.org
- @mybank.co.uk
- not an address
Prose with person@prose.com is not a list item.
`

func TestLabellerTrialLabelsOnly(t *testing.T) {
	f := newFakeLabelGmail(t)
	f.add("promo", "")
	f.add("promo2", "Deals <DEALS@Other.com>")
	f.add("labelled", "", "INBOX", "CATEGORY_PROMOTIONS", "Label_7")
	f.add("starred", "", "INBOX", "CATEGORY_PROMOTIONS", "STARRED")
	// Gmail's Important guess keeps nothing: shop mail gets it too.
	f.add("important", "", "INBOX", "CATEGORY_PROMOTIONS", "IMPORTANT")
	f.add("updates", "", "INBOX", "CATEGORY_UPDATES")
	f.add("archived", "", "CATEGORY_PROMOTIONS")
	f.add("nounsub", "").unsub = " "
	f.add("keepaddr", "Club <friends@club.org>")
	f.add("keepdomain", "Bank <alerts@mail.mybank.co.uk>")
	f.add("notkept", "Fake <alerts@mybank.co.uk.evil.com>")
	f.add("prose", "P <person@prose.com>")
	f.add("self", "Me <me@gmail.com>")
	f.add("contact", "Pat <pat@shop.com>")
	f.wrote["pat@shop.com"] = true
	f.add("badfrom", `"x} OR {label:inbox"@evil.com`)
	f.add("nofrom", "not an address")
	f.add("replied", "")
	f.msgs["replied"].thread = "tconv"
	f.msgs["replyto"] = &labelMsg{thread: "tconv", labels: []string{"SENT"}}
	f.add("drafted", "")
	f.msgs["drafted"].thread = "tdraft"
	f.msgs["draft"] = &labelMsg{thread: "tdraft", labels: []string{"DRAFT"}}
	f.add("starredconv", "")
	f.msgs["starredconv"].thread = "tstar"
	f.msgs["starredreply"] = &labelMsg{thread: "tstar", labels: []string{"STARRED"}}
	f.add("sentself", "", "INBOX", "CATEGORY_PROMOTIONS", "SENT")
	f.order = append(f.order, "replyto", "draft", "starredreply", "../bad", "gone")

	l := f.labeller(t, t.TempDir(), keepNote)
	r := l.run(context.Background())
	if want := []string{"promo", "promo2", "important", "notkept", "prose"}; !slices.Equal(f.modifiedIDs(), want) {
		t.Errorf("modified %v, want %v", f.modifiedIDs(), want)
	}
	for _, c := range f.modified {
		if !slices.Equal(c.Add, []string{"Label_7"}) || len(c.Remove) != 0 {
			t.Errorf("%s: add %v remove %v, want the label only during the trial", c.ID, c.Add, c.Remove)
		}
	}
	if r.Archive || r.Labelled != 5 || r.Archived != 0 || r.Kept != 9 || r.Errors != 0 || r.Stopped != "" {
		t.Errorf("result = %+v", r)
	}
	if r.KeepEntries != 2 || r.KeepIgnored != 1 {
		t.Errorf("keep list: %d entries, %d ignored", r.KeepEntries, r.KeepIgnored)
	}
	after := labelNow.Add(-labelFirstLookback).Unix()
	if want := "|in:inbox category:promotions -is:starred after:" + strconv.FormatInt(after, 10); len(f.queries) != 1 || f.queries[0] != want {
		t.Errorf("queries %q, want %q", f.queries, want)
	}
	for _, q := range f.sentQueries {
		if strings.Contains(q, "OR") || strings.Contains(q, `"`) {
			t.Errorf("a stranger's From reached the search: %q", q)
		}
	}
	// One search per sender: news@shop.com sent three of these, and the
	// conversation Kyle replied in is kept before any search.
	if len(f.sentQueries) != 5 {
		t.Errorf("sent searches %q", f.sentQueries)
	}
	st := readLabelState(t, l)
	if !st.Since.Equal(labelNow) || !st.Last.Equal(labelNow) || st.CaughtUp {
		t.Errorf("state = %+v", st)
	}
	for _, c := range f.calls {
		if strings.Contains(c, "trash") || strings.Contains(c, "delete") || strings.Contains(c, "batch") {
			t.Errorf("called %s", c)
		}
	}
}

func TestLabellerArchivesAfterTheTrial(t *testing.T) {
	f := newFakeLabelGmail(t)
	f.add("trial", "", "INBOX", "CATEGORY_PROMOTIONS", "Label_7")
	f.add("trialstarred", "", "INBOX", "CATEGORY_PROMOTIONS", "Label_7", "STARRED")
	f.add("trialimportant", "", "INBOX", "CATEGORY_PROMOTIONS", "Label_7", "IMPORTANT")
	f.add("filtered", "", "INBOX", "Label_7") // Kyle's own label on non-promotion mail
	f.add("new", "")
	dir := t.TempDir()
	l := f.labeller(t, dir, "")
	since := labelNow.Add(-7 * 24 * time.Hour)
	b, _ := json.Marshal(labelState{Since: since, Last: labelNow.Add(-10 * time.Minute), Seen: map[string]time.Time{"trial": labelNow.Add(-20 * time.Minute)}})
	if err := os.WriteFile(l.statePath, b, 0o600); err != nil {
		t.Fatal(err)
	}

	r := l.run(context.Background())
	if !r.Archive || r.Archived != 3 || r.Labelled != 1 || r.Stopped != "" {
		t.Errorf("result = %+v", r)
	}
	want := []modifyCall{
		{ID: "trial", Remove: []string{"INBOX"}},
		{ID: "trialimportant", Remove: []string{"INBOX"}},
		{ID: "new", Add: []string{"Label_7"}, Remove: []string{"INBOX"}},
	}
	if len(f.modified) != len(want) {
		t.Fatalf("modified %+v", f.modified)
	}
	for i, c := range want {
		g := f.modified[i]
		if g.ID != c.ID || !slices.Equal(g.Add, c.Add) || !slices.Equal(g.Remove, c.Remove) {
			t.Errorf("modify %d = %+v, want %+v", i, g, c)
		}
	}
	if f.queries[0] != "Label_7|in:inbox" {
		t.Errorf("catch-up query %q", f.queries[0])
	}
	st := readLabelState(t, l)
	if !st.CaughtUp || !st.Since.Equal(since) {
		t.Errorf("state = %+v", st)
	}

	// The catch-up runs once.
	f.modified, f.queries = nil, nil
	l.run(context.Background())
	if len(f.queries) != 1 || strings.HasPrefix(f.queries[0], "Label_7") {
		t.Errorf("second run queries %q", f.queries)
	}
}

func TestLabellerArchivesAtOnceWithNoTrial(t *testing.T) {
	f := newFakeLabelGmail(t)
	f.add("new", "")
	l := f.labeller(t, t.TempDir(), "")
	l.trialDays = 0
	r := l.run(context.Background())
	if !r.Archive || r.Labelled != 1 || r.Archived != 1 {
		t.Errorf("result = %+v", r)
	}
}

// A label Kyle takes off is not put back by the next run's overlap.
func TestLabellerRemembersWhatItDecided(t *testing.T) {
	f := newFakeLabelGmail(t)
	m := f.add("promo", "")
	l := f.labeller(t, t.TempDir(), "")
	l.run(context.Background())
	m.labels = slices.DeleteFunc(m.labels, func(s string) bool { return s == "Label_7" })

	l.now = func() time.Time { return labelNow.Add(10 * time.Minute) }
	l.run(context.Background())
	if len(f.modified) != 1 {
		t.Errorf("modified %v", f.modifiedIDs())
	}
	want := "after:" + strconv.FormatInt(labelNow.Add(-labelOverlap).Unix(), 10)
	if q := f.queries[len(f.queries)-1]; !strings.HasSuffix(q, want) {
		t.Errorf("second window %q, want %s", q, want)
	}
	// A fresh labeller (a restart) reads what was decided from disk.
	l2 := f.labeller(t, filepath.Dir(l.statePath), "-")
	l2.now = l.now
	l2.run(context.Background())
	if len(f.modified) != 1 {
		t.Errorf("after a restart, modified %v", f.modifiedIDs())
	}
}

func TestLabellerWindowMovesOnlyAfterAFullPass(t *testing.T) {
	f := newFakeLabelGmail(t)
	for i := range maxLabelPerPass + 5 {
		f.add("m"+strconv.Itoa(i), "Shop <s"+strconv.Itoa(i)+"@shop.com>")
	}
	l := f.labeller(t, t.TempDir(), "")
	r := l.run(context.Background())
	if r.Labelled != maxLabelPerPass {
		t.Errorf("labelled %d", r.Labelled)
	}
	if st := readLabelState(t, l); !st.Last.IsZero() {
		t.Errorf("a capped pass moved the window to %v", st.Last)
	}
	l.now = func() time.Time { return labelNow.Add(10 * time.Minute) }
	r = l.run(context.Background())
	if r.Labelled != 5 {
		t.Errorf("second run labelled %d", r.Labelled)
	}
	if st := readLabelState(t, l); !st.Last.Equal(labelNow.Add(10 * time.Minute)) {
		t.Errorf("window %v", st.Last)
	}
}

func TestLabellerLooksBackAWeekAtMost(t *testing.T) {
	f := newFakeLabelGmail(t)
	l := f.labeller(t, t.TempDir(), "")
	b, _ := json.Marshal(labelState{Since: labelNow.Add(-24 * time.Hour), Last: labelNow.Add(-30 * 24 * time.Hour)})
	if err := os.WriteFile(l.statePath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	l.run(context.Background())
	want := "after:" + strconv.FormatInt(labelNow.Add(-labelMaxLookback).Unix(), 10)
	if len(f.queries) != 1 || !strings.HasSuffix(f.queries[0], want) {
		t.Errorf("queries %q, want %s", f.queries, want)
	}
}

func TestLabellerStops(t *testing.T) {
	cases := map[string]struct {
		keep     string
		setup    func(f *fakeLabelGmail)
		label    string
		reason   string
		searched bool
	}{
		"no keep list":   {keep: "-", reason: "there is no keep list"},
		"no label":       {label: "Missing", reason: "no label you made"},
		"refused modify": {setup: func(f *fakeLabelGmail) { f.modifyCode = http.StatusForbidden }, reason: "gmail.modify", searched: true},
		"failing list":   {setup: func(f *fakeLabelGmail) { f.listCode = http.StatusInternalServerError }, reason: "the search failed"},
	}
	for name, c := range cases {
		f := newFakeLabelGmail(t)
		f.add("promo", "")
		f.add("promo2", "Other <x@other.com>")
		if c.setup != nil {
			c.setup(f)
		}
		l := f.labeller(t, t.TempDir(), c.keep)
		if c.label != "" {
			l.label = c.label
		}
		r := l.run(context.Background())
		if !strings.Contains(r.Stopped, c.reason) {
			t.Errorf("%s: stopped %q, want %q", name, r.Stopped, c.reason)
		}
		if len(f.modified) != 0 {
			t.Errorf("%s: modified %v", name, f.modifiedIDs())
		}
		// The trial counts only from the first run that searched the inbox,
		// so days spent stopped before that don't use it up.
		wantSince := time.Time{}
		if c.searched {
			wantSince = labelNow
		}
		if st := readLabelState(t, l); !st.Last.IsZero() || !st.Since.Equal(wantSince) {
			t.Errorf("%s: state %+v", name, st)
		}
	}
}

// A damaged state file starts the trial again rather than archiving.
func TestLabellerDamagedStateRestartsTheTrial(t *testing.T) {
	f := newFakeLabelGmail(t)
	f.add("promo", "")
	l := f.labeller(t, t.TempDir(), "")
	if err := os.WriteFile(l.statePath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := l.run(context.Background())
	if r.Archive || r.Archived != 0 || r.Labelled != 1 {
		t.Errorf("result = %+v", r)
	}
}

func TestLoadKeep(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Keep.md")
	note := "# Keep\n\n- A@B.com\n* @Example.ORG \n+ c@d.co.uk\n  - nested@x.io\n- [ ] e@f.com\n- @\n- me\nplain@line.com\n"
	if err := os.WriteFile(path, []byte(note), 0o600); err != nil {
		t.Fatal(err)
	}
	k, ignored, err := loadKeep(path)
	if err != nil {
		t.Fatal(err)
	}
	if k.size() != 4 || ignored != 3 {
		t.Errorf("%d entries, %d ignored: %+v", k.size(), ignored, k)
	}
	for addr, want := range map[string]bool{
		"a@b.com": true, "x@example.org": true, "x@mail.example.org": true, "x@notexample.org": false,
		"c@d.co.uk": true, "nested@x.io": true, "plain@line.com": false, "e@f.com": false,
	} {
		if k.has(addr) != want {
			t.Errorf("has(%s) = %v", addr, !want)
		}
	}

	if err := os.WriteFile(path, []byte(strings.Repeat("x", maxKeepBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadKeep(path); err == nil || !strings.Contains(err.Error(), "over") {
		t.Errorf("oversized: %v", err)
	}
	linkDir := t.TempDir()
	link := filepath.Join(linkDir, "Keep.md")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadKeep(link); err == nil || !strings.Contains(err.Error(), "not a plain file") {
		t.Errorf("symlink: %v", err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if k, _, err := loadKeep(path); err != nil || k.size() != 0 {
		t.Errorf("empty: %v, %d", err, k.size())
	}
	// .DS_Store and the always list may sit beside it; anything else in the
	// folder stops the run, because the container can read the whole folder.
	if err := os.WriteFile(filepath.Join(dir, ".DS_Store"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, alwaysName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadKeep(path); err != nil {
		t.Errorf(".DS_Store: %v", err)
	}
	for _, extra := range []string{"Pasted image.png", ".hidden.md"} {
		other := filepath.Join(dir, extra)
		if err := os.WriteFile(other, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := loadKeep(path); err == nil || !strings.Contains(err.Error(), "as well as") {
			t.Errorf("%s beside it: %v", extra, err)
		}
		if err := os.Remove(other); err != nil {
			t.Fatal(err)
		}
	}
	// A folder under an allowed name would put what it holds in reach.
	if err := os.Remove(filepath.Join(dir, alwaysName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, alwaysName), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadKeep(path); err == nil || !strings.Contains(err.Error(), "holds a folder") {
		t.Errorf("a folder named %s: %v", alwaysName, err)
	}
	if err := os.Remove(filepath.Join(dir, alwaysName)); err != nil {
		t.Fatal(err)
	}
	hard := filepath.Join(t.TempDir(), "elsewhere.md")
	if err := os.Link(path, hard); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadKeep(path); err == nil || !strings.Contains(err.Error(), "hard links") {
		t.Errorf("hard link: %v", err)
	}
}

func TestParseLabellerSettings(t *testing.T) {
	for raw, want := range map[string]bool{"": false, "off": false, "OFF": false, " on ": true} {
		if got, err := parseLabeller(raw); err != nil || got != want {
			t.Errorf("parseLabeller(%q) = %v, %v", raw, got, err)
		}
	}
	if _, err := parseLabeller("true"); err == nil {
		t.Error("took true")
	}
	for raw, want := range map[string]int{"": 7, "0": 0, "90": 90} {
		if got, err := parseTrialDays(raw); err != nil || got != want {
			t.Errorf("parseTrialDays(%q) = %d, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"91", "-1", "a week"} {
		if _, err := parseTrialDays(raw); err == nil {
			t.Errorf("took %q", raw)
		}
	}
}

// A sender added to the keep list during the trial: the catch-up keeps their
// mail in the inbox and takes off the label the labeller gave it, so the
// sweep never trashes it. A label Kyle's own filter put on stays.
func TestLabellerUnlabelsWhatItNowKeeps(t *testing.T) {
	f := newFakeLabelGmail(t)
	f.add("mine", "Club <friends@club.org>")
	dir := t.TempDir()
	l := f.labeller(t, dir, "")
	l.run(context.Background())
	if !slices.Equal(f.modifiedIDs(), []string{"mine"}) {
		t.Fatalf("trial modified %v", f.modifiedIDs())
	}
	f.add("filtered", "Club <friends@club.org>", "INBOX", "CATEGORY_PROMOTIONS", "Label_7")

	f.modified = nil
	l = f.labeller(t, dir, "- friends@club.org\n")
	l.now = func() time.Time { return labelNow.Add(8 * 24 * time.Hour) }
	r := l.run(context.Background())
	if !r.Archive || r.Unlabelled != 1 || r.Archived != 0 {
		t.Errorf("result = %+v", r)
	}
	if len(f.modified) != 1 || f.modified[0].ID != "mine" || !slices.Equal(f.modified[0].Remove, []string{"Label_7"}) || len(f.modified[0].Add) != 0 {
		t.Errorf("modified %+v", f.modified)
	}
	if !slices.Contains(f.msgs["filtered"].labels, "Label_7") {
		t.Error("took off a label the labeller never put on")
	}
	if st := readLabelState(t, l); len(st.Labelled) != 0 || !st.CaughtUp {
		t.Errorf("state = %+v", st)
	}
}

// A catch-up that is capped carries on past what it decided, even when more
// than a pass's worth of the trial's mail is kept.
func TestLabellerCatchUpPagesPastWhatItKeeps(t *testing.T) {
	f := newFakeLabelGmail(t)
	for i := range maxLabelPerPass + 10 {
		f.add("k"+strconv.Itoa(i), "Club <friends@club.org>", "INBOX", "CATEGORY_PROMOTIONS", "Label_7")
	}
	f.add("move", "", "INBOX", "CATEGORY_PROMOTIONS", "Label_7")
	dir := t.TempDir()
	l := f.labeller(t, dir, "- friends@club.org\n")
	since := labelNow.Add(-8 * 24 * time.Hour)
	b, _ := json.Marshal(labelState{Since: since, Last: labelNow.Add(-10 * time.Minute)})
	if err := os.WriteFile(l.statePath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	r := l.run(context.Background())
	if r.Archived != 0 {
		t.Errorf("first run = %+v", r)
	}
	if st := readLabelState(t, l); st.CaughtUp || len(st.CatchUp) != maxLabelPerPass {
		t.Errorf("first run state: caught up %v, %d decided", st.CaughtUp, len(st.CatchUp))
	}
	l.now = func() time.Time { return labelNow.Add(10 * time.Minute) }
	r = l.run(context.Background())
	if r.Archived != 1 || f.modified[0].ID != "move" {
		t.Errorf("second run = %+v, modified %v", r, f.modifiedIDs())
	}
	if st := readLabelState(t, l); !st.CaughtUp || len(st.CatchUp) != 0 {
		t.Errorf("second run state: caught up %v, %d decided", st.CaughtUp, len(st.CatchUp))
	}
}

// A state file that can't be saved costs only what a restart would forget:
// the labeller carries on from memory and doesn't relabel what it decided.
func TestLabellerKeepsStateInMemory(t *testing.T) {
	f := newFakeLabelGmail(t)
	m := f.add("promo", "")
	l := f.labeller(t, t.TempDir(), "")
	l.statePath = filepath.Join(t.TempDir(), "missing", labelStateName)
	l.run(context.Background())
	m.labels = slices.DeleteFunc(m.labels, func(s string) bool { return s == "Label_7" })
	l.now = func() time.Time { return labelNow.Add(10 * time.Minute) }
	l.run(context.Background())
	if len(f.modified) != 1 {
		t.Errorf("modified %v", f.modifiedIDs())
	}
}

// Times later than now, left by a clock that ran ahead, don't push the window
// into the future.
func TestLabellerUndoesFutureTimes(t *testing.T) {
	f := newFakeLabelGmail(t)
	l := f.labeller(t, t.TempDir(), "")
	b, _ := json.Marshal(labelState{Since: labelNow.Add(-time.Hour), Last: labelNow.Add(48 * time.Hour), Seen: map[string]time.Time{"x": labelNow.Add(48 * time.Hour)}})
	if err := os.WriteFile(l.statePath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	l.run(context.Background())
	want := "after:" + strconv.FormatInt(labelNow.Add(-labelFirstLookback).Unix(), 10)
	if len(f.queries) != 1 || !strings.HasSuffix(f.queries[0], want) {
		t.Errorf("queries %q, want %s", f.queries, want)
	}
	if st := readLabelState(t, l); !st.Seen["x"].Equal(labelNow) {
		t.Errorf("seen %v", st.Seen)
	}
}

// A longer trial after the first one ended gets its own catch-up.
func TestLabellerSecondTrialCatchesUpAgain(t *testing.T) {
	f := newFakeLabelGmail(t)
	l := f.labeller(t, t.TempDir(), "")
	b, _ := json.Marshal(labelState{Since: labelNow.Add(-8 * 24 * time.Hour), Last: labelNow.Add(-10 * time.Minute), CaughtUp: true})
	if err := os.WriteFile(l.statePath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	l.trialDays = 14
	if r := l.run(context.Background()); r.Archive {
		t.Errorf("result = %+v", r)
	}
	if st := readLabelState(t, l); st.CaughtUp {
		t.Error("still caught up in a new trial")
	}
}

func TestDropOldest(t *testing.T) {
	m := map[string]time.Time{"a": labelNow, "b": labelNow.Add(-time.Hour), "c": labelNow.Add(time.Hour)}
	dropOldest(m, 2)
	if _, ok := m["b"]; ok || len(m) != 2 {
		t.Errorf("kept %v", m)
	}
}

func TestLabellerAlwaysList(t *testing.T) {
	f := newFakeLabelGmail(t)
	updates := []string{"INBOX", "CATEGORY_UPDATES"}
	f.add("li", "LinkedIn <Newsletters-Noreply@LinkedIn.com>", updates...).unsub = ""
	f.add("lidomain", "News <x@mail.news.example.com>", "INBOX", "CATEGORY_SOCIAL")
	f.add("lipromo", "Editors <editors-noreply@linkedin.com>").unsub = "" // Promotions, no unsubscribe header
	f.add("lideal", "LinkedIn <newsletters-noreply@linkedin.com>")        // Promotions with an unsubscribe header
	f.add("notlisted", "Updates <alerts@linkedin.com>", updates...)
	f.add("both", "Both <a@keepboth.com>", updates...)
	f.add("starred", "LinkedIn <newsletters-noreply@linkedin.com>", "INBOX", "CATEGORY_UPDATES", "STARRED")
	f.add("archived", "LinkedIn <newsletters-noreply@linkedin.com>", "CATEGORY_UPDATES")
	f.add("conv", "LinkedIn <newsletters-noreply@linkedin.com>", updates...)
	f.msgs["conv"].thread = "tconv"
	f.msgs["reply"] = &labelMsg{thread: "tconv", labels: []string{"SENT"}}
	f.add("emailed", "Pat <pat@news.example.com>", updates...)
	f.wrote["pat@news.example.com"] = true
	f.add("emailedpromo", "Shop <sam@shop.com>")
	f.wrote["sam@shop.com"] = true
	f.add("lookalike", "Fake <x@news.example.com.evil.com>", updates...)
	f.order = append(f.order, "reply")

	dir := t.TempDir()
	l := f.labeller(t, dir, "- @keepboth.com\n")
	always := "Always in Digest.\n\n- newsletters-noreply@linkedin.com\n- editors-noreply@linkedin.com\n- @news.example.com\n- a@keepboth.com\n- not an address\n"
	if err := os.WriteFile(filepath.Join(dir, "keep", alwaysName), []byte(always), 0o600); err != nil {
		t.Fatal(err)
	}
	r := l.run(context.Background())
	if want := []string{"li", "lidomain", "lipromo", "lideal", "emailed"}; !slices.Equal(f.modifiedIDs(), want) {
		t.Errorf("modified %v, want %v", f.modifiedIDs(), want)
	}
	if r.Labelled != 5 || r.Kept != 3 || r.Errors != 0 || r.Stopped != "" || r.AlwaysEntries != 4 || r.AlwaysIgnored != 1 {
		t.Errorf("result = %+v", r)
	}
	after := strconv.FormatInt(labelNow.Add(-labelFirstLookback).Unix(), 10)
	want := []string{
		"|in:inbox category:promotions -is:starred after:" + after,
		"|in:inbox -is:starred after:" + after + " {from:a@keepboth.com from:editors-noreply@linkedin.com from:news.example.com from:newsletters-noreply@linkedin.com}",
	}
	if !slices.Equal(f.queries, want) {
		t.Errorf("queries %q, want %q", f.queries, want)
	}
	// Kyle has emailed sam@shop.com, so that promotion stays; pat@ is on the
	// always list by domain, which beats that rule.
	if slices.Contains(f.modifiedIDs(), "emailedpromo") {
		t.Error("a promotion from a sender Kyle emailed was moved")
	}

	// After the trial, what the trial labelled from the always list is
	// archived with the rest, and what it labelled from a sender since taken
	// off the list loses the label, unless it is a promotion the labeller
	// takes anyway: lideal stays in Digest and is archived.
	always = strings.Replace(always, "- newsletters-noreply@linkedin.com\n", "", 1)
	if err := os.WriteFile(filepath.Join(dir, "keep", alwaysName), []byte(always), 0o600); err != nil {
		t.Fatal(err)
	}
	st := readLabelState(t, l)
	st.Since = labelNow.Add(-8 * 24 * time.Hour)
	b, _ := json.Marshal(st)
	if err := os.WriteFile(l.statePath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	l.state = nil
	f.modified = nil
	r = l.run(context.Background())
	if r.Archived != 4 || r.Unlabelled != 1 || r.Errors != 0 || r.Stopped != "" {
		t.Errorf("after the trial: %+v, modified %v", r, f.modifiedIDs())
	}
	for _, c := range f.modified {
		if c.ID == "li" && (!slices.Equal(c.Remove, []string{"Label_7"}) || len(c.Add) != 0) {
			t.Errorf("li: add %v remove %v, want the label taken off", c.Add, c.Remove)
		}
		if c.ID == "lideal" && !slices.Contains(c.Remove, "INBOX") {
			t.Errorf("lideal: add %v remove %v, want it archived", c.Add, c.Remove)
		}
	}
}

func TestLabellerAlwaysListIsOptionalButChecked(t *testing.T) {
	f := newFakeLabelGmail(t)
	f.add("promo", "")
	dir := t.TempDir()
	l := f.labeller(t, dir, "")
	if r := l.run(context.Background()); r.Stopped != "" || r.Labelled != 1 || r.AlwaysEntries != 0 || len(f.queries) != 1 {
		t.Errorf("no always list: %+v, queries %q", r, f.queries)
	}
	target := filepath.Join(t.TempDir(), "elsewhere.md")
	if err := os.WriteFile(target, []byte("- a@b.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "keep", alwaysName)); err != nil {
		t.Fatal(err)
	}
	f.modified = nil
	if r := l.run(context.Background()); !strings.Contains(r.Stopped, "always list") || len(f.modified) != 0 {
		t.Errorf("linked always list: %+v", r)
	}
}

func TestAlwaysQueriesAreGrouped(t *testing.T) {
	k := keepList{addrs: map[string]bool{}}
	for i := range 45 {
		k.addrs[fmt.Sprintf("n%02d@x.com", i)] = true
	}
	k.domains = []string{"y.com", "y.com"}
	qs := k.queries()
	if len(qs) != 3 {
		t.Fatalf("%d queries: %q", len(qs), qs)
	}
	total := 0
	for _, q := range qs {
		total += strings.Count(q, "from:")
		if !strings.HasPrefix(q, "{") || !strings.HasSuffix(q, "}") || strings.Count(q, "from:") > alwaysPerQuery {
			t.Errorf("query %q", q)
		}
	}
	if total != 46 {
		t.Errorf("%d senders searched, want 46", total)
	}
	if (keepList{}).queries() != nil {
		t.Error("an empty list made a search")
	}
}

// A promotion the trial labelled that Kyle then moves out of Promotions keeps
// the label at the end of the trial: only what the always list moved loses it
// when it stops being a candidate.
func TestLabellerKeepsTheLabelOnAPromotionThatLeftPromotions(t *testing.T) {
	f := newFakeLabelGmail(t)
	f.add("promo", "")
	dir := t.TempDir()
	l := f.labeller(t, dir, "")
	if r := l.run(context.Background()); r.Labelled != 1 {
		t.Fatalf("trial: %+v", r)
	}
	f.msgs["promo"].labels = []string{"INBOX", "CATEGORY_PERSONAL", "Label_7"}
	st := readLabelState(t, l)
	st.Since = labelNow.Add(-8 * 24 * time.Hour)
	b, _ := json.Marshal(st)
	if err := os.WriteFile(l.statePath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	l.state = nil
	f.modified = nil
	r := l.run(context.Background())
	if len(f.modified) != 0 || r.Unlabelled != 0 || r.Archived != 0 {
		t.Errorf("after the trial: %+v, modified %+v", r, f.modified)
	}
}
