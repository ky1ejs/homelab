package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ky1ejs/homelab/dashboard/cifeed"
)

// A feed as mac/ci-feed serves it: the shape of mac/ci-feed/testdata/feed.json,
// which the Studio's tests hold its writer and server to. This one is short
// and lives here because the image's build runs these tests with only
// dashboard/ in its context.
const testFeed = `{"generated_at":"2026-11-28T15:00:00Z",
"slots":{"collected_at":"2026-11-28T14:58:00Z","total":2,"busy":1,"items":[
 {"slot":"2","phase":"idle","phase_minutes":3,"busy":false,"held":true,"runner_running":false},
 {"slot":"1","phase":"registered","phase_minutes":18,"busy":true,"held":false,"runner_running":true,
  "job":{"repository":"ky1ejs/pillar","run_id":20512345678,"commit":"acb5820ced9479c074f688cc328bf03f341a511d","pull_request":227,"polled_seconds_ago":40}}]},
"queue":{"collected_at":"2026-11-28T14:58:00Z","state":"ok","entries":[
 {"name":"cut","queued":0,"polled_seconds_ago":40},
 {"name":"app<b>","queued":3,"oldest_wait_minutes":31,"polled_seconds_ago":40}]},
"trend":{"collected_at":"2026-11-28T14:58:00Z","state":"ok","last_24h":{"samples":288,"slots_busy_pct":61,"all_slots_busy_pct":22,"entries":[
 {"name":"app","samples":288,"waiting_pct":9,"max_queued":4,"max_wait_minutes":31,"p90_wait_minutes":12}]},
 "last_7d":{"samples":0,"entries":[]}},
"last_week":{"collected_at":"2026-11-28T14:00:00Z","cut_data_stale":false,
 "cut_by_runner":[{"runner":"mac-studio","jobs":40,"minutes":210.5,"failed":2},{"runner":"github-macos","jobs":6,"failed":0}],
 "by_repository":[{"repository":"ky1ejs/pillar","jobs":12,"minutes":216,"job_minutes_mean":18}]}}`

var testNow = time.Date(2026, 11, 28, 15, 1, 0, 0, time.UTC)

type studio struct {
	srv    *httptest.Server
	pub    ed25519.PublicKey
	status int
	body   string
	calls  atomic.Int32
}

// newStudio stands in for mac/ci-feed: TLS 1.3, a self-signed key, and
// only the given client key let in.
func newStudio(t *testing.T, allowed ed25519.PublicKey) *studio {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	cert, err := clientCertificate(priv)
	if err != nil {
		t.Fatal(err)
	}
	s := &studio{pub: pub, status: http.StatusOK, body: testFeed}
	s.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/ci" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(s.status)
		_, _ = w.Write([]byte(s.body))
	}))
	s.srv.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAnyClientCert,
		VerifyConnection: func(cs tls.ConnectionState) error {
			k, ok := cs.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
			if !ok || !k.Equal(allowed) {
				return errWrongServer
			}
			return nil
		},
	}
	s.srv.StartTLS()
	t.Cleanup(s.srv.Close)
	return s
}

func newKey(t *testing.T) (ed25519.PublicKey, string) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	return pub, base64.StdEncoding.EncodeToString(priv.Seed())
}

