package main

import (
	"slices"
	"strings"
	"testing"
)

func setGoodEnv(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{
		"GOOGLE_CLIENT_ID":       "id",
		"GOOGLE_CLIENT_SECRET":   "secret",
		"GMAIL_ACCOUNT":          "Me@Example.com",
		"GMAIL_TOKEN_KEY":        strings.Repeat("ab", 32),
		"OAUTH_ISSUER":           "https://auth.example.com",
		"OAUTH_RESOURCE":         "https://gmail-mcp.example.ts.net/mcp",
		"OAUTH_ALLOWED_SUBJECTS": " user_kyle , ",
		"OAUTH_ALLOWED_CLIENTS":  " https://claude.ai/oauth/mcp-oauth-client-metadata , client_other",
		"LOGIN_REDIRECT":         "",
		"LOCAL_READ_ADDR":        "",
		"LOCAL_READ_ALLOW_CIDR":  "",
		"SWEEP_LABEL":            "",
		"SWEEP_AFTER_DAYS":       "",
		"LABELLER":               "",
		"LABELLER_TRIAL_DAYS":    "",
		"KEEP_FILE":              "",
		"BRIEF_FEEDBACK_LABEL":   "",
		"BRIEF_FEEDBACK_TO":      "",
	} {
		t.Setenv(k, v)
	}
}

func TestLoadConfig(t *testing.T) {
	setGoodEnv(t)
	c, err := loadConfig(false)
	if err != nil {
		t.Fatal(err)
	}
	if c.account != "me@example.com" || len(c.oauthSubjects) != 1 || c.oauthSubjects[0] != "user_kyle" || len(c.oauthClients) != 2 || c.oauthClients[0] != "https://claude.ai/oauth/mcp-oauth-client-metadata" {
		t.Errorf("config = %+v", c)
	}
	if c.loginRedirect != "http://127.0.0.1:8766/callback" || c.tokenFile != "/data/google-token.json" {
		t.Errorf("defaults = %q, %q", c.loginRedirect, c.tokenFile)
	}
}

// The real config path, fail closed: every blank or malformed gating value
// refuses to start rather than quietly meaning "no check".
func TestLoadConfigFailsClosed(t *testing.T) {
	cases := map[string][2]string{
		"blank subjects":    {"OAUTH_ALLOWED_SUBJECTS", " , "},
		"blank clients":     {"OAUTH_ALLOWED_CLIENTS", " , "},
		"blank issuer":      {"OAUTH_ISSUER", ""},
		"blank resource":    {"OAUTH_RESOURCE", ""},
		"resource not /mcp": {"OAUTH_RESOURCE", "https://gmail-mcp.example.ts.net/"},
		"resource http":     {"OAUTH_RESOURCE", "http://gmail-mcp.example.ts.net/mcp"},
		"blank account":     {"GMAIL_ACCOUNT", ""},
		"short key":         {"GMAIL_TOKEN_KEY", "abcd"},
		"public redirect":   {"LOGIN_REDIRECT", "https://gmail-mcp.example.ts.net/callback"},
		"labeller typo":     {"LABELLER", "yes"},
		"labeller no label": {"LABELLER", "on"},
	}
	for name, kv := range cases {
		setGoodEnv(t)
		t.Setenv(kv[0], kv[1])
		if _, err := loadConfig(false); err == nil {
			t.Errorf("%s: started", name)
		}
	}
	// The trial length is checked only with the labeller on.
	for name, env := range map[string]map[string]string{
		"trial too long":          {"LABELLER_TRIAL_DAYS": "91", "SWEEP_AFTER_DAYS": "365"},
		"trial negative":          {"LABELLER_TRIAL_DAYS": "-1"},
		"trial not a number":      {"LABELLER_TRIAL_DAYS": "abc"},
		"trial longer than sweep": {"LABELLER_TRIAL_DAYS": "8", "SWEEP_AFTER_DAYS": "7"},
	} {
		setGoodEnv(t)
		t.Setenv("SWEEP_LABEL", "Digest")
		t.Setenv("LABELLER", "on")
		for k, v := range env {
			t.Setenv(k, v)
		}
		if _, err := loadConfig(false); err == nil {
			t.Errorf("%s: started", name)
		}
		t.Setenv("LABELLER", "")
		if _, err := loadConfig(false); err != nil {
			t.Errorf("%s with the labeller off: %v", name, err)
		}
	}
}

