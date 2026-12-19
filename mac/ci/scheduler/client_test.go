package scheduler

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// A fake api.github.com for Client: it checks each request's headers and
// token and answers as GitHub's REST docs (DESIGN.md sections 3 and 6) say.
type fakeAPI struct {
	t   *testing.T
	key *rsa.PublicKey
	mu  sync.Mutex
	// calls are "METHOD path?query", in order.
	calls []string
	// perms is the body of each token request.
	perms []map[string]string
	// handle answers what the cases set; nil falls back to the defaults.
	handle func(w http.ResponseWriter, r *http.Request) bool
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls = append(f.calls, r.Method+" "+r.URL.RequestURI())
	f.mu.Unlock()
	if r.Header.Get("X-GitHub-Api-Version") != "2022-11-28" || r.Header.Get("Accept") != "application/vnd.github+json" {
		f.t.Errorf("%s: headers %v", r.URL, r.Header)
	}
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(r.URL.Path, "/app/") {
		f.checkJWT(strings.TrimPrefix(auth, "Bearer "))
	} else if auth != "Bearer ghs_TOKEN" {
		f.t.Errorf("%s: authorization %q, want the installation token", r.URL, auth)
	}
	if f.handle != nil && f.handle(w, r) {
		return
	}
	switch {
	case r.URL.Path == "/app/installations":
		// As "List installations for the authenticated app" answers: each
		// installation's account, with its type.
		fmt.Fprint(w, `[{"id": 41, "account": {"login": "someone", "type": "User"}},
			{"id": 42, "account": {"login": "Cut-Watch", "type": "Organization"}},
			{"id": 43, "account": {"login": "ky1ejs", "type": "User"}}]`)
	case (r.URL.Path == "/app/installations/42/access_tokens" || r.URL.Path == "/app/installations/43/access_tokens") &&
		r.Method == http.MethodPost:
		var body struct {
			Permissions map[string]string `json:"permissions"`
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &body); err != nil {
			f.t.Errorf("token request %s: %v", b, err)
		}
		f.mu.Lock()
		f.perms = append(f.perms, body.Permissions)
		f.mu.Unlock()
		fmt.Fprintf(w, `{"token": "ghs_TOKEN", "expires_at": %q}`, t0.Add(time.Hour).Format(time.RFC3339))
	default:
		http.NotFound(w, r)
	}
}

// checkJWT verifies the App's token against its public key.
func (f *fakeAPI) checkJWT(jwt string) {
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		f.t.Errorf("JWT %q", jwt)
		return
	}
	header, _ := base64.RawURLEncoding.DecodeString(parts[0])
	claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(f.key, crypto.SHA256, sum[:], sig); err != nil {
		f.t.Errorf("JWT signature: %v", err)
	}
	var c struct {
		Iat, Exp int64
		Iss      string
	}
	if err := json.Unmarshal(claims, &c); err != nil || string(header) != `{"alg":"RS256","typ":"JWT"}` ||
		c.Iss != "Iv23liTEST" || c.Iat != t0.Unix()-60 || c.Exp != t0.Unix()+540 {
		f.t.Errorf("JWT header %s, claims %s", header, claims)
	}
}

func newClient(t *testing.T, cfg Config) (*Client, *fakeAPI) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	app := filepath.Join(dir, "cut-mac-runners")
	if err := os.MkdirAll(app, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(app, "client-id"), "Iv23liTEST \n")
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	write(t, filepath.Join(app, "cut-mac-runners.pem"), string(pemKey))
	api := &fakeAPI{t: t, key: &key.PublicKey}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	clock := &fakeClock{t: t0}
	c := NewClient(cfg, dir, clock.Now)
	c.BaseURL = srv.URL
	return c, api
}

var cut = Installation{App: "cut-mac-runners", Owner: "cut-watch"}

func TestClientSignsInOnceAndAsksForLittle(t *testing.T) {
	c, api := newClient(t, config(cutEntry()))
	ctx := context.Background()
	api.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/actions/runs") {
			fmt.Fprint(w, `{"workflow_runs": []}`)
			return true
		}
		return false
	}
	for range 2 {
		if _, err := c.ListRuns(ctx, cut, Repo{"cut-watch", "cut"}, StatusQueued, ""); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{
		"GET /app/installations?per_page=100",
		"POST /app/installations/42/access_tokens",
		"GET /repos/cut-watch/cut/actions/runs?status=queued&per_page=100",
		"GET /repos/cut-watch/cut/actions/runs?status=queued&per_page=100",
	}
	if !reflect.DeepEqual(api.calls, want) {
		t.Fatalf("calls\n%v\nwant\n%v", api.calls, want)
	}
	// Actions: read for the queue, and the organisation's runners for the
	// cleanup: no Administration, no Members, for a private entry.
	if want := []map[string]string{{"actions": "read", "metadata": "read", "organization_self_hosted_runners": "write"}}; !reflect.DeepEqual(api.perms, want) {
		t.Fatalf("token asked for %v, want %v", api.perms, want)
	}
}

