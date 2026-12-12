package main

// `daily-brief feedback`: the reader's replies to the brief, read back from
// their own Sent mail each morning, so they can steer it in plain words from
// their phone. brief-personal runs it from personal.sh before the writer's
// first session.
//
// Only mail sent from the account counts: a message must carry Gmail's SENT
// label and not TRASH, SPAM or DRAFT, its From must be BRIEF_TO or
// BRIEF_FROM, and every To and Cc address must be one of the brief's own (BRIEF_TO, BRIEF_FROM, or the optional plus address
// BRIEF_FEEDBACK_TO). It must be a reply to the brief (its subject starts "Re:
// Daily brief for") or be sent to BRIEF_FEEDBACK_TO. A stranger's mail never
// has SENT, so a stranger cannot write feedback, and the brief itself has no
// "Re:". SENT means sent from the account by anything that can send as it,
// an agent with a send tool included: README.md#feedback says so. read_thread
// returns no Bcc, so a Bcc is not checked. A reply the reader deletes stops
// counting.
//
// Two outputs, for two readers on two sides of the trust boundary
// (README.md#feedback):
//
//   - stdout: every reply, quoted text taken off, newest first, for the
//     "your day" writer's prompt. That writer already reads the mail.
//   - NEWS_FEEDBACK_FILE: only the lines that start "News:", each held to the
//     same checks as "your day" (no addresses, links, domains, long numbers
//     or codes), for brief-agent, which has web access and must never see
//     the mail. Nothing else from the mail reaches that file.
//
// It talks to gmail-mcp's local read listener the way the writer does, as an
// MCP client over HTTP, with the standard library only.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	defaultGmailReadURL = "http://gmail-mcp:8090/mcp"
	defaultFeedbackDays = 90
	// Each brief, and each failure notice, is a thread in Sent that the
	// search finds, so maxFeedbackPages pages of 25 cover about 100 days.
	// The window stays inside that, and a search that still has pages left
	// is logged.
	maxFeedbackDays = 90
	// Search pages of 25, gmail-mcp's most.
	feedbackPageSize = 25
	maxFeedbackPages = 4
	feedbackCallWait = 30 * time.Second
	maxMCPResponse   = 8 << 20
	// One reply, after the quoted text is taken off.
	maxFeedbackReply = 1500
	// Everything that goes into the writer's prompt. Older replies go first.
	maxFeedbackBytes = 8 << 10
	// The news file: lines of at most maxNewsLine characters, at most
	// maxNewsBytes in all.
	maxNewsLine  = 300
	maxNewsBytes = 4 << 10
)

type fbConfig struct {
	readURL   string
	days      int
	newsPath  string
	ownAddrs  map[string]bool // where feedback may be sent: the brief's addresses
	plusAddr  string          // BRIEF_FEEDBACK_TO, lower case, or ""
	loc       *time.Location
	now       func() time.Time
	userAgent string
}

func loadFeedbackConfig() (fbConfig, error) {
	c := fbConfig{
		readURL:   env("GMAIL_READ_URL", defaultGmailReadURL),
		newsPath:  env("NEWS_FEEDBACK_FILE", "/news-feedback/news-feedback.md"),
		ownAddrs:  map[string]bool{},
		loc:       time.Local,
		now:       time.Now,
		userAgent: "daily-brief/" + version,
	}
	days, err := strconv.Atoi(env("FEEDBACK_DAYS", strconv.Itoa(defaultFeedbackDays)))
	if err != nil || days < 1 || days > maxFeedbackDays {
		return c, fmt.Errorf("FEEDBACK_DAYS must be a whole number of days from 1 to %d", maxFeedbackDays)
	}
	c.days = days
	for _, k := range []string{"BRIEF_TO", "BRIEF_FROM"} {
		a, err := plainAddress(os.Getenv(k))
		if err != nil {
			return c, fmt.Errorf("%s: %v", k, err)
		}
		c.ownAddrs[a] = true
	}
	if raw := strings.TrimSpace(os.Getenv("BRIEF_FEEDBACK_TO")); raw != "" {
		a, err := plainAddress(raw)
		if err != nil {
			return c, fmt.Errorf("BRIEF_FEEDBACK_TO: %v", err)
		}
		// The brief goes to BRIEF_TO from BRIEF_FROM, so the same address
		// would make every brief count as feedback.
		if c.ownAddrs[a] {
			return c, errors.New("BRIEF_FEEDBACK_TO must differ from BRIEF_TO and BRIEF_FROM, such as a plus address")
		}
		c.plusAddr = a
		c.ownAddrs[a] = true
	}
	return c, nil
}

