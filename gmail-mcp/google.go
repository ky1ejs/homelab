package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Google OAuth, from the client side only. The server never handles a Google
// authorization code over the internet: -login does that once, on the NAS,
// over loopback. After that this file only ever refreshes.

// The scopes -login asks for by default, and the only ones. compose covers
// drafts and send; there is no gmail.modify (labels, archive, trash) and no
// full mail.google.com access, so the token itself cannot delete mail or
// change filters and forwarding even if this code were made to try.
var googleScopes = []string{
	"openid",
	"email",
	"https://www.googleapis.com/auth/gmail.readonly",
	"https://www.googleapis.com/auth/gmail.compose",
}

// modifyScope is what the digest sweep needs to move mail to the trash. It is
// asked for only when SWEEP_LABEL or BRIEF_FEEDBACK_LABEL is set. With it,
// the token CAN trash mail and change labels: no MCP tool on either listener
// exposes that, and the only code that uses it is sweep.go, labeller.go and
// filer.go, on timers. It still cannot delete mail outright (that needs
// mail.google.com) or change filters and forwarding (gmail.settings.*).
// README.md#the-digest-sweep.
const modifyScope = "https://www.googleapis.com/auth/gmail.modify"

// scopesFor is the scope list -login asks for and accepts back.
func scopesFor(sweep bool) []string {
	if !sweep {
		return googleScopes
	}
	return append(append([]string{}, googleScopes...), modifyScope)
}

// hasScope reports whether a space-separated scope string, as Google writes
// it back, holds want.
func hasScope(granted, want string) bool {
	for _, s := range strings.Fields(granted) {
		if s == want {
			return true
		}
	}
	return false
}

const (
	googleAuthURL     = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL    = "https://oauth2.googleapis.com/token"
	googleRevokeURL   = "https://oauth2.googleapis.com/revoke"
	googleUserinfoURL = "https://openidconnect.googleapis.com/v1/userinfo"
)

var errGoogleRevoked = errors.New("Google no longer accepts the stored token (revoked, expired or password changed): run `gmail-mcp -login` again")

type googleToken struct {
	AccessToken  string `json:"access_token"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
}

type googleOAuth struct {
	clientID     string
	clientSecret string
	http         *http.Client
	tokenURL     string // overridden in tests
	userinfoURL  string
	revokeURL    string
}

func newGoogleOAuth(clientID, clientSecret string, client *http.Client) *googleOAuth {
	return &googleOAuth{
		clientID:     clientID,
		clientSecret: clientSecret,
		http:         client,
		tokenURL:     googleTokenURL,
		userinfoURL:  googleUserinfoURL,
		revokeURL:    googleRevokeURL,
	}
}

func (g *googleOAuth) token(ctx context.Context, form url.Values) (*googleToken, error) {
	form.Set("client_id", g.clientID)
	form.Set("client_secret", g.clientSecret)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := g.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var t googleToken
	_ = json.NewDecoder(resp.Body).Decode(&t)
	if resp.StatusCode != http.StatusOK || t.AccessToken == "" {
		if t.Error == "invalid_grant" {
			return nil, errGoogleRevoked
		}
		return nil, fmt.Errorf("google token endpoint: status %d %s", resp.StatusCode, t.Error)
	}
	return &t, nil
}

func (g *googleOAuth) exchange(ctx context.Context, code, verifier, redirectURI string) (*googleToken, error) {
	return g.token(ctx, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verifier},
		"redirect_uri":  {redirectURI},
	})
}

func (g *googleOAuth) refresh(ctx context.Context, refreshToken string) (*googleToken, error) {
	return g.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}})
}

// email reports which account an access token belongs to.
func (g *googleOAuth) email(ctx context.Context, accessToken string) (string, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.userinfoURL, nil)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := g.http.Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("google userinfo: status %d", resp.StatusCode)
	}
	var body struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", false, err
	}
	return strings.ToLower(body.Email), body.EmailVerified, nil
}

// revoke asks Google to drop a grant. Anything but a 200 is a failure: the
// caller has to tell the person, because a grant they meant to refuse is
// still live until they remove it themselves.
func (g *googleOAuth) revoke(ctx context.Context, token string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.revokeURL, strings.NewReader(url.Values{"token": {token}}.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := g.http.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("google revoke: status %d", resp.StatusCode)
	}
	return nil
}

// accessTokens hands out a Gmail access token, refreshing from the sealed
// refresh token when the cached one is within a minute of expiry.
type accessTokens struct {
	oauth *googleOAuth
	store *tokenStore

	mu      sync.Mutex
	current string
	expiry  time.Time
	// The refresh token Google last answered invalid_grant for. It is not
	// tried again until the file holds a different one, so a dead token
	// costs one request, not one per tool call.
	dead string
}

// Invalidate drops the cached access token, for when Gmail answers 401 to a
// token that has not reached its expiry yet.
func (a *accessTokens) Invalidate() {
	a.mu.Lock()
	a.current = ""
	a.mu.Unlock()
}

func (a *accessTokens) Get(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current != "" && time.Until(a.expiry) > time.Minute {
		return a.current, nil
	}
	refresh, err := a.store.Load()
	if err != nil {
		return "", err
	}
	if refresh == a.dead {
		return "", errGoogleRevoked
	}
	t, err := a.oauth.refresh(ctx, refresh)
	if errors.Is(err, errGoogleRevoked) {
		// The file stays. invalid_grant can also mean a clock or client
		// mix-up, and deleting the only copy would turn a fixable problem
		// into a forced re-consent. A fresh -login overwrites it.
		a.current, a.dead = "", refresh
		return "", err
	}
	if err != nil {
		return "", err
	}
	a.current, a.expiry = t.AccessToken, time.Now().Add(time.Duration(t.ExpiresIn)*time.Second)
	return a.current, nil
}
