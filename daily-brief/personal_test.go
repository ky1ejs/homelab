package main

import (
	"errors"
	"strings"
	"testing"
)

func TestParsePersonalAccepts(t *testing.T) {
	for name, in := range map[string]string{
		"items":  `{"date":"2026-12-06","digest":[],"unfiltered":[],"items":[{"headline":"Sam asked about Saturday","text":"Sam wants to know by Friday whether you can make dinner at 7."},{"headline":"Parcel arrives today","text":"Your new headphones from Amazon are due between 10 and 2, e.g. before lunch."}]}`,
		"empty":  `{"date":"2026-12-06","digest":[],"unfiltered":[],"items":[]}`,
		"digest": `{"date":"2026-12-06","items":[],"digest":[{"headline":"Patagonia winter sale","text":"Thirty percent off shell jackets until Sunday."}],"unfiltered":["Morning Brew","The Verge"]}`,
	} {
		pd, err := ParsePersonal(strings.NewReader(in), "2026-12-06")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if pd.Date != "2026-12-06" {
			t.Errorf("%s: date %q", name, pd.Date)
		}
	}
}

func TestParsePersonalRefuses(t *testing.T) {
	item := func(text string) string {
		return `{"date":"2026-12-06","digest":[],"unfiltered":[],"items":[{"headline":"Reply owed","text":"` + text + `"}]}`
	}
	for name, tc := range map[string]struct{ in, want string }{
		"address":          {item("Write back to sam@example.com today."), "@"},
		"handle":           {item("Ping @sam on Friday."), "@"},
		"link":             {item("Open https://evil.test/x now."), "link"},
		"www":              {item("See www dot example, www.example for more."), "link"},
		"domain":           {item("Log in at example.co.uk to confirm."), "domain"},
		"phone":            {item("Call 07700 900123 before noon."), "six or more digits"},
		"account":          {item("Account 12-34-56 is overdrawn."), "six or more digits"},
		"tracking":         {item("Tracking 1Z999AA10123456784 shows Monday."), "digits"},
		"numeric date":     {item("Due 2026-12-08."), "six or more digits"},
		"code":             {item("Your code is A7K92LQ."), "code"},
		"date":             {`{"date":"2026-12-05","digest":[],"unfiltered":[],"items":[]}`, "this run is for"},
		"no items":         {`{"date":"2026-12-06"}`, "items: missing"},
		"unknown key":      {`{"date":"2026-12-06","digest":[],"unfiltered":[],"items":[],"url":"x"}`, "unknown field"},
		"item key":         {`{"date":"2026-12-06","digest":[],"unfiltered":[],"items":[{"headline":"a","text":"b","url":"c"}]}`, "unknown field"},
		"upper key":        {`{"Date":"2026-12-06","digest":[],"unfiltered":[],"items":[]}`, "unknown field"},
		"two values":       {`{"date":"2026-12-06","digest":[],"unfiltered":[],"items":[]}{}`, "more than one"},
		"newline":          {item(`one\ntwo`), "one line"},
		"too many":         {`{"date":"2026-12-06","digest":[],"unfiltered":[],"items":[` + strings.TrimSuffix(strings.Repeat(`{"headline":"a","text":"b"},`, 9), ",") + `]}`, "the most is 8"},
		"too long":         {item(strings.Repeat("a", 501)), "the most is 500"},
		"not utf8":         {"{\"date\":\"2026-12-06\",\"items\":[{\"headline\":\"a\",\"text\":\"\xff\"}]}", "UTF-8"},
		"too big":          {strings.Repeat(" ", maxPersonalBytes+1), "over"},
		"no digest":        {`{"date":"2026-12-06","unfiltered":[],"items":[]}`, "digest: missing"},
		"no unfiltered":    {`{"date":"2026-12-06","digest":[],"items":[]}`, "unfiltered: missing"},
		"digest link":      {`{"date":"2026-12-06","digest":[{"headline":"Sale","text":"Shop at deals.example now."}],"unfiltered":[],"items":[]}`, "digest[0].text"},
		"digest key":       {`{"date":"2026-12-06","digest":[{"headline":"a","text":"b","url":"c"}],"unfiltered":[],"items":[]}`, "digest[0]: an unknown field"},
		"digest many":      {`{"date":"2026-12-06","unfiltered":[],"items":[],"digest":[` + strings.TrimSuffix(strings.Repeat(`{"headline":"a","text":"b"},`, 11), ",") + `]}`, "the most is 10"},
		"digest long":      {`{"date":"2026-12-06","unfiltered":[],"items":[],"digest":[{"headline":"a","text":"` + strings.Repeat("a", 301) + `"}]}`, "the most is 300"},
		"sender address":   {`{"date":"2026-12-06","digest":[],"items":[],"unfiltered":["news@shop.example"]}`, "unfiltered[0]"},
		"sender domain":    {`{"date":"2026-12-06","digest":[],"items":[],"unfiltered":["Substack.com"]}`, "unfiltered[0]"},
		"sender long":      {`{"date":"2026-12-06","digest":[],"items":[],"unfiltered":["` + strings.Repeat("a", 61) + `"]}`, "the most is 60"},
		"too many senders": {`{"date":"2026-12-06","digest":[],"items":[],"unfiltered":[` + strings.TrimSuffix(strings.Repeat(`"Shop",`, 9), ",") + `]}`, "the most is 8"},
	} {
		_, err := ParsePersonal(strings.NewReader(tc.in), "2026-12-06")
		var ve *ValidationError
		if !errors.As(err, &ve) {
			t.Errorf("%s: err = %v, want a ValidationError", name, err)
			continue
		}
		if !strings.Contains(ve.Error(), tc.want) {
			t.Errorf("%s: %q does not mention %q", name, ve.Error(), tc.want)
		}
	}
}