func feedFor(t *testing.T, s *studio, key string) *ciFeed {
	t.Helper()
	addr := strings.TrimPrefix(s.srv.URL, "https://")
	f, err := newCIFeed(addr, key, formatSSHEd25519(s.pub, "studio"), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestCIFeedFetches(t *testing.T) {
	pub, key := newKey(t)
	s := newStudio(t, pub)
	f := feedFor(t, s, key)
	v := f.view(context.Background(), testNow)
	if v.Err != "" || v.Feed == nil {
		t.Fatalf("err %q", v.Err)
	}
	if v.Busy != 1 || v.Total != 2 || v.Slots[0].Slot != "1" || !v.Slots[1].Held || !v.Slots[1].RunnerDown {
		t.Fatalf("slots: %+v", v.Slots)
	}
	if v.Queue[0].Name != "app<b>" || v.Queue[0].Queued != 3 || v.Queue[0].Stale {
		t.Fatalf("the longest queue should come first: %+v", v.Queue)
	}
	if v.Stale || v.Age != "1m ago" {
		t.Fatalf("stale %v, age %q", v.Stale, v.Age)
	}
	if !v.Week || v.Runners[0].Minutes != "210" || !v.Runners[0].Failed || v.Runners[1].Failed || v.Runners[1].Minutes != "\u2014" {
		t.Fatalf("week: %+v", v.Runners)
	}
	if v.Repos[0].Third != "18.0m" {
		t.Fatalf("repos: %+v", v.Repos)
	}

	// Within the TTL a second page load asks nothing of the Studio.
	f.view(context.Background(), testNow.Add(30*time.Second))
	if n := s.calls.Load(); n != 1 {
		t.Fatalf("%d calls within the TTL", n)
	}
}

func TestCIFeedKeepsOldFiguresWhenAFetchFails(t *testing.T) {
	pub, key := newKey(t)
	s := newStudio(t, pub)
	f := feedFor(t, s, key)
	f.view(context.Background(), testNow)

	s.status, s.body = http.StatusServiceUnavailable, `{"code":"no_feed"}`
	v := f.view(context.Background(), testNow.Add(2*time.Minute))
	if v.Feed == nil || !v.Stale || !strings.Contains(v.Err, "no figures yet") {
		t.Fatalf("feed %v, stale %v, err %q", v.Feed != nil, v.Stale, v.Err)
	}
}

func TestCIFeedRefusals(t *testing.T) {
	pub, key := newKey(t)
	s := newStudio(t, pub)

	_, other := newKey(t)
	v := feedFor(t, s, other).view(context.Background(), testNow)
	if v.Feed != nil || !strings.Contains(v.Err, "refused this dashboard's key") {
		t.Errorf("a key the Studio does not hold: %q", v.Err)
	}

	wrong, _, _ := ed25519.GenerateKey(rand.Reader)
	f, err := newCIFeed(strings.TrimPrefix(s.srv.URL, "https://"), key, formatSSHEd25519(wrong, ""), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	v = f.view(context.Background(), testNow)
	if v.Feed != nil || !strings.Contains(v.Err, "not the one in DASH_CI_FEED_SERVER_KEY") {
		t.Errorf("a server key that is not the pinned one: %q", v.Err)
	}

	for name, c := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"unreadable": {503, `{"code":"unreadable_feed"}`, "could not read its own figures"},
		"not json":   {200, `<html>`, "not the CI feed"},
		"too large":  {200, `{"generated_at":"` + strings.Repeat("x", ciFeedMaxBytes) + `"}`, "larger than any feed"},
		"no time":    {200, `{"slots":{"items":[]}}`, "no time on them"},
		"other code": {500, `oops`, "answered 500"},
	} {
		s.status, s.body = c.status, c.body
		v := feedFor(t, s, key).view(context.Background(), testNow)
		if v.Feed != nil || !strings.Contains(v.Err, c.want) {
			t.Errorf("%s: %q", name, v.Err)
		}
	}
}

func TestCIFeedStaleness(t *testing.T) {
	var feed cifeed.CIFeed
	if err := jsonUnmarshal([]byte(testFeed), &feed); err != nil {
		t.Fatal(err)
	}
	if v := buildCIView(&feed, "", testNow); v.Stale || v.WeekStale {
		t.Fatalf("fresh figures marked stale: %+v", v)
	}
	v := buildCIView(&feed, "", testNow.Add(20*time.Minute))
	if !v.Stale || v.Age != "21m ago" {
		t.Errorf("figures 21 minutes old: stale %v, age %q", v.Stale, v.Age)
	}
	if !v.Queue[0].Stale {
		t.Error("a count polled 21 minutes ago is not marked old")
	}
	if v := buildCIView(&feed, "", testNow.Add(3*time.Hour)); !v.WeekStale {
		t.Error("a week read 4 hours ago is not stale")
	}
	stale := true
	feed.LastWeek.CutDataStale = &stale
	if v := buildCIView(&feed, "", testNow); !v.WeekStale {
		t.Error("Cut's stale GitHub figures are not marked")
	}
}

func TestCIFeedConfig(t *testing.T) {
	pub, key := newKey(t)
	server := formatSSHEd25519(pub, "x")
	for name, c := range map[string][3]string{
		"no port":        {"192.168.40.2", key, server},
		"key not base64": {"192.168.40.2:45877", "!!", server},
		"key too short":  {"192.168.40.2:45877", base64.StdEncoding.EncodeToString([]byte("short")), server},
		"server not ssh": {"192.168.40.2:45877", key, "ssh-rsa AAAA x"},
	} {
		if _, err := newCIFeed(c[0], c[1], c[2], time.Minute); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	t.Setenv("DASH_CI_FEED_ADDR", "")
	t.Setenv("DASH_CI_FEED_KEY", "")
	t.Setenv("DASH_CI_FEED_SERVER_KEY", "")
	if f := newCIFeedFromEnv(); f != nil {
		t.Error("no settings should be no CI section")
	}
	if v := (*ciFeed)(nil).view(context.Background(), testNow); v.Configured || v.ConfigErr != "" {
		t.Error("an unset feed should render nothing")
	}
	t.Setenv("DASH_CI_FEED_ADDR", "192.168.40.2:45877")
	f := newCIFeedFromEnv()
	if f == nil || f.configErr == "" {
		t.Fatal("half the settings should be a section that says what is wrong")
	}
	if strings.Contains(f.configErr, key) {
		t.Error("the error names the key")
	}
}

func TestCIFeedKeygen(t *testing.T) {
	t.Setenv("DASH_CI_FEED_KEY", "")
	var out, errOut bytes.Buffer
	if err := ciFeedKeygen(&out, &errOut); err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(out.String())
	if !strings.HasPrefix(line, "DASH_CI_FEED_KEY=") || strings.Count(out.String(), "\n") != 1 {
		t.Fatalf("stdout is not one .env line: %q", out.String())
	}
	if strings.Contains(errOut.String(), strings.TrimPrefix(line, "DASH_CI_FEED_KEY=")) {
		t.Fatal("the private key reached stderr")
	}
	priv, err := parseCIFeedKey(strings.TrimPrefix(line, "DASH_CI_FEED_KEY="))
	if err != nil {
		t.Fatal(err)
	}
	pubLine := strings.TrimSpace(strings.SplitN(errOut.String(), "\n", 2)[1])
	pub, err := parseSSHEd25519(pubLine)
	if err != nil || !pub.Equal(priv.Public().(ed25519.PublicKey)) {
		t.Fatalf("stderr's key is not the pair: %v", err)
	}

	t.Setenv("DASH_CI_FEED_KEY", strings.TrimPrefix(line, "DASH_CI_FEED_KEY="))
	var pubOut bytes.Buffer
	if err := ciFeedPublicKey(&pubOut); err != nil || strings.TrimSpace(pubOut.String()) != pubLine {
		t.Fatalf("-ci-feed-public-key: %q, %v", pubOut.String(), err)
	}
	if err := ciFeedKeygen(&out, &errOut); err == nil {
		t.Fatal("made a second key over the first")
	}
}

func TestPageRendersCI(t *testing.T) {
	tmpl := mustTemplate(t)
	pub, key := newKey(t)
	s := newStudio(t, pub)
	fresh := feedFor(t, s, key).view(context.Background(), testNow)
	for name, v := range map[string]*ciView{
		"fresh":      fresh,
		"failing":    buildCIView(nil, "could not reach the Studio", testNow),
		"stale":      buildCIView(fresh.Feed, "the Studio did not answer in time", testNow.Add(time.Hour)),
		"misconfigd": {ConfigErr: "DASH_CI_FEED_ADDR is not host:port"},
		"unset":      {},
	} {
		var sb strings.Builder
		if err := tmpl.Execute(&sb, pageData{Now: testNow, CI: v}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		page := sb.String()
		has := strings.Contains(page, "mac studio CI")
		if has != (name != "unset") {
			t.Errorf("%s: CI section shown = %v", name, has)
		}
		if strings.Contains(page, "<b>") {
			t.Errorf("%s: an entry name reached the page unescaped", name)
		}
		if strings.Contains(page, "0x") {
			t.Errorf("%s: a pointer reached the page", name)
		}
	}
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

func TestCIFeedQueueWithNoFigures(t *testing.T) {
	var feed cifeed.CIFeed
	if err := json.Unmarshal([]byte(testFeed), &feed); err != nil {
		t.Fatal(err)
	}
	feed.Queue.State, feed.Queue.Entries = cifeed.QueueStateUnreadable, nil
	feed.Trend.State = cifeed.TrendStateUnreadable
	v := buildCIView(&feed, "", testNow)
	if !strings.Contains(v.QueueNote, "could not read") || !strings.Contains(v.TrendNote, "could not work") {
		t.Fatalf("notes %q, %q", v.QueueNote, v.TrendNote)
	}
	var sb strings.Builder
	if err := mustTemplate(t).Execute(&sb, pageData{Now: testNow, CI: v}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sb.String(), "reported no entries") || !strings.Contains(sb.String(), "no queue figures") {
		t.Fatal("a queue with no figures reads as an empty queue")
	}
	if strings.Contains(sb.String(), "no samples yet") {
		t.Fatal("an unreadable trend still shows its empty windows")
	}
	feed.Queue.State = cifeed.QueueStateMissing
	if v := buildCIView(&feed, "", testNow); !strings.Contains(v.QueueNote, "no queue file") {
		t.Fatalf("missing: %q", v.QueueNote)
	}
}

// A visitor whose page load is cancelled must not leave the cancellation
// cached as every visitor's error.
func TestCIFeedCancelledLoadIsNotCached(t *testing.T) {
	pub, key := newKey(t)
	s := newStudio(t, pub)
	f := feedFor(t, s, key)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	v := f.view(ctx, testNow)
	if v.Err != "" || v.Feed == nil {
		t.Fatalf("a cancelled request's fetch: feed %v, err %q", v.Feed != nil, v.Err)
	}
}

// A Studio that accepts and never answers costs the page the timeout and
// no more.
func TestCIFeedStalledStudio(t *testing.T) {
	pub, key := newKey(t)
	s := newStudio(t, pub)
	release := make(chan struct{})
	s.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	s.srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	defer close(release)
	f := feedFor(t, s, key)
	f.timeout = 300 * time.Millisecond
	start := time.Now()
	v := f.view(context.Background(), testNow)
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("took %s", took)
	}
	if !strings.Contains(v.Err, "did not answer in time") {
		t.Fatalf("err %q", v.Err)
	}
}

func TestAgentRefusesTheCIFeedKey(t *testing.T) {
	t.Setenv("DASH_CI_FEED_KEY", "x")
	if _, err := newAgentServer(); err == nil || !strings.Contains(err.Error(), "DASH_CI_FEED_KEY") {
		t.Fatalf("the agent started holding the CI feed key: %v", err)
	}
}

func TestDurationText(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "0m", 42 * time.Minute: "42m", 2 * time.Hour: "2h", 185 * time.Minute: "3h 5m",
		3043 * time.Minute: "2d 2h", 48 * time.Hour: "2d", -time.Minute: "0m",
	} {
		if got := durationText(d); got != want {
			t.Errorf("durationText(%v) = %q, want %q", d, got, want)
		}
	}
	if got := minutesText(nil); got != "\u2014" {
		t.Errorf("minutesText(nil) = %q", got)
	}
}

// Long times read in days and hours, a window with little history says how
// far back it goes, and a repository table that starts inside the week says
// so, so none of them reads as a quiet week.
func TestCIFeedSaysHowMuchItCovers(t *testing.T) {
	var feed cifeed.CIFeed
	if err := json.Unmarshal([]byte(testFeed), &feed); err != nil {
		t.Fatal(err)
	}
	long, oldest, mean := 3043, 1500, 75.0
	feed.Slots.Items[0].PhaseMinutes = &long
	feed.Queue.Entries[1].OldestWaitMinutes = &oldest
	feed.LastWeek.ByRepository[0].JobMinutesMean = &mean
	p90, longest := 95, 2000
	feed.Trend.Last24h.Entries[0].P90WaitMinutes, feed.Trend.Last24h.Entries[0].MaxWaitMinutes = &p90, &longest
	first := feed.Trend.CollectedAt.Add(-2 * time.Hour)
	feed.Trend.Last7d.Samples, feed.Trend.Last7d.FirstSample = 24, &first
	full := feed.Trend.CollectedAt.Add(-24 * time.Hour)
	feed.Trend.Last24h.FirstSample = &full
	started := feed.LastWeek.CollectedAt.Add(-(3*24 + 22) * time.Hour)
	feed.LastWeek.RecordStartedAt = &started

	v := buildCIView(&feed, "", testNow)
	if v.Slots[1].For != "2d 2h" || v.Queue[0].Oldest != "1d 1h" {
		t.Fatalf("slots %+v, queue %+v", v.Slots, v.Queue)
	}
	if e := v.Windows[0].Entries[0]; e.P90Wait != "1h 35m" || e.Longest != "1d 9h" {
		t.Fatalf("trend entry: %+v", e)
	}
	if v.Windows[0].Covers != "" || v.Windows[1].Covers != "only the last 2h" {
		t.Fatalf("windows: %q, %q", v.Windows[0].Covers, v.Windows[1].Covers)
	}
	if v.Repos[0].Third != "1h 15m" || !strings.Contains(v.RecordNote, "3d 22h") {
		t.Fatalf("repos %+v, note %q", v.Repos, v.RecordNote)
	}
	var sb strings.Builder
	if err := mustTemplate(t).Execute(&sb, pageData{Now: testNow, CI: v}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"2d 2h", "only the last 2h", "the runners&#39; record began then", "from GitHub"} {
		if !strings.Contains(sb.String(), want) {
			t.Errorf("page lacks %q", want)
		}
	}

	// A record from before the week's start, midnight UTC seven days
	// before the report, says nothing. One that began after it does, even
	// past seven days back, since the window runs back to that midnight.
	for back, note := range map[time.Duration]bool{30 * 24 * time.Hour: false, (7*24 + 14) * time.Hour: false,
		(7*24 + 2) * time.Hour: true, (6*24 + 23) * time.Hour: true} {
		st := feed.LastWeek.CollectedAt.Add(-back)
		feed.LastWeek.RecordStartedAt = &st
		if v := buildCIView(&feed, "", testNow); (v.RecordNote != "") != note {
			t.Errorf("record %v before the report: note %q", back, v.RecordNote)
		}
	}
}

// api/README.md lets a response gain an optional field without the
// breaking-api label, because this client skips a field it doesn't know.
func TestCIFeedToleratesANewField(t *testing.T) {
	pub, key := newKey(t)
	s := newStudio(t, pub)
	s.body = strings.Replace(testFeed, `"last_week":{`, `"last_week":{"a_later_field":{"x":1},`, 1)
	s.body = strings.Replace(s.body, `"generated_at":`, `"another_later_field":true,"generated_at":`, 1)
	v := feedFor(t, s, key).view(context.Background(), testNow)
	if v.Err != "" || v.Feed == nil || !v.Week {
		t.Fatalf("a feed with a field this client doesn't know: err %q", v.Err)
	}
}

// A running job's links: the run always, the commit and the pull request
// when the feed has them, each built from a checked value.
func TestSlotJobLinks(t *testing.T) {
	sha := "acb5820ced9479c074f688cc328bf03f341a511d"
	got := slotJob(&cifeed.SlotJob{Repository: "ky1ejs/pillar", RunId: 9, Commit: &sha, PullRequest: ptr(227)})
	want := &ciSlotJob{Repo: "ky1ejs/pillar", Name: "pillar",
		RunURL: "https://github.com/ky1ejs/pillar/actions/runs/9",
		Commit: "acb5820", CommitURL: "https://github.com/ky1ejs/pillar/commit/" + sha,
		PullRequest: 227, PullRequestURL: "https://github.com/ky1ejs/pillar/pull/227"}
	if *got != *want {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if got := slotJob(&cifeed.SlotJob{Repository: "cut-watch/cut", RunId: 8}); got.CommitURL != "" || got.PullRequestURL != "" || got.RunURL != "https://github.com/cut-watch/cut/actions/runs/8" {
		t.Fatalf("no commit or pull request: %+v", got)
	}
	bad := "javascript:alert(1)"
	if got := slotJob(&cifeed.SlotJob{Repository: "cut-watch/cut", RunId: 8, Commit: &bad, PullRequest: ptr(0)}); got.Commit != "" || got.PullRequest != 0 {
		t.Fatalf("a commit that is not one: %+v", got)
	}
	for _, j := range []*cifeed.SlotJob{nil, {Repository: "../../etc", RunId: 8}, {Repository: "a/b", RunId: 0}} {
		if got := slotJob(j); got != nil {
			t.Fatalf("%+v: %+v", j, got)
		}
	}
}

// The card links the job slot 1 runs, and nothing on slot 2, which holds
// none.
func TestPageLinksTheRunningJob(t *testing.T) {
	tmpl := mustTemplate(t)
	pub, key := newKey(t)
	s := newStudio(t, pub)
	v := feedFor(t, s, key).view(context.Background(), testNow)
	if v.Slots[0].Job == nil || v.Slots[1].Job != nil {
		t.Fatalf("slots %+v", v.Slots)
	}
	// The feed was collected at 14:58 and the poll was 40 seconds before:
	// at 15:08 that is 10m40s, so a feed kept through failed fetches links
	// no job.
	if old := buildCIView(v.Feed, "could not reach the Studio", time.Date(2026, 11, 28, 15, 8, 0, 0, time.UTC)); old.Slots[0].Job != nil {
		t.Fatalf("an old feed's job: %+v", old.Slots[0].Job)
	}
	if fresh := buildCIView(v.Feed, "", time.Date(2026, 11, 28, 15, 7, 0, 0, time.UTC)); fresh.Slots[0].Job == nil {
		t.Fatal("a job 9m40s old is not linked")
	}
	var sb strings.Builder
	if err := tmpl.Execute(&sb, pageData{Now: testNow, CI: v}); err != nil {
		t.Fatal(err)
	}
	page := sb.String()
	for _, want := range []string{
		`href="https://github.com/ky1ejs/pillar/actions/runs/20512345678"`,
		`href="https://github.com/ky1ejs/pillar/pull/227"`,
		`href="https://github.com/ky1ejs/pillar/commit/acb5820ced9479c074f688cc328bf03f341a511d"`,
		`<code>acb5820</code>`, `>#227</a>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page has no %s", want)
		}
	}
}
