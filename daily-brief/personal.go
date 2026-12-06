package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// PersonalDay is what brief-personal writes: a few lines on the reader's own
// day, from their mail. It is kept apart from the Issue on purpose: brief-agent,
// which has web access, never reads it (see README.md#trust-boundary), and
// the publisher and voice job only add it in front of the news.
//
// The writer read mail that strangers wrote, so its output is held to stricter
// rules than the news: on top of checkText, no addresses, links, domains or
// long numbers (checkPrivate), because the script is read aloud into a podcast
// and sent by email, and those are what a planted message would try to leak.
type PersonalDay struct {
	Date  string         `json:"date"`
	Items []PersonalItem `json:"items"`
	// Digest is the mail the reader's own Gmail filters moved past the inbox
	// into the digest label, cut to what matches their interests: one line
	// each. The writer never decides what is filtered; it only reads.
	Digest []PersonalItem `json:"digest"`
	// Unfiltered names senders of newsletters and marketing that still reach
	// the inbox, so the reader can add a filter. Names, never addresses.
	Unfiltered []string `json:"unfiltered"`
}

// PersonalItem is one thing for the reader: a reply that is owed, an event
// today, a delivery.
type PersonalItem struct {
	Headline string `json:"headline"`
	Text     string `json:"text"`
}

// PersonalTitle is the section's name in the email and the podcast, and
// DigestTitle the digest's. Fixed here, not written by the model.
const (
	PersonalTitle = "Your day"
	DigestTitle   = "From your digest"
)

const (
	maxPersonalBytes    = 32 << 10
	maxPersonalItems    = 8
	maxPersonalHeadline = 120
	maxPersonalText     = 500
	maxPersonalSpoken   = 4000
	maxDigestItems      = 10
	maxDigestText       = 300
	maxDigestSpoken     = 3500
	maxUnfiltered       = 8
	maxUnfilteredName   = 60
)

var (
	// A dot between letters or digits and two or more letters: a domain or a
	// file name. A dot with a space on each side counts too ("evil . com").
	// "e.g." and "St. James" pass; "Node.js" does not, which costs a rewrite,
	// not a leak.
	domainRE = regexp.MustCompile(`[A-Za-z0-9-](?:\.| \. )[A-Za-z]{2,}`)
	// Six or more digits, with up to three of space . , / ( ) + - between
	// them: phone, account, order and tracking numbers in any punctuation,
	// and dates written as numbers.
	longNumberRE = regexp.MustCompile(`[0-9](?:[ .,/()+-]{0,3}[0-9]){5,}`)
	// What may be a code or a reference: a word of letters and digits, words
	// of them joined by hyphens (ABC-123-XYZ), or words that each hold a
	// digit joined by single spaces (A7K 92L Q4). Each is judged with its
	// separators taken out.
	// An amount of money, written the usual way: £1,250.50. Taken out before
	// the long number check, which would count its digits. The last group
	// keeps a number that runs on ("£555,123,4567") from being cut short.
	moneyRE      = regexp.MustCompile(`[£$€][0-9]{1,3}(?:,[0-9]{3})*(?:\.[0-9]{2})?([^0-9.,]|[.,][^0-9]|[.,]?$)`)
	codeWordRE   = regexp.MustCompile(`[A-Za-z0-9]{6,}`)
	codeHyphenRE = regexp.MustCompile(`[A-Za-z0-9]+(?:-[A-Za-z0-9]+)+`)
	codeSpacedRE = regexp.MustCompile(`\b[A-Za-z]*[0-9][A-Za-z0-9]*(?: [A-Za-z]*[0-9][A-Za-z0-9]*)+\b`)
)

// foldLookalikes maps the full-width and small forms of ASCII, and the other
// full stops, onto ASCII, so "evil．com", "x＠y" and "５５５１２３４５６７" are
// checked as what they read as. ok is false when s holds a digit or number
// outside ASCII, which a summary in English never needs. voice.py's
// fold_lookalikes is the same table.
func foldLookalikes(s string) (string, bool) {
	ok := true
	folded := strings.Map(func(r rune) rune {
		switch {
		case r >= 0xff01 && r <= 0xff5e: // full-width ASCII
			r -= 0xfee0
		case r == 0x3002 || r == 0xff61 || r == 0xfe52 || r == 0x2024: // other full stops
			r = '.'
		case r == 0xfe6b: // small commercial at
			r = '@'
		case r == 0xfe50: // small comma
			r = ','
		case r == 0xfe63: // small hyphen-minus
			r = '-'
		}
		if r > 0x7f && unicode.IsNumber(r) {
			ok = false
		}
		return r
	}, s)
	return folded, ok
}

// checkPrivate refuses text that carries something a summary of the reader's
// day never needs. The message never quotes the text: the problems are shown
// to the writer on retry and may reach a log.
func checkPrivate(s string) string {
	s, ascii := foldLookalikes(s)
	lower := strings.ToLower(s)
	switch {
	case !ascii:
		return "contains a digit or number that is not 0 to 9; write numbers with 0 to 9, or in words"
	case strings.Contains(s, "@"):
		return "contains @; leave out email addresses and handles"
	case strings.Contains(lower, "://") || strings.Contains(lower, "www."):
		return "contains a link; leave out links"
	case domainRE.MatchString(s):
		return "contains something shaped like a domain or file name (a dot between words); name the company or service in words"
	case longNumberRE.MatchString(moneyRE.ReplaceAllString(s, "£$1")):
		return "contains six or more digits close together; leave out phone, account, order and tracking numbers, and write dates in words"
	}
	for _, re := range []*regexp.Regexp{codeWordRE, codeHyphenRE, codeSpacedRE} {
		for _, w := range re.FindAllString(s, -1) {
			if codeLike(w) {
				return "contains a code or reference made of letters and digits; leave out codes and references"
			}
		}
	}
	return ""
}

