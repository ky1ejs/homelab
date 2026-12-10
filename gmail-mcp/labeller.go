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
	"syscall"
	"time"
)

// The digest labeller: every 10 minutes, inbox mail that Gmail filed under
// Promotions and that carries a List-Unsubscribe header gets the digest label
// (SWEEP_LABEL), so nobody has to write a Gmail filter per sender. For the
// first LABELLER_TRIAL_DAYS (default 7) it only labels, so Kyle can check what
// it picks; after that it also takes the mail out of the inbox, starting with
// what the trial labelled.
//
// Mail stays in the inbox when it is starred, when any message in its
// conversation is one Kyle sent, drafted or starred, when Kyle has ever sent
// mail to its sender, or when its sender is on the keep list: a note Kyle
// edits in Obsidian, mounted read-only (KEEP_FILE). Mail the labeller
// labelled that a rule now keeps has the label taken off again, so the sweep
// never trashes it.
//
// The always list, Always.md beside Keep.md, names senders whose inbox mail
// goes to the label whatever Gmail category it is in and whether or not it
// has an unsubscribe header: newsletters Gmail files under Updates, such as
// LinkedIn's. It is optional. The keep rules still win over it: a sender on
// both lists, starred mail, a conversation Kyle sent, drafted or starred a
// message in, and Kyle's own address stay in the inbox. The one rule it beats
// is "Kyle has sent mail to this sender", which is a guess; the list is his
// own word.
//
// Gmail's Important marker keeps nothing. Gmail guesses it, and it marked
// about 140 of Kyle's Promotions threads in three weeks Important, food
// delivery deals among them, so mail he wants kept goes on the keep list.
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

	// The note beside Keep.md that names the always list.
	alwaysName = "Always.md"
	// Senders per always-list search, so no one query grows past what Gmail
	// takes.
	alwaysPerQuery = 20
)

// Labels that keep a message where it is. A message must also be in INBOX,
// and in CATEGORY_PROMOTIONS unless its sender is on the always list, to be
// a candidate at all.
// IMPORTANT is left out on purpose: see the comment at the top of this file.
var labelKeepLabels = []string{"STARRED", "SENT", "DRAFT", "TRASH", "SPAM"}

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

// loadKeep reads the keep list. Its folder is the only part of the vault this
// container can see, so it must hold nothing else but the always list: a
// note or attachment that Obsidian or Sync puts beside Keep.md after the
// deploy stops the run, as preflight would have stopped the deploy. A
// missing keep list is an error, and the run stops rather than moving mail
// the list might have kept.
func loadKeep(path string) (k keepList, ignored int, err error) {
	if err := checkKeepFolder(path); err != nil {
		return k, 0, err
	}
	return loadSenders(path, "keep list", false)
}

// loadAlways reads the always list, which may be missing: then it names no
// sender. It sits in the keep list's folder, which loadKeep has checked.
func loadAlways(path string) (keepList, int, error) {
	return loadSenders(path, "always list", true)
}

// checkKeepFolder refuses a folder that holds anything but Keep.md, the
// always list and the Finder's .DS_Store.
func checkKeepFolder(path string) error {
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("could not read the keep list's folder: %w", err)
	}
	for _, e := range entries {
		// A folder under an allowed name would put everything in it in
		// reach of this container.
		if e.IsDir() {
			return fmt.Errorf("the keep list's folder holds a folder, %q; move it out, because this container can read everything in that folder", e.Name())
		}
		if e.Name() != filepath.Base(path) && e.Name() != alwaysName && e.Name() != ".DS_Store" {
			return fmt.Errorf("the keep list's folder holds %q as well as %s; move it out, because this container can read everything in that folder", e.Name(), filepath.Base(path))
		}
	}
	return nil
}

// loadSenders reads a list of senders. Only list items count ("- ", "* " or
// "+ "), each holding one address or one @domain; any other line is prose and
// is passed over. ignored counts the list items that are neither, so a typo
// shows in the log. A missing file is an error unless optional; an oversized
// or non-plain file always is.
func loadSenders(path, what string, optional bool) (k keepList, ignored int, err error) {
	k.addrs = map[string]bool{}
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if optional {
				return k, 0, nil
			}
			return k, 0, fmt.Errorf("there is no %s at %s; make an empty one to keep no sender", what, path)
		}
		return k, 0, fmt.Errorf("could not read the %s: %w", what, err)
	}
	if !fi.Mode().IsRegular() {
		return k, 0, fmt.Errorf("the %s %s is not a plain file", what, path)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
		return k, 0, fmt.Errorf("the %s %s has other hard links, so a file elsewhere could change it", what, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return k, 0, fmt.Errorf("could not read the %s: %w", what, err)
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, maxKeepBytes+1))
	if err != nil {
		return k, 0, fmt.Errorf("could not read the %s: %w", what, err)
	}
	if len(body) > maxKeepBytes {
		return k, 0, fmt.Errorf("the %s is over %d KiB", what, maxKeepBytes>>10)
	}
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

