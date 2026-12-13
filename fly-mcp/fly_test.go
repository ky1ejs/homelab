package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testAuth = "FlyV1 fm2_dGVzdHRva2Vu"

type fakeEntry struct {
	ts, msg, level, instance, region string
}

// fakeFly stands in for api.fly.io's logs endpoint, over TLS and behind the
// production egress client.
type fakeFly struct {
	*httptest.Server
	hits atomic.Int32
	// pages[i] is the answer to next_token=strconv(i) ("" for 0).
	pages [][]fakeEntry
	// next, when set, overrides the next_token sent back for page i.
	next   func(i int) string
	status int
	body   string
	seen   atomic.Pointer[http.Request]
}

func newFakeFly(t *testing.T) *fakeFly {
	t.Helper()
	f := &fakeFly{}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		f.seen.Store(r)
		if f.status != 0 {
			w.WriteHeader(f.status)
			_, _ = w.Write([]byte(f.body))
			return
		}
		i := 0
		if tok := r.URL.Query().Get("next_token"); tok != "" {
			_, _ = fmt.Sscan(tok, &i)
		}
		type attrs struct {
			Timestamp string            `json:"timestamp"`
			Message   string            `json:"message"`
			Level     string            `json:"level"`
			Instance  string            `json:"instance,omitempty"`
			Region    string            `json:"region,omitempty"`
			Meta      map[string]string `json:"meta"`
		}
		type entry struct {
			ID         string `json:"id"`
			Attributes attrs  `json:"attributes"`
		}
		var out struct {
			Data []entry `json:"data"`
			Meta struct {
				NextToken string `json:"next_token"`
			} `json:"meta"`
		}
		out.Data = []entry{}
		if i < len(f.pages) {
			for _, e := range f.pages[i] {
				// The real answer carries instance and region in meta; the
				// fake puts them there to test the fallback.
				out.Data = append(out.Data, entry{ID: "x", Attributes: attrs{Timestamp: e.ts, Message: e.msg, Level: e.level,
					Meta: map[string]string{"instance": e.instance, "region": e.region}}})
			}
		}
		out.Meta.NextToken = fmt.Sprint(i + 1)
		if f.next != nil {
			out.Meta.NextToken = f.next(i)
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeFly) client(t *testing.T) *flyClient {
	t.Helper()
	u, _ := url.Parse(f.URL)
	hc := egressClient(map[string]bool{u.Hostname(): true}, f.Client().Transport.(*http.Transport))
	return &flyClient{base: f.URL, http: hc, auth: testAuth}
}

var flyNow = time.Date(2026, 12, 13, 13, 0, 0, 0, time.UTC)

func ts(minAgo int) string {
	return flyNow.Add(-time.Duration(minAgo) * time.Minute).Format(time.RFC3339Nano)
}

func TestReadPagesToTheEnd(t *testing.T) {
	f := newFakeFly(t)
	f.pages = [][]fakeEntry{
		{{ts(30), "booting", "info", "e2865641be1d89", "ewr"}, {ts(29), "listening", "info", "e2865641be1d89", "ewr"}},
		{{ts(2), "PrismaClientInitializationError", "error", "e2865641be1d89", "ewr"}},
	}
	res, err := f.client(t).read(context.Background(), logQuery{App: "orca-api", Lines: 200}, flyNow)
	if err != nil {
		t.Fatal(err)
	}
	if res.Pages != 3 || res.Seen != 3 || len(res.Lines) != 3 || res.Cut != "" {
		t.Fatalf("pages %d seen %d lines %d cut %q", res.Pages, res.Seen, len(res.Lines), res.Cut)
	}
	if l := res.Lines[2]; l.Message != "PrismaClientInitializationError" || l.Instance != "e2865641be1d89" || l.Region != "ewr" || l.Level != "error" {
		t.Errorf("last line = %+v", l)
	}
	r := f.seen.Load()
	if got := r.Header.Get("Authorization"); got != testAuth {
		t.Errorf("Authorization = %q", got)
	}
	if r.URL.Path != "/api/v1/apps/orca-api/logs" || r.Method != http.MethodGet {
		t.Errorf("request = %s %s", r.Method, r.URL.Path)
	}
}

func TestReadKeepsNewestAndFilters(t *testing.T) {
	f := newFakeFly(t)
	f.pages = [][]fakeEntry{
		{{ts(90), "old", "info", "m", "ewr"}, {ts(50), "a", "info", "m", "ewr"}},
		{{ts(40), "b", "info", "m", "ewr"}, {"not a time", "untimed", "info", "m", "ewr"}, {ts(10), "c", "info", "m", "ewr"}},
	}
	res, err := f.client(t).read(context.Background(), logQuery{App: "orca-api", Lines: 2, Since: time.Hour, Machine: "e2865641be1d89", Region: "ewr"}, flyNow)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range res.Lines {
		got = append(got, l.Message)
	}
	// "old" is outside the hour; an untimed line is kept, since its age is
	// unknown; then only the newest two.
	if strings.Join(got, ",") != "untimed,c" {
		t.Errorf("lines = %v", got)
	}
	if res.Seen != 5 {
		t.Errorf("seen = %d", res.Seen)
	}
	q := f.seen.Load().URL.Query()
	if q.Get("instance") != "e2865641be1d89" || q.Get("region") != "ewr" {
		t.Errorf("filters not sent: %v", q)
	}
}

func TestReadSortsByTime(t *testing.T) {
	f := newFakeFly(t)
	f.pages = [][]fakeEntry{{{ts(1), "second", "", "", ""}, {ts(5), "first", "", "", ""}}}
	res, err := f.client(t).read(context.Background(), logQuery{App: "a", Lines: 10}, flyNow)
	if err != nil {
		t.Fatal(err)
	}
	if res.Lines[0].Message != "first" {
		t.Errorf("not sorted: %+v", res.Lines)
	}
}

func TestReadStopsWithoutANewToken(t *testing.T) {
	for name, next := range map[string]func(int) string{
		"empty token": func(int) string { return "" },
		"same token":  func(i int) string { return fmt.Sprint(i) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeFly(t)
			f.pages = [][]fakeEntry{{{ts(1), "x", "", "", ""}}, {{ts(1), "x", "", "", ""}}}
			// Page 0 answers token "" and the fake hands back "0" for "same";
			// the read then asks once more with "0" and is told "0" again.
			f.next = next
			res, err := f.client(t).read(context.Background(), logQuery{App: "a", Lines: 10}, flyNow)
			if err != nil {
				t.Fatal(err)
			}
			if f.hits.Load() > 2 {
				t.Errorf("asked %d times", f.hits.Load())
			}
			if res.Cut != "" {
				t.Errorf("cut = %q", res.Cut)
			}
		})
	}
}