// codeLike: six or more letters and digits, once separators are taken out,
// of which three or more are digits and at least one is a letter.
func codeLike(w string) bool {
	n, digits := 0, 0
	for _, r := range w {
		switch {
		case r >= '0' && r <= '9':
			digits++
			n++
		case r != ' ' && r != '-':
			n++
		}
	}
	return n >= 6 && digits >= 3 && digits < n
}

// LoadPersonal reads and validates a personal.json for date want.
func LoadPersonal(path, want string) (*PersonalDay, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParsePersonal(f, want)
}

// ParsePersonal decodes as strictly as ParseIssue: UTF-8, exact lower-case
// keys, no unknown fields, one value.
func ParsePersonal(r io.Reader, want string) (*PersonalDay, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxPersonalBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxPersonalBytes {
		return nil, &ValidationError{[]string{fmt.Sprintf("file is over %d bytes", maxPersonalBytes)}}
	}
	if !utf8.Valid(raw) {
		return nil, &ValidationError{[]string{"file is not valid UTF-8"}}
	}
	if p := personalKeys(raw); len(p) > 0 {
		return nil, &ValidationError{p}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var pd PersonalDay
	if err := dec.Decode(&pd); err != nil {
		return nil, &ValidationError{[]string{"not the expected JSON: " + jsonProblem(err)}}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, &ValidationError{[]string{"more than one JSON value in the file"}}
	}
	if err := pd.Validate(want); err != nil {
		return nil, err
	}
	return &pd, nil
}

func personalKeys(raw []byte) []string {
	type object = map[string]json.RawMessage
	var p []string
	check := func(path string, m object, want ...string) {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !slices.Contains(want, k) && len(p) < maxProblems {
				// The key is the writer's, so it is never quoted (checkPrivate
				// never sees it, and give_up can put the problem in the email).
				p = append(p, fmt.Sprintf("%s: an unknown field; the fields are %s, in lower case",
					path, strings.Join(want, ", ")))
			}
		}
	}
	var top object
	if json.Unmarshal(raw, &top) != nil {
		return nil
	}
	check("personal", top, "date", "items", "digest", "unfiltered")
	for _, list := range []string{"items", "digest"} {
		var items []object
		if json.Unmarshal(top[list], &items) != nil {
			continue
		}
		for i, it := range items {
			check(fmt.Sprintf("%s[%d]", list, i), it, "headline", "text")
		}
	}
	return p
}

// Validate checks every rule and reports up to maxProblems of them. Zero items
// is valid: nothing in the mail needs the reader today.
func (pd *PersonalDay) Validate(want string) error {
	var p []string
	add := func(format string, a ...any) {
		if len(p) < maxProblems {
			p = append(p, fmt.Sprintf(format, a...))
		}
	}
	switch {
	case !validDate(pd.Date):
		add("date: not a YYYY-MM-DD date")
	case want != "" && pd.Date != want:
		add("date: %s, but this run is for %s", pd.Date, want)
	}
	checkList := func(list string, items []PersonalItem, maxItems, maxText, maxSpoken int, empty string) {
		if items == nil {
			add("%s: missing; use [] %s", list, empty)
		}
		if len(items) > maxItems {
			add("%s: %d, the most is %d", list, len(items), maxItems)
		}
		spoken := 0
		for i, it := range items {
			for _, f := range []struct {
				name, val string
				max       int
			}{{"headline", it.Headline, maxPersonalHeadline}, {"text", it.Text, maxText}} {
				if prob := checkText(f.val, f.max); prob != "" {
					add("%s[%d].%s: %s", list, i, f.name, prob)
				} else if prob := checkPrivate(f.val); prob != "" {
					add("%s[%d].%s: %s", list, i, f.name, prob)
				}
			}
			spoken += runes(it.Headline) + runes(it.Text)
		}
		if spoken > maxSpoken {
			add("%s: %d characters in all, the most is %d", list, spoken, maxSpoken)
		}
	}
	checkList("items", pd.Items, maxPersonalItems, maxPersonalText, maxPersonalSpoken,
		"when nothing needs the reader today")
	checkList("digest", pd.Digest, maxDigestItems, maxDigestText, maxDigestSpoken,
		"when nothing in the digest is worth a line")
	if pd.Unfiltered == nil {
		add("unfiltered: missing; use [] when no newsletter or marketing reached the inbox")
	}
	if len(pd.Unfiltered) > maxUnfiltered {
		add("unfiltered: %d, the most is %d", len(pd.Unfiltered), maxUnfiltered)
	}
	for i, name := range pd.Unfiltered {
		if prob := checkText(name, maxUnfilteredName); prob != "" {
			add("unfiltered[%d]: %s", i, prob)
		} else if prob := checkPrivate(name); prob != "" {
			add("unfiltered[%d]: %s", i, prob)
		}
	}
	if len(p) > 0 {
		return &ValidationError{p}
	}
	return nil
}
