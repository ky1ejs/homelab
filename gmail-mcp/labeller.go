package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The digest labeller: every 10 minutes, inbox mail that Gmail filed under
// Promotions and that carries a List-Unsubscribe header gets the digest label
// (SWEEP_LABEL), so nobody has to write a Gmail filter per sender. For the
// first LABELLER_TRIAL_DAYS (default 7) it only labels, so Kyle can check what
// it picks; after that it also takes the mail out of the inbox, starting with
// what the trial labelled.
//
// Mail stays in the inbox when it is starred or marked Important, when anyone
// in its conversation was written to, starred or drafted, when Kyle has ever
// sent mail to its sender, or when its sender is on the keep list: a note Kyle
// edits in Obsidian, mounted read-only (KEEP_FILE).
//
// Like the sweep it is plain code on a timer. No MCP tool reaches it, no model
// chooses what it moves, and the only words of a stranger it reads are two
// headers, used as data: whether List-Unsubscribe is there, and the From
// address, which must look like a plain address before it goes into a search.
// README.md#the-digest-labeller.

const (
	labelFirstDelay = 2 * time.Minute
	labelEvery      = 10 * time.Minute
	// The most one pass lists. Mail past it waits for the next run, because
	// the window only moves on after a pass that saw everything.
	maxLabelPerPass = 200
	labelPageSize   = 100
	// The most pages one pass reads, decided mail included.
	maxLabelPages = 30
	// Each run looks back to the start of the last complete one, less this,
	// so mail that Gmail dates a little late is not missed.
	labelOverlap = time.Hour
	// How far the first run looks back, and the furthest any run does.
	labelFirstLookback = 24 * time.Hour
	labelMaxLookback   = 7 * 24 * time.Hour
	// Decided messages are remembered this long, so a label Kyle takes off is
	// not put back by the next run's overlap.
	labelSeenFor = 8 * 24 * time.Hour
	maxLabelSeen = 10000
	// Whether Kyle has written to a sender is asked once a day per sender.
	sentCacheFor = 24 * time.Hour
	maxSentCache = 5000
	maxKeepBytes = 64 << 10

	minTrialDays     = 0
	maxTrialDays     = 90
	defaultTrialDays = 7

	labelStateName = "labeller.json"
)

// Labels that keep a message where it is. A message must also be in INBOX
// and CATEGORY_PROMOTIONS to be a candidate at all.
var labelKeepLabels = []string{"STARRED", "IMPORTANT", "SENT", "DRAFT", "TRASH", "SPAM"}

// Labels on any message of a conversation that keep the whole conversation:
// a newsletter Kyle replied to, starred or drafted a reply to stays.
var labelKeepThreadLabels = []string{"SENT", "DRAFT", "STARRED"}

// plainAddrRe is what a From address must look like to be searched for in
// Kyle's sent mail. Anything else (quotes, spaces, brackets) could change
// the search, so the message stays in the inbox instead.
var plainAddrRe = regexp.MustCompile(`^[a-z0-9._%+=-]{1,64}@[a-z0-9-]{1,63}(\.[a-z0-9-]{1,63})+$`)

var keepDomainRe = regexp.MustCompile(`^@[a-z0-9-]{1,63}(\.[a-z0-9-]{1,63})+$`)

// parseLabeller reads LABELLER: blank or off is off, on is on.
func parseLabeller(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "off":
		return false, nil
	case "on":
		return true, nil
	}
	return false, fmt.Errorf("LABELLER must be on, off or blank; got %q", raw)
}

func parseTrialDays(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultTrialDays, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < minTrialDays || n > maxTrialDays {
		return 0, fmt.Errorf("LABELLER_TRIAL_DAYS must be a whole number of days from %d to %d; got %q", minTrialDays, maxTrialDays, raw)
	}
	return n, nil
}

// keepList is the senders whose mail stays in the inbox: whole addresses, and
// domains that cover their subdomains too.
type keepList struct {
	addrs   map[string]bool
	domains []string
}

func (k keepList) has(addr string) bool {
	if k.addrs[addr] {
		return true
	}
	_, domain, ok := strings.Cut(addr, "@")
	if !ok {
		return false
	}
	for _, d := range k.domains {
		if domain == d || strings.HasSuffix(domain, "."+d) {
			return true
		}
	}
	return false
}

func (k keepList) size() int { return len(k.addrs) + len(k.domains) }

