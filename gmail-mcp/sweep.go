package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The digest sweep: once a day, mail that carries one user label (the
// "Digest" label Kyle's own Gmail filters apply), is older than
// SWEEP_AFTER_DAYS and is not starred goes to the trash. Gmail empties the
// trash itself 30 days later, so a sweep that went wrong can be undone for a
// month from Gmail's Trash.
//
// It is plain code on a timer. No MCP tool on either listener reaches it, no
// model chooses what it trashes, and nothing it reads steers it: which mail
// carries the label is decided by filters Kyle wrote in Gmail. The daily
// brief only reads that label. README.md#the-digest-sweep.
//
// Each candidate the search returns is read again and checked here before it
// is trashed, so a search that returns more than it should (a quirk of
// Gmail's query language, or a label renamed in between) trashes nothing it
// should not.

const (
	sweepFirstDelay = 10 * time.Minute
	sweepEvery      = 24 * time.Hour
	// The most one run trashes. A filter that suddenly labels far more than
	// usual is cleared over several days, not in one go.
	maxSweepPerRun = 500
	sweepPageSize  = 100
	// Consecutive failed calls that end a run early.
	maxSweepErrors = 3

	minSweepAfterDays     = 7
	maxSweepAfterDays     = 365
	defaultSweepAfterDays = 30
)

var sweepLabelRe = regexp.MustCompile(`^[A-Za-z0-9 _/.-]{1,64}$`)

// Gmail's own labels. Gmail addresses user labels by name in search and by id
// in the API, and system label ids are these names, so refusing them by name
// keeps the sweep off the inbox, starred mail and the rest.
var systemLabels = map[string]bool{
	"INBOX": true, "STARRED": true, "IMPORTANT": true, "SENT": true, "DRAFT": true,
	"SPAM": true, "TRASH": true, "UNREAD": true, "CHAT": true,
}

// checkSweepLabel refuses a SWEEP_LABEL that is malformed or names one of
// Gmail's own labels. Blank is fine: no sweep.
func checkSweepLabel(label string) error {
	if label == "" {
		return nil
	}
	if !sweepLabelRe.MatchString(label) {
		return fmt.Errorf("SWEEP_LABEL must be 1 to 64 letters, digits, spaces or _ / . -; got %q", label)
	}
	up := strings.ToUpper(label)
	if systemLabels[up] || strings.HasPrefix(up, "CATEGORY_") {
		return fmt.Errorf("SWEEP_LABEL must be a label you made, not Gmail's own %q", label)
	}
	return nil
}

func parseSweepAfterDays(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultSweepAfterDays, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < minSweepAfterDays || n > maxSweepAfterDays {
		return 0, fmt.Errorf("SWEEP_AFTER_DAYS must be a whole number of days from %d to %d; got %q", minSweepAfterDays, maxSweepAfterDays, raw)
	}
	return n, nil
}

// Labels that mean a message is kept, whatever else it carries.
var keepLabels = []string{"INBOX", "STARRED", "SENT", "DRAFT", "TRASH"}

type sweeper struct {
	gmail     *gmailClient
	label     string
	afterDays int
	now       func() time.Time
	log       *slog.Logger
	// ready reports whether the stored token holds gmail.modify. A run
	// without it would only collect 403s.
	ready func() bool
}

type sweepResult struct {
	Trashed, Skipped, Errors int
	Stopped                  string // why the run ended early; blank when it did not
}

// loop runs the sweep first after first, then every every, until ctx ends.
func (s *sweeper) loop(ctx context.Context, first, every time.Duration) {
	t := time.NewTimer(first)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if s.ready != nil && !s.ready() {
			s.log.Error("digest sweep: the stored Google token has no gmail.modify, so nothing was trashed; run `gmail-mcp -login` again")
		} else {
			s.run(ctx)
		}
		t.Reset(every)
	}
}

func (s *sweeper) query() string {
	return fmt.Sprintf("older_than:%dd -in:inbox -is:starred -in:sent -in:drafts", s.afterDays)
}

// run is one pass. It logs counts only: never a subject, a sender or the
// search.
func (s *sweeper) run(ctx context.Context) sweepResult {
	r := s.sweep(ctx)
	attrs := []any{"label", s.label, "trashed", r.Trashed, "skipped", r.Skipped, "errors", r.Errors}
	if r.Stopped != "" {
		s.log.Warn("digest sweep stopped early", append(attrs, "reason", r.Stopped)...)
	} else {
		s.log.Info("digest sweep", attrs...)
	}
	return r
}

