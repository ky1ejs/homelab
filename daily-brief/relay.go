package main

// Sending the brief: one SMTP transaction with the homelab's mail relay.
//
// The relay (mail-relay/) holds the homelab's only Gmail credential, a
// gmail.send grant, and sends with Gmail's API. This container holds none.
// Until 2026-12-05 the publisher had its own OAuth client, sealed refresh
// token and `gmail-login`; all of that moved into the relay so that a new
// sender is a network attachment, not a new Google client
// (DECISIONS.md, "One mail relay for every sender").
//
// The relay is reached over the internal Docker network homelab-mail-brief,
// so the connection never leaves the NAS: no TLS and no AUTH, by design
// (mail-relay/README.md#trust-boundary). PRIVATE ADDRESSES ONLY: the send is
// refused before a byte is written unless the far end is a loopback or
// private address, so a mistyped MAIL_RELAY cannot send the brief in the clear
// across the internet.
//
// THE OUTCOME IS THREE-WAY, as it was with Gmail, and publish depends on it:
// a brief must never go out twice. The relay answers the end of DATA only
// once Gmail has answered, and closes the connection with no reply when
// Gmail's answer was lost. So:
//
//   - anything that fails before the message's closing dot is written, and
//     any reply the relay sends to it, is notSent: the relay cannot have
//     handed it to Gmail, and publish retries next tick;
//   - 250 is sent, and its "id=" is Gmail's message id;
//   - no reply at all (EOF, a reset, the deadline) is unknown, and publish
//     does not send again.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// Mailer sends one message. An interface so publish's tests need no relay.
type Mailer interface {
	Send(ctx context.Context, raw []byte) (messageID string, err error)
}

// notSentError marks a failure that came before the message could have been
// sent, so sending again cannot deliver it twice. Every other send error
// leaves the outcome unknown, and publish does not repeat an unknown send.
type notSentError struct{ err error }

func (e *notSentError) Error() string { return e.err.Error() }
func (e *notSentError) Unwrap() error { return e.err }

func notSent(err error) error { return &notSentError{err} }

func definitelyNotSent(err error) bool {
	var e *notSentError
	return errors.As(err, &e)
}

// relayMailer sends from one address to one address. The envelope repeats the
// message's own From and To: the relay checks that they agree, and refuses a
// From that is not its account.
type relayMailer struct {
	addr     string // host:port, MAIL_RELAY
	from, to string
	// Overridden in tests, which run the relay stand-in on loopback.
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

func newRelayMailer(addr, from, to string) *relayMailer {
	d := &net.Dialer{Timeout: 30 * time.Second}
	return &relayMailer{addr: addr, from: from, to: to, dial: d.DialContext}
}

func (m *relayMailer) Send(ctx context.Context, raw []byte) (string, error) {
	conn, err := m.dial(ctx, "tcp", m.addr)
	if err != nil {
		return "", notSent(fmt.Errorf("mail relay %s: %w", m.addr, err))
	}
	defer conn.Close()
	if !privateAddr(conn.RemoteAddr()) {
		return "", notSent(fmt.Errorf("mail relay %s is at %s, which is not a private address; refusing to send in the clear", m.addr, conn.RemoteAddr()))
	}
	// The context's deadline bounds the whole transaction, Gmail's answer
	// included. Cancelling closes the connection, so a blocked read returns.
	if d, ok := ctx.Deadline(); ok {
		conn.SetDeadline(d)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	tp := textproto.NewConn(conn)
	// Every command before the closing dot. A failure here, or a refusal,
	// means nothing was sent.
	step := func(want int, format string, args ...any) error {
		if format != "" {
			if err := tp.PrintfLine(format, args...); err != nil {
				return notSent(err)
			}
		}
		if _, _, err := tp.ReadResponse(want); err != nil {
			return notSent(err)
		}
		return nil
	}
	if err := step(220, ""); err != nil {
		return "", err
	}
	if err := step(250, "EHLO nas-brief-publisher"); err != nil {
		return "", err
	}
	if err := step(250, "MAIL FROM:<%s>", m.from); err != nil {
		return "", err
	}
	if err := step(250, "RCPT TO:<%s>", m.to); err != nil {
		return "", err
	}
	if err := step(354, "DATA"); err != nil {
		return "", err
	}

	// The body. A failed write before Close leaves the message without its
	// closing dot, which the relay never treats as a message. Close writes
	// the dot and flushes, and once any of that may have reached the relay
	// the outcome is no longer certain.
	dw := tp.DotWriter()
	if _, err := dw.Write(raw); err != nil {
		return "", notSent(err)
	}
	if err := dw.Close(); err != nil {
		return "", fmt.Errorf("mail relay: writing the end of the message: %w", err)
	}

	_, msg, err := tp.ReadResponse(250)
	var refused *textproto.Error
	switch {
	case errors.As(err, &refused):
		// The relay answered, and answering anything but 250 means it did
		// not send: 451 when Gmail refused it or never got it, 5xx for a
		// message it would not hand on.
		return "", notSent(fmt.Errorf("mail relay refused it: %w", err))
	case err != nil:
		return "", fmt.Errorf("mail relay: no answer after the message (the relay's log says whether Gmail sent it): %w", err)
	}
	tp.PrintfLine("QUIT") // best effort: the message is sent either way
	return relayMessageID(msg), nil
}

// relayMessageID is Gmail's id from the relay's "2.0.0 OK id=<id>", or the
// whole reply if the relay ever words it differently: publish records it
// either way, and a reply is not worth failing a sent message over.
func relayMessageID(reply string) string {
	if _, id, ok := strings.Cut(reply, "id="); ok {
		if id, _, _ = strings.Cut(id, " "); id != "" {
			return id
		}
	}
	return strings.TrimSpace(reply)
}

// privateAddr reports a loopback or private (RFC 1918, RFC 4193) peer.
func privateAddr(a net.Addr) bool {
	tcp, ok := a.(*net.TCPAddr)
	return ok && (tcp.IP.IsLoopback() || tcp.IP.IsPrivate())
}

// relayAddr checks MAIL_RELAY: host:port, with a host that is a name or an
// address and nothing that could carry a second command.
func relayAddr(raw string) (string, error) {
	host, port, err := net.SplitHostPort(raw)
	n, perr := strconv.Atoi(port)
	if err != nil || host == "" || perr != nil || n < 1 || n > 65535 || strings.ContainsAny(raw, " \t\r\n/@") {
		return "", errors.New("MAIL_RELAY must be host:port, like mail-relay:2525")
	}
	return raw, nil
}
