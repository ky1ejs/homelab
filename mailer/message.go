package main

import (
	"errors"
	"fmt"
	"net/mail"
	"strings"
)

// What the mailer changes in a message, and what it refuses, before Gmail sees
// it.
//
// Gmail's messages.send delivers to the addresses in the message's To, Cc and
// Bcc headers. It has no envelope. SMTP callers, though, say who a message is
// for in the envelope (RCPT TO), and the mailer's recipient list is checked
// there. So the headers are made to agree with the envelope:
//
//   - every address in To, Cc and Bcc must also be an envelope recipient,
//     so no header can add someone the RCPT check never saw;
//   - an envelope recipient that is in neither To nor Cc is written into a
//     Bcc header, which is what SMTP means by it (Beszel's mail library
//     sends Bcc this way) and which Gmail strips before delivery;
//   - To, Cc and Bcc are written back from the addresses Go parsed, not
//     copied, so Gmail cannot read an address out of them that this code
//     did not (an unbalanced quote or a comment parsed two ways is the
//     classic route past a recipient check).
//
// From must be the mailer's own account. Gmail would send as the account
// whatever From said, or refuse; refusing here gives the caller a clear
// reason. The display name is kept, so Beszel's alerts still read "homelab
// monitoring", unless it holds an @: many mail views show only the name, so
// `"security@bank.example" <account>` would read as someone else. Headers
// that would make a message look like it came from, or route its replies or
// receipts to, someone else (Sender, Reply-To, Return-Path, Resent-*,
// Mail-Reply-To, Mail-Followup-To, Disposition-Notification-To,
// Return-Receipt-To) are refused rather than stripped: no caller sends them,
// so one that appears is a mistake or a forgery, and either should be loud.

// refusedHeaders route a reply, follow-up or read receipt somewhere the
// recipient list never saw. Resent-* is matched by prefix below.
var refusedHeaders = map[string]bool{
	"sender": true, "reply-to": true, "return-path": true,
	"mail-reply-to": true, "mail-followup-to": true,
	"disposition-notification-to": true, "return-receipt-to": true,
}

// errNoBlankLine is a message with no end to its header. Every caller sends a
// body, and guessing where the header ends is how two parsers disagree.
var errNoBlankLine = errors.New("message has no blank line between its header and body")

const (
	maxHeaderBytes  = 64 << 10
	maxHeaderFields = 200
)

type headerField struct {
	name  string   // as written
	lines []string // the field's lines, first one including "Name:", without line endings
}

// value is the field body unfolded: continuation lines joined back on.
func (f headerField) value() string {
	v := strings.Join(f.lines, "")
	return v[strings.IndexByte(v, ':')+1:]
}

