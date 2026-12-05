package main

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustContain(t *testing.T, s, sub string) {
	t.Helper()
	if !strings.Contains(s, sub) {
		t.Fatalf("missing %q in:\n%s", sub, s)
	}
}

// counts reads the fake under its lock: its handlers ran on other goroutines.
func (g *fakeGoogle) counts() (refreshes int, sent [][]byte) {
	g.with(func(g *fakeGoogle) { refreshes, sent = g.refreshes, append([][]byte(nil), g.sent...) })
	return
}

func newTestSender(t *testing.T, perHour, perDay int) (*gmailSender, *fakeGoogle, *tokenStore) {
	t.Helper()
	g := newFakeGoogle(t)
	store := &tokenStore{path: filepath.Join(t.TempDir(), "google-token.json"), key: testKey(), account: "you@example.com"}
	return newGmailSender(g.oauth(), store, perHour, perDay), g, store
}

func TestSenderNotSignedIn(t *testing.T) {
	s, _, _ := newTestSender(t, 20, 200)
	_, err := s.Send(context.Background(), []byte("x"))
	if !definitelyNotSent(err) || !errors.Is(err, errNoToken) {
		t.Fatalf("Send = %v, want a not-sent errNoToken", err)
	}
	// Not counted: nothing reached Gmail.
	if n := s.hour.count(time.Now()); n != 0 {
		t.Fatalf("%d sends counted", n)
	}
}

func TestSenderCachesTheAccessToken(t *testing.T) {
	s, g, store := newTestSender(t, 20, 200)
	if err := store.Save("rt-1", ""); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		id, err := s.Send(context.Background(), []byte("Subject: hi\r\n\r\nbody"))
		if err != nil || id != "m-1" {
			t.Fatalf("Send = %q, %v", id, err)
		}
	}
	refreshes, sent := g.counts()
	if refreshes != 1 {
		t.Fatalf("%d refreshes for three sends, want 1", refreshes)
	}
	if string(sent[0]) != "Subject: hi\r\n\r\nbody" {
		t.Fatalf("sent %q", sent[0])
	}

	// An expired token is refreshed.
	s.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if _, err := s.Send(context.Background(), []byte("x")); err != nil {
		t.Fatal(err)
	}
	if refreshes, _ := g.counts(); refreshes != 2 {
		t.Fatalf("%d refreshes after expiry, want 2", refreshes)
	}
}

// A refused access token (Google rotated it, or a new login replaced the
// grant) is refreshed and the send tried once more.
func TestSenderRetriesARefusedAccessToken(t *testing.T) {
	s, g, store := newTestSender(t, 20, 200)
	_ = store.Save("rt-1", "")
	if _, err := s.Send(context.Background(), []byte("x")); err != nil {
		t.Fatal(err)
	}
	g.with(func(g *fakeGoogle) { g.accessToken = "at-2" })
	id, err := s.Send(context.Background(), []byte("y"))
	if err != nil || id != "m-1" {
		t.Fatalf("Send after rotation = %q, %v", id, err)
	}
	if refreshes, sent := g.counts(); refreshes != 2 || len(sent) != 2 {
		t.Fatalf("%d refreshes, %d sent", refreshes, len(sent))
	}
}

func TestSenderRevokedGrant(t *testing.T) {
	s, g, store := newTestSender(t, 20, 200)
	_ = store.Save("rt-1", "")
	g.with(func(g *fakeGoogle) { g.invalid = true })
	if _, err := s.Send(context.Background(), []byte("x")); !errors.Is(err, errGoogleRevoked) || !definitelyNotSent(err) {
		t.Fatalf("revoked grant: %v", err)
	}
}

func TestSenderGmailRefusalIsNotSent(t *testing.T) {
	s, g, store := newTestSender(t, 20, 200)
	_ = store.Save("rt-1", "")
	g.with(func(g *fakeGoogle) { g.sendStatus = http.StatusTooManyRequests })
	_, err := s.Send(context.Background(), []byte("x"))
	if !definitelyNotSent(err) {
		t.Fatalf("429: %v", err)
	}
	// Given back: Gmail did not send it.
	if n := s.hour.count(time.Now()); n != 0 {
		t.Fatalf("%d sends counted after a refusal", n)
	}
}

// A 5xx may come after Gmail sent the message, so it is never reported as
// not sent: the brief must not go out twice.
func TestSenderGmailServerErrorIsUnknown(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable} {
		s, g, store := newTestSender(t, 20, 200)
		_ = store.Save("rt-1", "")
		g.with(func(g *fakeGoogle) { g.sendStatus = status })
		if _, err := s.Send(context.Background(), []byte("x")); err == nil || definitelyNotSent(err) {
			t.Fatalf("%d: err = %v, want an unknown outcome", status, err)
		}
	}
}

func TestSenderLimits(t *testing.T) {
	s, _, store := newTestSender(t, 2, 3)
	_ = store.Save("rt-1", "")
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	send := func() error { _, err := s.Send(context.Background(), []byte("x")); return err }

	for i := 0; i < 2; i++ {
		if err := send(); err != nil {
			t.Fatal(err)
		}
	}
	err := send()
	if !definitelyNotSent(err) || !strings.Contains(err.Error(), "MAILER_MAX_PER_HOUR") {
		t.Fatalf("third send in an hour: %v", err)
	}
	now = now.Add(time.Hour)
	if err := send(); err != nil {
		t.Fatalf("an hour later: %v", err)
	}
	now = now.Add(time.Hour)
	err = send()
	if !definitelyNotSent(err) || !strings.Contains(err.Error(), "MAILER_MAX_PER_DAY") {
		t.Fatalf("fourth send in a day: %v", err)
	}
	now = now.Add(23 * time.Hour)
	if err := send(); err != nil {
		t.Fatalf("a day later: %v", err)
	}
}
