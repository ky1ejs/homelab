package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// The one Fly.io call this server makes: GET /api/v1/apps/<app>/logs, the
// endpoint `fly logs --no-tail` polls (superfly/fly-go resource_logs.go,
// GetAppLogs). It answers with a page of the app's buffered log lines and a
// next_token; asking again with that token gives the lines after them, and
// an empty page means there are no more yet. Fly keeps only recent lines
// there, so this reads the recent past, not history.
//
// Nothing here can change anything at Fly: the client has no other method,
// the token is refused at start unless it is read-only (token.go), and the
// egress transport reaches no other host.

const (
	flyAPIBase = "https://" + flyAPIHost

	// Bounds on one read. A page is Fly's choice of size; these stop a busy
	// app's buffer, or a token that never stops changing, from turning one
	// tool call into minutes of requests.
	maxPages    = 40
	readTimeout = 25 * time.Second
	// A page larger than this is not a log page.
	maxPageBytes = 4 << 20
)

type logLine struct {
	Time     time.Time // zero when Fly's timestamp did not parse
	RawTime  string
	Region   string
	Instance string
	Level    string
	Message  string
	// Cut says Message was cut short when it arrived, before cleaning.
	Cut bool
}

// The page's shape, from fly-go's getLogsResponse. Field names match
// case-insensitively, as fly-go's untagged struct does.
type logsPage struct {
	Data []struct {
		Attributes struct {
			Timestamp string
			Message   string
			Level     string
			Instance  string
			Region    string
			Meta      struct {
				Instance string
				Region   string
			}
		}
	}
	Meta struct {
		NextToken string `json:"next_token"`
	}
}

// flyError is Fly's answer when it was not 200. Only the status reaches the
// model, in a fixed sentence (refusalFor in tools.go); the body is for the log.
type flyError struct {
	status int
	body   string
}

func (e *flyError) Error() string {
	return fmt.Sprintf("fly api: status %d: %s", e.status, e.body)
}

type flyClient struct {
	base string // flyAPIBase; tests point it at a stand-in
	http *http.Client
	auth string // the Authorization header value; never logged or returned
}

