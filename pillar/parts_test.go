package main

// The pieces that touch the outside, checked against stand-ins: the registry
// read against an httptest server, the gh and docker argv against a recording
// runner, the health check against an httptest server, the email's bytes, the
// state files and the settings.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	return answering(calls, "output", "", err)
}

func answering(calls *[]call, stdout, stderr string, err error) runner {
	return func(_ context.Context, env []string, name string, args ...string) (string, string, error) {
		*calls = append(*calls, call{env, name, args})
		return stdout, stderr, err
	}
}

func TestVerifyIsTheBriefsCommand(t *testing.T) {
	var calls []call
	g := gh{run: recorder(&calls, nil), token: "github_pat_x", home: "/tmp/agent"}
	if _, _, err := g.Verify(context.Background(), digA); err != nil {
		t.Fatal(err)
	}
	got := calls[0].name + " " + strings.Join(calls[0].args, " ")
	want := "gh attestation verify oci://ghcr.io/ky1ejs/pillar-service@" + digA +
		" --repo ky1ejs/pillar" +
		" --signer-workflow ky1ejs/pillar/.github/workflows/image.yml" +
		" --source-ref refs/heads/main" +
		" --deny-self-hosted-runners" +
		" --bundle-from-oci" +
		" --format json"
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
	g := gh{run: answering(&calls, "", "Error: verifying with issuer", errors.New("exit status 1")), token: "t", home: "/tmp"}
	commit, out, err := g.Verify(context.Background(), digA)
	if err == nil || out != "Error: verifying with issuer" || commit != "" {
		t.Fatalf("commit %q out %q err %v", commit, out, err)
	}
}

// One entry of gh's --format json, cut to what the agent reads, plus a
// field it ignores.
func ghEntry(commit string) string {
	return `{"verificationResult":{"mediaType":"application/vnd.dev.sigstore.verificationresult+json;version=0.1",` +
		`"signature":{"certificate":{"certificateIssuer":"CN=sigstore-intermediate,O=sigstore.dev",` +
		`"sourceRepositoryURI":"https://github.com/ky1ejs/pillar","sourceRepositoryDigest":"` + commit + `",` +
		`"sourceRepositoryRef":"refs/heads/main"}}}}`
}

func TestVerifyReadsTheCommit(t *testing.T) {
	c40 := strings.Repeat("0123456789", 4)
	var calls []call
	g := gh{run: answering(&calls, "["+ghEntry(c40)+"]\n", "", nil), token: "t", home: "/tmp"}
	commit, _, err := g.Verify(context.Background(), digA)
	if err != nil || commit != c40 {
		t.Fatalf("commit %q err %v", commit, err)
	}
}

func TestVerifiedCommit(t *testing.T) {
	c := strings.Repeat("ab", 20)
	other := strings.Repeat("cd", 20)
	for _, tc := range []struct {
		name, out, want string
	}{
		{"one", "[" + ghEntry(c) + "]", c},
		{"two that agree", "[" + ghEntry(c) + "," + ghEntry(c) + "]", c},
		{"two that differ", "[" + ghEntry(c) + "," + ghEntry(other) + "]", ""},
		{"one without", "[" + ghEntry(c) + "," + ghEntry("") + "]", ""},
		{"short", "[" + ghEntry("abc123") + "]", ""},
		{"upper case", "[" + ghEntry(strings.ToUpper(c)) + "]", ""},
		{"not hex", "[" + ghEntry(strings.Repeat("zz", 20)) + "]", ""},
		{"none", "[]", ""},
		{"not JSON", "Verification succeeded!", ""},
		{"an object", ghEntry(c), ""},
		{"empty", "", ""},
	} {
		if got := verifiedCommit(tc.out); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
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
		"GITHUB_DEPLOYMENTS_TOKEN":     "github_pat_x", // the verify token again
	} {
		e := goodEnv()
		e[k] = v
		if _, err := loadConfig(envOf(e)); err == nil {
			t.Errorf("accepted %s=%q", k, v)
		}
	}
}