// loadKeep reads the keep list. Only list items count ("- ", "* " or "+ "),
// each holding one address or one @domain; any other line is prose and is
// passed over. ignored counts the list items that are neither, so a typo
// shows in the log. A missing, oversized or non-plain file is an error, and
// the run stops rather than moving mail the list might have kept.
func loadKeep(path string) (k keepList, ignored int, err error) {
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return k, 0, fmt.Errorf("there is no keep list at %s; make an empty one to keep no sender", path)
		}
		return k, 0, fmt.Errorf("could not read the keep list: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return k, 0, fmt.Errorf("the keep list %s is not a plain file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return k, 0, fmt.Errorf("could not read the keep list: %w", err)
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, maxKeepBytes+1))
	if err != nil {
		return k, 0, fmt.Errorf("could not read the keep list: %w", err)
	}
	if len(body) > maxKeepBytes {
		return k, 0, fmt.Errorf("the keep list is over %d KiB", maxKeepBytes>>10)
	}
	k.addrs = map[string]bool{}
	sc := bufio.NewScanner(strings.NewReader(string(body)))
	sc.Buffer(make([]byte, 0, 4096), maxKeepBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		item, isItem := "", false
		for _, mark := range []string{"- ", "* ", "+ "} {
			if rest, ok := strings.CutPrefix(line, mark); ok {
				item, isItem = strings.ToLower(strings.TrimSpace(rest)), true
				break
			}
		}
		if !isItem {
			continue
		}
		switch {
		case keepDomainRe.MatchString(item):
			k.domains = append(k.domains, item[1:])
		case plainAddrRe.MatchString(item):
			k.addrs[item] = true
		default:
			ignored++
		}
	}
	return k, ignored, sc.Err()
}

type labelState struct {
	// When the labeller first ran: the trial counts from here.
	Since time.Time `json:"since"`
	// The start of the last run whose new-mail pass saw every candidate.
	Last time.Time `json:"last"`
	// Whether the one pass that archives what the trial labelled has finished.
	CaughtUp bool `json:"caught_up"`
	// Message ids already decided, and when.
	Seen map[string]time.Time `json:"seen"`
}

type sentEntry struct {
	wrote bool
	at    time.Time
}

type labeller struct {
	gmail     *gmailClient
	label     string
	account   string
	trialDays int
	keepFile  string
	statePath string
	now       func() time.Time
	log       *slog.Logger
	// ready reports whether the stored token holds gmail.modify.
	ready func() bool
	sent  map[string]sentEntry
}

type labelResult struct {
	Archive                  bool
	Labelled, Archived       int
	Kept, Skipped, Errors    int
	KeepEntries, KeepIgnored int
	Stopped                  string
}

func (l *labeller) loop(ctx context.Context, first, every time.Duration) {
	t := time.NewTimer(first)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if l.ready != nil && !l.ready() {
			l.log.Error("digest labeller: the stored Google token has no gmail.modify, so nothing was labelled; run `gmail-mcp -login` again")
		} else {
			l.run(ctx)
		}
		t.Reset(every)
	}
}

// run is one pass. Like the sweep it logs counts only.
func (l *labeller) run(ctx context.Context) labelResult {
	r := l.label1(ctx)
	mode := "trial: label only"
	if r.Archive {
		mode = "label and archive"
	}
	attrs := []any{"label", l.label, "mode", mode, "labelled", r.Labelled, "archived", r.Archived, "kept", r.Kept, "skipped", r.Skipped, "errors", r.Errors, "keep_list", r.KeepEntries}
	if r.KeepIgnored > 0 {
		l.log.Warn("digest labeller: some list items in the keep list are not an address or an @domain, so they keep nothing", "items", r.KeepIgnored)
	}
	if r.Stopped != "" {
		l.log.Warn("digest labeller stopped early", append(attrs, "reason", r.Stopped)...)
	} else {
		l.log.Info("digest labeller", attrs...)
	}
	return r
}

