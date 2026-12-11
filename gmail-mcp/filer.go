package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The feedback filer: every 10 minutes, Kyle's replies to the daily brief
// that sit in his inbox get one user label (BRIEF_FEEDBACK_LABEL) and leave
// the inbox. A reply to the brief goes to his own address, so Gmail puts it
// in the inbox as well as in Sent; this files it away. It never trashes:
// the daily brief reads these replies back from Sent each morning, for
// daily-brief's FEEDBACK_DAYS. README.md#the-feedback-filer.
//
// A message is filed only when all of these hold, all read from Gmail's own
// labels and headers:
//   - it carries SENT and INBOX, so Kyle sent it and it is still in the inbox;
//   - it does not have the label yet: one that does was filed before and
//     moved back by Kyle, who wants it there;
//   - its From is this account;
//   - every To, Cc and Bcc address is this account or BRIEF_FEEDBACK_TO;
//   - its subject is a reply to a brief ("Re: Daily brief for Fri 11 Dec: …"),
//     or it went to BRIEF_FEEDBACK_TO.
//
// Like the sweep and the labeller it is plain code on a timer: no MCP tool
// reaches it and no model decides what it files. It keeps no state, because
// its search finds only mail still in the inbox.

const (
	filerFirstDelay = 3 * time.Minute
	filerEvery      = 10 * time.Minute
	// How far back each search looks. Mail Kyle moved back into the inbox
	// by hand after this is left where he put it.
	filerLookbackDays = 7
	// The most one run files; the rest waits for the next run.
	maxFilerPerRun = 50
)

// filerReplyRe is a reply to the brief's subject, "Daily brief for Fri 11
// Dec: <title>", which daily-brief/email.go writes. Its failure notice,
// "Daily brief for Fri 11 Dec did not go out", does not match.
var filerReplyRe = regexp.MustCompile(`(?i)^\s*(?:re\s*:\s*)+daily brief for (?:mon|tue|wed|thu|fri|sat|sun) [0-9]{1,2} (?:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)\s*:`)

// checkFeedbackConfig refuses a feedback label that is malformed, one of
// Gmail's own, or the digest label, which the sweep trashes; and a
// BRIEF_FEEDBACK_TO that is not a plain address other than the account.
func checkFeedbackConfig(label, to, sweepLabel, account string) error {
	if label == "" {
		if to != "" {
			return errors.New("BRIEF_FEEDBACK_TO needs BRIEF_FEEDBACK_LABEL: the label the filer puts feedback in")
		}
		return nil
	}
	if !sweepLabelRe.MatchString(label) {
		return fmt.Errorf("BRIEF_FEEDBACK_LABEL must be 1 to 64 letters, digits, spaces or _ / . -; got %q", label)
	}
	up := strings.ToUpper(label)
	if systemLabels[up] || strings.HasPrefix(up, "CATEGORY_") {
		return fmt.Errorf("BRIEF_FEEDBACK_LABEL must be a label you made, not Gmail's own %q", label)
	}
	if sweepLabel != "" && strings.EqualFold(label, sweepLabel) {
		return errors.New("BRIEF_FEEDBACK_LABEL must not be SWEEP_LABEL, because the sweep trashes that label's old mail")
	}
	if to != "" && (!plainAddrRe.MatchString(to) || to == account) {
		return fmt.Errorf("BRIEF_FEEDBACK_TO must be a plain address other than GMAIL_ACCOUNT, such as you+brief@example.com; got %q", to)
	}
	return nil
}

type filer struct {
	gmail   *gmailClient
	label   string
	account string
	// to is BRIEF_FEEDBACK_TO, lower case; blank for none.
	to  string
	log *slog.Logger
	// ready reports whether the stored token holds gmail.modify.
	ready func() bool
}

type filerResult struct {
	Filed, Skipped, Errors int
	Stopped                string
}

func (f *filer) loop(ctx context.Context, first, every time.Duration) {
	t := time.NewTimer(first)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if f.ready != nil && !f.ready() {
			f.log.Error("feedback filer: the stored Google token has no gmail.modify, so nothing was filed; run `gmail-mcp -login` again")
		} else {
			f.run(ctx)
		}
		t.Reset(every)
	}
}

