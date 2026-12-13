package main

// Email through the homelab's mailer (mailer/), plain SMTP on its internal
// network, no TLS and no AUTH: mailer/README.md#trust-boundary says why. The
// same shape as monitoring/mail.go, cut down to one text/plain part.
//
// PRIVATE ADDRESSES ONLY, as there: the message goes in clear, so it is
// refused before a byte is written unless the far end is a loopback or
// private address, which a container on a Docker network always is.
//
// From must be the mailer's MAILER_ACCOUNT, and To on its MAILER_ALLOW_TO (or
// the account itself), or the mailer refuses the message.

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"
)

type smtpMailer struct {
	addr string // mailer:2525
	from string
	to   string
	now  func() time.Time
}

func (m smtpMailer) Send(subject, body string) error {
	msg, err := m.build(subject, body)
	if err != nil {
		return err
	}
	conn, err := (&net.Dialer{Timeout: 30 * time.Second}).Dial("tcp", m.addr)
	if err != nil {
		return fmt.Errorf("smtp dial %s: %w", m.addr, err)
	}
	if tcp, ok := conn.RemoteAddr().(*net.TCPAddr); !ok || !(tcp.IP.IsLoopback() || tcp.IP.IsPrivate()) {
		conn.Close()
		return fmt.Errorf("%s is %s, not a private address: mail goes in clear, so only to the mailer on the NAS", m.addr, conn.RemoteAddr())
	}
	// The mailer answers only once Gmail has, which it gives two minutes.
	_ = conn.SetDeadline(time.Now().Add(3 * time.Minute))
	host, _, _ := net.SplitHostPort(m.addr)
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("smtp greeting: %w", err)
	}
	defer c.Close()
	from, _ := mail.ParseAddress(m.from)
	to, _ := mail.ParseAddress(m.to)
	if err := c.Mail(from.Address); err != nil {
		return fmt.Errorf("smtp MAIL FROM: %w", err)
	}
	if err := c.Rcpt(to.Address); err != nil {
		return fmt.Errorf("smtp RCPT TO: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp DATA: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp end of data: %w", err)
	}
	_ = c.Quit() // accepted at end of DATA; a failed QUIT is not a failed send
	return nil
}

// build makes a 7-bit text/plain message. The subject and body are the
// agent's own words plus gh's and Docker's output, which is ASCII in
// practice; anything else, and every control character but a newline, is
// replaced, so the message is always valid 7bit and no header can be
// injected.
func (m smtpMailer) build(subject, body string) ([]byte, error) {
	for _, a := range []string{m.from, m.to} {
		if _, err := mail.ParseAddress(a); err != nil || strings.ContainsAny(a, "\r\n") {
			return nil, fmt.Errorf("not an email address: %q", a)
		}
	}
	id := make([]byte, 12)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	domain := "homelab.invalid"
	if at := strings.LastIndex(m.from, "@"); at >= 0 {
		domain = strings.Trim(m.from[at+1:], "> ")
	}
	var b strings.Builder
	h := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	h("From", m.from)
	h("To", m.to)
	h("Subject", ascii(subject, false))
	h("Date", m.now().Format(time.RFC1123Z))
	h("Message-ID", "<"+hex.EncodeToString(id)+"@"+domain+">")
	h("MIME-Version", "1.0")
	h("Content-Type", "text/plain; charset=us-ascii")
	h("Content-Transfer-Encoding", "7bit")
	b.WriteString("\r\n")
	for _, line := range strings.Split(ascii(body, true), "\n") {
		// SMTP caps a line at 1000 octets with its CRLF.
		for len(line) > 990 {
			b.WriteString(line[:990] + "\r\n")
			line = line[990:]
		}
		b.WriteString(line + "\r\n")
	}
	return []byte(b.String()), nil
}

// ascii keeps printable ASCII (and newlines, when allowed) and replaces the
// rest with '?'.
func ascii(s string, newlines bool) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' && newlines:
			b.WriteRune(r)
		case r == '\t':
			b.WriteString("  ")
		case r >= 0x20 && r < 0x7f:
			b.WriteRune(r)
		case r == '\r':
		default:
			b.WriteByte('?')
		}
	}
	return b.String()
}