func (l *labeller) label1(ctx context.Context) labelResult {
	var r labelResult
	now := l.now()
	st := l.loadState()
	if st.Since.IsZero() {
		st.Since = now
	}
	defer func() {
		l.prune(&st, now)
		if err := l.saveState(st); err != nil {
			l.log.Error("digest labeller: could not save its state, so the trial starts again at the next restart", "err", err)
		}
	}()
	r.Archive = !now.Before(st.Since.Add(time.Duration(l.trialDays) * 24 * time.Hour))

	keep, ignored, err := loadKeep(l.keepFile)
	if err != nil {
		r.Stopped = err.Error()
		return r
	}
	r.KeepEntries, r.KeepIgnored = keep.size(), ignored

	labelID, err := userLabelID(ctx, l.gmail, l.label)
	if err != nil {
		r.Errors++
		r.Stopped = stopReason(err, "could not list labels")
		return r
	}
	if labelID == "" {
		r.Stopped = "no label you made has that name"
		return r
	}
	threads := map[string]bool{} // thread id -> the conversation keeps its mail

	// The trial is over: take what it labelled out of the inbox, once.
	if r.Archive && !st.CaughtUp {
		ids, capped, err := l.list(ctx, url.Values{"labelIds": {labelID}, "q": {"in:inbox"}}, nil)
		if err != nil {
			r.Errors++
			r.Stopped = stopReason(err, "the search for what the trial labelled failed")
			return r
		}
		before := r.Errors
		if !l.process(ctx, ids, labelID, keep, threads, true, nil, now, &r) {
			return r
		}
		st.CaughtUp = !capped && r.Errors == before
	}

	after := st.Last.Add(-labelOverlap)
	if st.Last.IsZero() {
		after = now.Add(-labelFirstLookback)
	}
	if oldest := now.Add(-labelMaxLookback); after.Before(oldest) {
		after = oldest
	}
	q := fmt.Sprintf("in:inbox category:promotions -is:starred -is:important after:%d", after.Unix())
	ids, capped, err := l.list(ctx, url.Values{"q": {q}}, st.Seen)
	if err != nil {
		r.Errors++
		r.Stopped = stopReason(err, "the search failed")
		return r
	}
	before := r.Errors
	if !l.process(ctx, ids, labelID, keep, threads, r.Archive, st.Seen, now, &r) {
		return r
	}
	if !capped && r.Errors == before {
		st.Last = now
	}
	return r
}

// process decides each message and labels or archives it. seen, when not
// nil, skips messages already decided and records the new decisions. It
// returns false when the run must stop.
func (l *labeller) process(ctx context.Context, ids []string, labelID string, keep keepList, threads map[string]bool, archive bool, seen map[string]time.Time, now time.Time, r *labelResult) bool {
	streak := 0
	for _, id := range ids {
		if ctx.Err() != nil {
			r.Stopped = "shutting down"
			return false
		}
		if checkID("message id", id) != nil {
			r.Skipped++
			continue
		}
		if seen != nil {
			if _, done := seen[id]; done {
				continue
			}
		}
		v, has, err := l.decide(ctx, id, labelID, keep, threads)
		if err == nil {
			switch v {
			case verdictSkip:
				r.Skipped++
			case verdictKeep:
				r.Kept++
			case verdictMove:
				err = l.move(ctx, id, labelID, !has, archive, r)
			}
		}
		if err == nil {
			if seen != nil {
				seen[id] = now
			}
			streak = 0
			continue
		}
		var api *apiError
		if errors.As(err, &api) && api.Status == http.StatusNotFound {
			r.Skipped++
			continue
		}
		r.Errors++
		streak++
		if fatal(err) || streak >= maxSweepErrors {
			r.Stopped = stopReason(err, fmt.Sprintf("%d calls in a row failed", streak))
			return false
		}
	}
	return true
}

type verdict int

const (
	verdictSkip verdict = iota // not a candidate, or nothing left to do
	verdictKeep                // a candidate that a rule keeps in the inbox
	verdictMove                // label it, and archive it after the trial
)

// decide reads one message and its conversation and applies the rules. has
// says whether it already carries the label.
func (l *labeller) decide(ctx context.Context, id, labelID string, keep keepList, threads map[string]bool) (v verdict, has bool, err error) {
	var m gmailMessage
	q := url.Values{"format": {"metadata"}, "metadataHeaders": {"From", "List-Unsubscribe"}}.Encode()
	if err := l.gmail.call(ctx, http.MethodGet, "/messages/"+id+"?"+q, nil, &m); err != nil {
		return verdictSkip, false, err
	}
	if !slices.Contains(m.LabelIDs, "INBOX") || !slices.Contains(m.LabelIDs, "CATEGORY_PROMOTIONS") || hasAny(m.LabelIDs, labelKeepLabels) {
		return verdictSkip, false, nil
	}
	has = slices.Contains(m.LabelIDs, labelID)
	if strings.TrimSpace(header(m.Payload.Headers, "List-Unsubscribe")) == "" {
		return verdictSkip, has, nil
	}
	from, err := mail.ParseAddress(header(m.Payload.Headers, "From"))
	if err != nil {
		return verdictKeep, has, nil
	}
	addr := strings.ToLower(from.Address)
	if !plainAddrRe.MatchString(addr) || addr == l.account || keep.has(addr) {
		return verdictKeep, has, nil
	}
	if checkID("thread id", m.ThreadID) != nil {
		return verdictKeep, has, nil
	}
	keepThread, seen := threads[m.ThreadID]
	if !seen {
		var t struct {
			Messages []struct {
				LabelIDs []string `json:"labelIds"`
			} `json:"messages"`
		}
		if err := l.gmail.call(ctx, http.MethodGet, "/threads/"+m.ThreadID+"?format=minimal", nil, &t); err != nil {
			return verdictSkip, has, err
		}
		keepThread = len(t.Messages) == 0
		for _, tm := range t.Messages {
			if hasAny(tm.LabelIDs, labelKeepThreadLabels) {
				keepThread = true
				break
			}
		}
		threads[m.ThreadID] = keepThread
	}
	if keepThread {
		return verdictKeep, has, nil
	}
	wrote, err := l.wroteTo(ctx, addr)
	if err != nil {
		return verdictSkip, has, err
	}
	if wrote {
		return verdictKeep, has, nil
	}
	return verdictMove, has, nil
}