func TestPermissionsByEntry(t *testing.T) {
	pub := cutEntry()
	pub.Name, pub.Repo, pub.Label, pub.Public, pub.AllowPublicRepositories = "web", "web", "web", true, true
	got := Permissions(config(cutEntry(), pub, repoEntry("orca", 0)))
	want := map[Installation]map[string]string{
		cut: {"actions": "read", "metadata": "read", "organization_self_hosted_runners": "write", "administration": "read", "members": "read"},
		{App: "ky1ejs-mac-runners", Owner: "ky1ejs"}: {"actions": "read", "metadata": "read"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%v\nwant\n%v", got, want)
	}
}

// A public repository on a personal account, such as ky1ejs/pillar: its
// installation's token never names Members: read, an organisation
// permission the installation cannot hold, and the actor check makes no
// membership call there, so only the collaborator permission counts
// (DESIGN.md section 6: "A personal account has no members").
func TestClientPersonalAccountAsksNoOrganisationPermission(t *testing.T) {
	pillar := Entry{
		Name: "pillar", Owner: "ky1ejs", Repo: "pillar", App: "cut-mac-runners",
		Scope: ScopeRepository, Label: "pillar-mac", Profile: "macos", Priority: 5,
		Public: true, AllowPublicRepositories: true,
	}
	// A public entry on the organisation, which can grant Members: read.
	public := cutEntry()
	public.Public, public.AllowPublicRepositories = true, true
	c, api := newClient(t, config(public, pillar))
	ctx := context.Background()
	in := pillar.installation()
	api.handle = func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/repos/ky1ejs/pillar/collaborators/kyle/permission":
			fmt.Fprint(w, `{"permission": "admin"}`)
		case "/repos/ky1ejs/pillar/collaborators/outsider/permission":
			fmt.Fprint(w, `{"permission": "read"}`)
		default:
			return false
		}
		return true
	}
	if p, err := c.CollaboratorPermission(ctx, in, pillar.repo(), "kyle"); err != nil || p != "admin" {
		t.Fatalf("permission %q %v", p, err)
	}
	if member, err := c.IsOrgMember(ctx, in, "ky1ejs", "outsider"); err != nil || member {
		t.Fatalf("member %v %v on a personal account, want no", member, err)
	}
	want := []map[string]string{{"actions": "read", "metadata": "read", "administration": "read"}}
	if !reflect.DeepEqual(api.perms, want) {
		t.Fatalf("token asked for %v, want %v", api.perms, want)
	}
	for _, call := range api.calls {
		if strings.HasPrefix(call, "GET /orgs/") {
			t.Fatalf("a membership call for a personal account: %v", api.calls)
		}
	}
	// The same App on an organisation still asks for Members: read there.
	if member, err := c.IsOrgMember(ctx, cut, "cut-watch", "someone"); err != nil || member {
		t.Fatalf("member %v %v, want the fake's 404, no", member, err)
	}
	if len(api.perms) != 2 || api.perms[1]["members"] != "read" || !strings.HasPrefix(api.calls[len(api.calls)-1], "GET /orgs/cut-watch/members/someone") {
		t.Fatalf("the organisation: token %v, calls %v", api.perms, api.calls)
	}
}