func TestReadStopsAtMaxPages(t *testing.T) {
	f := newFakeFly(t)
	f.pages = make([][]fakeEntry, maxPages+10)
	for i := range f.pages {
		f.pages[i] = []fakeEntry{{ts(1), "x", "", "", ""}}
	}
	res, err := f.client(t).read(context.Background(), logQuery{App: "a", Lines: 10}, flyNow)
	if err != nil {
		t.Fatal(err)
	}
	if int(f.hits.Load()) != maxPages || res.Cut == "" {
		t.Errorf("hits %d cut %q", f.hits.Load(), res.Cut)
	}
}

func TestReadErrorsAreRedacted(t *testing.T) {
	f := newFakeFly(t)
	f.status = http.StatusUnauthorized
	f.body = `{"error":"token fm2_dGVzdHRva2Vu is not valid"}`
	_, err := f.client(t).read(context.Background(), logQuery{App: "a", Lines: 10}, flyNow)
	var fe *flyError
	if !errors.As(err, &fe) || fe.status != 401 {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "dGVzdHRva2Vu") {
		t.Errorf("error holds the token: %v", err)
	}
	if !strings.Contains(refusalFor("a", err), "refused the token") {
		t.Errorf("refusal = %q", refusalFor("a", err))
	}
	if strings.Contains(refusalFor("a", err), "not valid") {
		t.Errorf("Fly's words reached the model: %q", refusalFor("a", err))
	}
}

