package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The SMTP side: just enough of RFC 5321 for the homelab's three callers
// (Go's net/smtp in the weekly report and the daily brief, and Beszel's mail
// library, which is net/smtp underneath) to hand over one message at a time.
//
// NO TLS AND NO AUTH, on purpose. The relay listens only on internal Docker
// networks (docker-compose.yml), so a connection to it never leaves the NAS's
// kernel, and who may connect is decided by which containers are attached to
// those networks. TLS would protect nothing that crosses a wire, and Beszel
// could not use it anyway: its library verifies the certificate against the
// host name, which a private certificate for "mail-relay" fails. AUTH without
// TLS is refused by Go's client for any host but localhost, so Beszel could
// not send credentials either. What bounds a caller instead is the recipient
// list, the From rule (message.go) and the send limits (sender.go).
//
// A message is accepted (250) only once Gmail has returned its id, and
// refused (4xx or 5xx) only when it certainly was not sent. When Gmail's
// answer is lost (a timeout or a reset mid-request), the relay cannot know,
// so it closes the connection without replying: the caller sees the same
// unknown outcome the relay does, and the daily brief's at-most-once rule
// (daily-brief/publish.go) holds across the hop.

const (
	maxMessageBytes = 4 << 20 // homelab messages are tens of KB; base64 in Gmail's JSON adds a third
	maxRecipients   = 50
	maxLineBytes    = 4096 // RFC 5321 asks for 512 per command line; anything near this is not a client
	maxBadCommands  = 10
)

type server struct {
	hostname string
	account  string
	allow    map[string]bool
	sender   Sender
	log      *log.Logger

	// Timeouts are fields so the tests can shorten them.
	cmdTimeout, dataTimeout, sendTimeout, sessionMax time.Duration
	// lookupName names a peer in the log by Docker's DNS (e.g.
	// "weekly-report.homelab-mail-monitoring"). Logged only, never trusted.
	lookupName func(ctx context.Context, ip string) string

	conns chan struct{} // a semaphore: at most cap() sessions at once
	wg    sync.WaitGroup

	// Shutdown state. mu guards all three, and a session holds it while it
	// marks itself idle and sets its read deadline, so Shutdown cannot miss
	// a session that is about to wait for a command.
	mu       sync.Mutex
	stopping bool
	sessions map[*session]struct{}
}

func newServer(cfg *config, sender Sender, logger *log.Logger) *server {
	return &server{
		hostname:    "mail-relay",
		account:     cfg.account,
		allow:       cfg.allow,
		sender:      sender,
		log:         logger,
		cmdTimeout:  time.Minute,
		dataTimeout: 5 * time.Minute,
		// Shorter than daily-brief/publish.go's 3m deadline on the whole
		// SMTP exchange, so the brief hears this relay's answer, and shorter
		// than docker-compose.yml's stop_grace_period. Change them together.
		sendTimeout: 2 * time.Minute,
		sessionMax:  10 * time.Minute,
		lookupName:  reverseName,
		conns:       make(chan struct{}, 16),
		sessions:    map[*session]struct{}{},
	}
}

func reverseName(ctx context.Context, ip string) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	names, err := net.DefaultResolver.LookupAddr(ctx, ip)
	if err != nil || len(names) == 0 {
		return ""
	}
	return strings.TrimSuffix(names[0], ".")
}

// Serve accepts until ln is closed, then waits for open sessions to finish,
// so a message being handed to Gmail when the container stops still gets its
// answer. Call Shutdown first, or an idle client keeps its session open for
// up to cmdTimeout and a busy one can start another send.
func (s *server) Serve(ln net.Listener) error {
	defer s.wg.Wait()
	for {
		conn, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		if err != nil {
			s.log.Printf("accept: %v", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		select {
		case s.conns <- struct{}{}:
		default:
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_, _ = io.WriteString(conn, "421 4.3.2 too many connections, try again later\r\n")
			conn.Close()
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() { <-s.conns }()
			s.session(conn)
		}()
	}
}

// Shutdown stops sessions from starting new work, so Serve's wait is bounded
// by one send (sendTimeout) and not by what clients do next. A session
// waiting for a command is woken and told 421. A session reading a message
// finishes reading it and is told 451 without sending it: nothing has gone,
// so the caller may try again. A send already under way runs to Gmail's
// answer. docker-compose.yml's stop_grace_period is longer than sendTimeout
// for that one send.
func (s *server) Shutdown() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopping = true
	for ss := range s.sessions {
		if ss.idle {
			_ = ss.conn.SetReadDeadline(time.Now())
		}
	}
}

func (s *server) isStopping() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopping
}

