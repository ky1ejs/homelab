// The Mac Studio's CI figures, for the page's CI section.
//
// The web role pulls them from mac/ci-feed on the Studio's LAN address, as
// monitoring/'s Beszel hub pulls the Studio's agent (docs/decisions/0002).
// The call and its types are generated from api/ci-feed.yaml into
// ./cifeed; this file holds what the schema cannot: the keys, the cache,
// and how old each part of the figures is.
//
// THE KEY HERE READS THESE FIGURES AND NOTHING ELSE. DASH_CI_FEED_KEY is
// this dashboard's ed25519 key, which the Studio holds the public half of
// (mac/keys/dashboard-ci.pub). The web role holds it because the web role
// is the one that renders the page; the agent's environment blanks it
// (docker-compose.yml), since it has no use for it. The Studio's own key is
// pinned (DASH_CI_FEED_SERVER_KEY), and no certificate chain is checked on
// either side.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ky1ejs/homelab/dashboard/cifeed"
)

const (
	// ciFeedMaxBytes caps an answer. A whole feed is a few kilobytes.
	ciFeedMaxBytes = 256 << 10
	// The collector writes every 5 minutes, and the scheduler polls each
	// entry about every 30 seconds; the report behind last_week is read
	// once an hour.
	ciFeedStaleAfter  = 15 * time.Minute
	ciEntryStaleAfter = 10 * time.Minute
	ciWeekStaleAfter  = 3 * time.Hour
)

const sshEd25519 = "ssh-ed25519"

// ciFeed fetches and caches the figures. Zero value: not set up.
type ciFeed struct {
	configErr string
	client    *cifeed.ClientWithResponses
	ttl       time.Duration
	timeout   time.Duration

	mu        sync.Mutex
	last      *cifeed.CIFeed
	lastErr   string
	fetchedAt time.Time
}

// newCIFeedFromEnv reads DASH_CI_FEED_ADDR, DASH_CI_FEED_KEY and
// DASH_CI_FEED_SERVER_KEY. All three empty is a dashboard with no CI
// section. One wrong is a section that says which, not a page that fails to
// start: this is the page you open when something is broken.
func newCIFeedFromEnv() *ciFeed {
	addr := strings.TrimSpace(os.Getenv("DASH_CI_FEED_ADDR"))
	key := strings.TrimSpace(os.Getenv("DASH_CI_FEED_KEY"))
	server := strings.TrimSpace(os.Getenv("DASH_CI_FEED_SERVER_KEY"))
	if addr == "" && key == "" && server == "" {
		return nil
	}
	f, err := newCIFeed(addr, key, server, envDurationOr("DASH_CI_FEED_TTL", time.Minute))
	if err != nil {
		log.Printf("CI feed: %v", err)
		return &ciFeed{configErr: err.Error()}
	}
	return f
}

func newCIFeed(addr, key, server string, ttl time.Duration) (*ciFeed, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" || port == "" {
		return nil, errors.New("DASH_CI_FEED_ADDR is not host:port, such as 192.168.40.2:45877")
	}
	priv, err := parseCIFeedKey(key)
	if err != nil {
		return nil, fmt.Errorf("DASH_CI_FEED_KEY: %w", err)
	}
	pinned, err := parseSSHEd25519(server)
	if err != nil {
		return nil, fmt.Errorf("DASH_CI_FEED_SERVER_KEY: %w (it is the line in the Studio's /var/db/mac-ci-feed/key/server.pub)", err)
	}
	cert, err := clientCertificate(priv)
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{cert},
			// Not "skip verification": VerifyConnection below is the
			// verification. The Studio's certificate is self-signed, and
			// what is checked is its key, as SSH checks a host key.
			InsecureSkipVerify: true,
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 {
					return errWrongServer
				}
				k, ok := cs.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
				if !ok || !k.Equal(pinned) {
					return errWrongServer
				}
				return nil
			},
		},
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
		// No Proxy: the Studio is on the LAN, and a Transport built here,
		// unlike http.DefaultTransport, reads no proxy variables.
	}
	client, err := cifeed.NewClientWithResponses("https://"+net.JoinHostPort(host, port),
		cifeed.WithHTTPClient(capped{&http.Client{Transport: tr, Timeout: 5 * time.Second}}))
	if err != nil {
		return nil, err
	}
	return &ciFeed{client: client, ttl: ttl, timeout: 5 * time.Second}, nil
}