// feedbackAddrRe is what an address must look like to go into a Gmail search.
var feedbackAddrRe = regexp.MustCompile(`^[a-z0-9._%+=-]{1,64}@[a-z0-9-]{1,63}(\.[a-z0-9-]{1,63})+$`)

func plainAddress(s string) (string, error) {
	a := strings.ToLower(strings.TrimSpace(s))
	if !feedbackAddrRe.MatchString(a) {
		return "", errors.New("must be one plain email address")
	}
	return a, nil
}

// --- The MCP client -----------------------------------------------------------

type mcpClient struct {
	url, userAgent string
	http           *http.Client
	next           int
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	ID     json.RawMessage `json:"id"`
	Result *struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	} `json:"result"`
	Error *rpcError `json:"error"`
}

// call runs one tool and decodes the JSON in its text result into out.
// gmail-mcp's read listener is stateless, so a tools/call needs no session.
// Errors never quote what the server sent back, which could hold mail.
func (c *mcpClient) call(ctx context.Context, tool string, args, out any) error {
	c.next++
	id := c.next
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, feedbackCallWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2025-06-18")
	req.Header.Set("User-Agent", c.userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", tool, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: the read listener answered HTTP %d", tool, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxMCPResponse+1))
	if err != nil {
		return fmt.Errorf("%s: %w", tool, err)
	}
	if len(raw) > maxMCPResponse {
		return fmt.Errorf("%s: the answer was over %d MiB", tool, maxMCPResponse>>20)
	}
	var r *rpcResponse
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		r, err = fromEventStream(raw, id)
	} else {
		r = &rpcResponse{}
		err = json.Unmarshal(raw, r)
	}
	if err != nil {
		return fmt.Errorf("%s: could not read the answer: %w", tool, err)
	}
	switch {
	case r.Error != nil:
		return fmt.Errorf("%s: the read listener refused the call (JSON-RPC error %d)", tool, r.Error.Code)
	case r.Result == nil:
		return fmt.Errorf("%s: the answer had no result", tool)
	case r.Result.IsError:
		return fmt.Errorf("%s: the tool reported an error", tool)
	case len(r.Result.Content) == 0 || r.Result.Content[0].Type != "text":
		return fmt.Errorf("%s: the answer had no text", tool)
	}
	if err := json.Unmarshal([]byte(r.Result.Content[0].Text), out); err != nil {
		return fmt.Errorf("%s: the result was not the JSON expected", tool)
	}
	return nil
}

// fromEventStream finds the response to id among the stream's data lines.
func fromEventStream(raw []byte, id int) (*rpcResponse, error) {
	want := strconv.Itoa(id)
	var data strings.Builder
	flush := func() (*rpcResponse, bool) {
		defer data.Reset()
		if data.Len() == 0 {
			return nil, false
		}
		var r rpcResponse
		if json.Unmarshal([]byte(data.String()), &r) != nil || string(r.ID) != want {
			return nil, false
		}
		return &r, true
	}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64<<10), maxMCPResponse)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if r, ok := flush(); ok {
				return r, nil
			}
			continue
		}
		if rest, ok := strings.CutPrefix(line, "data:"); ok {
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(rest, " "))
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if r, ok := flush(); ok {
		return r, nil
	}
	return nil, errors.New("no response in the event stream")
}

// The shapes gmail-mcp's search_threads and read_thread return.
type fbSearch struct {
	Threads []struct {
		ID string `json:"id"`
	} `json:"threads"`
	NextPageToken string `json:"next_page_token"`
}

type fbMessage struct {
	ID          string   `json:"id"`
	From        string   `json:"from"`
	To          string   `json:"to"`
	Cc          string   `json:"cc"`
	Date        string   `json:"date"`
	Subject     string   `json:"subject"`
	Labels      []string `json:"labels"`
	Body        string   `json:"body"`
	BodyOmitted bool     `json:"body_omitted"`
	Snippet     string   `json:"snippet"`
}

type fbThread struct {
	Messages []fbMessage `json:"messages"`
}

// --- Which mail counts ----------------------------------------------------------

type feedbackReply struct {
	id    string
	sent  time.Time
	brief string // "Fri 11 Dec", the brief it answers, or "" for the plus address
	text  string // quoted text and News: lines taken off
	news  []string
}

