package main

import (
	"context"
	"io"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// fakeRelay accepts one connection on loopback and runs the SMTP dialogue up
// to the end of DATA, then answers it with end. It records the envelope and
// the message as the relay would see them, dot-unstuffed.
type fakeRelay struct {
	addr       string
	got        chan relayCapture
	rcptAnswer string // default 250
}

type relayCapture struct {
	from, to, body string
}

// end answers the end of DATA. It returns false to close the connection
// without a word, as the relay does when Gmail's answer was lost.
func startFakeRelay(t *testing.T, end func(tp *textproto.Conn) bool) *fakeRelay {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	r := &fakeRelay{addr: ln.Addr().String(), got: make(chan relayCapture, 1)}
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		tp := textproto.NewConn(conn)
		var c relayCapture
		tp.PrintfLine("220 fake ESMTP")
		for {
			line, err := tp.ReadLine()
			if err != nil {
				return
			}
			verb, arg, _ := strings.Cut(line, " ")
			switch strings.ToUpper(verb) {
			case "EHLO":
				tp.PrintfLine("250-fake\r\n250 8BITMIME")
			case "MAIL":
				c.from = arg
				tp.PrintfLine("250 2.1.0 OK")
			case "RCPT":
				c.to = arg
				if r.rcptAnswer != "" {
					tp.PrintfLine("%s", r.rcptAnswer)
					continue
				}
				tp.PrintfLine("250 2.1.5 OK")
			case "DATA":
				tp.PrintfLine("354 go ahead")
				b, err := io.ReadAll(tp.DotReader())
				if err != nil {
					return
				}
				c.body = string(b)
				r.got <- c
				if !end(tp) {
					return
				}
			case "QUIT":
				tp.PrintfLine("221 bye")
				return
			default:
				tp.PrintfLine("500 what")
			}
		}
	}()
	return r
}

func (r *fakeRelay) mailer() *relayMailer {
	return newRelayMailer(r.addr, "you@example.com", "ops@example.com")
}

func reply(line string) func(*textproto.Conn) bool {
	return func(tp *textproto.Conn) bool { tp.PrintfLine("%s", line); return true }
}

const relayTestMsg = "From: you@example.com\nTo: ops@example.com\nSubject: hi\n\nline one\n.starts with a dot\n"

func TestRelaySends(t *testing.T) {
	r := startFakeRelay(t, reply("250 2.0.0 OK id=18c0ffee"))
	id, err := r.mailer().Send(context.Background(), []byte(relayTestMsg))
	if err != nil || id != "18c0ffee" {
		t.Fatalf("Send = %q, %v", id, err)
	}
	c := <-r.got
	if c.from != "FROM:<you@example.com>" || c.to != "TO:<ops@example.com>" {
		t.Fatalf("envelope %q %q", c.from, c.to)
	}
	// textproto unstuffs the dot and hands the lines back with \n.
	if c.body != relayTestMsg {
		t.Fatalf("body %q", c.body)
	}
}

// Every refusal the relay can send is a message it did not send, so publish
// may try again.
func TestRelayRefusalsAreNotSent(t *testing.T) {
	for _, line := range []string{
		"451 4.3.0 not sent: not signed in",
		"550 5.7.1 refused: From must be RELAY_ACCOUNT",
		"552 5.3.4 message too big",
	} {
		r := startFakeRelay(t, reply(line))
		_, err := r.mailer().Send(context.Background(), []byte(relayTestMsg))
		if err == nil || !definitelyNotSent(err) {
			t.Errorf("%q: err = %v, want not sent", line, err)
		}
	}
}

func TestRelayRecipientRefusedIsNotSent(t *testing.T) {
	r := startFakeRelay(t, reply("250 2.0.0 OK id=x"))
	r.rcptAnswer = "550 5.7.1 not on this relay's recipient list"
	_, err := r.mailer().Send(context.Background(), []byte(relayTestMsg))
	if err == nil || !definitelyNotSent(err) {
		t.Fatalf("err = %v, want not sent", err)
	}
}

// THE TEST THAT MATTERS: the relay closes without a reply when Gmail's answer
// was lost. That must come back as an unknown outcome, or publish would send
// the brief a second time.
func TestRelayNoAnswerIsUnknown(t *testing.T) {
	r := startFakeRelay(t, func(*textproto.Conn) bool { return false })
	_, err := r.mailer().Send(context.Background(), []byte(relayTestMsg))
	if err == nil || definitelyNotSent(err) {
		t.Fatalf("err = %v, want an unknown outcome", err)
	}
}

func TestRelaySilentPastTheDeadlineIsUnknown(t *testing.T) {
	r := startFakeRelay(t, func(*textproto.Conn) bool { time.Sleep(2 * time.Second); return false })
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := r.mailer().Send(ctx, []byte(relayTestMsg))
	if err == nil || definitelyNotSent(err) {
		t.Fatalf("err = %v, want an unknown outcome", err)
	}
	if time.Since(start) > 1500*time.Millisecond {
		t.Fatalf("Send took %s, past its deadline", time.Since(start))
	}
}

func TestRelayUnreachableIsNotSent(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	_, err = newRelayMailer(addr, "you@example.com", "ops@example.com").Send(context.Background(), []byte(relayTestMsg))
	if err == nil || !definitelyNotSent(err) {
		t.Fatalf("err = %v, want not sent", err)
	}
}

// A relay that is not on a private address gets nothing, not even EHLO.
func TestRelayRefusesAPublicAddress(t *testing.T) {
	client, server := net.Pipe()
	read := make(chan int, 1)
	go func() {
		n, _ := io.Copy(io.Discard, server)
		read <- int(n)
	}()
	m := newRelayMailer("relay.example.com:2525", "you@example.com", "ops@example.com")
	m.dial = func(context.Context, string, string) (net.Conn, error) {
		return publicConn{client}, nil
	}
	_, err := m.Send(context.Background(), []byte(relayTestMsg))
	if err == nil || !definitelyNotSent(err) || !strings.Contains(err.Error(), "not a private address") {
		t.Fatalf("err = %v", err)
	}
	if n := <-read; n != 0 {
		t.Fatalf("wrote %d bytes to a public address", n)
	}
}

type publicConn struct{ net.Conn }

func (publicConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("203.0.113.7"), Port: 2525}
}

func TestRelayMessageID(t *testing.T) {
	for in, want := range map[string]string{
		"2.0.0 OK id=18c0ffee":       "18c0ffee",
		"2.0.0 OK id=18c0ffee extra": "18c0ffee",
		"2.0.0 OK":                   "2.0.0 OK",
		"2.0.0 OK id=":               "2.0.0 OK id=",
	} {
		if got := relayMessageID(in); got != want {
			t.Errorf("relayMessageID(%q) = %q, want %q", in, got, want)
		}
	}
}