// page fetches one page. region and machine are filters Fly applies.
func (f *flyClient) page(ctx context.Context, app, token, region, machine string) ([]logLine, string, error) {
	q := url.Values{}
	q.Set("next_token", token)
	if machine != "" {
		q.Set("instance", machine)
	}
	if region != "" {
		q.Set("region", region)
	}
	u := fmt.Sprintf("%s/api/v1/apps/%s/logs?%s", f.base, url.PathEscape(app), q.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", f.auth)
	req.Header.Set("Accept", "application/json")
	res, err := f.http.Do(req)
	if err != nil {
		return nil, "", f.scrub(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		// Redact before cutting, so a token cut in half is still found.
		return nil, "", &flyError{status: res.StatusCode, body: oneLine(f.redact(string(b)), 200)}
	}
	var p logsPage
	dec := json.NewDecoder(io.LimitReader(res.Body, maxPageBytes+1))
	if err := dec.Decode(&p); err != nil {
		return nil, "", fmt.Errorf("fly api: reading the page: %w", err)
	}
	out := make([]logLine, 0, len(p.Data))
	for _, d := range p.Data {
		a := d.Attributes
		// Cut every field to what render could show of it now, so a page of
		// huge lines does not stay in memory for the rest of the read: only
		// this page's decoded copy is ever whole.
		l := logLine{RawTime: cutBytes(a.Timestamp, 64), Level: cutBytes(a.Level, 64),
			Instance: cutBytes(a.Instance, 64), Region: cutBytes(a.Region, 64)}
		l.Message = cutBytes(a.Message, maxMessageBytes)
		l.Cut = len(l.Message) < len(a.Message)
		if l.Instance == "" {
			l.Instance = cutBytes(a.Meta.Instance, 64)
		}
		if l.Region == "" {
			l.Region = cutBytes(a.Meta.Region, 64)
		}
		if t, err := time.Parse(time.RFC3339Nano, a.Timestamp); err == nil {
			l.Time = t.UTC()
		}
		out = append(out, l)
	}
	return out, p.Meta.NextToken, nil
}

type logQuery struct {
	App     string
	Machine string
	Region  string
	Lines   int           // the newest this many lines are kept
	Since   time.Duration // zero: no time filter
}

type logResult struct {
	Lines []logLine
	Pages int
	// Seen counts every line Fly returned, before the since filter and the
	// line limit.
	Seen int
	// Cut says why the read stopped before an empty page, or "" when it
	// reached one: newer lines than these may exist.
	Cut string
}

// read pages through the app's buffer, oldest first as Fly returns it, and
// keeps the newest q.Lines lines that pass the since filter.
func (f *flyClient) read(ctx context.Context, q logQuery, now time.Time) (*logResult, error) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	var cutoff time.Time
	if q.Since > 0 {
		cutoff = now.Add(-q.Since)
	}
	res := &logResult{}
	token := ""
	for {
		if res.Pages == maxPages {
			res.Cut = fmt.Sprintf("stopped after %d pages", maxPages)
			break
		}
		lines, next, err := f.page(ctx, q.App, token, q.Region, q.Machine)
		if err != nil {
			if res.Pages == 0 {
				return nil, err
			}
			// What arrived is still worth showing; say the rest did not.
			res.Cut = "Fly's answer failed partway"
			if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
				res.Cut = fmt.Sprintf("stopped at the %s time limit", readTimeout)
			}
			break
		}
		res.Pages++
		if len(lines) == 0 {
			break
		}
		res.Seen += len(lines)
		for _, l := range lines {
			if !cutoff.IsZero() && !l.Time.IsZero() && l.Time.Before(cutoff) {
				continue
			}
			res.Lines = append(res.Lines, l)
		}
		if len(res.Lines) > q.Lines {
			res.Lines = append(res.Lines[:0], res.Lines[len(res.Lines)-q.Lines:]...)
		}
		// No token, or the same one again, would ask for this page again.
		if next == "" || next == token {
			break
		}
		token = next
	}
	// Fly's order within and across pages is by time as far as is known;
	// sorting makes it so whatever the pages did. Only when every time
	// parsed, since a line with no time cannot be placed, and stable, so
	// lines with the same time keep Fly's order.
	allTimed := true
	for _, l := range res.Lines {
		allTimed = allTimed && !l.Time.IsZero()
	}
	if allTimed {
		sort.SliceStable(res.Lines, func(i, j int) bool { return res.Lines[i].Time.Before(res.Lines[j].Time) })
	}
	return res, nil
}

// redact takes the token out of s wherever it appears: whole, without its
// scheme, each comma-separated part on its own, and each part's base64
// without its prefix. Each part is a credential to Fly by itself. Fly has no
// reason to echo any of it; this is in case it ever does.
func (f *flyClient) redact(s string) string {
	if f.auth == "" {
		return s
	}
	s = strings.ReplaceAll(s, f.auth, "[token]")
	_, bare, _ := strings.Cut(f.auth, " ")
	if bare == "" {
		return s
	}
	s = strings.ReplaceAll(s, bare, "[token]")
	for _, part := range strings.Split(bare, ",") {
		if part == "" {
			continue
		}
		s = strings.ReplaceAll(s, part, "[token]")
		if _, b64, ok := strings.Cut(part, "_"); ok && len(b64) >= 16 {
			s = strings.ReplaceAll(s, b64, "[token]")
		}
	}
	return s
}

// scrub keeps a transport error's kind but takes the token out of its text.
// Go's url.Error names the URL, which holds no token, but the error chain
// below it is the dependencies' to word.
func (f *flyClient) scrub(err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return err
	}
	return errors.New(f.redact(err.Error()))
}

// cutBytes keeps at most max bytes of s, on a character boundary. The copy
// lets the page's decoded string go.
func cutBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.Clone(s[:cut])
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > max {
		s = s[:max]
	}
	return s
}