var errWrongServer = errors.New("the Studio's key is not DASH_CI_FEED_SERVER_KEY")

// capped makes every answer's body fail past ciFeedMaxBytes, so the
// generated client's read of it is bounded.
type capped struct{ c *http.Client }

func (c capped) Do(req *http.Request) (*http.Response, error) {
	resp, err := c.c.Do(req)
	if err != nil {
		return nil, err
	}
	resp.Body = &limitedBody{r: io.LimitReader(resp.Body, ciFeedMaxBytes+1), c: resp.Body}
	return resp, nil
}

type limitedBody struct {
	r io.Reader
	c io.Closer
	n int
}

func (b *limitedBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.n += n
	if b.n > ciFeedMaxBytes {
		return n, errors.New("the answer is too large")
	}
	return n, err
}

func (b *limitedBody) Close() error { return b.c.Close() }

// get returns the newest figures it has, fetching when the last fetch is
// older than ttl, and why the last fetch failed, "" when it did not. A
// failed fetch keeps the figures before it, which the page shows as stale.
func (f *ciFeed) get(ctx context.Context, now time.Time) (*cifeed.CIFeed, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.fetchedAt.IsZero() && now.Sub(f.fetchedAt) < f.ttl {
		return f.last, f.lastErr
	}
	// The answer is kept for every visitor, so the fetch outlives the
	// request that started it: a visitor closing the tab must not leave a
	// cancelled fetch cached as everyone's error. The timeout still holds.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), f.timeout)
	defer cancel()
	feed, err := f.fetch(ctx)
	if errors.Is(err, context.Canceled) {
		return f.last, f.lastErr
	}
	f.fetchedAt = now
	if err != nil {
		f.lastErr = err.Error()
		return f.last, f.lastErr
	}
	f.last, f.lastErr = feed, ""
	return f.last, ""
}

func (f *ciFeed) fetch(ctx context.Context) (*cifeed.CIFeed, error) {
	resp, err := f.client.GetCIWithResponse(ctx)
	if errors.Is(err, context.Canceled) {
		return nil, err
	}
	if err != nil {
		return nil, describeFetchError(err)
	}
	switch {
	case resp.JSON200 != nil:
		if resp.JSON200.GeneratedAt.IsZero() {
			return nil, errors.New("the Studio answered figures with no time on them")
		}
		return resp.JSON200, nil
	case resp.JSON503 != nil && resp.JSON503.Code == cifeed.NoFeed:
		return nil, errors.New("the Studio has no figures yet: its collector has not written them")
	case resp.JSON503 != nil:
		return nil, errors.New("the Studio could not read its own figures: hl logs daemon-mac-ci-feed on the Studio")
	default:
		return nil, fmt.Errorf("the Studio answered %d", resp.StatusCode())
	}
}