// queries returns the from: terms that find this list's senders, in groups
// of alwaysPerQuery, sorted so a run's searches are the same each time.
// Every entry has passed plainAddrRe or keepDomainRe, so none can change the
// search around it. A domain is searched as from:domain, which Gmail also
// matches inside longer addresses; decide checks each message itself.
func (k keepList) queries() []string {
	terms := make([]string, 0, k.size())
	for a := range k.addrs {
		terms = append(terms, "from:"+a)
	}
	for _, d := range k.domains {
		terms = append(terms, "from:"+d)
	}
	slices.Sort(terms)
	terms = slices.Compact(terms)
	var out []string
	for len(terms) > 0 {
		n := min(alwaysPerQuery, len(terms))
		out = append(out, "{"+strings.Join(terms[:n], " ")+"}")
		terms = terms[n:]
	}
	return out
}

type labelState struct {
	// When the labeller first searched the inbox: the trial counts from here.
	// It stays zero while runs stop before that, such as with no keep list or
	// no label, so those days don't use up the trial.
	Since time.Time `json:"since"`
	// The start of the last run whose new-mail pass saw every candidate.
	Last time.Time `json:"last"`
	// Whether the one pass that archives what the trial labelled has finished.
	CaughtUp bool `json:"caught_up"`
	// Message ids already decided, and when.
	Seen map[string]time.Time `json:"seen"`
	// Message ids the labeller labelled itself, so that a rule that keeps one
	// later (a sender added to the keep list) can take the label off again.
	Labelled map[string]time.Time `json:"labelled"`
	// The part of Labelled that the always list moved, so that mail from a
	// sender taken off that list can lose the label again, and a promotion
	// that later leaves Promotions keeps it.
	ByAlways map[string]time.Time `json:"by_always"`
	// Message ids the catch-up has decided, so a catch-up that takes several
	// runs pages past them. Emptied once it finishes.
	CatchUp map[string]time.Time `json:"catch_up"`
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
	// state is read from statePath once and kept between runs, so a save
	// that fails costs only what a restart would forget.
	state *labelState
}

