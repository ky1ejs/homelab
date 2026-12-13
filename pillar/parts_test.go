package main

// The pieces that touch the outside, checked against stand-ins: the registry
// read against an httptest server, the gh and docker argv against a recording
// runner, the health check against an httptest server, the email's bytes, the
// state files and the settings.

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// --- registry --------------------------------------------------------------

func fakeGHCR(t *testing.T, tokenStatus int, digest string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			if r.URL.Query().Get("scope") != "repository:ky1ejs/pillar-service:pull" {
				t.Errorf("scope %q", r.URL.Query().Get("scope"))
			}
			w.WriteHeader(tokenStatus)
			w.Write([]byte(`{"token":"anon"}`))
		case r.URL.Path == "/v2/ky1ejs/pillar-service/manifests/main":
			if r.Method != http.MethodHead {
				t.Errorf("method %s, want HEAD", r.Method)
			}
			if r.Header.Get("Authorization") != "Bearer anon" {
				t.Errorf("auth %q", r.Header.Get("Authorization"))
			}
			if !strings.Contains(r.Header.Get("Accept"), "application/vnd.oci.image.index.v1+json") {
				t.Errorf("accept %q", r.Header.Get("Accept"))
			}
			w.Header().Set("Docker-Content-Digest", digest)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestRegistryDigest(t *testing.T) {
	srv := fakeGHCR(t, 200, digA)
	defer srv.Close()
	g := newGHCR()
	g.base = srv.URL
	d, err := g.Digest(context.Background())
	if err != nil || d != digA {
		t.Fatalf("Digest = %q, %v", d, err)
	}
}

func TestRegistryPrivatePackage(t *testing.T) {
	srv := fakeGHCR(t, 403, digA)
	defer srv.Close()
	g := newGHCR()
	g.base = srv.URL
	if _, err := g.Digest(context.Background()); err == nil || !strings.Contains(err.Error(), "still public") {
		t.Fatalf("err = %v", err)
	}
}

func TestRegistryBadDigest(t *testing.T) {
	for _, d := range []string{"", "sha256:short", "sha512:" + strings.Repeat("a", 128), digA + " extra"} {
		srv := fakeGHCR(t, 200, d)
		g := newGHCR()
		g.base = srv.URL
		if got, err := g.Digest(context.Background()); err == nil {
			t.Errorf("accepted %q as %q", d, got)
		}
		srv.Close()
	}
}

// --- gh and docker argv ----------------------------------------------------

type call struct {
	env  []string
	name string
	args []string
}

func recorder(calls *[]call, err error) runner {
	return func(_ context.Context, env []string, name string, args ...string) (string, error) {
		*calls = append(*calls, call{env, name, args})
		return "output", err
	}
}

func TestVerifyIsTheBriefsCommand(t *testing.T) {
	var calls []call
	g := gh{run: recorder(&calls, nil), token: "github_pat_x", home: "/tmp/agent"}
	if _, err := g.Verify(context.Background(), digA); err != nil {
		t.Fatal(err)
	}
	got := calls[0].name + " " + strings.Join(calls[0].args, " ")
	want := "gh attestation verify oci://ghcr.io/ky1ejs/pillar-service@" + digA +
		" --repo ky1ejs/pillar" +
		" --signer-workflow ky1ejs/pillar/.github/workflows/image.yml" +
		" --source-ref refs/heads/main" +
		" --deny-self-hosted-runners" +
		" --bundle-from-oci"
	if got != want {
		t.Fatalf("ran\n  %s\nwant\n  %s", got, want)
	}
	env := strings.Join(calls[0].env, "\n")
	if !strings.Contains(env, "GH_TOKEN=github_pat_x") || strings.Contains(env, "DOCKER_HOST") {
		t.Fatalf("env:\n%s", env)
	}
}

func TestVerifyFailurePassesOutput(t *testing.T) {
	var calls []call
	g := gh{run: recorder(&calls, errors.New("exit status 1")), token: "t", home: "/tmp"}
	out, err := g.Verify(context.Background(), digA)
	if err == nil || out != "output" {
		t.Fatalf("out %q err %v", out, err)
	}
}

func TestDockerArgv(t *testing.T) {
	var calls []call
	d := docker{run: recorder(&calls, nil), host: "unix:///var/run/docker.sock", home: "/tmp/agent", stackDir: "/share/homelab/pillar"}
	ctx := context.Background()
	d.Pull(ctx, ref(digA))
	d.Tag(ctx, ref(digA), localTag)
	d.Up(ctx)
	d.Stop(ctx)
	d.Retire(ctx)
	compose := "compose -p pillar --project-directory /share/homelab/pillar -f /share/homelab/pillar/docker-compose.yml "
	want := []string{
		"pull --quiet ghcr.io/ky1ejs/pillar-service@" + digA,
		"tag ghcr.io/ky1ejs/pillar-service@" + digA + " pillar-service:running",
		compose + "up -d --no-deps --force-recreate pillar",
		compose + "stop pillar",
		compose + "rm --stop --force pillar",
		"image rm pillar-service:running",
	}
	if len(calls) != len(want) {
		t.Fatalf("%d calls, want %d", len(calls), len(want))
	}
	for i, c := range calls {
		if got := strings.Join(c.args, " "); got != want[i] {
			t.Errorf("call %d: docker %s\nwant docker %s", i, got, want[i])
		}
		// Only these three, so compose interpolates from .env alone.
		wantEnv := []string{"PATH=" + execPath, "HOME=/tmp/agent", "DOCKER_HOST=unix:///var/run/docker.sock"}
		if !reflect.DeepEqual(c.env, wantEnv) {
			t.Errorf("call %d env %v", i, c.env)
		}
	}
}

func TestDockerErrorCarriesOutput(t *testing.T) {
	var calls []call
	d := docker{run: recorder(&calls, errors.New("exit status 1")), host: "h", home: "/tmp", stackDir: "/s"}
	err := d.Pull(context.Background(), ref(digA))
	if err == nil || !strings.Contains(err.Error(), "output") {
		t.Fatalf("err = %v", err)
	}
}

// --- health check ----------------------------------------------------------

func fastHealth(url string, timeout time.Duration) healthz {
	h := newHealthz(timeout)
	h.url, h.every = url, 5*time.Millisecond
	return h
}

func TestHealthyNeedsAStreak(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// 200, 503, then 200s: the streak restarts after the 503.
		if n.Add(1) == 2 {
			w.WriteHeader(503)
		}
	}))
	defer srv.Close()
	if err := fastHealth(srv.URL, 2*time.Second).Healthy(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := n.Load(); got != 5 {
		t.Fatalf("%d requests, want 5", got)
	}
}

func TestUnhealthyTimesOutWithTheLastAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(503)
	}))
	defer srv.Close()
	err := fastHealth(srv.URL, 100*time.Millisecond).Healthy(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("err = %v", err)
	}
}

func TestHealthDoesNotFollowRedirects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			http.Redirect(w, r, "/ok", http.StatusFound)
		}
	}))
	defer srv.Close()
	err := fastHealth(srv.URL+"/healthz", 100*time.Millisecond).Healthy(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Fatalf("err = %v", err)
	}
}

// --- mail ------------------------------------------------------------------

func TestMailMessage(t *testing.T) {
	m := smtpMailer{from: "Pillar <me@example.com>", to: "me@example.com",
		now: func() time.Time { return time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC) }}
	msg, err := m.build("Pillar: sha256:aaaa rolled back", "line one\nline two\n")
	if err != nil {
		t.Fatal(err)
	}
	s := string(msg)
	for _, want := range []string{"From: Pillar <me@example.com>\r\n", "To: me@example.com\r\n",
		"Subject: Pillar: sha256:aaaa rolled back\r\n", "line one\r\nline two\r\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("message lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(strings.ReplaceAll(s, "\r\n", ""), "\n") {
		t.Error("bare LF in message")
	}
}

func TestMailSubjectCannotAddHeaders(t *testing.T) {
	m := smtpMailer{from: "me@example.com", to: "me@example.com", now: time.Now}
	msg, err := m.build("x\r\nBcc: someone@example.org", "b")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(msg), "\r\nBcc:") {
		t.Fatalf("header injected:\n%s", msg)
	}
}