type session struct {
	s    *server
	conn net.Conn
	br   *bufio.Reader
	bw   *bufio.Writer
	end  time.Time // the session's hard deadline
	peer string    // for the log

	idle    bool // waiting for a command; guarded by s.mu
	greeted bool
	mail    bool // MAIL FROM given
	rcpts   []string
	bad     int
}

// errClose ends a session without another reply.
var errClose = errors.New("close")

func (s *server) session(conn net.Conn) {
	defer conn.Close()
	ip, _, _ := net.SplitHostPort(conn.RemoteAddr().String())
	ss := &session{
		s: s, conn: conn,
		br:   bufio.NewReaderSize(conn, maxLineBytes),
		bw:   bufio.NewWriter(conn),
		end:  time.Now().Add(s.sessionMax),
		peer: ip,
	}
	if name := s.lookupName(context.Background(), ip); name != "" {
		ss.peer = name + " (" + ip + ")"
	}
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		_ = ss.reply(421, "4.3.2 shutting down, try again later")
		return
	}
	s.sessions[ss] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.sessions, ss)
		s.mu.Unlock()
	}()
	if err := ss.reply(220, s.hostname+" ESMTP homelab send-only relay"); err != nil {
		return
	}
	for {
		line, err := ss.nextCommand()
		if errors.Is(err, errStopping) {
			_ = ss.reply(421, "4.3.2 shutting down, try again later")
			return
		}
		if err != nil {
			if errors.Is(err, bufio.ErrBufferFull) {
				_ = ss.reply(500, "5.5.2 line too long")
			}
			return
		}
		if err := ss.command(line); err != nil {
			return
		}
		if ss.bad >= maxBadCommands {
			_ = ss.reply(421, "4.7.0 too many errors, closing")
			return
		}
	}
}

// errStopping ends a session because the relay is shutting down.
var errStopping = errors.New("shutting down")

// nextCommand waits for a command line, unless the relay is shutting down.
// A command that arrives after Shutdown is refused too, QUIT aside, so no
// new transaction starts.
func (ss *session) nextCommand() (string, error) {
	s := ss.s
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return "", errStopping
	}
	ss.idle = true
	_ = ss.conn.SetReadDeadline(ss.deadline(s.cmdTimeout))
	s.mu.Unlock()

	b, err := ss.br.ReadSlice('\n')

	s.mu.Lock()
	ss.idle = false
	stopping := s.stopping
	s.mu.Unlock()
	if err != nil {
		var ne net.Error
		if stopping && errors.As(err, &ne) && ne.Timeout() {
			return "", errStopping
		}
		return "", err
	}
	line := strings.TrimRight(string(b), "\r\n")
	if verb, _, _ := strings.Cut(line, " "); stopping && !strings.EqualFold(verb, "QUIT") {
		return "", errStopping
	}
	return line, nil
}

func (ss *session) deadline(d time.Duration) time.Time {
	t := time.Now().Add(d)
	if t.After(ss.end) {
		return ss.end
	}
	return t
}

// reply writes one reply; more than one text makes it multi-line.
func (ss *session) reply(code int, text ...string) error {
	_ = ss.conn.SetWriteDeadline(ss.deadline(time.Minute))
	for i, t := range text {
		sep := " "
		if i < len(text)-1 {
			sep = "-"
		}
		fmt.Fprintf(ss.bw, "%d%s%s\r\n", code, sep, oneLine(t))
	}
	return ss.bw.Flush()
}