func TestLoginNeedsNoResourceServerSettings(t *testing.T) {
	setGoodEnv(t)
	t.Setenv("OAUTH_ISSUER", "")
	t.Setenv("OAUTH_RESOURCE", "")
	t.Setenv("OAUTH_ALLOWED_SUBJECTS", "")
	t.Setenv("OAUTH_ALLOWED_CLIENTS", "")
	if _, err := loadConfig(true); err != nil {
		t.Errorf("login refused: %v", err)
	}
	if _, err := loadConfig(false); err == nil {
		t.Error("serve started without resource-server settings")
	}
}

func TestLoadConfigLabeller(t *testing.T) {
	setGoodEnv(t)
	c, err := loadConfig(false)
	if err != nil {
		t.Fatal(err)
	}
	if c.labeller || c.keepFile != "/keep/Keep.md" {
		t.Errorf("defaults: labeller %v, keep %q", c.labeller, c.keepFile)
	}
	t.Setenv("SWEEP_LABEL", "Digest")
	t.Setenv("LABELLER", " On ")
	if c, err = loadConfig(false); err != nil {
		t.Fatal(err)
	}
	if !c.labeller || c.trialDays != 7 {
		t.Errorf("default trial: labeller %v, trial %d", c.labeller, c.trialDays)
	}
	t.Setenv("LABELLER_TRIAL_DAYS", "0")
	if c, err = loadConfig(false); err != nil {
		t.Fatal(err)
	}
	if !c.labeller || c.trialDays != 0 {
		t.Errorf("labeller %v, trial %d", c.labeller, c.trialDays)
	}
	t.Setenv("LABELLER", "off")
	if c, err = loadConfig(false); err != nil || c.labeller {
		t.Errorf("off: labeller %v, err %v", c != nil && c.labeller, err)
	}
}

func TestLoadConfigFeedback(t *testing.T) {
	setGoodEnv(t)
	c, err := loadConfig(false)
	if err != nil {
		t.Fatal(err)
	}
	if c.feedbackLabel != "" || c.needsModify() {
		t.Errorf("defaults: label %q, needs modify %v", c.feedbackLabel, c.needsModify())
	}
	t.Setenv("BRIEF_FEEDBACK_LABEL", "Brief feedback")
	t.Setenv("BRIEF_FEEDBACK_TO", " Me+Brief@Example.com ")
	if c, err = loadConfig(false); err != nil {
		t.Fatal(err)
	}
	if c.feedbackLabel != "Brief feedback" || c.feedbackTo != "me+brief@example.com" || !c.needsModify() {
		t.Errorf("label %q, to %q, needs modify %v", c.feedbackLabel, c.feedbackTo, c.needsModify())
	}
	if s := scopesFor(c.needsModify()); !slices.Contains(s, modifyScope) {
		t.Errorf("login would not ask for gmail.modify: %v", s)
	}
	for name, env := range map[string]map[string]string{
		"system label":        {"BRIEF_FEEDBACK_LABEL": "inbox"},
		"category label":      {"BRIEF_FEEDBACK_LABEL": "CATEGORY_UPDATES"},
		"bad label":           {"BRIEF_FEEDBACK_LABEL": "a\"b"},
		"the digest label":    {"BRIEF_FEEDBACK_LABEL": "digest", "SWEEP_LABEL": "Digest"},
		"plus without label":  {"BRIEF_FEEDBACK_LABEL": ""},
		"plus is the account": {"BRIEF_FEEDBACK_TO": "me@example.com"},
		"plus not an address": {"BRIEF_FEEDBACK_TO": "me+brief"},
		"plus with a search":  {"BRIEF_FEEDBACK_TO": "x@y.com OR from:z@y.com"},
	} {
		setGoodEnv(t)
		t.Setenv("BRIEF_FEEDBACK_LABEL", "Brief feedback")
		t.Setenv("BRIEF_FEEDBACK_TO", "me+brief@example.com")
		for k, v := range env {
			t.Setenv(k, v)
		}
		if _, err := loadConfig(false); err == nil {
			t.Errorf("%s: started", name)
		}
	}
}