// A 401 drops the cached token and the call goes once more with a new one;
// a second 401 is an error, not a loop.
func TestClientMintsAgainOnceAfterA401(t *testing.T) {
	c, api := newClient(t, config(cutEntry()))
	ctx := context.Background()
	fails := 1
	api.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/actions/runs") {
			return false
		}
		if fails > 0 {
			fails--
			w.WriteHeader(http.StatusUnauthorized)
			return true
		}
		fmt.Fprint(w, `{"workflow_runs": []}`)
		return true
	}
	if _, err := c.ListRuns(ctx, cut, Repo{"cut-watch", "cut"}, StatusQueued, ""); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GET /app/installations?per_page=100",
		"POST /app/installations/42/access_tokens",
		"GET /repos/cut-watch/cut/actions/runs?status=queued&per_page=100",
		"POST /app/installations/42/access_tokens",
		"GET /repos/cut-watch/cut/actions/runs?status=queued&per_page=100",
	}
	if !reflect.DeepEqual(api.calls, want) {
		t.Fatalf("calls\n%v\nwant\n%v", api.calls, want)
	}
	api.calls, fails = nil, 5
	if _, err := c.ListRuns(ctx, cut, Repo{"cut-watch", "cut"}, StatusQueued, ""); err == nil {
		t.Fatal("two 401s read as an answer")
	}
	// The cached token, a 401, one new token, a 401: no third try.
	if len(api.calls) != 3 {
		t.Fatalf("after two 401s: %v, want two tries and one mint", api.calls)
	}
}

// A 404 from the token request is an installation ID that no longer
// exists, as after the App is reinstalled: the ID is looked up again,
// once.
func TestClientLooksUpAgainOnceAfterA404(t *testing.T) {
	c, api := newClient(t, config(cutEntry()))
	ctx := context.Background()
	reinstalled := false
	api.handle = func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case strings.HasSuffix(r.URL.Path, "/actions/runs"):
			fmt.Fprint(w, `{"workflow_runs": []}`)
		case r.URL.Path == "/app/installations" && reinstalled:
			fmt.Fprint(w, `[{"id": 99, "account": {"login": "cut-watch", "type": "Organization"}}]`)
		case r.URL.Path == "/app/installations/42/access_tokens" && reinstalled:
			http.NotFound(w, r)
		case r.URL.Path == "/app/installations/99/access_tokens":
			fmt.Fprintf(w, `{"token": "ghs_TOKEN", "expires_at": %q}`, t0.Add(2*time.Hour).Format(time.RFC3339))
		default:
			return false
		}
		return true
	}
	if _, err := c.ListRuns(ctx, cut, Repo{"cut-watch", "cut"}, StatusQueued, ""); err != nil {
		t.Fatal(err)
	}
	// The token expires; meanwhile the App was reinstalled.
	reinstalled = true
	c.mu.Lock()
	delete(c.tokens, cut)
	c.mu.Unlock()
	api.calls = nil
	if _, err := c.ListRuns(ctx, cut, Repo{"cut-watch", "cut"}, StatusQueued, ""); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"POST /app/installations/42/access_tokens",
		"GET /app/installations?per_page=100",
		"POST /app/installations/99/access_tokens",
		"GET /repos/cut-watch/cut/actions/runs?status=queued&per_page=100",
	}
	if !reflect.DeepEqual(api.calls, want) {
		t.Fatalf("calls\n%v\nwant\n%v", api.calls, want)
	}
	// Removed outright: the lookup finds nothing, and the call fails once.
	api.handle = func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case r.URL.Path == "/app/installations":
			fmt.Fprint(w, `[{"id": 99, "account": {"login": "cut-watch", "type": "Organization"}}]`)
		case strings.HasSuffix(r.URL.Path, "/access_tokens"):
			http.NotFound(w, r)
		default:
			return false
		}
		return true
	}
	c.mu.Lock()
	delete(c.tokens, cut)
	c.mu.Unlock()
	api.calls = nil
	if _, err := c.ListRuns(ctx, cut, Repo{"cut-watch", "cut"}, StatusQueued, ""); err == nil {
		t.Fatal("a removed installation read as an answer")
	}
	if len(api.calls) != 3 {
		t.Fatalf("for a removed installation: %v, want one mint, one lookup, one mint", api.calls)
	}
}

