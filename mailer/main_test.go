package main

import (
	"net"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func getenvFrom(m map[string]string) func(string, string) string {
	return func(k, def string) string {
		if v, ok := m[k]; ok && v != "" {
			return v
		}
		return def
	}
}

func validEnv() map[string]string {
	return map[string]string{
		"MAILER_ACCOUNT":      "You@Example.com",
		"MAILER_ALLOW_TO":     "ops@example.com, Other@example.org third@example.net",
		"GMAIL_CLIENT_ID":     "id",
		"GMAIL_CLIENT_SECRET": "secret",
		"MAILER_TOKEN_KEY":    strings.Repeat("ab", 32),
	}
}

func TestLoadConfig(t *testing.T) {
	c, err := loadConfig(getenvFrom(validEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if c.account != "you@example.com" {
		t.Fatalf("account %q", c.account)
	}
	want := []string{"you@example.com", "ops@example.com", "other@example.org", "third@example.net"}
	if got := c.allowed(); !reflect.DeepEqual(got, sortedCopy(want)) {
		t.Fatalf("allowed %v", got)
	}
	if c.maxPerHour != 20 || c.maxPerDay != 200 || c.listen != ":2525" || c.stateDir != "/state" {
		t.Fatalf("defaults: %+v", c)
	}
}

func sortedCopy(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

func TestLoadConfigErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		key, value, want string
	}{
		"no account":          {"MAILER_ACCOUNT", "", "MAILER_ACCOUNT"},
		"account with a name": {"MAILER_ACCOUNT", "Me <you@example.com>", "MAILER_ACCOUNT"},
		"bad allow entry":     {"MAILER_ALLOW_TO", "ops@example.com, Me <x@example.com>", "MAILER_ALLOW_TO"},
		"no client":           {"GMAIL_CLIENT_SECRET", "", "GMAIL_CLIENT_ID"},
		"short key":           {"MAILER_TOKEN_KEY", "abcd", "MAILER_TOKEN_KEY"},
		"hourly limit 0":      {"MAILER_MAX_PER_HOUR", "0", "MAILER_MAX_PER_HOUR"},
		"daily limit too big": {"MAILER_MAX_PER_DAY", "5000", "MAILER_MAX_PER_DAY"},
		"daily limit words":   {"MAILER_MAX_PER_DAY", "lots", "MAILER_MAX_PER_DAY"},
	} {
		env := validEnv()
		env[tc.key] = tc.value
		_, err := loadConfig(getenvFrom(env))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want one naming %s", name, err, tc.want)
		}
	}
}

// The account is always a recipient, even with an empty allowlist.
func TestLoadConfigAccountAlwaysAllowed(t *testing.T) {
	env := validEnv()
	delete(env, "MAILER_ALLOW_TO")
	c, err := loadConfig(getenvFrom(env))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.allowed(); !reflect.DeepEqual(got, []string{"you@example.com"}) {
		t.Fatalf("allowed %v", got)
	}
}

func TestHealth(t *testing.T) {
	addr, _, _ := startServer(t, &fakeSender{})
	_, port, _ := net.SplitHostPort(addr)
	if err := cmdHealth(":" + port); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, deadPort, _ := net.SplitHostPort(ln.Addr().String())
	ln.Close()
	if err := cmdHealth(":" + deadPort); err == nil {
		t.Fatal("health passed with nothing listening")
	}
}
