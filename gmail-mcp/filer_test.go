package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

type filerMsg struct {
	labels                     []string
	from, to, cc, bcc, subject string
}

// fakeFilerGmail stands in for labels, message list, metadata read and
// modify. Its list answers every search with every message it holds, so the
// filer's own checks are what decide.
type fakeFilerGmail struct {
	*httptest.Server
	mu         sync.Mutex
	msgs       map[string]*filerMsg
	order      []string
	queries    []string
	modified   []modifyCall
	labelName  string
	modifyCode int
}

func newFakeFilerGmail(t *testing.T) *fakeFilerGmail {
	t.Helper()
	f := &fakeFilerGmail{msgs: map[string]*filerMsg{}, labelName: "Brief feedback"}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		status := func(code int) {
			w.WriteHeader(code)
			write(map[string]any{"error": map[string]any{"message": http.StatusText(code)}})
		}
		switch {
		case r.URL.Path == "/labels":
			write(map[string]any{"labels": []map[string]string{
				{"id": "INBOX", "name": "INBOX", "type": "system"},
				{"id": "Label_9", "name": f.labelName, "type": "user"},
			}})
		case r.URL.Path == "/messages" && r.Method == http.MethodGet:
			f.queries = append(f.queries, r.URL.Query().Get("q"))
			var page []map[string]string
			for _, id := range f.order {
				page = append(page, map[string]string{"id": id})
			}
			write(map[string]any{"messages": page})
		case strings.HasSuffix(r.URL.Path, "/modify") && r.Method == http.MethodPost:
			if f.modifyCode != 0 {
				status(f.modifyCode)
				return
			}
			var c modifyCall
			_ = json.NewDecoder(r.Body).Decode(&c)
			c.ID = strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/messages/"), "/modify")
			f.modified = append(f.modified, c)
			write(map[string]any{"id": c.ID})
		case strings.HasPrefix(r.URL.Path, "/messages/") && r.Method == http.MethodGet:
			q := r.URL.Query()
			if q.Get("format") != "metadata" || !slices.Equal(q["metadataHeaders"], []string{"From", "To", "Cc", "Bcc", "Subject"}) {
				status(http.StatusBadRequest)
				return
			}
			m, ok := f.msgs[strings.TrimPrefix(r.URL.Path, "/messages/")]
			if !ok {
				status(http.StatusNotFound)
				return
			}
			var headers []map[string]string
			for _, h := range [][2]string{{"From", m.from}, {"To", m.to}, {"Cc", m.cc}, {"Bcc", m.bcc}, {"Subject", m.subject}} {
				if h[1] != "" {
					headers = append(headers, map[string]string{"name": h[0], "value": h[1]})
				}
			}
			write(map[string]any{"id": "x", "labelIds": m.labels, "payload": map[string]any{"headers": headers}})
		default:
			status(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

// add holds a reply Kyle sent to himself about Friday's brief, unless the
// fields set say otherwise.
func (f *fakeFilerGmail) add(id string, edit func(m *filerMsg)) {
	m := &filerMsg{
		labels:  []string{"SENT", "INBOX", "UNREAD"},
		from:    "Kyle <me@gmail.com>",
		to:      "me@gmail.com",
		subject: "Re: Daily brief for Fri 11 Dec: Rate cut lands",
	}
	if edit != nil {
		edit(m)
	}
	f.msgs[id] = m
	f.order = append(f.order, id)
}

func (f *fakeFilerGmail) filer(to string) *filer {
	return &filer{
		gmail:   &gmailClient{base: f.URL, http: f.Client(), tokens: staticTokens{}},
		label:   "Brief feedback",
		account: "me@gmail.com",
		to:      to,
		log:     quietLogger(),
	}
}

func (f *fakeFilerGmail) filed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []string
	for _, c := range f.modified {
		ids = append(ids, c.ID)
	}
	return ids
}

func TestFilerFilesTheReadersReplies(t *testing.T) {
	f := newFakeFilerGmail(t)
	f.add("good", nil)
	f.add("again", func(m *filerMsg) { m.subject = "RE: re: Daily Brief for Mon 7 Dec: Title" })
	f.add("labelled", func(m *filerMsg) { m.labels = append(m.labels, "Label_9") })
	f.add("notsent", func(m *filerMsg) { m.labels = []string{"INBOX"} })
	f.add("archived", func(m *filerMsg) { m.labels = []string{"SENT"} })
	f.add("trashed", func(m *filerMsg) { m.labels = append(m.labels, "TRASH") })
	f.add("otherfrom", func(m *filerMsg) { m.from = "someone@else.com" })
	f.add("badfrom", func(m *filerMsg) { m.from = "not an address" })
	f.add("cc", func(m *filerMsg) { m.cc = "friend@else.com" })
	f.add("bcc", func(m *filerMsg) { m.bcc = "friend@else.com" })
	f.add("otherto", func(m *filerMsg) { m.to = "friend@else.com" })
	f.add("noto", func(m *filerMsg) { m.to = "" })
	f.add("badto", func(m *filerMsg) { m.to = "me@gmail.com, <<<" })
	f.add("plain", func(m *filerMsg) { m.subject = "Daily brief for Fri 11 Dec: Rate cut lands" })
	f.add("notice", func(m *filerMsg) { m.subject = "Re: Daily brief for Fri 11 Dec did not go out" })
	f.add("fwd", func(m *filerMsg) { m.subject = "Fwd: Daily brief for Fri 11 Dec: Rate cut lands" })
	f.add("plus", func(m *filerMsg) { m.to = "me+brief@gmail.com"; m.subject = "more F1" })
	f.add("bad id!", nil)

	r := f.filer("").run(context.Background())
	// "labelled" was filed before and moved back to the inbox: it stays.
	if got, want := f.filed(), []string{"good", "again"}; !slices.Equal(got, want) {
		t.Errorf("filed %v, want %v", got, want)
	}
	if r.Filed != 2 || r.Skipped != 16 || r.Errors != 0 || r.Stopped != "" {
		t.Errorf("result = %+v", r)
	}
	for _, c := range f.modified {
		if !slices.Equal(c.Remove, []string{"INBOX"}) {
			t.Errorf("%s: removed %v, want INBOX only", c.ID, c.Remove)
		}
		if want := []string{"Label_9"}; !slices.Equal(c.Add, want) {
			t.Errorf("%s: added %v, want %v", c.ID, c.Add, want)
		}
	}
	if len(f.queries) != 1 || f.queries[0] != `in:inbox in:sent newer_than:7d subject:"daily brief for"` {
		t.Errorf("queries = %q", f.queries)
	}
}

func TestFilerPlusAddress(t *testing.T) {
	f := newFakeFilerGmail(t)
	f.add("plus", func(m *filerMsg) { m.to = "Me+Brief@gmail.com"; m.subject = "more F1" })
	f.add("both", func(m *filerMsg) { m.to = "me@gmail.com, me+brief@gmail.com"; m.subject = "hello" })
	f.add("reply", nil)
	f.add("plain", func(m *filerMsg) { m.subject = "hello" })
	f.add("otherplus", func(m *filerMsg) { m.to = "me+other@gmail.com"; m.subject = "hello" })

	f.filer("me+brief@gmail.com").run(context.Background())
	if got, want := f.filed(), []string{"plus", "both", "reply"}; !slices.Equal(got, want) {
		t.Errorf("filed %v, want %v", got, want)
	}
	if len(f.queries) != 1 || f.queries[0] != `in:inbox in:sent newer_than:7d {subject:"daily brief for" to:me+brief@gmail.com}` {
		t.Errorf("queries = %q", f.queries)
	}
}

func TestFilerStops(t *testing.T) {
	f := newFakeFilerGmail(t)
	f.labelName = "Something else"
	f.add("good", nil)
	r := f.filer("").run(context.Background())
	if r.Stopped == "" || len(f.filed()) != 0 || len(f.queries) != 0 {
		t.Errorf("no label: result %+v, filed %v, queries %v", r, f.filed(), f.queries)
	}

	f = newFakeFilerGmail(t)
	f.modifyCode = http.StatusForbidden
	for _, id := range []string{"a", "b", "c"} {
		f.add(id, nil)
	}
	r = f.filer("").run(context.Background())
	if r.Errors != 1 || r.Filed != 0 || !strings.Contains(r.Stopped, "gmail.modify") {
		t.Errorf("403: result %+v", r)
	}

	f = newFakeFilerGmail(t)
	f.modifyCode = http.StatusInternalServerError
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		f.add(id, nil)
	}
	r = f.filer("").run(context.Background())
	if r.Errors != maxSweepErrors || r.Stopped == "" {
		t.Errorf("500s: result %+v", r)
	}
}