func TestClientReadsRunsAndJobs(t *testing.T) {
	c, api := newClient(t, config(cutEntry()))
	ctx := context.Background()
	repo := Repo{"cut-watch", "cut"}
	api.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return true
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Remaining", "4321")
		switch r.URL.Path {
		case "/repos/cut-watch/cut/actions/runs":
			fmt.Fprint(w, `{"total_count": 1, "workflow_runs": [{"id": 9, "event": "pull_request",
				"head_repository": {"full_name": "someone/cut"}, "actor": {"login": "a"},
				"triggering_actor": {"login": "b"}, "repository": {"private": true}}]}`)
		case "/repos/cut-watch/cut/actions/runs/9/jobs":
			fmt.Fprint(w, `{"jobs": [{"id": 1, "run_id": 9, "status": "queued", "labels": ["cut-mac"],
				"created_at": "2026-12-17T11:00:00Z", "runner_name": null},
				{"id": 2, "run_id": 9, "status": "in_progress", "labels": ["cut-mac"],
				"created_at": "2026-12-17T10:00:00Z", "runner_name": "mac-studio-1-20261217100000"}]}`)
		default:
			return false
		}
		return true
	}
	runs, err := c.ListRuns(ctx, cut, repo, StatusInProgress, "")
	if err != nil {
		t.Fatal(err)
	}
	wantRun := Run{ID: 9, Event: "pull_request", HeadRepository: "someone/cut", Actor: "a", TriggeringActor: "b", Private: true}
	if len(runs.Items) != 1 || runs.Items[0] != wantRun || runs.ETag != `"v1"` || runs.Rate != (Rate{4321, 5000}) {
		t.Fatalf("runs %+v", runs)
	}
	jobs, err := c.ListJobs(ctx, cut, repo, 9, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs.Items) != 2 || jobs.Items[0].RunnerName != "" || jobs.Items[1].RunnerName != "mac-studio-1-20261217100000" ||
		!jobs.Items[0].CreatedAt.Equal(time.Date(2026, 12, 17, 11, 0, 0, 0, time.UTC)) || jobs.Items[0].Labels[0] != "cut-mac" {
		t.Fatalf("jobs %+v", jobs)
	}
	if !strings.HasSuffix(api.calls[len(api.calls)-1], "/actions/runs/9/jobs?filter=latest&per_page=100") {
		t.Fatalf("jobs call %s", api.calls[len(api.calls)-1])
	}
	again, err := c.ListJobs(ctx, cut, repo, 9, `"v1"`)
	if err != nil || !again.NotModified || len(again.Items) != 0 {
		t.Fatalf("with the ETag: %+v %v, want a 304", again, err)
	}
}

func TestClientRateLimits(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		headers map[string]string
		until   time.Time // zero: not a rate limit
	}{
		{"retry-after", 429, map[string]string{"Retry-After": "120"}, t0.Add(2 * time.Minute)},
		{"remaining 0", 403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": fmt.Sprint(t0.Add(time.Hour).Unix())}, t0.Add(time.Hour)},
		{"a 429 with neither", 429, nil, t0.Add(time.Minute)},
		{"a 403 that is no limit", 403, map[string]string{"X-RateLimit-Remaining": "10"}, time.Time{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, api := newClient(t, config(cutEntry()))
			api.handle = func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasPrefix(r.URL.Path, "/repos/") {
					return false
				}
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				return true
			}
			_, err := c.ListRuns(context.Background(), cut, Repo{"cut-watch", "cut"}, StatusQueued, "")
			var rl *RateLimitError
			if tc.until.IsZero() {
				if err == nil || errors.As(err, &rl) {
					t.Fatalf("err %v, want a plain error", err)
				}
				return
			}
			if !errors.As(err, &rl) || !rl.Until.Equal(tc.until) {
				t.Fatalf("err %v, want a rate limit until %v", err, tc.until)
			}
		})
	}
}

func TestClientTrustReads(t *testing.T) {
	c, api := newClient(t, config(cutEntry()))
	ctx := context.Background()
	repo := Repo{"cut-watch", "cut"}
	api.handle = func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/repos/cut-watch/cut/actions/permissions/fork-pr-contributor-approval":
			fmt.Fprint(w, `{"approval_policy": "all_external_contributors"}`)
		case "/repos/cut-watch/cut/collaborators/kyle/permission":
			fmt.Fprint(w, `{"permission": "write", "role_name": "maintain"}`)
		case "/orgs/cut-watch/members/member":
			w.WriteHeader(http.StatusNoContent)
		case "/orgs/cut-watch/members/outsider":
			w.WriteHeader(http.StatusNotFound)
		case "/orgs/cut-watch/members/redirected":
			w.Header().Set("Location", "https://example.invalid/public_members/redirected")
			w.WriteHeader(http.StatusFound)
		case "/orgs/cut-watch/members/broken":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			return false
		}
		return true
	}
	if p, err := c.ForkApprovalPolicy(ctx, cut, repo); err != nil || p != "all_external_contributors" {
		t.Fatalf("policy %q %v", p, err)
	}
	if p, err := c.CollaboratorPermission(ctx, cut, repo, "kyle"); err != nil || p != "write" {
		t.Fatalf("permission %q %v", p, err)
	}
	for user, want := range map[string]bool{"member": true, "outsider": false, "redirected": false} {
		if got, err := c.IsOrgMember(ctx, cut, "cut-watch", user); err != nil || got != want {
			t.Fatalf("%s: member %v %v, want %v", user, got, err, want)
		}
	}
	if _, err := c.IsOrgMember(ctx, cut, "cut-watch", "broken"); err == nil {
		t.Fatal("a 500 read as an answer")
	}
	for _, call := range api.calls {
		if strings.Contains(call, "example.invalid") || strings.Contains(call, "public_members") {
			t.Fatalf("followed the redirect: %s", call)
		}
	}
}