// oneLine keeps an error's text from splitting a reply.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return ' '
		}
		return r
	}, truncate(s, 400))
}

// fail counts a client error toward maxBadCommands.
func (ss *session) fail(code int, text string) error {
	ss.bad++
	return ss.reply(code, text)
}

func (ss *session) reset() {
	ss.mail = false
	ss.rcpts = nil
}

func (ss *session) command(line string) error {
	verb, arg, _ := strings.Cut(line, " ")
	switch strings.ToUpper(verb) {
	case "EHLO":
		ss.greeted = true
		ss.reset()
		return ss.reply(250, ss.s.hostname, "SIZE "+strconv.Itoa(maxMessageBytes), "8BITMIME", "ENHANCEDSTATUSCODES")
	case "HELO":
		ss.greeted = true
		ss.reset()
		return ss.reply(250, ss.s.hostname)
	case "MAIL":
		return ss.mailFrom(arg)
	case "RCPT":
		return ss.rcptTo(arg)
	case "DATA":
		return ss.data()
	case "RSET":
		ss.reset()
		return ss.reply(250, "2.0.0 OK")
	case "NOOP":
		return ss.reply(250, "2.0.0 OK")
	case "VRFY":
		return ss.reply(252, "2.5.0 send some mail, I'll try my best")
	case "HELP":
		return ss.reply(214, "2.0.0 send-only relay: EHLO, MAIL, RCPT, DATA, RSET, NOOP, QUIT")
	case "QUIT":
		_ = ss.reply(221, "2.0.0 bye")
		return errClose
	case "STARTTLS", "AUTH":
		return ss.fail(502, "5.5.1 not offered: this relay is reached over internal Docker networks only")
	default:
		return ss.fail(500, "5.5.2 unknown command")
	}
}

func (ss *session) mailFrom(arg string) error {
	if !ss.greeted {
		return ss.fail(503, "5.5.1 send EHLO first")
	}
	if ss.mail {
		return ss.fail(503, "5.5.1 MAIL already given; RSET to start over")
	}
	// The envelope sender is checked for shape only: Gmail sets the real one
	// to the account, and From is what message.go holds to the account.
	if _, params, err := parsePath(arg, "FROM:"); err != nil {
		return ss.fail(501, "5.5.4 "+err.Error())
	} else {
		for _, p := range params {
			k, v, _ := strings.Cut(strings.ToUpper(p), "=")
			switch k {
			case "SIZE":
				if n, err := strconv.Atoi(v); err != nil || n > maxMessageBytes {
					return ss.fail(552, "5.3.4 message is larger than this relay accepts")
				}
			case "BODY":
				if v != "7BIT" && v != "8BITMIME" {
					return ss.fail(555, "5.5.4 unsupported BODY")
				}
			default:
				return ss.fail(555, "5.5.4 unsupported MAIL parameter")
			}
		}
	}
	ss.mail = true
	return ss.reply(250, "2.1.0 OK")
}

func (ss *session) rcptTo(arg string) error {
	if !ss.mail {
		return ss.fail(503, "5.5.1 send MAIL first")
	}
	addr, params, err := parsePath(arg, "TO:")
	if err == nil && len(params) > 0 {
		return ss.fail(555, "5.5.4 RCPT takes no parameters here")
	}
	if err == nil && addr == "" {
		err = errors.New("empty recipient")
	}
	if err == nil {
		var a *mail.Address
		if a, err = mail.ParseAddress(addr); err == nil && !strings.EqualFold(a.Address, addr) {
			err = errors.New("not a plain address")
		}
	}
	if err != nil {
		return ss.fail(501, "5.1.3 "+err.Error())
	}
	addr = strings.ToLower(addr)
	if !ss.s.allow[addr] {
		ss.s.log.Printf("%s: refused a recipient that is not in RELAY_ALLOW_TO (at %s)", ss.peer, domainOf(addr))
		return ss.fail(550, "5.7.1 "+addr+" is not on this relay's recipient list (RELAY_ALLOW_TO in mail-relay/.env)")
	}
	for _, r := range ss.rcpts {
		if r == addr {
			return ss.reply(250, "2.1.5 OK")
		}
	}
	if len(ss.rcpts) == maxRecipients {
		return ss.fail(452, "4.5.3 too many recipients")
	}
	ss.rcpts = append(ss.rcpts, addr)
	return ss.reply(250, "2.1.5 OK")
}

