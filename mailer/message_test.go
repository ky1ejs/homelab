package main

import (
	"strings"
	"testing"
)

const acct = "you@example.com"

func lf(s string) []byte { return []byte(strings.ReplaceAll(s, "\r\n", "\n")) }

func TestRewriteWeeklyReport(t *testing.T) {
	// The shape monitoring/mail.go builds.
	msg := "From: you@example.com\nTo: ops@example.com\nSubject: [homelab] weekly\nMIME-Version: 1.0\n\nline one\nline two\n"
	out, err := rewrite([]byte(msg), []string{"ops@example.com"}, acct)
	if err != nil {
		t.Fatal(err)
	}
	want := "From: <you@example.com>\r\nTo: <ops@example.com>\r\nSubject: [homelab] weekly\r\nMIME-Version: 1.0\r\n\r\nline one\r\nline two\r\n"
	if string(out) != want {
		t.Fatalf("got\n%q\nwant\n%q", out, want)
	}
}

func TestRewriteDailyBrief(t *testing.T) {
	// The shape daily-brief/email.go builds: a Q-encoded subject, no
	// Message-ID, and a multipart body that must come through byte for byte.
	// Built with CRLF, and handed to rewrite with LF as the DotReader does.
	body := "--brief-1\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\na long line=\r\n wrapped =E2=80=94 here\r\n--brief-1--\r\n"
	msg := "From: you@example.com\r\nTo: you@example.com\r\nSubject: =?utf-8?q?Sat_28_Nov_=E2=80=94_brief?=\r\nDate: Sat, 28 Nov 2026 06:00:00 +0000\r\nMIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=\"brief-1\"\r\n\r\n" + body
	out, err := rewrite(lf(msg), []string{acct}, acct)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	mustContain(t, s, "From: <you@example.com>\r\nTo: <you@example.com>\r\nSubject: =?utf-8?q?Sat_28_Nov_=E2=80=94_brief?=\r\n")
	if !strings.HasSuffix(s, "\r\n\r\n"+body) {
		t.Fatalf("body changed:\n%q", s)
	}
}

func TestRewriteBeszel(t *testing.T) {
	// The shape Beszel's mail library writes: an unquoted display name, an
	// upper-case CC, comma-joined addresses with no space, and Bcc only in
	// the envelope.
	msg := "From: homelab monitoring <You@Example.com>\nMIME-Version: 1.0\nSubject: Alert\nTo: a@example.com,b@example.com\nCC: c@example.com\nMessage-ID: <x@nas>\n\nbody\n"
	out, err := rewrite([]byte(msg), []string{"a@example.com", "b@example.com", "c@example.com", "d@example.com"}, acct)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{
		"From: \"homelab monitoring\" <you@example.com>\r\n",
		"To: <a@example.com>, <b@example.com>\r\n",
		"Cc: <c@example.com>\r\n",
		"Message-ID: <x@nas>\r\n",
		"Bcc: d@example.com\r\n\r\nbody\r\n",
	} {
		mustContain(t, s, want)
	}
}

func TestRewriteKeepsFoldedHeaders(t *testing.T) {
	msg := "From: you@example.com\nTo: you@example.com\nSubject: a long\n subject\nX-Thing: 1\n\nb"
	out, err := rewrite([]byte(msg), []string{acct}, acct)
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, string(out), "Subject: a long\r\n subject\r\nX-Thing: 1\r\n")
}

func TestRewriteFoldedTo(t *testing.T) {
	msg := "From: you@example.com\nTo: a@example.com,\n b@example.com\n\nb"
	out, err := rewrite([]byte(msg), []string{"a@example.com", "b@example.com"}, acct)
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, string(out), "To: <a@example.com>, <b@example.com>\r\n\r\n")
}

func TestRewriteRefusals(t *testing.T) {
	env := []string{"a@example.com"}
	for name, msg := range map[string]string{
		"no blank line":               "From: you@example.com\nTo: a@example.com\n",
		"empty header":                "\nbody",
		"no From":                     "To: a@example.com\n\nb",
		"other From":                  "From: evil@example.net\nTo: a@example.com\n\nb",
		"two From addresses":          "From: you@example.com, evil@example.net\nTo: a@example.com\n\nb",
		"two From headers":            "From: you@example.com\nFrom: you@example.com\nTo: a@example.com\n\nb",
		"To not in envelope":          "From: you@example.com\nTo: a@example.com, b@example.com\n\nb",
		"Cc not in envelope":          "From: you@example.com\nCc: b@example.com\n\nb",
		"Bcc not in envelope":         "From: you@example.com\nBcc: b@example.com\n\nb",
		"two To headers":              "From: you@example.com\nTo: a@example.com\nTo: a@example.com\n\nb",
		"Sender":                      "From: you@example.com\nSender: evil@example.net\n\nb",
		"Reply-To":                    "From: you@example.com\nReply-To: evil@example.net\n\nb",
		"Resent-To":                   "From: you@example.com\nResent-To: evil@example.net\n\nb",
		"Return-Path":                 "From: you@example.com\nreturn-path: <evil@example.net>\n\nb",
		"Mail-Reply-To":               "From: you@example.com\nMail-Reply-To: evil@example.net\n\nb",
		"Mail-Followup-To":            "From: you@example.com\nMail-Followup-To: evil@example.net\n\nb",
		"read receipt":                "From: you@example.com\nDisposition-Notification-To: evil@example.net\n\nb",
		"Return-Receipt-To":           "From: you@example.com\nReturn-Receipt-To: evil@example.net\n\nb",
		"address in From name":        "From: \"security@bank.example\" <you@example.com>\nTo: a@example.com\n\nb",
		"full-width at in From name":  "From: \"security\uFF20bank.example\" <you@example.com>\nTo: a@example.com\n\nb",
		"encoded at in From name":     "From: =?utf-8?q?security=40bank.example?= <you@example.com>\nTo: a@example.com\n\nb",
		"whitespace-only fold":        "From: you@example.com\nSubject: hi\n \t\nTo: a@example.com\n\nb",
		"continuation first":          " folded\nFrom: you@example.com\n\nb",
		"no colon":                    "From: you@example.com\nnot a header\n\nb",
		"space in name":               "From: you@example.com\nBad Name: x\n\nb",
		"bare CR in header":           "From: you@example.com\nX: a\rTo: b@example.com\n\nb",
		"unparseable To":              "From: you@example.com\nTo: \"unbalanced <a@example.com>\n\nb",
		"address hidden in a comment": "From: you@example.com\nTo: a@example.com (b@example.com) <b@example.com>\n\nb",
	} {
		if _, err := rewrite(lf(msg), env, acct); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Whatever display name or comment a header carries, the rewritten header
// holds exactly the addresses Go parsed, so Gmail reads the same list.
func TestRewriteReserializesAddresses(t *testing.T) {
	msg := "From: you@example.com\nTo: \"b@example.net\" <a@example.com> (comment)\n\nb"
	out, err := rewrite(lf(msg), []string{"a@example.com"}, acct)
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, string(out), "To: \"b@example.net\" <a@example.com>\r\n")
	if strings.Contains(string(out), "comment") {
		t.Fatal("comment survived")
	}
}

func TestRewriteBccOnly(t *testing.T) {
	out, err := rewrite(lf("From: you@example.com\nSubject: s\n\nb"), []string{"a@example.com"}, acct)
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, string(out), "Subject: s\r\nBcc: a@example.com\r\n\r\nb")
}