type labelResult struct {
	Archive                      bool
	Labelled, Archived           int
	Unlabelled                   int
	Kept, Skipped, Errors        int
	KeepEntries, KeepIgnored     int
	AlwaysEntries, AlwaysIgnored int
	Stopped                      string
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
	attrs := []any{"label", l.label, "mode", mode, "labelled", r.Labelled, "archived", r.Archived, "unlabelled", r.Unlabelled, "kept", r.Kept, "skipped", r.Skipped, "errors", r.Errors, "keep_list", r.KeepEntries, "always_list", r.AlwaysEntries}
	if r.KeepIgnored > 0 {
		l.log.Warn("digest labeller: some list items in the keep list are not an address or an @domain, so they keep nothing", "items", r.KeepIgnored)
	}
	if r.AlwaysIgnored > 0 {
		l.log.Warn("digest labeller: some list items in the always list are not an address or an @domain, so they move nothing", "items", r.AlwaysIgnored)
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
	if l.state == nil {
		loaded := l.loadState()
		l.state = &loaded
	}
	st := l.state
	clampState(st, now)
	defer func() {
		l.prune(st, now)
		if err := l.saveState(*st); err != nil {
			l.log.Error("digest labeller: could not save its state; it carries on from memory, but a restart forgets what it decided and starts the trial again", "err", err)
		}
	}()
	r.Archive = l.trialDays == 0 || (!st.Since.IsZero() && !now.Before(st.Since.Add(time.Duration(l.trialDays)*24*time.Hour)))
	if !r.Archive {
		// A trial again (LABELLER_TRIAL_DAYS raised): its mail needs its own
		// catch-up when it ends.
		st.CaughtUp = false
		clear(st.CatchUp)
	}

	keep, ignored, err := loadKeep(l.keepFile)
	if err != nil {
		r.Stopped = err.Error()
		return r
	}
	r.KeepEntries, r.KeepIgnored = keep.size(), ignored
	always, ignored, err := loadAlways(filepath.Join(filepath.Dir(l.keepFile), alwaysName))
	if err != nil {
		r.Stopped = err.Error()
		return r
	}
	r.AlwaysEntries, r.AlwaysIgnored = always.size(), ignored
	lists := senderLists{keep: keep, always: always}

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
		ids, capped, err := l.list(ctx, url.Values{"labelIds": {labelID}, "q": {"in:inbox"}}, st.CatchUp)
		if err != nil {
			r.Errors++
			r.Stopped = stopReason(err, "the search for what the trial labelled failed")
			return r
		}
		before := r.Errors
		if !l.process(ctx, ids, labelID, lists, threads, true, st.CatchUp, labelMarks{st.Labelled, st.ByAlways}, now, &r) {
			return r
		}
		if !capped && r.Errors == before {
			st.CaughtUp = true
			clear(st.CatchUp)
		}
	}

	after := st.Last.Add(-labelOverlap)
	if st.Last.IsZero() {
		after = now.Add(-labelFirstLookback)
	}
	if oldest := now.Add(-labelMaxLookback); after.Before(oldest) {
		after = oldest
	}
	// Promotions first, then one search per group of always-list senders,
	// from any category. A message both find is decided once: the first pass
	// puts it in st.Seen, and list leaves out what is there.
	searches := []string{fmt.Sprintf("in:inbox category:promotions -is:starred after:%d", after.Unix())}
	for _, from := range always.queries() {
		searches = append(searches, fmt.Sprintf("in:inbox -is:starred after:%d %s", after.Unix(), from))
	}
	before := r.Errors
	complete := true
	for i, q := range searches {
		ids, capped, err := l.list(ctx, url.Values{"q": {q}}, st.Seen)
		if err != nil {
			r.Errors++
			r.Stopped = stopReason(err, "the search failed")
			return r
		}
		if i == 0 && st.Since.IsZero() {
			st.Since = now
		}
		if !l.process(ctx, ids, labelID, lists, threads, r.Archive, st.Seen, labelMarks{st.Labelled, st.ByAlways}, now, &r) {
			return r
		}
		complete = complete && !capped
	}
	if complete && r.Errors == before {
		st.Last = now
	}
	return r
}

// labelMarks are the state's records of what this labeller labelled: all of
// it, and the part the always list moved.
type labelMarks struct {
	all, byAlways map[string]time.Time
}

// senderLists are the two notes in the keep folder.
type senderLists struct {
	keep, always keepList
}