var (
	// A reply to the brief: one or more "Re:" and then the brief's subject.
	// The day is held to the shape email.go writes ("Mon 2 Jan"), so it can
	// go into the prompt as it is.
	replySubjectRe = regexp.MustCompile(`(?i)^\s*(?:re\s*:\s*)+daily brief for ((?:mon|tue|wed|thu|fri|sat|sun) [0-9]{1,2} (?:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec))\b`)
	// A line for the news writer: "News: less crypto". A colon only, so
	// "News-worthy: ..." stays with the personal writer.
	newsLineRe = regexp.MustCompile(`(?i)^news\s*:\s*(.+)$`)
	// Where a reply's own words end and the quote of what it answers starts.
	quoteStartRe  = regexp.MustCompile(`(?i)^(-+ ?original message ?-+|begin forwarded message:|-+ ?forwarded message ?-+|_{5,}|from: .+@.+)$`)
	attributionRe = regexp.MustCompile(`(?i)^on .*\bwrote:$`)
	// Outlook's quote header: "From:" then, within a few lines, "Sent:" or
	// "Date:" and "Subject:". Its From may have no address.
	headerFromRe    = regexp.MustCompile(`(?i)^from:\s`)
	headerSentRe    = regexp.MustCompile(`(?i)^(sent|date):\s`)
	headerSubjectRe = regexp.MustCompile(`(?i)^subject:\s`)
)

// counts says whether m is feedback, and if so which brief it answers.
func (c *fbConfig) counts(m fbMessage) (brief string, ok bool) {
	if !slices.Contains(m.Labels, "SENT") || slices.ContainsFunc(m.Labels, func(l string) bool {
		return l == "TRASH" || l == "SPAM" || l == "DRAFT"
	}) {
		return "", false
	}
	if from, err := mail.ParseAddress(m.From); err != nil || !c.ownAddrs[strings.ToLower(from.Address)] || strings.EqualFold(from.Address, c.plusAddr) {
		return "", false
	}
	addrs, err := mail.ParseAddressList(joinNonEmpty(m.To, m.Cc))
	if err != nil || len(addrs) == 0 {
		return "", false
	}
	toPlus := false
	for _, a := range addrs {
		addr := strings.ToLower(a.Address)
		if !c.ownAddrs[addr] {
			return "", false
		}
		toPlus = toPlus || (c.plusAddr != "" && addr == c.plusAddr)
	}
	if sm := replySubjectRe.FindStringSubmatch(m.Subject); sm != nil {
		return titleDay(sm[1]), true
	}
	return "", toPlus
}

func titleDay(s string) string {
	f := strings.Fields(strings.ToLower(s))
	for i := range f {
		f[i] = strings.ToUpper(f[i][:1]) + f[i][1:]
	}
	return strings.Join(f, " ")
}

func joinNonEmpty(parts ...string) string {
	var out []string
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, ", ")
}

// ownWords keeps what the reader wrote and drops what their mail app added:
// the quote of the brief, its "On ... wrote:" line, a signature, and
// anything that could be mistaken for the prompt's markers.
func ownWords(body string) string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.TrimSuffix(body, "\n[truncated]")
	lines := strings.Split(body, "\n")
	kept := lines[:quoteStart(lines)]
	var out []string
	for _, line := range kept {
		t := strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				return -1
			}
			return r
		}, line))
		if strings.HasPrefix(t, "---") || strings.HasPrefix(strings.ToLower(t), "sent from my ") {
			continue
		}
		out = append(out, t)
	}
	text := strings.TrimSpace(strings.Join(out, "\n"))
	for strings.Contains(text, "\n\n\n") {
		text = strings.ReplaceAll(text, "\n\n\n", "\n\n")
	}
	if r := []rune(text); len(r) > maxFeedbackReply {
		text = strings.TrimSpace(string(r[:maxFeedbackReply])) + " [cut short]"
	}
	return text
}

// quoteStart is the index of the first line that belongs to the quote of
// what the reply answers, or len(lines). The quote may have no ">" at all:
// gmail-mcp flattens an HTML reply's blockquote, and some apps indent.
func quoteStart(lines []string) int {
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, ">") || quoteStartRe.MatchString(t) || t == "--" {
			return i
		}
		// "On Fri, 11 Dec 2026 at 05:45, Kyle <...> wrote:", wrapped over up
		// to three lines.
		for n := 1; n <= 3 && i+n <= len(lines); n++ {
			if attributionRe.MatchString(strings.Join(trimEach(lines[i:i+n]), " ")) {
				return i
			}
		}
		if headerFromRe.MatchString(t) {
			sent, subject := false, false
			for _, l := range trimEach(lines[i+1 : min(i+6, len(lines))]) {
				sent = sent || headerSentRe.MatchString(l)
				subject = subject || headerSubjectRe.MatchString(l)
			}
			if sent && subject {
				return i
			}
		}
	}
	return len(lines)
}