func (s *sweeper) sweep(ctx context.Context) sweepResult {
	var r sweepResult
	labelID, err := s.labelID(ctx)
	if err != nil {
		r.Errors++
		r.Stopped = stopReason(err, "could not list labels")
		return r
	}
	if labelID == "" {
		r.Stopped = "no label you made has that name"
		return r
	}

	ids, err := s.candidates(ctx, labelID)
	if err != nil {
		r.Errors++
		r.Stopped = stopReason(err, "the search failed")
		return r
	}

	cutoff := s.now().Add(-time.Duration(s.afterDays) * 24 * time.Hour)
	streak := 0
	for _, id := range ids {
		if ctx.Err() != nil {
			r.Stopped = "shutting down"
			return r
		}
		if err := checkID("message id", id); err != nil {
			r.Skipped++
			continue
		}
		trash, err := s.check(ctx, id, labelID, cutoff)
		if err == nil && trash {
			err = s.gmail.call(ctx, http.MethodPost, "/messages/"+id+"/trash", nil, &struct{}{})
			if err == nil {
				r.Trashed++
				streak = 0
				continue
			}
		}
		if err == nil {
			r.Skipped++
			streak = 0
			continue
		}
		var api *apiError
		if errors.As(err, &api) && api.Status == http.StatusNotFound {
			// Gone between the search and now.
			r.Skipped++
			continue
		}
		r.Errors++
		streak++
		if fatal(err) || streak >= maxSweepErrors {
			r.Stopped = stopReason(err, fmt.Sprintf("%d calls in a row failed", streak))
			return r
		}
	}
	return r
}

// labelID finds the user label named s.label. A system label of that name,
// or none at all, gives "".
func (s *sweeper) labelID(ctx context.Context) (string, error) {
	var list struct {
		Labels []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"labels"`
	}
	if err := s.gmail.call(ctx, http.MethodGet, "/labels", nil, &list); err != nil {
		return "", err
	}
	for _, l := range list.Labels {
		if l.Name == s.label && l.Type == "user" && idRe.MatchString(l.ID) {
			return l.ID, nil
		}
	}
	return "", nil
}

func (s *sweeper) candidates(ctx context.Context, labelID string) ([]string, error) {
	var ids []string
	page := ""
	for len(ids) < maxSweepPerRun {
		q := url.Values{
			"labelIds":   {labelID},
			"q":          {s.query()},
			"maxResults": {strconv.Itoa(sweepPageSize)},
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
		if err := s.gmail.call(ctx, http.MethodGet, "/messages?"+q.Encode(), nil, &list); err != nil {
			return nil, err
		}
		for _, m := range list.Messages {
			if len(ids) == maxSweepPerRun {
				break
			}
			ids = append(ids, m.ID)
		}
		if list.NextPageToken == "" {
			break
		}
		page = list.NextPageToken
	}
	return ids, nil
}

// check reads one message again and says whether it may go: it carries the
// label, none of the labels that keep a message, and is older than cutoff.
func (s *sweeper) check(ctx context.Context, id, labelID string, cutoff time.Time) (bool, error) {
	var m struct {
		LabelIDs     []string `json:"labelIds"`
		InternalDate string   `json:"internalDate"`
	}
	if err := s.gmail.call(ctx, http.MethodGet, "/messages/"+id+"?format=minimal", nil, &m); err != nil {
		return false, err
	}
	labelled := false
	for _, l := range m.LabelIDs {
		if l == labelID {
			labelled = true
		}
		for _, k := range keepLabels {
			if l == k {
				return false, nil
			}
		}
	}
	if !labelled {
		return false, nil
	}
	ms, err := strconv.ParseInt(m.InternalDate, 10, 64)
	if err != nil || ms <= 0 {
		return false, nil
	}
	return time.UnixMilli(ms).Before(cutoff), nil
}

// fatal is an error no later call in the same run will get past: the token
// is refused, or it lacks the scope.
func fatal(err error) bool {
	var api *apiError
	if errors.As(err, &api) {
		return api.Status == http.StatusUnauthorized || api.Status == http.StatusForbidden
	}
	return errors.Is(err, errGoogleRevoked) || errors.Is(err, errNoToken)
}

func stopReason(err error, fallback string) string {
	var api *apiError
	if errors.As(err, &api) {
		switch api.Status {
		case http.StatusForbidden:
			return "Gmail refused the call (403): the token may lack gmail.modify; run `gmail-mcp -login` again"
		case http.StatusUnauthorized:
			return "Gmail refused the token (401); run `gmail-mcp -login` again"
		}
		return fmt.Sprintf("%s (Gmail answered %d)", fallback, api.Status)
	}
	if errors.Is(err, errGoogleRevoked) || errors.Is(err, errNoToken) {
		return err.Error()
	}
	return fallback
}