func TestMailRefusesPublicAddress(t *testing.T) {
	// A listener on a non-private address can't be made in a test, so
	// check the other half: a private one is dialled. The public refusal
	// is the same comparison monitoring/mail.go makes.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			c.Write([]byte("554 no\r\n"))
			c.Close()
		}
	}()
	m := smtpMailer{addr: ln.Addr().String(), from: "me@example.com", to: "me@example.com", now: time.Now}
	err = m.Send("s", "b")
	if err == nil || strings.Contains(err.Error(), "not a private address") {
		t.Fatalf("loopback was refused or the greeting was accepted: %v", err)
	}
}

// --- state -----------------------------------------------------------------

func TestStateRoundTrip(t *testing.T) {
	s := store{dir: t.TempDir()}
	if st, err := s.load(); err != nil || st.Running != "" || len(st.Refused) != 0 {
		t.Fatalf("empty folder: %+v %v", st, err)
	}
	s.set("running", digA)
	s.set("healthy", digB)
	s.refuse(time.Unix(0, 0), digC, "unhealthy: line one\nline two")
	st, err := s.load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Running != digA || st.Healthy != digB || st.Refused[digC] != "unhealthy: line one line two" {
		t.Fatalf("%+v", st)
	}
	s.set("running", "")
	if st, _ := s.load(); st.Running != "" {
		t.Fatal("running not cleared")
	}
	if err := s.set("running", "latest"); err == nil {
		t.Fatal("recorded a non-digest")
	}
}

func TestStateIgnoresHandEdits(t *testing.T) {
	s := store{dir: t.TempDir()}
	os.WriteFile(filepath.Join(s.dir, "healthy"), []byte("main\n"), 0o644)
	os.WriteFile(filepath.Join(s.dir, "refused.log"), []byte("garbage\n2026 notadigest x\n"), 0o644)
	st, err := s.load()
	if err != nil || st.Healthy != "" || len(st.Refused) != 0 {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestHealthcheck(t *testing.T) {
	c := config{stateDir: t.TempDir(), interval: 5 * time.Minute}
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	if healthy(c, now) == 0 {
		t.Fatal("healthy with no check yet")
	}
	store{dir: c.stateDir}.checked(now.Add(-10 * time.Minute))
	if healthy(c, now) != 0 {
		t.Fatal("unhealthy 10m after a check at a 5m interval")
	}
	if healthy(c, now.Add(10*time.Minute)) == 0 {
		t.Fatal("healthy 20m after a check at a 5m interval")
	}
}

// --- settings --------------------------------------------------------------

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func goodEnv() map[string]string {
	return map[string]string{
		"STACK_DIR":               "/share/homelab/pillar",
		"GH_TOKEN":                "github_pat_x",
		"PILLAR_DEPLOY_MAIL_FROM": "Pillar deploy <me@example.com>",
		"PILLAR_DEPLOY_MAIL_TO":   "me@example.com",
	}
}

func TestConfig(t *testing.T) {
	c, err := loadConfig(envOf(goodEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if c.interval != 5*time.Minute || c.healthTimeout != 90*time.Second || c.stateDir != "/state" {
		t.Fatalf("%+v", c)
	}
	for k, v := range map[string]string{
		"STACK_DIR":                    "pillar",
		"GH_TOKEN":                     " ",
		"PILLAR_DEPLOY_MAIL_TO":        "nobody",
		"PILLAR_DEPLOY_INTERVAL":       "10s",
		"PILLAR_DEPLOY_HEALTH_TIMEOUT": "forever",
	} {
		e := goodEnv()
		e[k] = v
		if _, err := loadConfig(envOf(e)); err == nil {
			t.Errorf("accepted %s=%q", k, v)
		}
	}
}