func TestRedactEveryPart(t *testing.T) {
	c := &flyClient{auth: "FlyV1 fm2_cGVybWlzc2lvbnBhcnQ=,fm2_ZGlzY2hhcmdlcGFydA=="}
	for _, in := range []string{
		"bad token fm2_cGVybWlzc2lvbnBhcnQ= here",
		"discharge fm2_ZGlzY2hhcmdlcGFydA== here",
		"raw cGVybWlzc2lvbnBhcnQ= here",
	} {
		if out := c.redact(in); strings.Contains(out, "cGVybWlzc2lvbnBhcnQ") || strings.Contains(out, "ZGlzY2hhcmdlcGFydA") {
			t.Errorf("redact(%q) = %q", in, out)
		}
	}
}

func TestErrorBodyRedactedBeforeTheCut(t *testing.T) {
	f := newFakeFly(t)
	f.status = http.StatusForbidden
	// The token straddles the 200-character cut.
	f.body = strings.Repeat("x", 190) + " fm2_dGVzdHRva2Vu"
	_, err := f.client(t).read(context.Background(), logQuery{App: "a", Lines: 10}, flyNow)
	if err == nil || strings.Contains(err.Error(), "dGVzdHRv") {
		t.Errorf("err = %v", err)
	}
}

func TestPageCutsHugeLinesOnArrival(t *testing.T) {
	f := newFakeFly(t)
	f.pages = [][]fakeEntry{{{ts(1), strings.Repeat("é", 1<<20), "info", strings.Repeat("m", 500), "ewr"}}}
	res, err := f.client(t).read(context.Background(), logQuery{App: "a", Lines: 10}, flyNow)
	if err != nil {
		t.Fatal(err)
	}
	l := res.Lines[0]
	if len(l.Message) > maxMessageBytes || !l.Cut || len(l.Instance) > 64 {
		t.Fatalf("kept %d bytes of message, %d of instance, cut %v", len(l.Message), len(l.Instance), l.Cut)
	}
	if !strings.HasSuffix(formatLine(l), " [cut]") {
		t.Error("no [cut] on a line cut on arrival")
	}
}

func TestReadLaterPageFailureKeepsWhatArrived(t *testing.T) {
	f := newFakeFly(t)
	f.pages = [][]fakeEntry{{{ts(1), "kept", "", "", ""}}}
	var calls atomic.Int32
	inner := f.Config.Handler
	f.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		inner.ServeHTTP(w, r)
	})
	res, err := f.client(t).read(context.Background(), logQuery{App: "a", Lines: 10}, flyNow)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Lines) != 1 || !strings.Contains(res.Cut, "failed partway") {
		t.Errorf("lines %d cut %q", len(res.Lines), res.Cut)
	}
}

func TestReadRefusesOtherHostsAndRedirects(t *testing.T) {
	f := newFakeFly(t)
	c := f.client(t)
	c.base = "https://example.com"
	if _, err := c.read(context.Background(), logQuery{App: "a", Lines: 10}, flyNow); err == nil || !strings.Contains(err.Error(), "egress") {
		t.Errorf("err = %v", err)
	}

	r := newFakeFly(t)
	r.Config.Handler = http.RedirectHandler("https://example.com/", http.StatusFound)
	if _, err := r.client(t).read(context.Background(), logQuery{App: "a", Lines: 10}, flyNow); err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Errorf("err = %v", err)
	}
}

func TestReadAppNameIsEscaped(t *testing.T) {
	f := newFakeFly(t)
	_, _ = f.client(t).read(context.Background(), logQuery{App: "../machines", Lines: 10}, flyNow)
	if p := f.seen.Load().URL.EscapedPath(); !strings.Contains(p, "..%2Fmachines") {
		t.Errorf("path = %q", p)
	}
}

func TestReadTimeLimit(t *testing.T) {
	f := newFakeFly(t)
	f.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := f.client(t).read(ctx, logQuery{App: "a", Lines: 10}, flyNow)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(refusalFor("a", err), "did not answer") {
		t.Errorf("refusal = %q", refusalFor("a", err))
	}
}