// rewrite applies the rules above. msg has LF line endings, as textproto's
// DotReader returns it; the result has CRLF throughout. envelope is the
// lowercased, de-duplicated RCPT TO list, each already on the allowlist.
func rewrite(msg []byte, envelope []string, account string) ([]byte, error) {
	text := string(msg)
	end := strings.Index(text, "\n\n")
	if strings.HasPrefix(text, "\n") {
		end = -1 // an empty header has no From
	}
	if end < 0 {
		return nil, errNoBlankLine
	}
	if end > maxHeaderBytes {
		return nil, fmt.Errorf("header is over %d bytes", maxHeaderBytes)
	}
	fields, err := parseHeader(text[:end])
	if err != nil {
		return nil, err
	}
	body := text[end+2:]

	inEnvelope := map[string]bool{}
	for _, r := range envelope {
		inEnvelope[r] = true
	}
	seen := map[string]int{}
	shown := map[string]bool{} // in To or Cc
	var out []string
	for _, f := range fields {
		key := strings.ToLower(f.name)
		seen[key]++
		switch {
		case refusedHeaders[key], strings.HasPrefix(key, "resent-"):
			return nil, fmt.Errorf("the mailer sets who a message is from: remove the %s header", f.name)
		case key == "from":
			if seen[key] > 1 {
				return nil, errors.New("more than one From header")
			}
			addrs, err := mail.ParseAddressList(f.value())
			if err != nil || len(addrs) != 1 {
				return nil, errors.New("From must be exactly one address")
			}
			if !strings.EqualFold(addrs[0].Address, account) {
				return nil, fmt.Errorf("From must be MAILER_ACCOUNT, the mailer's account; it was an address at %s", domainOf(strings.ToLower(addrs[0].Address)))
			}
			// The name as Go decoded it, encoded words included, and the
			// full-width and small at signs that render like one.
			if strings.ContainsAny(addrs[0].Name, "@\uFF20\uFE6B") {
				return nil, errors.New("the From display name must not contain an address (no @)")
			}
			out = append(out, "From: "+(&mail.Address{Name: addrs[0].Name, Address: account}).String())
		case key == "to", key == "cc", key == "bcc":
			if key != "bcc" && seen[key] > 1 {
				return nil, fmt.Errorf("more than one %s header", f.name)
			}
			if strings.TrimSpace(f.value()) == "" {
				continue // an empty field names nobody
			}
			addrs, err := mail.ParseAddressList(f.value())
			if err != nil {
				return nil, fmt.Errorf("cannot read the %s header: %v", f.name, err)
			}
			var parts []string
			for _, a := range addrs {
				addr := strings.ToLower(a.Address)
				if !inEnvelope[addr] {
					return nil, fmt.Errorf("%s names an address at %s that is not a recipient of this message (RCPT TO)", f.name, domainOf(addr))
				}
				if key == "bcc" {
					continue // rebuilt below from the envelope
				}
				shown[addr] = true
				parts = append(parts, (&mail.Address{Name: a.Name, Address: addr}).String())
			}
			if key != "bcc" {
				out = append(out, canonicalName(key)+": "+strings.Join(parts, ", "))
			}
		default:
			out = append(out, f.lines...)
		}
	}
	if seen["from"] == 0 {
		return nil, errors.New("message has no From header")
	}
	var bcc []string
	for _, r := range envelope {
		if !shown[r] {
			bcc = append(bcc, r)
		}
	}
	if len(bcc) > 0 {
		out = append(out, "Bcc: "+strings.Join(bcc, ", "))
	}

	var b strings.Builder
	b.Grow(len(msg) + len(msg)/20)
	for _, l := range out {
		b.WriteString(l)
		b.WriteString("\r\n")
	}
	b.WriteString("\r\n")
	b.WriteString(strings.ReplaceAll(body, "\n", "\r\n"))
	return []byte(b.String()), nil
}

func canonicalName(key string) string {
	switch key {
	case "to":
		return "To"
	case "cc":
		return "Cc"
	}
	return "Bcc"
}

// parseHeader splits a header block (LF line endings, no trailing blank line)
// into fields. It is strict: a line that is neither a field nor a
// continuation, a continuation line that is only spaces or tabs (RFC 5322
// forbids it, and some parsers end the header there, which would push the
// mailer's own Bcc line into the body), a field name with a space or control
// character in it, and a bare CR anywhere are all refused, because each is a
// place where the mailer and Gmail could read the header differently.
func parseHeader(head string) ([]headerField, error) {
	if strings.ContainsRune(head, '\r') {
		return nil, errors.New("header contains a bare CR")
	}
	var fields []headerField
	for _, line := range strings.Split(head, "\n") {
		if line != "" && (line[0] == ' ' || line[0] == '\t') {
			if len(fields) == 0 {
				return nil, errors.New("header starts with a continuation line")
			}
			if strings.TrimLeft(line, " \t") == "" {
				return nil, errors.New("header has a folded line that is only whitespace")
			}
			last := &fields[len(fields)-1]
			last.lines = append(last.lines, line)
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			return nil, fmt.Errorf("malformed header line %q", truncate(line, 60))
		}
		name := line[:colon]
		for i := 0; i < len(name); i++ {
			if name[i] < 33 || name[i] > 126 {
				return nil, fmt.Errorf("malformed header name %q", truncate(name, 60))
			}
		}
		if len(fields) == maxHeaderFields {
			return nil, fmt.Errorf("more than %d header fields", maxHeaderFields)
		}
		fields = append(fields, headerField{name: name, lines: []string{line}})
	}
	return fields, nil
}
