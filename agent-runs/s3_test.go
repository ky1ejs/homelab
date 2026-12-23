package main

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The two GET examples in AWS's Signature Version 4 guide for S3:
// https://docs.aws.amazon.com/AmazonS3/latest/API/sig-v4-header-based-auth.html
const (
	awsKeyID  = "AKIAIOSFODNN7EXAMPLE"
	awsSecret = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
)

func TestSignMatchesAWSExamples(t *testing.T) {
	at := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name, url, rng, signed, sig string
	}{
		{
			name:   "GET Object",
			url:    "https://examplebucket.s3.amazonaws.com/test.txt",
			rng:    "bytes=0-9",
			signed: "host;range;x-amz-content-sha256;x-amz-date",
			sig:    "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41",
		},
		{
			name:   "GET Bucket (List Objects)",
			url:    "https://examplebucket.s3.amazonaws.com/?" + canonicalQuery(url.Values{"max-keys": {"2"}, "prefix": {"J"}}),
			signed: "host;x-amz-content-sha256;x-amz-date",
			sig:    "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, c.url, nil)
			if err != nil {
				t.Fatal(err)
			}
			if c.rng != "" {
				req.Header.Set("Range", c.rng)
			}
			sign(req, awsKeyID, awsSecret, "us-east-1", "s3", at)
			want := "AWS4-HMAC-SHA256 Credential=" + awsKeyID + "/20130524/us-east-1/s3/aws4_request, SignedHeaders=" +
				c.signed + ", Signature=" + c.sig
			if got := req.Header.Get("Authorization"); got != want {
				t.Errorf("Authorization\n got %s\nwant %s", got, want)
			}
		})
	}
}

func TestURIEncode(t *testing.T) {
	cases := []struct {
		in    string
		slash bool
		want  string
	}{
		{"v1/2026-12-18/a_b.~c", false, "v1/2026-12-18/a_b.~c"},
		{"v1/a b", true, "v1%2Fa%20b"},
		{"a+b=c&d", true, "a%2Bb%3Dc%26d"},
		{"é", true, "%C3%A9"},
	}
	for _, c := range cases {
		if got := uriEncode(c.in, c.slash); got != c.want {
			t.Errorf("uriEncode(%q, %v) = %q, want %q", c.in, c.slash, got, c.want)
		}
	}
}