func TestConfigDeploymentsToken(t *testing.T) {
	c, err := loadConfig(envOf(goodEnv()))
	if err != nil || c.deploymentsToken != "" || newAgent(c, nil).github != nil {
		t.Fatalf("blank token: %q, %v", c.deploymentsToken, err)
	}
	e := goodEnv()
	e["GITHUB_DEPLOYMENTS_TOKEN"] = " github_pat_y "
	c, err = loadConfig(envOf(e))
	if err != nil || c.deploymentsToken != "github_pat_y" || newAgent(c, nil).github == nil {
		t.Fatalf("token set: %q, %v", c.deploymentsToken, err)
	}
}

// --- GitHub deployments -------------------------------------------------------

type ghRequest struct {
	method, path string
	header       http.Header
	body         map[string]any
}

// fakeGitHub answers the two calls, recording each request. status is what
// it answers the first call with.
func fakeGitHub(t *testing.T, reqs *[]ghRequest, status int, answer string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(b, &body); err != nil {
			t.Errorf("body %q: %v", b, err)
		}
		*reqs = append(*reqs, ghRequest{r.Method, r.URL.Path, r.Header.Clone(), body})
		if len(*reqs) == 1 {
			w.WriteHeader(status)
			w.Write([]byte(answer))
			return
		}
		w.WriteHeader(201)
		w.Write([]byte(`{"id":1,"state":"success"}`))
	}))
}

func TestGitHubRecord(t *testing.T) {
	var reqs []ghRequest
	srv := fakeGitHub(t, &reqs, 201, `{"id":4242,"sha":"x","environment":"nas"}`)
	defer srv.Close()
	g := newGitHubDeployments("github_pat_d")
	g.base = srv.URL
	commit := strings.Repeat("ab", 20)
	id, err := g.Record(context.Background(), commit, digA, deploySuccess, "Healthy on the NAS")
	if err != nil || id != 4242 {
		t.Fatalf("id %d err %v", id, err)
	}
	if len(reqs) != 2 {
		t.Fatalf("%d requests", len(reqs))
	}
	d, s := reqs[0], reqs[1]
	if d.method != "POST" || d.path != "/repos/ky1ejs/pillar/deployments" {
		t.Errorf("first call %s %s", d.method, d.path)
	}
	for k, want := range map[string]string{
		"Authorization":        "Bearer github_pat_d",
		"Accept":               "application/vnd.github+json",
		"X-Github-Api-Version": "2022-11-28",
	} {
		if d.header.Get(k) != want {
			t.Errorf("%s: %q", k, d.header.Get(k))
		}
	}
	if d.body["ref"] != commit || d.body["environment"] != "nas" || d.body["auto_merge"] != false {
		t.Errorf("deployment body %v", d.body)
	}
	if rc, ok := d.body["required_contexts"].([]any); !ok || len(rc) != 0 {
		t.Errorf("required_contexts %v: must be an empty list, or GitHub wants every check green", d.body["required_contexts"])
	}
	if p, _ := d.body["payload"].(map[string]any); p["digest"] != digA {
		t.Errorf("payload %v", d.body["payload"])
	}
	if _, ok := d.body["production_environment"]; ok {
		t.Error("production_environment set: GitHub would stop marking older deployments inactive")
	}
	if s.path != "/repos/ky1ejs/pillar/deployments/4242/statuses" || s.body["state"] != "success" || s.body["auto_inactive"] != true {
		t.Errorf("status call %s %v", s.path, s.body)
	}
	if s.body["environment_url"] != nil || s.body["log_url"] != nil {
		t.Errorf("status names a URL: %v", s.body)
	}
}

func TestGitHubDeactivate(t *testing.T) {
	var reqs []ghRequest
	srv := fakeGitHub(t, &reqs, 201, `{}`)
	defer srv.Close()
	g := newGitHubDeployments("t")
	g.base = srv.URL
	if err := g.Deactivate(context.Background(), 7, "No longer running on the NAS"); err != nil {
		t.Fatal(err)
	}
	if reqs[0].path != "/repos/ky1ejs/pillar/deployments/7/statuses" || reqs[0].body["state"] != "inactive" {
		t.Fatalf("%s %v", reqs[0].path, reqs[0].body)
	}
}

