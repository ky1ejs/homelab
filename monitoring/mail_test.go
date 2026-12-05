package main

import (
	"bufio"
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func testMail() mailConfig {
	return mailConfig{Host: "127.0.0.1", Port: "2525", From: "NAS <nas@example.com>", To: []string{"me@example.com"}}
}

func TestBuildMessage(t *testing.T) {
	msg, err := buildMessage(testMail(), email{Subject: "[homelab] weekly: all clear", Text: "line one\nline two\n"}, time.Date(2026, 11, 2, 8, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	s := string(msg)
	for _, want := range []string{
		"From: NAS <nas@example.com>\r\n",
		"To: me@example.com\r\n",
		"Subject: [homelab] weekly: all clear\r\n",
		"Content-Type: text/plain; charset=us-ascii\r\n",
		"@example.com>\r\n",
		"\r\n\r\nline one\r\nline two\r\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	if strings.Contains(strings.ReplaceAll(s, "\r\n", ""), "\n") {
		t.Error("bare LF left in message")
	}
}

// With an HTML part the message is multipart/alternative, text first, and
// parses back into the two bodies it was built from.
func TestBuildMessageMultipart(t *testing.T) {
	m := email{Subject: "s", Text: "plain\n", HTML: "<p>html</p>\n"}
	raw, err := buildMessage(testMail(), m, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	mt, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/alternative" {
		t.Fatalf("content type %q: %v", msg.Header.Get("Content-Type"), err)
	}
	r := multipart.NewReader(msg.Body, params["boundary"])
	// The CRLF before each boundary belongs to the boundary (RFC 2046).
	for _, want := range []struct{ typ, body string }{{"text/plain", "plain"}, {"text/html", "<p>html</p>"}} {
		p, err := r.NextPart()
		if err != nil {
			t.Fatalf("part %s: %v", want.typ, err)
		}
		if got := p.Header.Get("Content-Type"); got != want.typ+"; charset=us-ascii" {
			t.Errorf("part content type %q, want %s", got, want.typ)
		}
		body, _ := io.ReadAll(p)
		if string(body) != want.body {
			t.Errorf("%s body %q, want %q", want.typ, body, want.body)
		}
	}
	if _, err := r.NextPart(); err != io.EOF {
		t.Errorf("want exactly two parts, got more: %v", err)
	}
}

func TestBuildMessageRefusesHeaderInjection(t *testing.T) {
	c := testMail()
	if _, err := buildMessage(c, email{Subject: "hi\r\nBcc: x@evil.example"}, time.Now()); err == nil {
		t.Error("newline in subject accepted")
	}
	c.To = []string{"me@example.com\nBcc: x@evil.example"}
	if _, err := buildMessage(c, email{Subject: "hi"}, time.Now()); err == nil {
		t.Error("newline in recipient accepted")
	}
}

func TestValidate(t *testing.T) {
	if err := testMail().validate(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []mailConfig{
		{Port: "587", From: "a@b.c", To: []string{"d@e.f"}},
		{Host: "h", Port: "587", To: []string{"d@e.f"}},
		{Host: "h", Port: "587", From: "a@b.c"},
		{Host: "h", Port: "587", From: "a@b.c", To: []string{"not an address"}},
	} {
		if err := c.validate(); err == nil {
			t.Errorf("%+v: want an error", c)
		}
	}
}

// The mailer is spoken to as it expects: no STARTTLS and no AUTH, even when a
// server offers both, and the message whole.
func TestSendsPlainToTheMailer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	seen := make(chan []string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		var lines []string
		r := bufio.NewReader(conn)
		conn.Write([]byte("220 fake ESMTP\r\n"))
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				break
			}
			lines = append(lines, strings.TrimSpace(line))
			switch {
			case inData:
				if line == ".\r\n" {
					inData = false
					conn.Write([]byte("250 2.0.0 OK id=g-1\r\n"))
				}
			case strings.HasPrefix(line, "EHLO"):
				conn.Write([]byte("250-fake\r\n250-STARTTLS\r\n250 AUTH PLAIN\r\n"))
			case strings.HasPrefix(line, "DATA"):
				inData = true
				conn.Write([]byte("354 go on\r\n"))
			case strings.HasPrefix(line, "QUIT"):
				conn.Write([]byte("221 bye\r\n"))
				seen <- lines
				return
			default:
				conn.Write([]byte("250 ok\r\n"))
			}
		}
		seen <- lines
	}()

	c := testMail()
	_, c.Port, _ = net.SplitHostPort(ln.Addr().String())
	if err := sendMail(c, []byte("Subject: weekly\r\n\r\nthe report\r\n")); err != nil {
		t.Fatal(err)
	}
	lines := <-seen
	got := strings.Join(lines, "\n")
	for _, l := range lines {
		if strings.HasPrefix(l, "STARTTLS") || strings.HasPrefix(l, "AUTH") {
			t.Errorf("client sent %q to the mailer", l)
		}
	}
	for _, want := range []string{"MAIL FROM:<nas@example.com>", "RCPT TO:<me@example.com>", "the report"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

// A refusal from the mailer (here, "not sent") is a failed send.
func TestMailerRefusalIsAFailedSend(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		r := bufio.NewReader(conn)
		conn.Write([]byte("220 fake ESMTP\r\n"))
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "EHLO"):
				conn.Write([]byte("250 fake\r\n"))
			case strings.HasPrefix(line, "RCPT"):
				conn.Write([]byte("550 5.7.1 not on this mailer's recipient list\r\n"))
			default:
				conn.Write([]byte("250 ok\r\n"))
			}
		}
	}()
	c := testMail()
	_, c.Port, _ = net.SplitHostPort(ln.Addr().String())
	err = sendMail(c, []byte("Subject: weekly\r\n\r\nthe report\r\n"))
	if err == nil || !strings.Contains(err.Error(), "recipient list") {
		t.Fatalf("want the mailer's refusal, got %v", err)
	}
}

func TestPrivateAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:2525":    true,
		"172.31.91.3:2525":  true,
		"10.0.0.5:2525":     true,
		"192.168.40.2:2525": true,
		"[::1]:2525":        true,
		"[fd00::1]:2525":    true,
		"142.250.0.1:587":   false,
		"8.8.8.8:25":        false,
		"[2001:db8::1]:25":  false,
	} {
		a, err := net.ResolveTCPAddr("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		if got := privateAddr(a); got != want {
			t.Errorf("privateAddr(%s) = %v, want %v", addr, got, want)
		}
	}
}