func (ss *session) data() error {
	if len(ss.rcpts) == 0 {
		return ss.fail(503, "5.5.1 send RCPT first")
	}
	if err := ss.reply(354, "end with <CRLF>.<CRLF>"); err != nil {
		return err
	}
	_ = ss.conn.SetReadDeadline(ss.deadline(ss.s.dataTimeout))
	dot := textproto.NewReader(ss.br).DotReader()
	var buf bytes.Buffer
	n, err := io.Copy(&buf, io.LimitReader(dot, maxMessageBytes+1))
	if err != nil {
		return err // the connection broke mid-message; nothing was sent
	}
	rcpts := ss.rcpts
	ss.reset()
	if n > maxMessageBytes {
		if _, err := io.Copy(io.Discard, dot); err != nil {
			return err
		}
		return ss.fail(552, "5.3.4 message is larger than this relay accepts")
	}

	if ss.s.isStopping() {
		ss.s.log.Printf("%s: not sent: shutting down", ss.peer)
		_ = ss.reply(451, "4.3.2 not sent: shutting down, try again later")
		return errClose
	}

	raw, err := rewrite(buf.Bytes(), rcpts, ss.s.account)
	if err != nil {
		ss.s.log.Printf("%s: refused a message: %v", ss.peer, err)
		return ss.fail(550, "5.6.0 "+err.Error())
	}

	// Not the client's context: a caller that hangs up mid-send does not
	// cancel a request Gmail may already be acting on.
	ctx, cancel := context.WithTimeout(context.Background(), ss.s.sendTimeout)
	defer cancel()
	id, err := ss.s.sender.Send(ctx, raw)
	switch {
	case err == nil:
		ss.s.log.Printf("%s: sent to %d recipient(s), %d bytes, gmail id %s", ss.peer, len(rcpts), len(raw), id)
		return ss.reply(250, "2.0.0 OK id="+id)
	case definitelyNotSent(err):
		ss.s.log.Printf("%s: not sent: %v", ss.peer, err)
		return ss.reply(451, "4.3.0 not sent: "+err.Error())
	default:
		ss.s.log.Printf("%s: OUTCOME UNKNOWN, Gmail's answer was lost, so the caller gets no reply (check the Sent folder): %v", ss.peer, err)
		return errClose
	}
}

// parsePath reads "FROM:<addr> PARAMS" or "TO:<addr> PARAMS". A space after
// the colon is tolerated, as most servers do. Source routes are not.
func parsePath(arg, prefix string) (string, []string, error) {
	if len(arg) < len(prefix) || !strings.EqualFold(arg[:len(prefix)], prefix) {
		return "", nil, fmt.Errorf("syntax: %s<address>", prefix)
	}
	rest := strings.TrimLeft(arg[len(prefix):], " ")
	end := strings.IndexByte(rest, '>')
	if !strings.HasPrefix(rest, "<") || end < 0 {
		return "", nil, fmt.Errorf("syntax: %s<address>", prefix)
	}
	addr := rest[1:end]
	if strings.HasPrefix(addr, "@") {
		return "", nil, errors.New("source routes are not accepted")
	}
	return addr, strings.Fields(rest[end+1:]), nil
}

// domainOf is what the log says about a refused address: enough to see which
// configuration is wrong, without writing someone's address into a log that
// `homelab logs` output may be pasted from.
func domainOf(addr string) string {
	if at := strings.LastIndexByte(addr, '@'); at >= 0 {
		return addr[at+1:]
	}
	return "?"
}