// process decides each message and labels or archives it. seen skips messages
// already decided and records the new decisions. labelled records what this
// labeller labelled, so a message it labelled that a rule now keeps has the
// label taken off. It returns false when the run must stop.
func (l *labeller) process(ctx context.Context, ids []string, labelID string, lists senderLists, threads map[string]bool, archive bool, seen map[string]time.Time, labelled labelMarks, now time.Time, r *labelResult) bool {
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
		if _, done := seen[id]; done {
			continue
		}
		v, has, err := l.decide(ctx, id, labelID, lists, threads)
		if err == nil {
			switch v {
			case verdictSkip:
				r.Skipped++
			case verdictKeep:
				r.Kept++
				if _, mine := labelled.all[id]; mine && has {
					if err = l.unlabel(ctx, id, labelID); err == nil {
						r.Unlabelled++
						delete(labelled.all, id)
						delete(labelled.byAlways, id)
					}
				}
			case verdictLapsed:
				// Only what the always list moved loses the label: a
				// promotion Kyle moved out of Promotions keeps it, as
				// before the always list.
				if _, mine := labelled.byAlways[id]; !mine || !has {
					r.Skipped++
					break
				}
				r.Kept++
				if err = l.unlabel(ctx, id, labelID); err == nil {
					r.Unlabelled++
					delete(labelled.all, id)
					delete(labelled.byAlways, id)
				}
			case verdictMove, verdictMoveAlways:
				if err = l.move(ctx, id, labelID, !has, archive, r); err == nil && !has {
					labelled.all[id] = now
					if v == verdictMoveAlways {
						labelled.byAlways[id] = now
					}
				}
			}
		}
		if err == nil {
			seen[id] = now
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
	verdictSkip       verdict = iota // not a candidate, or nothing left to do
	verdictKeep                      // a candidate that a rule keeps in the inbox
	verdictMove                      // label it, and archive it after the trial
	verdictMoveAlways                // the same, because its sender is on the always list
	verdictLapsed                    // has the label but is no longer a candidate
)

// decide reads one message and its conversation and applies the rules. has
// says whether it already carries the label.
//
// A candidate is inbox mail that is either in Promotions with an unsubscribe
// header, or from a sender on the always list in any category. The keep
// rules then apply to both, in this order: Kyle's own address, the keep list,
// a conversation he sent, drafted or starred a message in. Only Promotions
// mail is also kept when he has ever sent mail to its sender; the always list
// is his own word and beats that guess.
func (l *labeller) decide(ctx context.Context, id, labelID string, lists senderLists, threads map[string]bool) (v verdict, has bool, err error) {
	var m gmailMessage
	q := url.Values{"format": {"metadata"}, "metadataHeaders": {"From", "List-Unsubscribe"}}.Encode()
	if err := l.gmail.call(ctx, http.MethodGet, "/messages/"+id+"?"+q, nil, &m); err != nil {
		return verdictSkip, false, err
	}
	if !slices.Contains(m.LabelIDs, "INBOX") || hasAny(m.LabelIDs, labelKeepLabels) {
		return verdictSkip, false, nil
	}
	has = slices.Contains(m.LabelIDs, labelID)
	addr, plain := "", false
	if from, err := mail.ParseAddress(header(m.Payload.Headers, "From")); err == nil {
		addr = strings.ToLower(from.Address)
		plain = plainAddrRe.MatchString(addr)
	}
	always := plain && lists.always.has(addr)
	if !always {
		if !slices.Contains(m.LabelIDs, "CATEGORY_PROMOTIONS") || strings.TrimSpace(header(m.Payload.Headers, "List-Unsubscribe")) == "" {
			// Not a candidate. With the label, process takes it off only if
			// the always list put it there and the sender has left the list.
			if has {
				return verdictLapsed, has, nil
			}
			return verdictSkip, has, nil
		}
		if !plain {
			return verdictKeep, has, nil
		}
	}
	if addr == l.account || lists.keep.has(addr) {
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
	if always {
		return verdictMoveAlways, has, nil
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

// unlabel takes the label off a message that a rule now keeps.
func (l *labeller) unlabel(ctx context.Context, id, labelID string) error {
	body := struct {
		Remove []string `json:"removeLabelIds"`
	}{[]string{labelID}}
	return l.gmail.call(ctx, http.MethodPost, "/messages/"+id+"/modify", body, &struct{}{})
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
	for _, m := range []*map[string]time.Time{&st.Seen, &st.Labelled, &st.ByAlways, &st.CatchUp} {
		if *m == nil {
			*m = map[string]time.Time{}
		}
	}
	return st
}

// clampState undoes times later than now, which a host clock that ran ahead
// leaves behind. A window that starts in the future would search for nothing
// and then move past the mail it missed.
func clampState(st *labelState, now time.Time) {
	if st.Last.After(now) {
		st.Last = time.Time{}
	}
	if st.Since.After(now) {
		st.Since = now
	}
	for _, m := range []map[string]time.Time{st.Seen, st.Labelled, st.ByAlways, st.CatchUp} {
		for id, at := range m {
			if at.After(now) {
				m[id] = now
			}
		}
	}
}

func (l *labeller) prune(st *labelState, now time.Time) {
	// What the labeller labelled matters until the trial's catch-up has run,
	// and for as long as the overlap might list it again after that.
	labelledFor := time.Duration(l.trialDays)*24*time.Hour + labelSeenFor
	for m, keepFor := range map[*map[string]time.Time]time.Duration{&st.Seen: labelSeenFor, &st.Labelled: labelledFor, &st.ByAlways: labelledFor} {
		for id, at := range *m {
			if now.Sub(at) > keepFor || checkID("message id", id) != nil {
				delete(*m, id)
			}
		}
		dropOldest(*m, maxLabelSeen)
	}
	dropOldest(st.CatchUp, maxLabelSeen)
}

// dropOldest trims m to max entries, oldest first, so a full map forgets the
// least useful decisions rather than all of them.
func dropOldest(m map[string]time.Time, max int) {
	if len(m) <= max {
		return
	}
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int { return m[a].Compare(m[b]) })
	for _, id := range ids[:len(m)-max] {
		delete(m, id)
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
