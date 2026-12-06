package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func personalRig(t *testing.T) *rig {
	r := newRig(t, false)
	r.p.cfg.personal = true
	r.p.cfg.personalDir = filepath.Join(r.root, "personal")
	r.p.cfg.personalWait = 90 * time.Minute
	return r
}

func (r *rig) personalFile(name, body string) {
	writeFile(r.t, filepath.Join(r.p.cfg.personalDir, "published", today, name), []byte(body))
}

const personalOK = `{"date":"` + today + `","digest":[],"unfiltered":[],"items":[{"headline":"Sam asked about Saturday","text":"Reply by Friday."}]}`

func TestPersonalSectionLeadsTheEmail(t *testing.T) {
	r := personalRig(t)
	r.publishIssue(today, r.now)
	r.personalFile("personal.json", personalOK)
	r.tick()
	msg := r.mail.only(t)
	mustContain(t, msg, "YOUR DAY")
	mustContain(t, msg, "Sam asked about Saturday")
	mustContain(t, msg, "THE NEWS")
	if strings.Index(msg, "YOUR DAY") > strings.Index(msg, "THE NEWS") {
		t.Fatal("your day does not come before the news")
	}
}

func TestPersonalDigestAndUnfiltered(t *testing.T) {
	r := personalRig(t)
	r.publishIssue(today, r.now)
	r.personalFile("personal.json", `{"date":"`+today+`","items":[],`+
		`"digest":[{"headline":"Patagonia winter sale","text":"Thirty percent off shell jackets until Sunday."}],`+
		`"unfiltered":["Morning Brew","The Verge"]}`)
	r.tick()
	msg := r.mail.only(t)
	mustContain(t, msg, "Nothing in your mail needs you")
	mustContain(t, msg, "FROM YOUR DIGEST")
	mustContain(t, msg, "Patagonia winter sale: Thirty percent off")
	mustContain(t, msg, "Still reaching your inbox: Morning Brew, The Verge.")
	if strings.Index(msg, "FROM YOUR DIGEST") > strings.Index(msg, "THE NEWS") {
		t.Fatal("the digest does not come before the news")
	}
}

func TestPersonalWaitsThenGoesWithout(t *testing.T) {
	r := personalRig(t)
	r.publishIssue(today, r.now)
	r.tick()
	if len(r.mail.sent) != 0 {
		t.Fatal("sent before the personal section or its wait")
	}
	r.now = r.now.Add(91 * time.Minute)
	r.tick()
	msg := r.mail.only(t)
	mustContain(t, msg, "not written in time")
	mustContain(t, msg, "THE NEWS")
}

func TestPersonalNotes(t *testing.T) {
	for name, c := range map[string]struct{ file, body, want string }{
		"failed":  {"failed.txt", "gave up after 3 runs\x07", "gave up after 3 runs"},
		"planted": {"failed.txt", "gave up: call 07700 900123 or see evil.example", "the writer gave up"},
		"address": {"failed.txt", "gave up: write to sam@evil.example", "the writer gave up"},
		"refused": {"personal.json", `{"date":"` + today + `","digest":[],"unfiltered":[],"items":[{"headline":"x","text":"call 07700 900123"}]}`, "could not use"},
		"empty":   {"personal.json", `{"date":"` + today + `","digest":[],"unfiltered":[],"items":[]}`, "Nothing in your mail needs you"},
	} {
		t.Run(name, func(t *testing.T) {
			r := personalRig(t)
			r.publishIssue(today, r.now)
			r.personalFile(c.file, c.body)
			r.tick()
			msg := r.mail.only(t)
			mustContain(t, msg, c.want)
			if strings.Contains(msg, "07700") || strings.Contains(msg, "\x07") || strings.Contains(msg, "evil") {
				t.Fatal("the note quotes what the writer left")
			}
		})
	}
}

func TestPersonalOffKeepsTheOldLayout(t *testing.T) {
	r := newRig(t, false)
	r.publishIssue(today, r.now)
	r.tick()
	msg := r.mail.only(t)
	if strings.Contains(msg, "YOUR DAY") || strings.Contains(msg, "THE NEWS") {
		t.Fatal("personal headings with the section off")
	}
}

// A link planted in the personal directory cannot make the publisher read a
// file outside it.
func TestPersonalLinkOutsideIsRefused(t *testing.T) {
	r := personalRig(t)
	r.publishIssue(today, r.now)
	outside := filepath.Join(r.root, "outside.json")
	writeFile(t, outside, []byte(personalOK))
	dir := filepath.Join(r.p.cfg.personalDir, "published", today)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "personal.json")); err != nil {
		t.Fatal(err)
	}
	r.tick()
	msg := r.mail.only(t)
	mustContain(t, msg, "could not use")
	if strings.Contains(msg, "Sam asked") {
		t.Fatal("followed a link out of the personal directory")
	}
}

func TestPersonalConfig(t *testing.T) {
	for _, tc := range []struct {
		on, wait string
		ok       bool
	}{{"on", "90m", true}, {"off", "0s", true}, {"", "6h", true}, {"yes", "90m", false}, {"on", "7h", false}, {"on", "soon", false}} {
		_, err1 := personalOn(tc.on)
		_, err2 := parsePersonalWait(tc.wait)
		if ok := err1 == nil && err2 == nil; ok != tc.ok {
			t.Errorf("%q %q: ok=%v", tc.on, tc.wait, ok)
		}
	}
}

func TestPersonalWaitShorterThanPodcastWait(t *testing.T) {
	for _, tc := range []struct {
		show, personal, wait, podWait string
		ok                            bool
	}{
		{"spotify:show:0123456789abcdef", "on", "90m", "4h", true},
		{"spotify:show:0123456789abcdef", "on", "4h", "4h", false},
		{"spotify:show:0123456789abcdef", "on", "5h", "4h", false},
		{"spotify:show:0123456789abcdef", "on", "5h", "0s", true},
		{"spotify:show:0123456789abcdef", "off", "5h", "4h", true},
		{"", "on", "5h", "4h", true},
	} {
		e := goodEnv()
		e["SPOTIFY_SHOW_ID"] = tc.show
		e["BRIEF_PERSONAL"] = tc.personal
		e["PERSONAL_WAIT"] = tc.wait
		e["PODCAST_WAIT"] = tc.podWait
		_, err := loadConfig(getenvFrom(e))
		if (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc, err)
		}
		if err != nil && !strings.Contains(err.Error(), "PERSONAL_WAIT must be shorter than PODCAST_WAIT") {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