// run is one pass. It logs counts only, never a subject or an address.
func (f *filer) run(ctx context.Context) filerResult {
	r := f.file(ctx)
	attrs := []any{"label", f.label, "filed", r.Filed, "skipped", r.Skipped, "errors", r.Errors}
	if r.Stopped != "" {
		f.log.Warn("feedback filer stopped early", append(attrs, "reason", r.Stopped)...)
	} else if r.Filed > 0 || r.Errors > 0 {
		f.log.Info("feedback filer", attrs...)
	}
	return r
}

// query finds Kyle's replies to the brief still in the inbox. It only
// narrows the list: each message is checked again in decide.
func (f *filer) query() string {
	match := `subject:"daily brief for"`
	if f.to != "" {
		// f.to has passed plainAddrRe, so it cannot change the search.
		match = fmt.Sprintf(`{subject:"daily brief for" to:%s}`, f.to)
	}
	return fmt.Sprintf("in:inbox in:sent newer_than:%dd %s", filerLookbackDays, match)
}

func (f *filer) file(ctx context.Context) filerResult {
	var r filerResult
	labelID, err := userLabelID(ctx, f.gmail, f.label)
	if err != nil {
		r.Errors++
		r.Stopped = stopReason(err, "could not list labels")
		return r
	}
	if labelID == "" {
		r.Stopped = "no label you made has that name"
		return r
	}
	q := url.Values{"q": {f.query()}, "maxResults": {fmt.Sprint(maxFilerPerRun)}}
	var list struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	if err := f.gmail.call(ctx, http.MethodGet, "/messages?"+q.Encode(), nil, &list); err != nil {
		r.Errors++
		r.Stopped = stopReason(err, "the search failed")
		return r
	}
	streak := 0
	for _, m := range list.Messages {
		if ctx.Err() != nil {
			r.Stopped = "shutting down"
			return r
		}
		if checkID("message id", m.ID) != nil {
			r.Skipped++
			continue
		}
		ok, err := f.decide(ctx, m.ID, labelID)
		if err == nil {
			if !ok {
				r.Skipped++
				streak = 0
				continue
			}
			body := struct {
				Add    []string `json:"addLabelIds"`
				Remove []string `json:"removeLabelIds"`
			}{Add: []string{labelID}, Remove: []string{"INBOX"}}
			if err = f.gmail.call(ctx, http.MethodPost, "/messages/"+m.ID+"/modify", body, &struct{}{}); err == nil {
				r.Filed++
				streak = 0
				continue
			}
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
			return r
		}
	}
	return r
}

// decide reads one message's labels and headers and applies the rules at
// the top of this file. A reply that already has the label was filed before
// and moved back to the inbox by the reader, so it is left there.
func (f *filer) decide(ctx context.Context, id, labelID string) (bool, error) {
	var m gmailMessage
	q := url.Values{"format": {"metadata"}, "metadataHeaders": {"From", "To", "Cc", "Bcc", "Subject"}}.Encode()
	if err := f.gmail.call(ctx, http.MethodGet, "/messages/"+id+"?"+q, nil, &m); err != nil {
		return false, err
	}
	if slices.Contains(m.LabelIDs, labelID) {
		return false, nil
	}
	if !slices.Contains(m.LabelIDs, "SENT") || !slices.Contains(m.LabelIDs, "INBOX") || hasAny(m.LabelIDs, []string{"TRASH", "SPAM", "DRAFT"}) {
		return false, nil
	}
	from, err := mail.ParseAddress(header(m.Payload.Headers, "From"))
	if err != nil || !strings.EqualFold(from.Address, f.account) {
		return false, nil
	}
	toPlus, recipients := false, 0
	for _, name := range []string{"To", "Cc", "Bcc"} {
		raw := strings.TrimSpace(header(m.Payload.Headers, name))
		if raw == "" {
			continue
		}
		addrs, err := mail.ParseAddressList(raw)
		if err != nil {
			return false, nil
		}
		for _, a := range addrs {
			addr := strings.ToLower(a.Address)
			switch {
			case addr == f.account:
			case f.to != "" && addr == f.to:
				toPlus = true
			default:
				return false, nil
			}
			recipients++
		}
	}
	if recipients == 0 {
		return false, nil
	}
	if !toPlus && !filerReplyRe.MatchString(header(m.Payload.Headers, "Subject")) {
		return false, nil
	}
	return true, nil
}