// wroteTo reports whether Kyle's sent mail has ever gone to addr, caching the
// answer for a day. addr has passed plainAddrRe, so it cannot change the
// search around it.
func (l *labeller) wroteTo(ctx context.Context, addr string) (bool, error) {
	now := l.now()
	if e, ok := l.sent[addr]; ok && now.Sub(e.at) < sentCacheFor {
		return e.wrote, nil
	}
	q := url.Values{
		"q":          {fmt.Sprintf("in:sent {to:%s cc:%s bcc:%s}", addr, addr, addr)},
		"maxResults": {"1"},
	}
	var list struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	if err := l.gmail.call(ctx, http.MethodGet, "/messages?"+q.Encode(), nil, &list); err != nil {
		return false, err
	}
	if l.sent == nil || len(l.sent) >= maxSentCache {
		l.sent = map[string]sentEntry{}
	}
	wrote := len(list.Messages) > 0
	l.sent[addr] = sentEntry{wrote: wrote, at: now}
	return wrote, nil
}

// move adds the label when the message lacks it and, after the trial, takes
// it out of the inbox, in one call.
func (l *labeller) move(ctx context.Context, id, labelID string, add, archive bool, r *labelResult) error {
	body := struct {
		Add    []string `json:"addLabelIds,omitempty"`
		Remove []string `json:"removeLabelIds,omitempty"`
	}{}
	if add {
		body.Add = []string{labelID}
	}
	if archive {
		body.Remove = []string{"INBOX"}
	}
	if !add && !archive {
		r.Skipped++
		return nil
	}
	if err := l.gmail.call(ctx, http.MethodPost, "/messages/"+id+"/modify", body, &struct{}{}); err != nil {
		return err
	}
	if add {
		r.Labelled++
	}
	if archive {
		r.Archived++
	}
	return nil
}

// list returns up to maxLabelPerPass message ids not in seen, and whether
// there were more. Leaving out what was decided lets a run that follows a
// capped one page past it.
func (l *labeller) list(ctx context.Context, base url.Values, seen map[string]time.Time) ([]string, bool, error) {
	var ids []string
	page := ""
	for pages := 1; ; pages++ {
		q := url.Values{"maxResults": {strconv.Itoa(labelPageSize)}}
		for k, v := range base {
			q[k] = v
		}
		if page != "" {
			q.Set("pageToken", page)
		}
		var list struct {
			Messages []struct {
				ID string `json:"id"`
			} `json:"messages"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := l.gmail.call(ctx, http.MethodGet, "/messages?"+q.Encode(), nil, &list); err != nil {
			return nil, false, err
		}
		for i, m := range list.Messages {
			if _, done := seen[m.ID]; done {
				continue
			}
			if len(ids) == maxLabelPerPass {
				return ids, i < len(list.Messages) || list.NextPageToken != "", nil
			}
			ids = append(ids, m.ID)
		}
		if list.NextPageToken == "" {
			return ids, false, nil
		}
		if len(ids) == maxLabelPerPass || pages == maxLabelPages {
			return ids, true, nil
		}
		page = list.NextPageToken
	}
}

// loadState reads the state file. A missing one is a first run. A damaged one
// is logged and treated as a first run, which restarts the trial: the safe
// way to be wrong.
func (l *labeller) loadState() labelState {
	st := labelState{}
	b, err := os.ReadFile(l.statePath)
	if err == nil {
		err = json.Unmarshal(b, &st)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		l.log.Error("digest labeller: its state file is unreadable, so the trial starts again", "err", err)
		st = labelState{}
	}
	if st.Seen == nil {
		st.Seen = map[string]time.Time{}
	}
	return st
}

func (l *labeller) prune(st *labelState, now time.Time) {
	for id, at := range st.Seen {
		if now.Sub(at) > labelSeenFor || checkID("message id", id) != nil {
			delete(st.Seen, id)
		}
	}
	if len(st.Seen) > maxLabelSeen {
		st.Seen = map[string]time.Time{}
	}
}

func (l *labeller) saveState(st labelState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	dir := filepath.Dir(l.statePath)
	tmp, err := os.CreateTemp(dir, ".labeller-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op once renamed
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), l.statePath)
}