func TestClientRunnersAtOrganisationScope(t *testing.T) {
	c, api := newClient(t, config(cutEntry()))
	ctx := context.Background()
	api.handle = func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case r.URL.Path == "/orgs/cut-watch/actions/runners" && r.Method == http.MethodGet:
			var rs []string
			n := 100
			if r.URL.Query().Get("page") == "2" {
				n = 1
			}
			for i := range n {
				status := "offline"
				if i == 0 {
					status = "online"
				}
				rs = append(rs, fmt.Sprintf(`{"id": %d, "name": "r%d", "status": %q, "busy": %v}`, i, i, status, i == 1))
			}
			fmt.Fprintf(w, `{"total_count": 101, "runners": [%s]}`, strings.Join(rs, ","))
		case r.URL.Path == "/orgs/cut-watch/actions/runners/7" && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/orgs/cut-watch/actions/runners/8" && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNotFound) // already gone
		case r.URL.Path == "/orgs/cut-watch/actions/runners/9" && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusUnprocessableEntity)
		default:
			return false
		}
		return true
	}
	target := cutEntry().target()
	runners, err := c.ListRunners(ctx, cut, target)
	if err != nil || len(runners) != 101 {
		t.Fatalf("%d runners %v, want both pages' 101", len(runners), err)
	}
	if runners[0] != (Runner{ID: 0, Name: "r0", Online: true}) || runners[1] != (Runner{ID: 1, Name: "r1", Busy: true}) {
		t.Fatalf("runners %+v %+v", runners[0], runners[1])
	}
	if err := c.DeleteRunner(ctx, cut, target, 7); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteRunner(ctx, cut, target, 8); err != nil {
		t.Fatalf("a runner already gone: %v", err)
	}
	if err := c.DeleteRunner(ctx, cut, target, 9); err == nil {
		t.Fatal("a refused delete read as done")
	}
}

// Repository scope is the key holder's (HOMELAB-18): the client lists and
// deletes nothing there, and asks GitHub nothing, so no credential worker
// holds acts on a repository's runners. The config refuses such an entry
// first (TestParseConfigRefusesWhatTheFileDoesNotHave).
func TestClientRefusesRepositoryScope(t *testing.T) {
	c, api := newClient(t, config(cutEntry()))
	ctx := context.Background()
	target := repoEntry("orca", 0).target()
	if _, err := c.ListRunners(ctx, cut, target); !errors.Is(err, errRepositoryScope) {
		t.Fatalf("list: %v", err)
	}
	if err := c.DeleteRunner(ctx, cut, target, 1); !errors.Is(err, errRepositoryScope) {
		t.Fatalf("delete: %v", err)
	}
	if len(api.calls) != 0 {
		t.Fatalf("asked GitHub %v", api.calls)
	}
}

func TestClientWithoutItsApp(t *testing.T) {
	c, api := newClient(t, config(cutEntry()))
	other := Installation{App: "nobody-runners", Owner: "cut-watch"}
	if _, err := c.ListRuns(context.Background(), other, Repo{"cut-watch", "cut"}, StatusQueued, ""); err == nil {
		t.Fatal("signed in with no App files")
	}
	stranger := Installation{App: "cut-mac-runners", Owner: "nobody-org"}
	_, err := c.ListRuns(context.Background(), stranger, Repo{"nobody-org", "app"}, StatusQueued, "")
	if err == nil || !strings.Contains(err.Error(), "no installation on nobody-org") {
		t.Fatalf("err %v, want no installation", err)
	}
	for _, call := range api.calls {
		if strings.Contains(call, "access_tokens") {
			t.Fatalf("asked for a token: %v", api.calls)
		}
	}
}

func TestParseKeyTakesPKCS8(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseKey(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})); err != nil {
		t.Fatal(err)
	}
	if _, err := parseKey([]byte("not a key")); err == nil {
		t.Fatal("read a key from no PEM")
	}
}
