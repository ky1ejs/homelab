package scheduler

import (
	"bytes"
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
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Client is the scheduler's GitHub (the GitHub and Remover interfaces),
// signed in as each entry's App with the files mac/ci/runner reads for a
// named entry: ~/.config/ci/<app>/client-id and ~/.config/ci/<app>/<app>.pem
// (DESIGN.md section 2). Those are files worker can already read; the
// scheduler gains no credential of its own.
//
// Organisation scope only. At repository scope the App holds
// Administration: write, whose key is never worker's (section 1, D1 B): its
// deletions go through the key holder (mac/ci/key-holder), and who answers
// its reads is not yet decided (section 1, "Open: the reads"). So every
// call for a repository-scope target is refused here, as
// mac/ci/repositories.nix and Config.Validate refuse the entry, until
// allowRepositoryScope may be true.
//
// Each installation's token asks for no more than the scheduler reads and
// deletes: Actions: read for the queue (section 3, D3), Metadata: read,
// and Self-hosted runners: write at organisation scope for the cleanup's
// list and delete; and, only for an installation that serves a public
// entry, Administration: read and, on an organisation, Members: read for
// the trust test (section 6). Members: read is an organisation permission
// ("Permissions required for GitHub Apps", Organization permissions for
// "Members"), which an installation on a personal account cannot hold, so
// the token asks for it only when GET /app/installations says the
// installation's account is an Organization (token, orgOnly). For such a
// repository the actor check is the collaborator permission alone, as
// section 6 says: "A personal account has no members".
//
// What it caches it drops when GitHub says it is stale, and asks again
// once: the installation ID on a 404 from POST
// /app/installations/{id}/access_tokens (the App reinstalled), and the
// token on a 401 (revoked, or a clock behind GitHub's). Once only, so a
// bad key or a removed installation is one error per call, never a loop.
type Client struct {
	// BaseURL is https://api.github.com; the tests point it at a fake.
	BaseURL string
	// ConfigDir is ~/.config/ci.
	ConfigDir string
	HTTP      *http.Client
	Now       func() time.Time
	// Permissions are each installation's token's, from Permissions.
	Permissions map[Installation]map[string]string

	mu            sync.Mutex
	installations map[Installation]install
	tokens        map[Installation]token
}

// install is an installation as GET /app/installations lists it: its ID,
// and its account's type, "Organization" or "User".
type install struct {
	id   int64
	kind string
}

// orgOnly are the organisation permissions Permissions may list, which a
// token for an installation on a personal account never asks for.
var orgOnly = []string{"members", "organization_self_hosted_runners"}

type token struct {
	value   string
	expires time.Time
}

// Permissions is what each installation's token asks for, from the
// entries it serves (see Client), on an organisation; token drops orgOnly
// for a personal account.
func Permissions(cfg Config) map[Installation]map[string]string {
	out := map[Installation]map[string]string{}
	for _, e := range cfg.Entries {
		in := e.installation()
		p := out[in]
		if p == nil {
			p = map[string]string{"actions": "read", "metadata": "read"}
			out[in] = p
		}
		if e.Scope == ScopeOrganization {
			p["organization_self_hosted_runners"] = "write"
		}
		if e.Public {
			p["administration"] = "read"
			p["members"] = "read"
		}
	}
	return out
}

// NewClient is a Client for the entries in cfg. It never follows a
// redirect: the membership check's 302 is an answer, not a place to go.
func NewClient(cfg Config, configDir string, now func() time.Time) *Client {
	return &Client{
		BaseURL:     "https://api.github.com",
		ConfigDir:   configDir,
		Now:         now,
		Permissions: Permissions(cfg),
		HTTP: &http.Client{
			Timeout: 30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// errRepositoryScope refuses what only the key holder may do (see Client).
var errRepositoryScope = errors.New("repository scope goes through the key holder (DESIGN.md section 1), whose reads are not yet decided: refused")

// A response, with what the scheduler reads of its headers.
type response struct {
	status int
	body   []byte
	etag   string
	rate   Rate
}

// jwt is the App's JSON Web Token: RS256, issued a minute back for clock
// drift, valid 9 minutes, as mac/ci/key-holder makes it (and mac/ci/runner did
// before HOMELAB-31 moved its registration to the key holder).
func (c *Client) jwt(app string) (string, error) {
	dir := filepath.Join(c.ConfigDir, app)
	id, err := os.ReadFile(filepath.Join(dir, "client-id"))
	if err != nil {
		return "", err
	}
	keyPEM, err := os.ReadFile(filepath.Join(dir, app+".pem"))
	if err != nil {
		return "", err
	}
	key, err := parseKey(keyPEM)
	if err != nil {
		return "", fmt.Errorf("%s: %w", filepath.Join(dir, app+".pem"), err)
	}
	now := c.Now().Unix()
	enc := base64.RawURLEncoding
	header := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]any{"iat": now - 60, "exp": now + 540, "iss": strings.TrimSpace(string(id))})
	if err != nil {
		return "", err
	}
	signed := header + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signed + "." + enc.EncodeToString(sig), nil
}

// parseKey reads GitHub's PKCS#1 key, or a PKCS#8 one.
func parseKey(b []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, errors.New("no PEM key")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("not an RSA key")
	}
	return rk, nil
}

// token returns the installation's token, minting one when there is none
// or it has under 5 minutes left. Tokens last an hour.
func (c *Client) token(ctx context.Context, in Installation) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t, ok := c.tokens[in]; ok && c.Now().Add(5*time.Minute).Before(t.expires) {
		return t.value, nil
	}
	jwt, err := c.jwt(in.App)
	if err != nil {
		return "", fmt.Errorf("signing in as %s: %w", in.App, err)
	}
	var resp response
	for attempt := 0; ; attempt++ {
		inst, err := c.installation(ctx, jwt, in)
		if err != nil {
			return "", err
		}
		// "Create an installation access token for an app", POST
		// /app/installations/{installation_id}/access_tokens: permissions
		// the installation lacks are refused, so a personal account's
		// token never names an organisation permission.
		perms := map[string]string{}
		for k, v := range c.Permissions[in] {
			perms[k] = v
		}
		if inst.kind != "Organization" {
			for _, k := range orgOnly {
				delete(perms, k)
			}
		}
		body, err := json.Marshal(map[string]any{"permissions": perms})
		if err != nil {
			return "", err
		}
		resp, err = c.do(ctx, "Bearer "+jwt, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", inst.id), "", body)
		if err == nil {
			break
		}
		// A 404 is an installation ID that no longer exists, as after a
		// reinstall: look it up again, once.
		if resp.status != http.StatusNotFound || attempt > 0 {
			return "", err
		}
		delete(c.installations, in)
	}
	var t struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(resp.body, &t); err != nil || t.Token == "" {
		return "", fmt.Errorf("no installation token for %s on %s: %v", in.App, in.Owner, err)
	}
	if c.tokens == nil {
		c.tokens = map[Installation]token{}
	}
	c.tokens[in] = token{t.Token, t.ExpiresAt}
	return t.Token, nil
}

// installation is the App's installation on in.Owner, from the cache or
// GET /app/installations ("List installations for the authenticated app"),
// whose answer gives each installation's account and its `type`. The
// caller holds c.mu.
func (c *Client) installation(ctx context.Context, jwt string, in Installation) (install, error) {
	if inst, ok := c.installations[in]; ok {
		return inst, nil
	}
	resp, err := c.do(ctx, "Bearer "+jwt, http.MethodGet, "/app/installations?per_page=100", "", nil)
	if err != nil {
		return install{}, err
	}
	var list []struct {
		ID      int64 `json:"id"`
		Account struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"account"`
	}
	if err := json.Unmarshal(resp.body, &list); err != nil {
		return install{}, fmt.Errorf("the App's installations: %w", err)
	}
	for _, i := range list {
		if strings.EqualFold(i.Account.Login, in.Owner) {
			inst := install{id: i.ID, kind: i.Account.Type}
			if c.installations == nil {
				c.installations = map[Installation]install{}
			}
			c.installations[in] = inst
			return inst, nil
		}
	}
	return install{}, fmt.Errorf("%s has no installation on %s", in.App, in.Owner)
}

// isOrganisation says whether the installation's account is an
// organisation, looking the installation up if need be.
func (c *Client) isOrganisation(ctx context.Context, in Installation) (bool, error) {
	if _, err := c.token(ctx, in); err != nil {
		return false, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.installations[in].kind == "Organization", nil
}

// get is a GET as the installation. A 304 comes back as a response, not an
// error; so does any status in ok.
func (c *Client) get(ctx context.Context, in Installation, path, etag string, ok ...int) (response, error) {
	return c.asInstallation(ctx, in, http.MethodGet, path, etag, ok...)
}

// asInstallation sends one request with the installation's token. A 401
// drops that token, and the request goes once more with a new one.
func (c *Client) asInstallation(ctx context.Context, in Installation, method, path, etag string, ok ...int) (response, error) {
	for attempt := 0; ; attempt++ {
		tok, err := c.token(ctx, in)
		if err != nil {
			return response{}, err
		}
		resp, err := c.do(ctx, "Bearer "+tok, method, path, etag, nil, ok...)
		if resp.status != http.StatusUnauthorized || attempt > 0 {
			return resp, err
		}
		c.mu.Lock()
		if c.tokens[in].value == tok {
			delete(c.tokens, in)
		}
		c.mu.Unlock()
	}
}

// do sends one request. Answers in 2xx, a 304 and any status in ok come
// back; a rate limit is a *RateLimitError (section 3); anything else is an
// error naming the status.
func (c *Client) do(ctx context.Context, auth, method, path, etag string, body []byte, ok ...int) (response, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, r)
	if err != nil {
		return response{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "homelab-ci-scheduler")
	req.Header.Set("Authorization", auth)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return response{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return response{}, err
	}
	out := response{status: resp.StatusCode, body: b, etag: resp.Header.Get("ETag")}
	out.rate.Limit, _ = strconv.Atoi(resp.Header.Get("X-RateLimit-Limit"))
	out.rate.Remaining, _ = strconv.Atoi(resp.Header.Get("X-RateLimit-Remaining"))
	if until, limited := c.rateLimited(resp); limited {
		return out, &RateLimitError{Until: until}
	}
	if (resp.StatusCode >= 200 && resp.StatusCode < 300) || resp.StatusCode == http.StatusNotModified {
		return out, nil
	}
	for _, s := range ok {
		if resp.StatusCode == s {
			return out, nil
		}
	}
	return out, fmt.Errorf("%s %s: %s", method, path, resp.Status)
}

// rateLimited reads section 3's rule: a 403 or 429 waits for retry-after,
// or for x-ratelimit-reset when x-ratelimit-remaining is 0. A 429 with
// neither waits a minute.
func (c *Client) rateLimited(resp *http.Response) (time.Time, bool) {
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusTooManyRequests {
		return time.Time{}, false
	}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil {
		return c.Now().Add(time.Duration(s) * time.Second), true
	}
	if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			return time.Unix(reset, 0), true
		}
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return c.Now().Add(time.Minute), true
	}
	return time.Time{}, false
}

func repoPath(r Repo) string {
	return "/repos/" + url.PathEscape(r.Owner) + "/" + url.PathEscape(r.Name)
}

// ListRuns lists one status's runs, the first 100: more than 100 queued or
// in-progress runs on one repository is beyond what two slots serve.
func (c *Client) ListRuns(ctx context.Context, in Installation, repo Repo, status, etag string) (Page[Run], error) {
	resp, err := c.get(ctx, in, repoPath(repo)+"/actions/runs?status="+url.QueryEscape(status)+"&per_page=100", etag)
	if err != nil {
		return Page[Run]{}, err
	}
	page := Page[Run]{ETag: resp.etag, Rate: resp.rate, NotModified: resp.status == http.StatusNotModified}
	if page.NotModified {
		return page, nil
	}
	var body struct {
		Runs []struct {
			ID             int64  `json:"id"`
			Event          string `json:"event"`
			HeadRepository struct {
				FullName string `json:"full_name"`
			} `json:"head_repository"`
			Actor struct {
				Login string `json:"login"`
			} `json:"actor"`
			TriggeringActor struct {
				Login string `json:"login"`
			} `json:"triggering_actor"`
			Repository struct {
				Private bool `json:"private"`
			} `json:"repository"`
		} `json:"workflow_runs"`
	}
	if err := json.Unmarshal(resp.body, &body); err != nil {
		return Page[Run]{}, fmt.Errorf("%s's runs: %w", repo, err)
	}
	for _, r := range body.Runs {
		page.Items = append(page.Items, Run{
			ID: r.ID, Event: r.Event, HeadRepository: r.HeadRepository.FullName,
			Actor: r.Actor.Login, TriggeringActor: r.TriggeringActor.Login, Private: r.Repository.Private,
		})
	}
	return page, nil
}

// ListJobs lists a run's latest jobs, the first 100.
func (c *Client) ListJobs(ctx context.Context, in Installation, repo Repo, runID int64, etag string) (Page[Job], error) {
	resp, err := c.get(ctx, in, fmt.Sprintf("%s/actions/runs/%d/jobs?filter=latest&per_page=100", repoPath(repo), runID), etag)
	if err != nil {
		return Page[Job]{}, err
	}
	page := Page[Job]{ETag: resp.etag, Rate: resp.rate, NotModified: resp.status == http.StatusNotModified}
	if page.NotModified {
		return page, nil
	}
	var body struct {
		Jobs []struct {
			ID         int64     `json:"id"`
			RunID      int64     `json:"run_id"`
			Status     string    `json:"status"`
			Labels     []string  `json:"labels"`
			CreatedAt  time.Time `json:"created_at"`
			RunnerName *string   `json:"runner_name"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(resp.body, &body); err != nil {
		return Page[Job]{}, fmt.Errorf("%s's run %d's jobs: %w", repo, runID, err)
	}
	for _, j := range body.Jobs {
		job := Job{ID: j.ID, RunID: j.RunID, Status: j.Status, Labels: j.Labels, CreatedAt: j.CreatedAt}
		if j.RunnerName != nil {
			job.RunnerName = *j.RunnerName
		}
		page.Items = append(page.Items, job)
	}
	return page, nil
}

// ForkApprovalPolicy reads a public repository's fork approval setting.
func (c *Client) ForkApprovalPolicy(ctx context.Context, in Installation, repo Repo) (string, error) {
	resp, err := c.get(ctx, in, repoPath(repo)+"/actions/permissions/fork-pr-contributor-approval", "")
	if err != nil {
		return "", err
	}
	var body struct {
		Policy string `json:"approval_policy"`
	}
	if err := json.Unmarshal(resp.body, &body); err != nil {
		return "", err
	}
	return body.Policy, nil
}

// CollaboratorPermission reads a user's base role on the repository.
func (c *Client) CollaboratorPermission(ctx context.Context, in Installation, repo Repo, user string) (string, error) {
	resp, err := c.get(ctx, in, repoPath(repo)+"/collaborators/"+url.PathEscape(user)+"/permission", "")
	if err != nil {
		return "", err
	}
	var body struct {
		Permission string `json:"permission"`
	}
	if err := json.Unmarshal(resp.body, &body); err != nil {
		return "", err
	}
	return body.Permission, nil
}

// IsOrgMember is true only for a 204 (section 6): a 404 or a 302 is no,
// and anything else an error. GET /orgs/{org}/members/{username} ("Check
// organization membership for a user") needs Members: read, which a
// personal account's installation never holds and its token never asks
// for, so there it is no, with no call: "A personal account has no
// members" (section 6).
func (c *Client) IsOrgMember(ctx context.Context, in Installation, org, user string) (bool, error) {
	isOrg, err := c.isOrganisation(ctx, in)
	if err != nil || !isOrg {
		return false, err
	}
	resp, err := c.get(ctx, in, "/orgs/"+url.PathEscape(org)+"/members/"+url.PathEscape(user), "", http.StatusNotFound, http.StatusFound)
	if err != nil {
		return false, err
	}
	return resp.status == http.StatusNoContent, nil
}

// ListRunners lists the organisation's runners, every page. Cleanup keeps
// only the Studio's, named mac-studio-, whatever their group.
func (c *Client) ListRunners(ctx context.Context, in Installation, t Target) ([]Runner, error) {
	if t.Repo != "" {
		return nil, errRepositoryScope
	}
	var out []Runner
	for page := 1; ; page++ {
		resp, err := c.get(ctx, in, fmt.Sprintf("/orgs/%s/actions/runners?per_page=100&page=%d", url.PathEscape(t.Owner), page), "")
		if err != nil {
			return nil, err
		}
		var body struct {
			Runners []struct {
				ID     int64  `json:"id"`
				Name   string `json:"name"`
				Status string `json:"status"`
				Busy   bool   `json:"busy"`
			} `json:"runners"`
		}
		if err := json.Unmarshal(resp.body, &body); err != nil {
			return nil, fmt.Errorf("%s's runners: %w", t.Owner, err)
		}
		for _, r := range body.Runners {
			out = append(out, Runner{ID: r.ID, Name: r.Name, Online: r.Status == "online", Busy: r.Busy})
		}
		if len(body.Runners) < 100 {
			return out, nil
		}
	}
}

// DeleteRunner deletes an organisation's runner. One already gone is not
// an error.
func (c *Client) DeleteRunner(ctx context.Context, in Installation, t Target, runnerID int64) error {
	if t.Repo != "" {
		return errRepositoryScope
	}
	_, err := c.asInstallation(ctx, in, http.MethodDelete, fmt.Sprintf("/orgs/%s/actions/runners/%d", url.PathEscape(t.Owner), runnerID), "", http.StatusNotFound)
	return err
}
