package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Sender hands one finished message to Gmail. An interface so the SMTP
// server's tests need no Google.
type Sender interface {
	Send(ctx context.Context, raw []byte) (gmailID string, err error)
}

// gmailSender is the mailer's one use of the grant.
//
// It keeps the access token in memory until a minute before Google says it
// expires, and reads the sealed refresh token from disk only to get a new
// one, so a `login` run while the mailer is up is picked up at the next
// refresh, or at once if Gmail refuses the old access token.
//
// The two limits are the mailer's answer to "what if a caller is compromised,
// or loops". Every caller can only reach the addresses in MAILER_ALLOW_TO, so
// the worst a flood can do is fill those inboxes, and run the account into
// Gmail's own daily sending limit, which stops ALL sending from that account
// for up to a day, including the mail you send by hand. The defaults (20 an
// hour, 200 a day) are far above what the homelab sends (a weekly report, a
// daily brief, the odd alert) and well under Gmail's limit. They are counted
// in memory: a restart forgets them, which a crash loop cannot exploit much
// because each restart is a few seconds of downtime.
type gmailSender struct {
	oauth *googleOAuth
	store *tokenStore
	now   func() time.Time

	mu        sync.Mutex
	access    string
	expires   time.Time
	hour, day *window
}

func newGmailSender(oauth *googleOAuth, store *tokenStore, perHour, perDay int) *gmailSender {
	return &gmailSender{
		oauth: oauth, store: store, now: time.Now,
		hour: &window{span: time.Hour, limit: perHour},
		day:  &window{span: 24 * time.Hour, limit: perDay},
	}
}

func (s *gmailSender) Send(ctx context.Context, raw []byte) (string, error) {
	tok, err := s.accessToken(ctx, false)
	if err != nil {
		return "", notSent(err)
	}
	at, err := s.reserve()
	if err != nil {
		return "", notSent(err)
	}
	id, err := s.oauth.send(ctx, tok, raw)
	if errors.Is(err, errUnauthorized) {
		// Not sent, so one more try with a fresh token cannot send twice.
		if tok, err = s.accessToken(ctx, true); err == nil {
			id, err = s.oauth.send(ctx, tok, raw)
		} else {
			err = notSent(err)
		}
	}
	if err != nil && definitelyNotSent(err) {
		s.release(at)
	}
	return id, err
}

func (s *gmailSender) accessToken(ctx context.Context, fresh bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !fresh && s.access != "" && s.now().Before(s.expires) {
		return s.access, nil
	}
	s.access = ""
	refresh, err := s.store.Load()
	if err != nil {
		return "", err
	}
	t, err := s.oauth.refresh(ctx, refresh)
	if err != nil {
		return "", err
	}
	s.access = t.AccessToken
	s.expires = s.now().Add(time.Duration(t.ExpiresIn)*time.Second - time.Minute)
	return s.access, nil
}

// reserve counts a send against both limits before it is made. A send that
// turns out not to have happened gives its place back.
func (s *gmailSender) reserve() (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for _, w := range []*window{s.hour, s.day} {
		if n := w.count(now); n >= w.limit {
			return time.Time{}, fmt.Errorf("mailer limit reached: %d messages in the last %s (MAILER_MAX_PER_%s)", n, w.label(), w.envSuffix())
		}
	}
	s.hour.add(now)
	s.day.add(now)
	return now, nil
}

func (s *gmailSender) release(at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hour.remove(at)
	s.day.remove(at)
}

// window is a sliding count of send times.
type window struct {
	span  time.Duration
	limit int
	times []time.Time
}

func (w *window) count(now time.Time) int {
	cut := 0
	for cut < len(w.times) && now.Sub(w.times[cut]) >= w.span {
		cut++
	}
	w.times = w.times[cut:]
	return len(w.times)
}

func (w *window) add(t time.Time) { w.times = append(w.times, t) }

func (w *window) remove(t time.Time) {
	for i := len(w.times) - 1; i >= 0; i-- {
		if w.times[i].Equal(t) {
			w.times = append(w.times[:i], w.times[i+1:]...)
			return
		}
	}
}

func (w *window) label() string {
	if w.span == time.Hour {
		return "hour"
	}
	return "day"
}

func (w *window) envSuffix() string {
	if w.span == time.Hour {
		return "HOUR"
	}
	return "DAY"
}
