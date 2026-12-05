package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/smtp"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSender records what the server hands to Gmail and answers with err.
type fakeSender struct {
	mu   sync.Mutex
	err  error
	sent [][]byte
}

func (f *fakeSender) Send(_ context.Context, raw []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	f.sent = append(f.sent, append([]byte(nil), raw...))
	return "g-1", nil
}

func (f *fakeSender) messages() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]byte(nil), f.sent...)
}

func startServer(t *testing.T, sender Sender, opts ...func(*server)) (addr string, logs *syncBuffer, srv *server) {
	t.Helper()
	cfg := &config{account: acct, allow: map[string]bool{acct: true, "ops@example.com": true}}
	logs = &syncBuffer{}
	srv = newServer(cfg, sender, log.New(logs, "", 0))
	srv.lookupName = func(context.Context, string) string { return "" }
	for _, o := range opts {
		o(srv)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	t.Cleanup(func() {
		ln.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Serve: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("Serve did not return after the listener closed")
		}
	})
	return ln.Addr().String(), logs, srv
}

const weekly = "From: you@example.com\r\nTo: ops@example.com\r\nSubject: weekly\r\n\r\n.leading dot\r\nbody\r\n"

// The way all three callers send: Go's net/smtp with no TLS and no AUTH.
func TestSMTPSendMail(t *testing.T) {
	f := &fakeSender{}
	addr, logs, _ := startServer(t, f)
	if err := smtp.SendMail(addr, nil, "you@example.com", []string{"ops@example.com"}, []byte(weekly)); err != nil {
		t.Fatal(err)
	}
	sent := f.messages()
	if len(sent) != 1 {
		t.Fatalf("%d messages sent", len(sent))
	}
	mustContain(t, string(sent[0]), "To: <ops@example.com>\r\n")
	// Dot-stuffing undone, line endings back to CRLF.
	mustContain(t, string(sent[0]), "\r\n\r\n.leading dot\r\nbody\r\n")
	mustContain(t, logs.String(), "sent to 1 recipient(s)")
	if strings.Contains(logs.String(), "ops@example.com") {
		t.Fatalf("a recipient address reached the log:\n%s", logs)
	}
}

// A client conversation driven line by line, to see each reply.
type client struct {
	t *testing.T
	c *textproto.Conn
}

func dial(t *testing.T, addr string) *client {
	t.Helper()
	c, err := textproto.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	cl := &client{t, c}
	cl.expect("", 220)
	return cl
}

// expect sends line (unless empty) and checks the reply code.
func (cl *client) expect(line string, code int) string {
	cl.t.Helper()
	if line != "" {
		if err := cl.c.PrintfLine("%s", line); err != nil {
			cl.t.Fatal(err)
		}
	}
	got, msg, err := cl.c.ReadResponse(0)
	if got != code {
		cl.t.Fatalf("%q: got %d %q (%v), want %d", line, got, msg, err, code)
	}
	return msg
}

func (cl *client) data(msg string, code int) string {
	cl.t.Helper()
	cl.expect("DATA", 354)
	w := cl.c.DotWriter()
	if _, err := io.WriteString(w, msg); err != nil {
		cl.t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		cl.t.Fatal(err)
	}
	return cl.expect("", code)
}

func TestSMTPReplies(t *testing.T) {
	f := &fakeSender{}
	addr, _, _ := startServer(t, f)
	c := dial(t, addr)
	ehlo := c.expect("EHLO weekly-report", 250)
	for _, want := range []string{"SIZE 4194304", "8BITMIME", "ENHANCEDSTATUSCODES"} {
		mustContain(t, ehlo, want)
	}
	if strings.Contains(ehlo, "STARTTLS") || strings.Contains(ehlo, "AUTH") {
		t.Fatalf("EHLO offers TLS or AUTH:\n%s", ehlo)
	}
	c.expect("STARTTLS", 502)
	c.expect("AUTH PLAIN AGFiYwBkZWY=", 502)
	c.expect("RCPT TO:<ops@example.com>", 503)
	c.expect("DATA", 503)
	c.expect("MAIL FROM:<you@example.com> BODY=8BITMIME SIZE=100", 250)
	c.expect("MAIL FROM:<you@example.com>", 503)
	c.expect("RCPT TO:<OPS@example.com>", 250)
	if msg := c.data(weekly, 250); msg != "2.0.0 OK id=g-1" {
		t.Fatalf("DATA reply %q", msg)
	}
	// The transaction is over; a new one starts clean.
	c.expect("DATA", 503)
	c.expect("RSET", 250)
	c.expect("NOOP", 250)
	c.expect("QUIT", 221)
	if n := len(f.messages()); n != 1 {
		t.Fatalf("%d messages sent", n)
	}
}