// describeFetchError turns a failed call into the step that fixes it. The
// error text of a TLS alert or a dial is not shown as it is: it names
// addresses and internals, and says nothing about what to do.
func describeFetchError(err error) error {
	var ne net.Error
	switch {
	case errors.Is(err, errWrongServer):
		return errors.New("the Studio's key is not the one in DASH_CI_FEED_SERVER_KEY: pin the line in its server.pub again")
	case strings.Contains(err.Error(), "remote error: tls"):
		return errors.New("the Studio refused this dashboard's key: mac/keys/dashboard-ci.pub must hold its pair, then hl apply")
	case errors.As(err, &ne) && ne.Timeout():
		// A port the gateway blocks looks like this too: UniFi drops the
		// packets, so the connection hangs rather than being refused.
		return errors.New("the Studio did not answer in time: is mac-ci-feed running, and does the gateway let the NAS reach DASH_CI_FEED_ADDR?")
	case strings.Contains(err.Error(), "connection refused"):
		return errors.New("nothing is listening on DASH_CI_FEED_ADDR: is mac-ci-feed running on the Studio?")
	case strings.Contains(err.Error(), "too large"):
		return errors.New("the Studio's answer is larger than any feed")
	}
	var syn *json.SyntaxError
	var typ *json.UnmarshalTypeError
	var tp *time.ParseError
	if errors.As(err, &syn) || errors.As(err, &typ) || errors.As(err, &tp) {
		return errors.New("the Studio answered something that is not the CI feed")
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return errors.New("could not reach the Studio: check the gateway lets the NAS reach DASH_CI_FEED_ADDR")
	}
	// Anything else is not the network's: say the call failed without
	// guessing at a cause, and log the error for whoever looks.
	log.Printf("CI feed: %v", err)
	return errors.New("the call to the Studio failed: homelab logs dashboard has the error")
}

// --- what the page shows ------------------------------------------------------

// ciView is the CI section. Configured false and ConfigErr empty: there is
// no section.
type ciView struct {
	Configured bool
	ConfigErr  string
	// Err is why the newest fetch failed. Feed may still hold older figures.
	Err  string
	Feed *cifeed.CIFeed

	// Stale: the figures are older than the collector's interval allows, or
	// the newest fetch failed.
	Stale bool
	Age   string
	Slots []ciSlotRow
	Busy  int
	Total int
	Queue []ciQueueRow
	// QueueNote and TrendNote say why there are no figures, "" when there
	// are: the Studio could not read them, which is not an empty queue.
	QueueNote string
	TrendNote string
	Windows   []ciWindow
	Week      bool
	Runners   []ciWeekRow
	Repos     []ciWeekRow
	// RecordNote says the repository table covers less than the week,
	// because the runners' own record began inside it. "" when it covers
	// the whole week.
	RecordNote string
	WeekStale  bool
	WeekAge    string
	// History is the graphs, nil from a Studio whose feed has no days.
	History *ciHistoryView
}

// ciWeekRow is a row of last week's tables, its figures already text:
// the schema's numbers are optional, and a template cannot format a
// pointer to a float.
type ciWeekRow struct {
	Name, Jobs, Minutes, Third string
	Failed                     bool
}

type ciSlotRow struct {
	Slot, Phase string
	For         string
	Busy, Held  bool
	RunnerDown  bool
	// Job is the job the slot runs, with its links, or nil.
	Job *ciSlotJob
}

// ciSlotJob is a running job's links on GitHub, built here from the
// feed's repository, run, commit and pull request, each checked again
// against its pattern: the run's page always, the commit and the pull
// request when the feed has them.
type ciSlotJob struct {
	Repo, Name     string // owner/name, and the name alone
	RunURL         string
	Commit         string // the first 7 hex digits
	CommitURL      string
	PullRequest    int
	PullRequestURL string
}