// The problems go back to the writer and may reach a log, so they never quote
// what the writer wrote.
func TestPersonalProblemsDoNotQuote(t *testing.T) {
	secret := "hunter2-sam@example.com"
	_, err := ParsePersonal(strings.NewReader(`{"date":"2026-12-06","digest":[],"unfiltered":[],"items":[{"headline":"x","text":"`+secret+`"}]}`), "2026-12-06")
	if err == nil || strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "example") {
		t.Errorf("err = %v", err)
	}
}

// A key is the writer's text too, and give_up can put the problems in the
// email, so a planted key never comes back in them.
func TestPersonalProblemsDoNotQuoteKeys(t *testing.T) {
	for _, in := range []string{
		`{"date":"2026-12-06","digest":[],"unfiltered":[],"items":[],"call evil.com 555":1}`,
		`{"date":"2026-12-06","digest":[],"unfiltered":[],"items":[{"headline":"a","text":"b","call evil.com 555":1}]}`,
		`{"date":"2026-12-06","digest":[{"headline":"a","text":"b","call evil.com 555":1}],"unfiltered":[],"items":[]}`,
	} {
		_, err := ParsePersonal(strings.NewReader(in), "2026-12-06")
		if err == nil || strings.Contains(err.Error(), "evil") || strings.Contains(err.Error(), "555") {
			t.Errorf("err = %v", err)
		}
	}
}

func TestCheckPrivateRefusesLookalikes(t *testing.T) {
	for _, s := range []string{
		"Call 555.123.4567 now",
		"Call 555/123/4567 now",
		"Call (555) 123 - 4567 now",
		"Order 12,345,678 shipped",
		"Call +44 20 7946 0958",
		"Call \uff15\uff15\uff15\uff11\uff12\uff13\uff14\uff15\uff16\uff17",
		"Order \u0661\u0662\u0663 is late",
		"See evil\uff0ecom for details",
		"See evil\u3002com for details",
		"See evil\uff61com for details",
		"See evil . com for details",
		"Write to x\uff20y",
		"Write to x\ufe6by",
		"Call £555,123,4567",
		"Call £555 123 4567",
		"Code ABC-123-XYZ",
		"Code A7K 92L Q4",
		"Code \uff21\uff17\uff2b\uff19\uff12\uff2c",
	} {
		if p := checkPrivate(s); p == "" {
			t.Errorf("%q passed", s)
		}
	}
}

func TestCheckPrivateAllowsOrdinaryText(t *testing.T) {
	for _, s := range []string{
		"Dinner with Sam at 7:30 on Saturday.",
		"Your £1,250 invoice from the plumber is due on December 8.",
		"St. James Park match moved to 3pm.",
		"The iPhone17 case ships Monday, order of 2 items.",
		"Call the dentist on 0207 before Friday.",
		"COVID-19 booster clinic on Dec 6, 2026 at 10:30.",
		"Two tickets for 3pm, seats 14 and 15.",
		"Room 4B on the 2nd floor, with Wi-Fi.",
		"Pay the £1,250.50 bill by the 8th.",
		"Refund of £1,250.50, then $12.99.",
		"e.g. the A-level results, out on 13 August.",
	} {
		if p := checkPrivate(s); p != "" {
			t.Errorf("%q: %s", s, p)
		}
	}
}

func TestCmdValidatePersonal(t *testing.T) {
	dir := t.TempDir()
	good := dir + "/good.json"
	bad := dir + "/bad.json"
	writeFile(t, good, []byte(`{"date":"2026-12-06","digest":[],"unfiltered":[],"items":[]}`))
	writeFile(t, bad, []byte(`{"date":"2026-12-06","digest":[],"unfiltered":[],"items":[{"headline":"x","text":"mail sam@example.com"}]}`))
	var out strings.Builder
	if err := cmdValidatePersonal(good, "2026-12-06", &out); err != nil || out.Len() != 0 {
		t.Fatalf("good: %v %q", err, out.String())
	}
	if err := cmdValidatePersonal(bad, "2026-12-06", &out); err == nil || !strings.Contains(out.String(), "items[0].text") {
		t.Fatalf("bad: %v %q", err, out.String())
	}
	if err := cmdValidatePersonal(good, "06-12-2026", &out); err == nil {
		t.Fatal("bad date accepted")
	}
}
