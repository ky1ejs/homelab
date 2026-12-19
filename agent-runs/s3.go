package main

// The bucket, read through its S3 API: ListObjectsV2 and GetObject, signed
// with AWS Signature Version 4, which Cloudflare R2 takes with region "auto".
//
// Written here rather than taken from minio-go or the AWS SDK: those bring a
// dozen or more modules for two read-only calls, and a signing mistake here
// fails closed (R2 answers 403), so it cannot leak the secret or write
// anything. s3_test.go checks the signer against AWS's published examples.
//
// This process holds a token that can read the bucket, never one that writes
// it (README: The tokens). Nothing here sends a PUT or a DELETE.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Object is one listed object.
type Object struct {
	Key  string
	Size int64
	ETag string
	// When the bucket received the object: the bucket's own time, not the
	// uploader's. Zero when the listing did not give one.
	LastModified time.Time
}

// Store is the bucket. The fake in fakes_test.go stands in for it.
type Store interface {
	List(ctx context.Context, prefix string) ([]Object, error)
	Get(ctx context.Context, key string) (io.ReadCloser, error)
}

// s3Store reads one bucket over HTTPS.
type s3Store struct {
	endpoint *url.URL // scheme and host only
	bucket   string
	keyID    string
	secret   string
	region   string
	client   *http.Client
	now      func() time.Time
}

func newS3Store(endpoint, bucket, keyID, secret string) (*s3Store, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("AGENT_RUNS_ENDPOINT: %w", err)
	}
	if u.Scheme != "https" || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil {
		return nil, errors.New("AGENT_RUNS_ENDPOINT must be https://<host> and nothing more")
	}
	if bucket == "" || strings.ContainsAny(bucket, "/?#% ") {
		return nil, errors.New("AGENT_RUNS_BUCKET must be a bucket name")
	}
	if keyID == "" || secret == "" {
		return nil, errors.New("AGENT_RUNS_ACCESS_KEY_ID and AGENT_RUNS_SECRET_ACCESS_KEY are both needed")
	}
	return &s3Store{
		endpoint: &url.URL{Scheme: u.Scheme, Host: u.Host},
		bucket:   bucket,
		keyID:    keyID,
		secret:   secret,
		region:   "auto",
		// No redirects: a signed request goes to the endpoint and nowhere else.
		client: &http.Client{
			Timeout:       10 * time.Minute,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		now: time.Now,
	}, nil
}

// emptyHash is the SHA-256 of an empty body: every request here is a GET.
const emptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func (s *s3Store) request(ctx context.Context, key string, query url.Values) (*http.Response, error) {
	u := *s.endpoint
	u.Path = "/" + s.bucket + "/" + key
	if key == "" {
		u.Path = "/" + s.bucket
	}
	u.RawPath = uriEncode(u.Path, false)
	u.RawQuery = canonicalQuery(query)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	sign(req, s.keyID, s.secret, s.region, "s3", s.now())
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		return nil, fmt.Errorf("%s: HTTP %d: %s", u.Path, resp.StatusCode, oneLine(string(b)))
	}
	return resp, nil
}

type listResult struct {
	Contents []struct {
		Key          string `xml:"Key"`
		Size         int64  `xml:"Size"`
		ETag         string `xml:"ETag"`
		LastModified string `xml:"LastModified"`
	} `xml:"Contents"`
	IsTruncated           bool   `xml:"IsTruncated"`
	NextContinuationToken string `xml:"NextContinuationToken"`
}

// List returns every object under prefix, following continuation tokens.
func (s *s3Store) List(ctx context.Context, prefix string) ([]Object, error) {
	var out []Object
	token := ""
	for page := 0; ; page++ {
		if page >= 10000 {
			return nil, errors.New("list: over 10,000 pages, stopping")
		}
		q := url.Values{"list-type": {"2"}, "prefix": {prefix}}
		if token != "" {
			q.Set("continuation-token", token)
		}
		resp, err := s.request(ctx, "", q)
		if err != nil {
			return nil, fmt.Errorf("list: %w", err)
		}
		var r listResult
		err = xml.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&r)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("list: %w", err)
		}
		for _, c := range r.Contents {
			o := Object{Key: c.Key, Size: c.Size, ETag: strings.Trim(c.ETag, `"`)}
			if t, err := time.Parse(time.RFC3339Nano, c.LastModified); err == nil {
				o.LastModified = t
			}
			out = append(out, o)
		}
		if !r.IsTruncated {
			return out, nil
		}
		if r.NextContinuationToken == "" || r.NextContinuationToken == token {
			return nil, errors.New("list: truncated with no new continuation token")
		}
		token = r.NextContinuationToken
	}
}

// Get returns the object's body. The caller closes it.
func (s *s3Store) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	resp, err := s.request(ctx, key, nil)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// sign adds Signature Version 4 headers to a body-less request, as
// https://docs.aws.amazon.com/AmazonS3/latest/API/sig-v4-header-based-auth.html
// describes. It signs host, x-amz-content-sha256, x-amz-date and any Range.
func sign(req *http.Request, keyID, secret, region, service string, now time.Time) {
	amzDate := now.UTC().Format("20060102T150405Z")
	day := amzDate[:8]
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", emptyHash)

	headers := map[string]string{
		"host":                 req.URL.Host,
		"x-amz-content-sha256": emptyHash,
		"x-amz-date":           amzDate,
	}
	if r := req.Header.Get("Range"); r != "" {
		headers["range"] = r
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var canonHeaders strings.Builder
	for _, k := range names {
		canonHeaders.WriteString(k + ":" + strings.TrimSpace(headers[k]) + "\n")
	}
	signed := strings.Join(names, ";")

	canonical := strings.Join([]string{
		req.Method,
		req.URL.EscapedPath(),
		req.URL.RawQuery,
		canonHeaders.String(),
		signed,
		emptyHash,
	}, "\n")
	scope := day + "/" + region + "/" + service + "/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hexSHA256(canonical)

	k := hmacSHA256([]byte("AWS4"+secret), day)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, service)
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))

	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+keyID+"/"+scope+
		", SignedHeaders="+signed+", Signature="+sig)
}

func hmacSHA256(key []byte, msg string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(msg))
	return h.Sum(nil)
}

func hexSHA256(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// canonicalQuery sorts and encodes a query the way SigV4 signs it, and the
// request sends exactly that string, so the two cannot disagree.
func canonicalQuery(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vs := append([]string(nil), q[k]...)
		sort.Strings(vs)
		for _, v := range vs {
			parts = append(parts, uriEncode(k, true)+"="+uriEncode(v, true))
		}
	}
	return strings.Join(parts, "&")
}

// uriEncode is SigV4's UriEncode: every byte but A-Z a-z 0-9 - . _ ~ is
// percent-encoded, and "/" too unless it separates a path.
func uriEncode(s string, slash bool) string {
	const hexd = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'A' <= c && c <= 'Z', 'a' <= c && c <= 'z', '0' <= c && c <= '9',
			c == '-', c == '.', c == '_', c == '~':
			b.WriteByte(c)
		case c == '/' && !slash:
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hexd[c>>4])
			b.WriteByte(hexd[c&15])
		}
	}
	return b.String()
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}