var (
	ciRepoRE   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,40}/[A-Za-z0-9._-]{1,100}$`)
	ciCommitRE = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// slotJob is a slot's job for the card, or nil when the feed has none or
// one whose repository is not owner/name.
func slotJob(j *cifeed.SlotJob) *ciSlotJob {
	if j == nil || !ciRepoRE.MatchString(j.Repository) || j.RunId < 1 {
		return nil
	}
	base := "https://github.com/" + j.Repository
	out := &ciSlotJob{
		Repo: j.Repository, Name: j.Repository[strings.IndexByte(j.Repository, '/')+1:],
		RunURL: base + "/actions/runs/" + strconv.FormatInt(j.RunId, 10),
	}
	if j.Commit != nil && ciCommitRE.MatchString(*j.Commit) {
		out.Commit, out.CommitURL = (*j.Commit)[:7], base+"/commit/"+*j.Commit
	}
	if j.PullRequest != nil && *j.PullRequest >= 1 && *j.PullRequest <= 999999999 {
		out.PullRequest, out.PullRequestURL = *j.PullRequest, base+"/pull/"+strconv.Itoa(*j.PullRequest)
	}
	return out
}

type ciQueueRow struct {
	Name   string
	Queued int
	Oldest string
	// OldestMinutes is the oldest job's wait, 0 when nothing waits.
	OldestMinutes int
	Stale         bool
	PollAge       string
}

type ciWindow struct {
	Label        string
	Samples      int
	SlotsBusyPct *int
	AllBusyPct   *int
	Entries      []ciTrendRow
	// Covers says how far back the samples go when that is well short of
	// the window, so two hours of history doesn't read as a quiet week.
	Covers        string
	NoSamplesNote string
}

type ciTrendRow struct {
	Name             string
	WaitingPct       int
	P90Wait, Longest string
	MaxQueued        int
}

func (f *ciFeed) view(ctx context.Context, now time.Time) *ciView {
	if f == nil {
		return &ciView{}
	}
	if f.configErr != "" {
		return &ciView{ConfigErr: f.configErr}
	}
	feed, err := f.get(ctx, now)
	return buildCIView(feed, err, now)
}

func buildCIView(feed *cifeed.CIFeed, err string, now time.Time) *ciView {
	v := &ciView{Configured: true, Err: err, Feed: feed}
	if feed == nil {
		v.Stale = err != ""
		return v
	}
	age := now.Sub(feed.GeneratedAt)
	v.Age = roughAge(age)
	v.Stale = err != "" || age > ciFeedStaleAfter || now.Sub(feed.Slots.CollectedAt) > ciFeedStaleAfter

	v.Busy, v.Total = feed.Slots.Busy, feed.Slots.Total
	for _, s := range feed.Slots.Items {
		row := ciSlotRow{Slot: s.Slot, For: minutesText(s.PhaseMinutes), Busy: s.Busy, Held: s.Held}
		if s.Phase != nil {
			row.Phase = *s.Phase
		}
		row.RunnerDown = s.RunnerRunning != nil && !*s.RunnerRunning
		// Linked only while the scheduler's poll of it, counted from now,
		// is under ciEntryStaleAfter: a feed kept through failed fetches
		// never names a job that has ended as running.
		if s.Busy && s.Job != nil && now.Sub(feed.Slots.CollectedAt)+time.Duration(s.Job.PolledSecondsAgo)*time.Second <= ciEntryStaleAfter {
			row.Job = slotJob(s.Job)
		}
		v.Slots = append(v.Slots, row)
	}
	sort.Slice(v.Slots, func(i, j int) bool { return v.Slots[i].Slot < v.Slots[j].Slot })

	switch feed.Queue.State {
	case cifeed.QueueStateOk:
	case cifeed.QueueStateMissing:
		v.QueueNote = "no queue figures: the scheduler has written no queue file"
	default:
		v.QueueNote = "no queue figures: the Studio could not read the scheduler's queue"
	}
	if feed.Trend.State != cifeed.TrendStateOk {
		v.TrendNote = "no trend figures: the Studio could not work them out"
	}
	queueAge := now.Sub(feed.Queue.CollectedAt)
	for _, e := range feed.Queue.Entries {
		polled := queueAge + time.Duration(e.PolledSecondsAgo)*time.Second
		v.Queue = append(v.Queue, ciQueueRow{
			Name: e.Name, Queued: e.Queued, Oldest: minutesText(e.OldestWaitMinutes),
			OldestMinutes: intOr(e.OldestWaitMinutes, 0),
			Stale:         polled > ciEntryStaleAfter, PollAge: roughAge(polled),
		})
	}
	// The longest queue first: the row that matters when the page is open
	// because CI is slow.
	sort.SliceStable(v.Queue, func(i, j int) bool { return v.Queue[i].Queued > v.Queue[j].Queued })

	for _, w := range []struct {
		label string
		span  time.Duration
		w     cifeed.TrendWindow
	}{{"last 24 hours", 24 * time.Hour, feed.Trend.Last24h}, {"last 7 days", 7 * 24 * time.Hour, feed.Trend.Last7d}} {
		cw := ciWindow{Label: w.label, Samples: w.w.Samples, SlotsBusyPct: w.w.SlotsBusyPct,
			AllBusyPct: w.w.AllSlotsBusyPct}
		for _, e := range w.w.Entries {
			cw.Entries = append(cw.Entries, ciTrendRow{Name: e.Name, WaitingPct: e.WaitingPct,
				P90Wait: minutesText(e.P90WaitMinutes), Longest: minutesText(e.MaxWaitMinutes), MaxQueued: e.MaxQueued})
		}
		if w.w.Samples == 0 {
			cw.NoSamplesNote = "no samples yet"
		} else if w.w.FirstSample != nil {
			if back := feed.Trend.CollectedAt.Sub(*w.w.FirstSample); back < w.span*9/10 {
				cw.Covers = "only the last " + durationText(back)
			}
		}
		v.Windows = append(v.Windows, cw)
	}

	if w := feed.LastWeek; w != nil {
		v.Week = true
		for _, r := range w.CutByRunner {
			v.Runners = append(v.Runners, ciWeekRow{Name: string(r.Runner), Jobs: intText(r.Jobs),
				Minutes: floatText(r.Minutes, "%.0f"), Third: intText(r.Failed),
				Failed: r.Failed != nil && *r.Failed > 0})
		}
		for _, r := range w.ByRepository {
			mean := "\u2014"
			if m := r.JobMinutesMean; m != nil {
				mean = fmt.Sprintf("%.1fm", *m)
				if *m >= 60 {
					mean = durationText(time.Duration(*m * float64(time.Minute)))
				}
			}
			v.Repos = append(v.Repos, ciWeekRow{Name: r.Repository, Jobs: intText(r.Jobs),
				Minutes: floatText(r.Minutes, "%.0f"), Third: mean})
		}
		// The week starts at midnight UTC seven days before the report, as
		// mac/diag-mcp/diskscan.py's usage_summary asks mac-usage for it.
		if st := w.RecordStartedAt; st != nil {
			start := w.CollectedAt.UTC().AddDate(0, 0, -7).Truncate(24 * time.Hour)
			if st.After(start.Add(time.Hour)) {
				v.RecordNote = "covers only the last " + durationText(w.CollectedAt.Sub(*st)) + ": the runners' record began then"
			}
		}
		v.WeekAge = roughAge(now.Sub(w.CollectedAt))
		v.WeekStale = now.Sub(w.CollectedAt) > ciWeekStaleAfter || (w.CutDataStale != nil && *w.CutDataStale)
	}
	v.History = buildCIHistory(feed.History, now)
	return v
}

func intText(v *int) string {
	if v == nil {
		return "\u2014"
	}
	return fmt.Sprint(*v)
}

func floatText(v *float64, format string) string {
	if v == nil {
		return "\u2014"
	}
	return fmt.Sprintf(format, *v)
}

// minutesText is a whole number of minutes as durationText says it, or a
// dash for none.
func minutesText(m *int) string {
	if m == nil {
		return "\u2014"
	}
	return durationText(time.Duration(*m) * time.Minute)
}

// durationText is a length of time a reader takes in at a glance: 42m,
// 3h 5m, 2d 2h. Past a day the minutes no longer matter.
func durationText(d time.Duration) string {
	m := int(d / time.Minute)
	if m < 0 {
		m = 0
	}
	switch {
	case m < 60:
		return fmt.Sprintf("%dm", m)
	case m < 24*60:
		if m%60 == 0 {
			return fmt.Sprintf("%dh", m/60)
		}
		return fmt.Sprintf("%dh %dm", m/60, m%60)
	default:
		h := m / 60
		if h%24 == 0 {
			return fmt.Sprintf("%dd", h/24)
		}
		return fmt.Sprintf("%dd %dh", h/24, h%24)
	}
}

// roughAge is how long ago, as the rest of the page says it.
func roughAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

// --- keys ---------------------------------------------------------------------

// parseCIFeedKey reads DASH_CI_FEED_KEY: the base64 of a 32-byte ed25519
// seed, as -ci-feed-keygen prints it.
func parseCIFeedKey(s string) (ed25519.PrivateKey, error) {
	seed, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("not the base64 of a 32-byte key, as homelab-dash -ci-feed-keygen prints")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// clientCertificate wraps the key in a self-signed certificate, which is
// how TLS carries it. The Studio checks the key in it, not its dates or
// its signer.
func clientCertificate(priv ed25519.PrivateKey) (tls.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "homelab-dash"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, priv.Public(), priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}, nil
}

// ciFeedKeygen prints a new key: the .env line to stdout and its public
// half, for mac/keys/dashboard-ci.pub, to stderr, so `>> .env` keeps the
// private half out of the terminal. It refuses when a key is already set,
// so a second run cannot leave two lines that disagree.
func ciFeedKeygen(stdout, stderr io.Writer) error {
	if strings.TrimSpace(os.Getenv("DASH_CI_FEED_KEY")) != "" {
		return errors.New("DASH_CI_FEED_KEY is already set: remove it from .env first to make a new one")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "DASH_CI_FEED_KEY=%s\n", base64.StdEncoding.EncodeToString(priv.Seed()))
	fmt.Fprintf(stderr, "Put this line in mac/keys/dashboard-ci.pub (a public key):\n%s\n", formatSSHEd25519(pub, "homelab-dash"))
	return nil
}

// ciFeedPublicKey prints DASH_CI_FEED_KEY's public half, to check it
// against mac/keys/dashboard-ci.pub.
func ciFeedPublicKey(stdout io.Writer) error {
	priv, err := parseCIFeedKey(strings.TrimSpace(os.Getenv("DASH_CI_FEED_KEY")))
	if err != nil {
		return fmt.Errorf("DASH_CI_FEED_KEY: %w", err)
	}
	fmt.Fprintln(stdout, formatSSHEd25519(priv.Public().(ed25519.PublicKey), "homelab-dash"))
	return nil
}

// parseSSHEd25519 reads "ssh-ed25519 <base64> [comment]". mac/ci-feed's
// keys.go has the same two functions, for the other side of the pair.
func parseSSHEd25519(line string) (ed25519.PublicKey, error) {
	f := strings.Fields(line)
	if len(f) < 2 || f[0] != sshEd25519 {
		return nil, errors.New("not an ssh-ed25519 key")
	}
	b, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil {
		return nil, errors.New("the key is not base64")
	}
	typ, rest, ok := sshString(b)
	if !ok || string(typ) != sshEd25519 {
		return nil, errors.New("the key's type is not ssh-ed25519")
	}
	k, rest, ok := sshString(rest)
	if !ok || len(rest) != 0 || len(k) != ed25519.PublicKeySize {
		return nil, errors.New("the key is not 32 bytes")
	}
	return ed25519.PublicKey(k), nil
}

func sshString(b []byte) (s, rest []byte, ok bool) {
	if len(b) < 4 {
		return nil, nil, false
	}
	n := binary.BigEndian.Uint32(b)
	if uint64(n) > uint64(len(b)-4) {
		return nil, nil, false
	}
	return b[4 : 4+n], b[4+n:], true
}

func formatSSHEd25519(k ed25519.PublicKey, comment string) string {
	var b bytes.Buffer
	for _, s := range [][]byte{[]byte(sshEd25519), k} {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(s)))
		b.Write(s)
	}
	return sshEd25519 + " " + base64.StdEncoding.EncodeToString(b.Bytes()) + " " + comment
}
