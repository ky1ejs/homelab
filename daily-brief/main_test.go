package main

import (
	"strings"
	"testing"
	"time"
)

func goodEnv() map[string]string {
	return map[string]string{
		"BRIEF_FROM": "You@Example.com",
		"BRIEF_TO":   "you@example.com",
	}
}

func getenvFrom(m map[string]string) func(string, string) string {
	return func(k, def string) string {
		if v := m[k]; v != "" {
			return v
		}
		return def
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	c, err := loadConfig(getenvFrom(goodEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if c.from != "you@example.com" || c.to != "you@example.com" || c.relay != "mail-relay:2525" || c.podcasts ||
		c.podcastWait != 4*time.Hour || c.lookbackDays != 2 || c.stateDir != "/state" ||
		c.podcastDays != "/podcast/days" {
		t.Fatalf("%+v", c)
	}
	e := goodEnv()
	e["SPOTIFY_SHOW_ID"] = "spotify:show:0123456789abcdef"
	if c, err = loadConfig(getenvFrom(e)); err != nil || !c.podcasts {
		t.Fatalf("a show id should turn podcasts on: %v %+v", err, c)
	}
}

func TestLoadConfigRefuses(t *testing.T) {
	for k, v := range map[string]string{
		"BRIEF_FROM":      "You <you@example.com>",
		"BRIEF_TO":        "a@b.co, c@d.co",
		"MAIL_RELAY":      "mail-relay",
		"SPOTIFY_SHOW_ID": "--new-show",
		"PODCAST_WAIT":    "forever",
		"LOOKBACK_DAYS":   "30",
		"HC_PING_URL":     "http://hc-ping.com/x",
	} {
		e := goodEnv()
		e[k] = v
		if _, err := loadConfig(getenvFrom(e)); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%q: got %v", k, v, err)
		}
	}
	for _, v := range []string{"mail-relay:smtp", "mail-relay:0", "mail-relay:2525\r\nRSET", "user@mail-relay:2525", ":2525"} {
		e := goodEnv()
		e["MAIL_RELAY"] = v
		if _, err := loadConfig(getenvFrom(e)); err == nil || !strings.Contains(err.Error(), "MAIL_RELAY") {
			t.Errorf("MAIL_RELAY=%q: got %v", v, err)
		}
	}
	e := goodEnv()
	e["BRIEF_TO"] = "you@example.com\r\nBcc: x@y.z"
	if _, err := loadConfig(getenvFrom(e)); err == nil {
		t.Error("accepted a header break in BRIEF_TO")
	}
}

func TestLoadPodConfig(t *testing.T) {
	c, err := loadPodConfig(getenvFrom(map[string]string{"SPOTIFY_SHOW_ID": " spotify:show:0123456789abcdef "}))
	if err != nil {
		t.Fatal(err)
	}
	if c.showID != "0123456789abcdef" || c.retentionDays != 21 || c.lookbackDays != 2 ||
		c.podcastDir != "/podcast" || c.audioDir != "/audio" {
		t.Fatalf("%+v", c)
	}
	// The podcast job reads no mail setting, so none is required.
	for k, v := range map[string]string{
		"SPOTIFY_SHOW_ID": "--new-show",
		"RETENTION_DAYS":  "-1",
		"LOOKBACK_DAYS":   "30",
	} {
		if _, err := loadPodConfig(getenvFrom(map[string]string{k: v})); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%q: got %v", k, v, err)
		}
	}
}