func TestGitHubRefusals(t *testing.T) {
	commit := strings.Repeat("ab", 20)
	for _, tc := range []struct {
		name, answer, want string
		status             int
	}{
		{"no permission", `{"message":"Resource not accessible by personal access token"}`, "HTTP 403 Resource not accessible", 403},
		{"no id", `{"message":"ok"}`, "no id", 201},
		{"negative id", `{"id":-1}`, "no id", 201},
		{"not JSON", `<html>`, "read GitHub's answer", 201},
		{"a redirect", ``, "HTTP 307", 307},
	} {
		var reqs []ghRequest
		srv := fakeGitHub(t, &reqs, tc.status, tc.answer)
		g := newGitHubDeployments("t")
		g.base = srv.URL
		_, err := g.Record(context.Background(), commit, digA, deploySuccess, "d")
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want %q", tc.name, err, tc.want)
		}
		if len(reqs) != 1 {
			t.Errorf("%s: %d requests; nothing after a refusal", tc.name, len(reqs))
		}
	}
}

func TestGitHubDoesNotFollowRedirects(t *testing.T) {
	var hit atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit.Store(true) }))
	defer elsewhere.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	g := newGitHubDeployments("t")
	g.base = srv.URL
	if _, err := g.Record(context.Background(), strings.Repeat("ab", 20), digA, deploySuccess, "d"); err == nil {
		t.Fatal("want an error")
	}
	if hit.Load() {
		t.Fatal("followed the redirect, token and all")
	}
}

func TestGitHubRejectsNonCommits(t *testing.T) {
	g := newGitHubDeployments("t")
	g.base = "http://127.0.0.1:1"
	if _, err := g.Record(context.Background(), "main", digA, deploySuccess, "d"); err == nil || !strings.Contains(err.Error(), "not a commit") {
		t.Fatalf("err %v", err)
	}
}

func TestShorten(t *testing.T) {
	if got := shorten(strings.Repeat("x", 200)); len([]rune(got)) != 140 {
		t.Fatalf("%d characters", len([]rune(got)))
	}
	if shorten("short") != "short" {
		t.Fatal("changed a short one")
	}
}

func TestCommitsKept(t *testing.T) {
	s := store{dir: t.TempDir()}
	if c, err := s.commit(digA); err != nil || c != "" {
		t.Fatalf("empty: %q %v", c, err)
	}
	ca, cb := strings.Repeat("a", 40), strings.Repeat("b", 40)
	s.setCommit(digA, ca)
	s.setCommit(digB, cb)
	s.setCommit(digA, cb) // the same digest again: the newer line wins
	if c, _ := s.commit(digA); c != cb {
		t.Fatalf("A is %q", c)
	}
	if err := s.setCommit(digA, "main"); err == nil {
		t.Fatal("recorded a non-commit")
	}
	if err := s.setCommit("latest", ca); err == nil {
		t.Fatal("recorded a non-digest")
	}
	for i := 0; i < keepCommits+10; i++ {
		s.setCommit(fmt.Sprintf("sha256:%064x", i), ca)
	}
	lines, _ := s.commitLines()
	if len(lines) != keepCommits {
		t.Fatalf("%d lines kept", len(lines))
	}
	// A hand edit that is not a digest and a commit reads as nothing.
	os.WriteFile(filepath.Join(s.dir, "commits"), []byte(digC+" HEAD\n"), 0o644)
	if c, _ := s.commit(digC); c != "" {
		t.Fatalf("read %q", c)
	}
}

func TestDeploymentRoundTrip(t *testing.T) {
	s := store{dir: t.TempDir()}
	if id, err := s.deployment(); id != 0 || err != nil {
		t.Fatalf("empty: %d %v", id, err)
	}
	s.setDeployment(99)
	if id, _ := s.deployment(); id != 99 {
		t.Fatalf("%d", id)
	}
	os.WriteFile(filepath.Join(s.dir, "github-deployment"), []byte("-3\n"), 0o644)
	if id, _ := s.deployment(); id != 0 {
		t.Fatalf("read a hand edit as %d", id)
	}
	if err := s.setDeployment(0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "github-deployment")); !os.IsNotExist(err) {
		t.Fatal("not removed")
	}
}