func TestSMTPRecipientRefusals(t *testing.T) {
	addr, logs, _ := startServer(t, &fakeSender{})
	c := dial(t, addr)
	c.expect("EHLO x", 250)
	c.expect("MAIL FROM:<you@example.com>", 250)
	c.expect("RCPT TO:<evil@example.net>", 550)
	c.expect("RCPT TO:<OPS@example.com> NOTIFY=NEVER", 555)
	c.expect("RCPT TO:<\"x y\"@example.com>", 501)
	c.expect("RCPT TO:<not an address>", 501)
	c.expect("RCPT TO:<@relay:ops@example.com>", 501)
	c.expect("RCPT TO:<>", 501)
	mustContain(t, logs.String(), "(at example.net)")
	if strings.Contains(logs.String(), "evil@") {
		t.Fatalf("a refused address reached the log:\n%s", logs)
	}
}

func TestSMTPGreetFirst(t *testing.T) {
	addr, _, _ := startServer(t, &fakeSender{})
	c := dial(t, addr)
	c.expect("MAIL FROM:<you@example.com>", 503)
	c.expect("HELO x", 250)
	c.expect("MAIL FROM:<>", 250)
}

func TestSMTPRefusedMessage(t *testing.T) {
	f := &fakeSender{}
	addr, logs, _ := startServer(t, f)
	c := dial(t, addr)
	c.expect("EHLO x", 250)
	c.expect("MAIL FROM:<you@example.com>", 250)
	c.expect("RCPT TO:<ops@example.com>", 250)
	msg := c.data("From: evil@example.net\r\nTo: ops@example.com\r\n\r\nb\r\n", 550)
	mustContain(t, msg, "5.6.0")
	mustContain(t, logs.String(), "refused a message")
	if len(f.messages()) != 0 {
		t.Fatal("a refused message was sent")
	}
}

func TestSMTPTooLarge(t *testing.T) {
	f := &fakeSender{}
	addr, _, _ := startServer(t, f)
	c := dial(t, addr)
	c.expect("EHLO x", 250)
	c.expect("MAIL FROM:<you@example.com> SIZE=99999999", 552)
	c.expect("MAIL FROM:<you@example.com>", 250)
	c.expect("RCPT TO:<ops@example.com>", 250)
	big := "From: you@example.com\r\nTo: ops@example.com\r\n\r\n" + strings.Repeat(strings.Repeat("x", 998)+"\r\n", maxMessageBytes/1000+10)
	c.data(big, 552)
	// The session survives a refusal.
	c.expect("NOOP", 250)
	if len(f.messages()) != 0 {
		t.Fatal("an oversize message was sent")
	}
}

func TestSMTPNotSent(t *testing.T) {
	f := &fakeSender{err: notSent(errors.New("mailer limit reached"))}
	addr, _, _ := startServer(t, f)
	err := smtp.SendMail(addr, nil, "you@example.com", []string{"ops@example.com"}, []byte(weekly))
	var tpErr *textproto.Error
	if !errors.As(err, &tpErr) || tpErr.Code != 451 || !strings.Contains(tpErr.Msg, "mailer limit reached") {
		t.Fatalf("SendMail = %v, want a 451 naming the reason", err)
	}
}

// When Gmail's answer is lost, the caller must not be told either way.
func TestSMTPUnknownOutcomeClosesWithoutReply(t *testing.T) {
	f := &fakeSender{err: errors.New("gmail send: connection reset")}
	addr, logs, _ := startServer(t, f)
	c := dial(t, addr)
	c.expect("EHLO x", 250)
	c.expect("MAIL FROM:<you@example.com>", 250)
	c.expect("RCPT TO:<ops@example.com>", 250)
	c.expect("DATA", 354)
	w := c.c.DotWriter()
	_, _ = io.WriteString(w, weekly)
	_ = w.Close()
	code, msg, err := c.c.ReadResponse(0)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("got %d %q (%v), want the connection closed with no reply", code, msg, err)
	}
	mustContain(t, logs.String(), "OUTCOME UNKNOWN")
}

func TestSMTPLineTooLong(t *testing.T) {
	addr, _, _ := startServer(t, &fakeSender{})
	c := dial(t, addr)
	c.expect("NOOP "+strings.Repeat("x", maxLineBytes), 500)
}

func TestSMTPTooManyErrors(t *testing.T) {
	addr, _, _ := startServer(t, &fakeSender{})
	c := dial(t, addr)
	for i := 0; i < maxBadCommands-1; i++ {
		c.expect("BOGUS", 500)
	}
	if err := c.c.PrintfLine("BOGUS"); err != nil {
		t.Fatal(err)
	}
	code, _, _ := c.c.ReadResponse(0)
	if code != 500 {
		t.Fatalf("tenth bad command: %d", code)
	}
	c.expect("", 421)
}