func TestNewS3StoreRefusesBadSettings(t *testing.T) {
	cases := map[string][4]string{
		"http":          {"http://x.example", "b", "k", "s"},
		"path":          {"https://x.example/bucket", "b", "k", "s"},
		"query":         {"https://x.example?a=1", "b", "k", "s"},
		"userinfo":      {"https://u:p@x.example", "b", "k", "s"},
		"empty bucket":  {"https://x.example", "", "k", "s"},
		"bucket slash":  {"https://x.example", "b/c", "k", "s"},
		"no key":        {"https://x.example", "b", "", "s"},
		"no secret":     {"https://x.example", "b", "k", ""},
		"no endpoint":   {"", "b", "k", "s"},
		"bucket ?":      {"https://x.example", "b?x", "k", "s"},
		"bucket escape": {"https://x.example", "b%2F", "k", "s"},
	}
	for name, c := range cases {
		if _, err := newS3Store(c[0], c[1], c[2], c[3]); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := newS3Store("https://x.example/", "b", "k", "s"); err != nil {
		t.Errorf("a trailing slash: %v", err)
	}
}

// testS3 serves ListObjectsV2 in two pages and GET for one object, and
// checks each request is signed with the store's key.
func testS3(t *testing.T) (*s3Store, *httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.RequestURI())
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=key-id/") || !strings.Contains(auth, "/auto/s3/aws4_request") {
			http.Error(w, "unsigned", http.StatusForbidden)
			return
		}
		switch {
		case r.URL.Path == "/bucket" && r.URL.Query().Get("list-type") == "2":
			if r.URL.Query().Get("prefix") != "v1/" {
				http.Error(w, "prefix", http.StatusBadRequest)
				return
			}
			if r.URL.Query().Get("continuation-token") == "" {
				io.WriteString(w, `<ListBucketResult><Contents><Key>v1/2026-12-18/a.tar.age</Key><Size>3</Size><ETag>"abc"</ETag><LastModified>2026-12-18T10:00:00.000Z</LastModified></Contents>`+
					`<IsTruncated>true</IsTruncated><NextContinuationToken>t+1/=</NextContinuationToken></ListBucketResult>`)
				return
			}
			if r.URL.Query().Get("continuation-token") != "t+1/=" {
				http.Error(w, "token", http.StatusBadRequest)
				return
			}
			io.WriteString(w, `<ListBucketResult><Contents><Key>v1/2026-12-18/b.tar.age</Key><Size>5</Size><ETag>"def-2"</ETag></Contents>`+
				`<IsTruncated>false</IsTruncated></ListBucketResult>`)
		case r.URL.Path == "/bucket/v1/2026-12-18/a.tar.age":
			io.WriteString(w, "abc")
		case r.URL.Path == "/bucket/moved":
			http.Redirect(w, r, "https://elsewhere.example/", http.StatusFound)
		default:
			http.Error(w, "<Error><Code>NoSuchKey</Code>\n</Error>", http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	s, err := newS3Store(srv.URL, "bucket", "key-id", "secret")
	if err != nil {
		t.Fatal(err)
	}
	// The test server's own certificate, and the store's no-redirect rule.
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: tr.TLSClientConfig.RootCAs}
	s.client.Transport = tr
	return s, srv, &seen
}

func TestS3ListFollowsContinuationTokens(t *testing.T) {
	s, _, seen := testS3(t)
	objs, err := s.List(context.Background(), "v1/")
	if err != nil {
		t.Fatal(err)
	}
	got := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	if len(objs) != 2 || objs[0] != (Object{"v1/2026-12-18/a.tar.age", 3, "abc", got}) ||
		objs[1] != (Object{"v1/2026-12-18/b.tar.age", 5, "def-2", time.Time{}}) {
		t.Errorf("objects: %+v", objs)
	}
	if len(*seen) != 2 || !strings.Contains((*seen)[1], "continuation-token=t%2B1%2F%3D") {
		t.Errorf("requests: %v", *seen)
	}
}

func TestS3Get(t *testing.T) {
	s, _, _ := testS3(t)
	rc, err := s.Get(context.Background(), "v1/2026-12-18/a.tar.age")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if b, _ := io.ReadAll(rc); string(b) != "abc" {
		t.Errorf("body %q", b)
	}
}

func TestS3ErrorsSayWhy(t *testing.T) {
	s, _, _ := testS3(t)
	_, err := s.Get(context.Background(), "missing")
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") || !strings.Contains(err.Error(), "NoSuchKey") ||
		strings.Contains(err.Error(), "\n") {
		t.Errorf("error: %v", err)
	}
}

func TestS3DoesNotFollowRedirects(t *testing.T) {
	s, _, seen := testS3(t)
	if _, err := s.Get(context.Background(), "moved"); err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Errorf("error: %v", err)
	}
	if len(*seen) != 1 {
		t.Errorf("requests: %v", *seen)
	}
}

func TestS3ListRefusesARepeatedToken(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<ListBucketResult><IsTruncated>true</IsTruncated><NextContinuationToken>same</NextContinuationToken></ListBucketResult>`)
	}))
	defer srv.Close()
	s, err := newS3Store(srv.URL, "bucket", "k", "s")
	if err != nil {
		t.Fatal(err)
	}
	s.client.Transport = srv.Client().Transport
	if _, err := s.List(context.Background(), "v1/"); err == nil || !strings.Contains(err.Error(), "continuation token") {
		t.Errorf("error: %v", err)
	}
}