func trimEach(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.TrimSpace(l)
	}
	return out
}

// splitNews takes the "News:" lines out of a reply. It returns the rest, the
// lines that pass the checks, and how many were dropped. Dropped lines are
// counted, never quoted.
func splitNews(text string) (rest string, news []string, dropped int) {
	var keep []string
	for _, line := range strings.Split(text, "\n") {
		sm := newsLineRe.FindStringSubmatch(strings.TrimSpace(line))
		if sm == nil {
			keep = append(keep, line)
			continue
		}
		n := strings.TrimSpace(sm[1])
		if checkText(n, maxNewsLine) != "" || checkPrivate(n) != "" {
			dropped++
			continue
		}
		news = append(news, n)
	}
	return strings.TrimSpace(strings.Join(keep, "\n")), news, dropped
}

// --- The run ----------------------------------------------------------------------

func cmdFeedback(ctx context.Context, stdout io.Writer) error {
	c, err := loadFeedbackConfig()
	if err != nil {
		return err
	}
	return runFeedback(ctx, c, stdout)
}

func runFeedback(ctx context.Context, c fbConfig, stdout io.Writer) error {
	client := &mcpClient{url: c.readURL, userAgent: c.userAgent, http: &http.Client{}}
	// A Gmail search: the brief's subject, or the plus address. The checks in
	// counts decide; the search only narrows.
	q := fmt.Sprintf(`in:sent newer_than:%dd subject:"daily brief for"`, c.days)
	if c.plusAddr != "" {
		q = fmt.Sprintf(`in:sent newer_than:%dd {subject:"daily brief for" to:%s}`, c.days, c.plusAddr)
	}
	var threadIDs []string
	token, more := "", false
	for page := 0; page < maxFeedbackPages; page++ {
		var s fbSearch
		args := map[string]any{"query": q, "max_results": feedbackPageSize}
		if token != "" {
			args["page_token"] = token
		}
		if err := client.call(ctx, "search_threads", args, &s); err != nil {
			return err
		}
		for _, t := range s.Threads {
			threadIDs = append(threadIDs, t.ID)
		}
		if token = s.NextPageToken; token == "" {
			break
		}
		more = page == maxFeedbackPages-1
	}

	seen := map[string]bool{}
	var replies []feedbackReply
	dropped, undated, omitted := 0, 0, 0
	oldest := c.now().AddDate(0, 0, -c.days)
	for _, tid := range threadIDs {
		var th fbThread
		if err := client.call(ctx, "read_thread", map[string]any{"thread_id": tid}, &th); err != nil {
			return err
		}
		for _, m := range th.Messages {
			if m.ID == "" || seen[m.ID] {
				continue
			}
			seen[m.ID] = true
			brief, ok := c.counts(m)
			if !ok {
				continue
			}
			sent, err := mail.ParseDate(m.Date)
			if err != nil {
				undated++
				continue
			}
			if sent.Before(oldest) {
				continue
			}
			// gmail-mcp cuts older messages in a long thread to their
			// snippet: one flattened line in which the quote can't be told
			// from the reply. Such a reply is left out rather than guessed at.
			if m.BodyOmitted {
				omitted++
				continue
			}
			text, news, d := splitNews(ownWords(m.Body))
			dropped += d
			if text == "" && len(news) == 0 {
				continue
			}
			replies = append(replies, feedbackReply{id: m.ID, sent: sent, brief: brief, text: text, news: news})
		}
	}
	sort.SliceStable(replies, func(i, j int) bool { return replies[i].sent.After(replies[j].sent) })

	block, shown := personalFeedback(replies, c.loc)
	if _, err := io.WriteString(stdout, block); err != nil {
		return err
	}
	// A news file that can't be written costs the news its feedback, not
	// your day: brief-agent keeps the last file it was given.
	if err := writeNewsFeedback(c.newsPath, replies, c.loc); err != nil {
		log.Printf("feedback: could not write the news feedback file, so the news keeps the last one: %v", err)
	}
	log.Printf("feedback: %d replies in the last %d days, %d for your day, %d news lines refused by the checks, %d without a date, %d too long to read in their thread",
		len(replies), c.days, shown, dropped, undated, omitted)
	if more {
		log.Printf("feedback: the search found more than %d threads, so older replies were not read; lower FEEDBACK_DAYS", maxFeedbackPages*feedbackPageSize)
	}
	return nil
}