func TestSMTPCommandTimeout(t *testing.T) {
	addr, _, _ := startServer(t, &fakeSender{}, func(s *server) { s.cmdTimeout = 50 * time.Millisecond })
	c := dial(t, addr)
	// The server hangs up on an idle client.
	if _, _, err := c.c.ReadResponse(0); err == nil {
		t.Fatal("an idle session stayed open")
	}
}

func TestSMTPConnectionLimit(t *testing.T) {
	addr, _, _ := startServer(t, &fakeSender{}, func(s *server) { s.conns = make(chan struct{}, 1) })
	first := dial(t, addr)
	second, err := textproto.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if code, _, _ := second.ReadResponse(0); code != 421 {
		t.Fatalf("second connection got %d, want 421", code)
	}
	first.expect("QUIT", 221)
}

// blockingSender holds each send until release is closed, so a test can stop
// the server while a message is with "Gmail".
type blockingSender struct {
	started chan struct{}
	release chan struct{}
}

func (b *blockingSender) Send(ctx context.Context, _ []byte) (string, error) {
	close(b.started)
	select {
	case <-b.release:
		return "g-slow", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// On shutdown an idle client is told 421 at once, not left to cmdTimeout.
func TestSMTPShutdownWakesIdleSession(t *testing.T) {
	addr, _, srv := startServer(t, &fakeSender{})
	c := dial(t, addr)
	c.expect("EHLO x", 250)
	start := time.Now()
	srv.Shutdown()
	c.expect("", 421)
	if time.Since(start) > 2*time.Second {
		t.Fatalf("idle session took %s to be told", time.Since(start))
	}
}

// A send under way when the mailer stops still gets Gmail's answer.
func TestSMTPShutdownLetsSendFinish(t *testing.T) {
	b := &blockingSender{started: make(chan struct{}), release: make(chan struct{})}
	addr, _, srv := startServer(t, b)
	c := dial(t, addr)
	c.expect("EHLO x", 250)
	c.expect("MAIL FROM:<you@example.com>", 250)
	c.expect("RCPT TO:<ops@example.com>", 250)
	c.expect("DATA", 354)
	w := c.c.DotWriter()
	_, _ = io.WriteString(w, weekly)
	_ = w.Close()
	<-b.started
	srv.Shutdown()
	close(b.release)
	mustContain(t, c.expect("", 250), "id=g-slow")
	// The next transaction is refused, not started.
	c.expect("MAIL FROM:<you@example.com>", 421)
}

// A message that finishes arriving after shutdown is not sent, and the caller
// is told so, so it can send it again later.
func TestSMTPShutdownRefusesNewMessage(t *testing.T) {
	f := &fakeSender{}
	addr, logs, srv := startServer(t, f)
	c := dial(t, addr)
	c.expect("EHLO x", 250)
	c.expect("MAIL FROM:<you@example.com>", 250)
	c.expect("RCPT TO:<ops@example.com>", 250)
	c.expect("DATA", 354)
	srv.Shutdown()
	w := c.c.DotWriter()
	_, _ = io.WriteString(w, weekly)
	_ = w.Close()
	mustContain(t, c.expect("", 451), "shutting down")
	if n := len(f.messages()); n != 0 {
		t.Fatalf("%d messages sent after shutdown", n)
	}
	mustContain(t, logs.String(), "not sent: shutting down")
}

func TestSMTPShutdownRefusesNewConnection(t *testing.T) {
	addr, _, srv := startServer(t, &fakeSender{})
	srv.Shutdown()
	c, err := textproto.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if code, _, _ := c.ReadResponse(0); code != 421 {
		t.Fatalf("got %d, want 421", code)
	}
}

func TestParsePath(t *testing.T) {
	for _, tc := range []struct {
		arg, addr string
		params    int
		ok        bool
	}{
		{"FROM:<a@b.c>", "a@b.c", 0, true},
		{"from: <a@b.c> BODY=8BITMIME", "a@b.c", 1, true},
		{"FROM:<>", "", 0, true},
		{"FROM:a@b.c", "", 0, false},
		{"TO:<a@b.c>", "", 0, false},
		{"FROM:<@x:a@b.c>", "", 0, false},
		{"FROM:<a@b.c", "", 0, false},
	} {
		addr, params, err := parsePath(tc.arg, "FROM:")
		if (err == nil) != tc.ok || addr != tc.addr || len(params) != tc.params {
			t.Errorf("parsePath(%q) = %q, %v, %v", tc.arg, addr, params, err)
		}
	}
}