// personalFeedback is the block for the "your day" writer, newest first,
// with the oldest replies left out past maxFeedbackBytes.
func personalFeedback(replies []feedbackReply, loc *time.Location) (string, int) {
	var b strings.Builder
	shown := 0
	for _, r := range replies {
		if r.text == "" {
			continue
		}
		var e strings.Builder
		fmt.Fprintf(&e, "- Sent %s", r.sent.In(loc).Format("Mon 2 Jan 2006"))
		if r.brief != "" {
			fmt.Fprintf(&e, ", in reply to the brief for %s", r.brief)
		}
		e.WriteString(":\n")
		for _, line := range strings.Split(r.text, "\n") {
			e.WriteString("  " + line + "\n")
		}
		if b.Len()+e.Len() > maxFeedbackBytes {
			break
		}
		b.WriteString(e.String())
		shown++
	}
	return b.String(), shown
}

// writeNewsFeedback replaces the news writer's file in one rename. With no
// News: lines it is written empty, so feedback that has aged out stops
// steering the news.
func writeNewsFeedback(path string, replies []feedbackReply, loc *time.Location) error {
	var b strings.Builder
	have := map[string]bool{}
	full := false
	for _, r := range replies {
		for _, n := range r.news {
			key := strings.ToLower(n)
			if full || have[key] {
				continue
			}
			line := fmt.Sprintf("- %s: %s\n", r.sent.In(loc).Format("2 Jan 2006"), n)
			if b.Len()+len(line) > maxNewsBytes {
				full = true
				continue
			}
			have[key] = true
			b.WriteString(line)
		}
	}
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".news-feedback-*")
	if err != nil {
		return fmt.Errorf("could not write the news feedback: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.WriteString(b.String()); err != nil {
		f.Close()
		return fmt.Errorf("could not write the news feedback: %w", err)
	}
	if err := f.Chmod(0o644); err != nil {
		f.Close()
		return fmt.Errorf("could not write the news feedback: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("could not write the news feedback: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("could not write the news feedback: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("could not write the news feedback: %w", err)
	}
	return nil
}

// newsFileLineRe is a line of the news feedback file as writeNewsFeedback
// writes it.
var newsFileLineRe = regexp.MustCompile(`^- ([0-9]{1,2} [A-Z][a-z]{2} [0-9]{4}): (.+)$`)

// cmdCheckNewsFeedback is `daily-brief check-news-feedback FILE`, run by
// write.sh in brief-agent. It prints the lines of the news feedback file that
// pass the same checks feedback.go applied when it wrote them, and drops the
// rest. brief-agent has the web, so it checks again rather than trust the
// container that reads the mail. A missing file prints nothing.
// Lines dated more than maxFeedbackDays before now are dropped, so a file
// that brief-personal stops rewriting (BRIEF_PERSONAL turned off, or Gmail
// failing for weeks) ages out rather than steering the news for ever.
func cmdCheckNewsFeedback(path string, now time.Time, w io.Writer) error {
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errors.New("the news feedback file is not a plain file")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxNewsBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > maxNewsBytes {
		return fmt.Errorf("the news feedback file is over %d bytes", maxNewsBytes)
	}
	var out strings.Builder
	dropped, old := 0, 0
	oldest := now.AddDate(0, 0, -maxFeedbackDays-1)
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "" {
			continue
		}
		m := newsFileLineRe.FindStringSubmatch(line)
		if m == nil || checkText(m[2], maxNewsLine) != "" || checkPrivate(m[2]) != "" {
			dropped++
			continue
		}
		if day, err := time.Parse("2 Jan 2006", m[1]); err != nil {
			dropped++
			continue
		} else if day.Before(oldest) {
			old++
			continue
		}
		out.WriteString(line + "\n")
	}
	if dropped > 0 {
		log.Printf("check-news-feedback: dropped %d lines that did not pass the checks", dropped)
	}
	if old > 0 {
		log.Printf("check-news-feedback: dropped %d lines older than %d days", old, maxFeedbackDays)
	}
	_, err = io.WriteString(w, out.String())
	return err
}
