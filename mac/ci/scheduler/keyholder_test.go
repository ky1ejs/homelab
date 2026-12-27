package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// The KeyHolder against scriptedCommand: what it sends the key holder for
// each method, how it reads each answer, and that a refusal, a failure, a
// time limit, an answer too long and one that is not the request's shape
// are each an error that carries no text of the key holder's. Then its
// parser against the answers mac/ci/test-key-holder records, and Exec
// against a real process.

func testKeyHolder(c Commander) *KeyHolder {
	return &KeyHolder{
		Path: keyHolderPath, Run: c, Entries: config(cutEntry(), repoEntry("pr-bar", 0)).Entries,
		Timeout: keyHolderTimeout, RunnersTimeout: keyHolderRunnersTimeout,
	}
}

var (
	prBar   = Repo{Owner: "ky1ejs", Name: "pr-bar"}
	cutRepo = Repo{Owner: "cut-watch", Name: "cut"}
	anyIn   = Installation{App: "ci-der", Owner: "ky1ejs"}
)

// khMethod is one of the KeyHolder's methods, called as the scheduler
// calls it, with the request it must send and an ok answer to it.
type khMethod struct {
	name string
	args []string
	ok   string
	read bool // a read: it may answer rate_limited and not_installed
	etag bool // sent an ETag: it may answer not_modified
	call func(context.Context, *KeyHolder) (any, error)
}

const okRate = `"etag":"","rate":{"remaining":0,"limit":0}`

var khMethods = []khMethod{
	{
		name: "runs", read: true, etag: true,
		args: []string{"runs", "ky1ejs/pr-bar", "queued", `W/"abc123"`},
		ok:   `{"answer":"ok","runs":[],` + okRate + `}`,
		call: func(ctx context.Context, k *KeyHolder) (any, error) {
			return k.ListRuns(ctx, anyIn, prBar, StatusQueued, `W/"abc123"`)
		},
	},
	{
		name: "jobs", read: true, etag: true,
		args: []string{"jobs", "cut-watch/cut", "29679449", `"def456"`},
		ok:   `{"answer":"ok","jobs":[],` + okRate + `}`,
		call: func(ctx context.Context, k *KeyHolder) (any, error) {
			return k.ListJobs(ctx, anyIn, cutRepo, 29679449, `"def456"`)
		},
	},
	{
		name: "fork-approval", read: true,
		args: []string{"fork-approval", "ky1ejs/pr-bar"},
		ok:   `{"answer":"ok","approval_policy":"all_external_contributors",` + okRate + `}`,
		call: func(ctx context.Context, k *KeyHolder) (any, error) {
			return k.ForkApprovalPolicy(ctx, anyIn, prBar)
		},
	},
	{
		name: "permission", read: true,
		args: []string{"permission", "ky1ejs/pr-bar", "dependabot[bot]"},
		ok:   `{"answer":"ok","permission":"read",` + okRate + `}`,
		call: func(ctx context.Context, k *KeyHolder) (any, error) {
			return k.CollaboratorPermission(ctx, anyIn, prBar, "dependabot[bot]")
		},
	},
	{
		name: "member", read: true,
		args: []string{"member", "cut-watch/cut", "someone"},
		ok:   `{"answer":"ok","member":true,` + okRate + `}`,
		call: func(ctx context.Context, k *KeyHolder) (any, error) {
			return k.IsOrgMember(ctx, anyIn, cutRepo, "someone")
		},
	},
	{
		name: "runners at organisation scope", read: true,
		args: []string{"runners", "cut-watch/cut"},
		ok:   `{"answer":"ok","runners":[],` + okRate + `}`,
		call: func(ctx context.Context, k *KeyHolder) (any, error) {
			return k.ListRunners(ctx, anyIn, cutEntry().target())
		},
	},
	{
		name: "runners at repository scope", read: true,
		args: []string{"runners", "ky1ejs/pr-bar"},
		ok:   `{"answer":"ok","runners":[],` + okRate + `}`,
		call: func(ctx context.Context, k *KeyHolder) (any, error) {
			return k.ListRunners(ctx, anyIn, repoEntry("pr-bar", 0).target())
		},
	},
	{
		name: "delete at organisation scope",
		args: []string{"delete", "cut-watch/cut", "888"},
		ok:   "deleted\n",
		call: func(ctx context.Context, k *KeyHolder) (any, error) {
			return nil, k.DeleteRunner(ctx, anyIn, cutEntry().target(), 888)
		},
	},
	{
		name: "delete at repository scope",
		args: []string{"delete", "ky1ejs/pr-bar", "777"},
		ok:   "gone\n",
		call: func(ctx context.Context, k *KeyHolder) (any, error) {
			return nil, k.DeleteRunner(ctx, anyIn, repoEntry("pr-bar", 0).target(), 777)
		},
	},
}

// Each method sends exactly its request, as arguments to the key
// holder's command, and reads an ok answer as a value.
func TestKeyHolderSendsEachRequest(t *testing.T) {
	for _, m := range khMethods {
		t.Run(m.name, func(t *testing.T) {
			c := &scriptedCommand{stdout: m.ok}
			if _, err := m.call(context.Background(), testKeyHolder(c)); err != nil {
				t.Fatal(err)
			}
			want := append([]string{keyHolderPath}, m.args...)
			if len(c.calls) != 1 || !slices.Equal(c.calls[0], want) {
				t.Fatalf("calls %q, want one: %q", c.calls, want)
			}
		})
	}
}

// What each method makes of an ok answer, field by field.
func TestKeyHolderReadsEachAnswer(t *testing.T) {
	ctx := context.Background()
	answer := func(s string) *KeyHolder { return testKeyHolder(&scriptedCommand{stdout: s + "\n"}) }
	rate := `"etag":"W/\"e1\"","rate":{"remaining":4999,"limit":5000}`

	runs, err := answer(`{"answer":"ok","runs":[{"id":7,"event":"pull_request","head_repository":"fork/pr-bar","actor":"a","triggering_actor":"b","private":false,"head_sha":"`+testSHA+`","pull_request":12}],`+rate+`}`).
		ListRuns(ctx, anyIn, prBar, StatusInProgress, "")
	want := Page[Run]{
		Items: []Run{{ID: 7, Event: "pull_request", HeadRepository: "fork/pr-bar", Actor: "a", TriggeringActor: "b", HeadSHA: testSHA, PullRequest: 12}},
		ETag:  `W/"e1"`, Rate: Rate{Remaining: 4999, Limit: 5000},
	}
	if err != nil || !reflect.DeepEqual(runs, want) {
		t.Fatalf("runs: %+v, %v", runs, err)
	}

	jobs, err := answer(`{"answer":"ok","jobs":[{"id":3,"run_id":7,"status":"queued","labels":["cut-mac"],"created_at":"2026-12-19T10:00:00Z","runner_name":""}],`+rate+`}`).
		ListJobs(ctx, anyIn, cutRepo, 7, "")
	wantJobs := Page[Job]{
		Items: []Job{{ID: 3, RunID: 7, Status: "queued", Labels: []string{"cut-mac"}, CreatedAt: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)}},
		ETag:  `W/"e1"`, Rate: Rate{Remaining: 4999, Limit: 5000},
	}
	if err != nil || !reflect.DeepEqual(jobs, wantJobs) {
		t.Fatalf("jobs: %+v, %v", jobs, err)
	}

	if p, err := answer(`{"answer":"ok","approval_policy":"first_time_contributors",`+okRate+`}`).ForkApprovalPolicy(ctx, anyIn, prBar); err != nil || p != "first_time_contributors" {
		t.Fatalf("fork-approval: %q, %v", p, err)
	}
	if p, err := answer(`{"answer":"ok","permission":"admin",`+okRate+`}`).CollaboratorPermission(ctx, anyIn, prBar, "kyle"); err != nil || p != "admin" {
		t.Fatalf("permission: %q, %v", p, err)
	}
	if m, err := answer(`{"answer":"ok","member":false,`+okRate+`}`).IsOrgMember(ctx, anyIn, prBar, "someone"); err != nil || m {
		t.Fatalf("member: %v, %v", m, err)
	}
	runners, err := answer(`{"answer":"ok","runners":[{"id":21,"name":"mac-studio-1-20261219100002","online":true,"busy":true},{"id":24,"name":"mac-studio-2-20261219100004","online":false,"busy":false}],`+okRate+`}`).
		ListRunners(ctx, anyIn, cutEntry().target())
	wantRunners := []Runner{{ID: 21, Name: "mac-studio-1-20261219100002", Online: true, Busy: true}, {ID: 24, Name: "mac-studio-2-20261219100004"}}
	if err != nil || !reflect.DeepEqual(runners, wantRunners) {
		t.Fatalf("runners: %+v, %v", runners, err)
	}
	for word, removed := range map[string]bool{"deleted": true, "gone": true, "busy": false} {
		err := answer(word).DeleteRunner(ctx, anyIn, cutEntry().target(), 888)
		if (err == nil) != removed {
			t.Fatalf("delete answered %s: %v", word, err)
		}
	}
}

// Every way a call can go wrong, for every method: each is an error that
// names the request and the entry, a rate limit is a *RateLimitError, and
// none carries what the key holder wrote on stderr.
func TestKeyHolderOutcomes(t *testing.T) {
	stderr := "key-holder: GitHub answered with SECRETTEXT\n"
	cases := []struct {
		name    string
		cmd     scriptedCommand
		applies func(khMethod) bool
		want    string // in the error; "" for a rate limit
	}{
		{"a refusal", scriptedCommand{exit: 2, stderr: stderr}, nil, "the key holder refused "},
		{"a failure", scriptedCommand{exit: 1, stderr: stderr}, nil, "the key holder failed "},
		{"a TERM's exit", scriptedCommand{exit: 143}, nil, "exit 143"},
		{"exit 0 with a refusal's stderr and no answer", scriptedCommand{stderr: stderr}, nil, "is not one"},
		{"a command that could not run", scriptedCommand{err: errors.New("permission denied")}, nil, "permission denied"},
		{"an answer that is not JSON", scriptedCommand{stdout: "sure\n"}, func(m khMethod) bool { return m.read }, "is not one"},
		{"another word for a delete", scriptedCommand{stdout: "removed\n"}, func(m khMethod) bool { return !m.read }, "is not one"},
		{"a read's answer to a delete", scriptedCommand{stdout: `{"answer":"rate_limited","until":1798000002}` + "\n"}, func(m khMethod) bool { return !m.read }, "is not one"},
		{"a rate limit", scriptedCommand{stdout: `{"answer":"rate_limited","until":1798000002}` + "\n"}, func(m khMethod) bool { return m.read }, ""},
		{"no installation", scriptedCommand{stdout: `{"answer":"not_installed"}` + "\n"}, func(m khMethod) bool { return m.read }, "the App is not installed there"},
	}
	for _, c := range cases {
		for _, m := range khMethods {
			if c.applies != nil && !c.applies(m) {
				continue
			}
			t.Run(c.name+"/"+m.name, func(t *testing.T) {
				cmd := c.cmd
				_, err := m.call(context.Background(), testKeyHolder(&cmd))
				if err == nil {
					t.Fatal("no error")
				}
				if c.want == "" {
					var rl *RateLimitError
					if !errors.As(err, &rl) || !rl.Until.Equal(time.Unix(1798000002, 0)) {
						t.Fatalf("%v, want a rate limit until 1798000002", err)
					}
					return
				}
				named := m.args[0] + " " + m.args[1]
				if !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), named) {
					t.Fatalf("%q, want %q naming %q", err, c.want, named)
				}
				if strings.Contains(err.Error(), "SECRETTEXT") {
					t.Fatalf("the error carries the key holder's stderr: %v", err)
				}
			})
		}
	}
}

// not_modified is Page.NotModified, with the rate, for runs and jobs that
// sent an ETag; for any other read, or one that sent none, it is not an
// answer.
func TestKeyHolderNotModified(t *testing.T) {
	ctx := context.Background()
	nm := `{"answer":"not_modified","etag":"\"def456\"","rate":{"remaining":4990,"limit":5000}}` + "\n"
	k := testKeyHolder(&scriptedCommand{stdout: nm})
	runs, err := k.ListRuns(ctx, anyIn, prBar, StatusQueued, `"abc"`)
	if err != nil || !runs.NotModified || runs.Items != nil || runs.Rate != (Rate{Remaining: 4990, Limit: 5000}) {
		t.Fatalf("runs: %+v, %v", runs, err)
	}
	jobs, err := k.ListJobs(ctx, anyIn, prBar, 5, `W/"abc"`)
	if err != nil || !jobs.NotModified || jobs.Items != nil {
		t.Fatalf("jobs: %+v, %v", jobs, err)
	}
	if _, err := k.ListRuns(ctx, anyIn, prBar, StatusQueued, ""); err == nil || !strings.Contains(err.Error(), "no ETag was sent") {
		t.Fatalf("not_modified to a list with no ETag: %v", err)
	}
	if _, err := k.ForkApprovalPolicy(ctx, anyIn, prBar); err == nil {
		t.Fatal("not_modified answered fork-approval")
	}
}

// An ETag outside the key holder's pattern is not sent, which would be a
// refusal: the read goes without one.
func TestKeyHolderSendsOnlyItsETags(t *testing.T) {
	for etag, sent := range map[string]bool{
		`"abc123"`: true, `W/"abc123"`: true, `"` + strings.Repeat("a", 128) + `"`: true,
		"": false, `"a-b"`: false, `abc`: false, `"` + strings.Repeat("a", 129) + `"`: false, `W/"a" x`: false,
	} {
		c := &scriptedCommand{stdout: `{"answer":"ok","runs":[],` + okRate + `}`}
		if _, err := testKeyHolder(c).ListRuns(context.Background(), anyIn, prBar, StatusQueued, etag); err != nil {
			t.Fatal(err)
		}
		if got := len(c.calls[0]) == 5; got != sent {
			t.Fatalf("ETag %q sent: %v, want %v (%q)", etag, got, sent, c.calls[0])
		}
	}
}

// The parse is strict: anything but exactly the request's answer fails.
func TestKeyHolderRefusesOtherAnswers(t *testing.T) {
	ctx := context.Background()
	runsRead := func(k *KeyHolder) error { _, err := k.ListRuns(ctx, anyIn, prBar, StatusQueued, ""); return err }
	jobsRead := func(k *KeyHolder) error { _, err := k.ListJobs(ctx, anyIn, prBar, 1, ""); return err }
	forkRead := func(k *KeyHolder) error { _, err := k.ForkApprovalPolicy(ctx, anyIn, prBar); return err }
	permRead := func(k *KeyHolder) error { _, err := k.CollaboratorPermission(ctx, anyIn, prBar, "x"); return err }
	memberRead := func(k *KeyHolder) error { _, err := k.IsOrgMember(ctx, anyIn, cutRepo, "x"); return err }
	runnersRead := func(k *KeyHolder) error { _, err := k.ListRunners(ctx, anyIn, cutEntry().target()); return err }
	run := `{"id":1,"event":"push","head_repository":"ky1ejs/pr-bar","actor":"a","triggering_actor":"a","private":true,"head_sha":"","pull_request":0}`
	job := `{"id":1,"run_id":1,"status":"queued","labels":[],"created_at":"2026-12-19T10:00:00Z","runner_name":""}`
	runner := `{"id":1,"name":"mac-studio-1-20261219100002","online":false,"busy":false}`
	for _, c := range []struct {
		name, out string
		read      func(*KeyHolder) error
	}{
		{"nothing", "", runsRead},
		{"two lines", `{"answer":"ok","runs":[],` + okRate + "}\n{}\n", runsRead},
		{"more after the object", `{"answer":"ok","runs":[],` + okRate + `} {}`, runsRead},
		{"an unknown key", `{"answer":"ok","runs":[],"steps":[],` + okRate + `}`, runsRead},
		{"an unknown key in a run", `{"answer":"ok","runs":[` + strings.TrimSuffix(run, "}") + `,"name":"x"}],` + okRate + `}`, runsRead},
		{"a run without its commit", `{"answer":"ok","runs":[` + strings.Replace(run, `"head_sha":"",`, "", 1) + `],` + okRate + `}`, runsRead},
		{"a run without its pull request", `{"answer":"ok","runs":[` + strings.Replace(run, `,"pull_request":0`, "", 1) + `],` + okRate + `}`, runsRead},
		{"a commit outside its pattern", `{"answer":"ok","runs":[` + strings.Replace(run, `"head_sha":""`, `"head_sha":"main"`, 1) + `],` + okRate + `}`, runsRead},
		{"an upper-case commit", `{"answer":"ok","runs":[` + strings.Replace(run, `"head_sha":""`, `"head_sha":"`+strings.ToUpper(testSHA)+`"`, 1) + `],` + okRate + `}`, runsRead},
		{"a negative pull request", `{"answer":"ok","runs":[` + strings.Replace(run, `"pull_request":0`, `"pull_request":-1`, 1) + `],` + okRate + `}`, runsRead},
		{"a pull request of a billion", `{"answer":"ok","runs":[` + strings.Replace(run, `"pull_request":0`, `"pull_request":1000000000`, 1) + `],` + okRate + `}`, runsRead},
		{"another read's field", `{"answer":"ok","jobs":[],` + okRate + `}`, runsRead},
		{"no etag", `{"answer":"ok","runs":[],"rate":{"remaining":0,"limit":0}}`, runsRead},
		{"no rate", `{"answer":"ok","runs":[],"etag":""}`, runsRead},
		{"a null list", `{"answer":"ok","runs":null,` + okRate + `}`, runsRead},
		{"a rate without its limit", `{"answer":"ok","runs":[],"etag":"","rate":{"remaining":3}}`, runsRead},
		{"a negative rate", `{"answer":"ok","runs":[],"etag":"","rate":{"remaining":-1,"limit":5000}}`, runsRead},
		{"an ETag outside its pattern", `{"answer":"ok","runs":[],"etag":"\"a-b\"","rate":{"remaining":0,"limit":0}}`, runsRead},
		{"an unknown answer", `{"answer":"maybe"}`, runsRead},
		{"no answer", `{"runs":[],` + okRate + `}`, runsRead},
		{"a rate limit with no time", `{"answer":"rate_limited"}`, runsRead},
		{"a rate limit at 0", `{"answer":"rate_limited","until":0}`, runsRead},
		{"a rate limit with more", `{"answer":"rate_limited","until":5,` + okRate + `}`, runsRead},
		{"not_installed with more", `{"answer":"not_installed","runs":[]}`, runsRead},
		{"a run with an ID of 0", `{"answer":"ok","runs":[` + strings.Replace(run, `"id":1`, `"id":0`, 1) + `],` + okRate + `}`, runsRead},
		{"a run without its actor", `{"answer":"ok","runs":[` + strings.Replace(run, `"actor":"a",`, "", 1) + `],` + okRate + `}`, runsRead},
		{"a run with a private string", `{"answer":"ok","runs":[` + strings.Replace(run, `true`, `"true"`, 1) + `],` + okRate + `}`, runsRead},
		{"a fractional ID", `{"answer":"ok","runs":[` + strings.Replace(run, `"id":1`, `"id":1.5`, 1) + `],` + okRate + `}`, runsRead},
		{"a job without a creation time", `{"answer":"ok","jobs":[` + strings.Replace(job, `"created_at":"2026-12-19T10:00:00Z",`, "", 1) + `],` + okRate + `}`, jobsRead},
		{"a job's creation time that is not one", `{"answer":"ok","jobs":[` + strings.Replace(job, `2026-12-19T10:00:00Z`, `yesterday`, 1) + `],` + okRate + `}`, jobsRead},
		{"a job with no labels", `{"answer":"ok","jobs":[` + strings.Replace(job, `"labels":[],`, "", 1) + `],` + okRate + `}`, jobsRead},
		{"a policy outside its pattern", `{"answer":"ok","approval_policy":"First Time",` + okRate + `}`, forkRead},
		{"an empty permission", `{"answer":"ok","permission":"",` + okRate + `}`, permRead},
		{"a membership that is not a boolean", `{"answer":"ok","member":"yes",` + okRate + `}`, memberRead},
		{"a runner without busy", `{"answer":"ok","runners":[` + strings.Replace(runner, `,"busy":false`, "", 1) + `],` + okRate + `}`, runnersRead},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := c.read(testKeyHolder(&scriptedCommand{stdout: c.out}))
			if err == nil || !strings.Contains(err.Error(), "is not one") {
				t.Fatalf("%v, want the answer refused", err)
			}
		})
	}
}

// A target no entry serves names no entry: an error, and the key holder
// is never run.
func TestKeyHolderNamesOnlyEntries(t *testing.T) {
	ctx := context.Background()
	c := &scriptedCommand{}
	k := testKeyHolder(c)
	if _, err := k.ListRunners(ctx, anyIn, Target{Owner: "cut-watch", Group: "other"}); err == nil {
		t.Fatal("a runner list for a group no entry names")
	}
	if err := k.DeleteRunner(ctx, anyIn, Target{Owner: "ky1ejs", Group: "cut-mac"}, 1); err == nil {
		t.Fatal("a delete for an organisation target of a personal account's")
	}
	if len(c.calls) != 0 {
		t.Fatalf("ran the key holder: %q", c.calls)
	}
	if _, err := NewKeyHolder("ci-key-holder", Config{}, nil); err == nil {
		t.Fatal("a command named by a relative path")
	}
}

// A member read names the entry whose run is checked, not the first of
// its owner's: with two entries of one organisation, and the App not
// installed on the first's repository, the second's member reads still
// answer, and only the first's fail.
func TestKeyHolderMemberNamesTheCheckedEntry(t *testing.T) {
	ctx := context.Background()
	first := Entry{Name: "cut-docs", Owner: "cut-watch", Repo: "cut-docs", Scope: ScopeOrganization, Group: "cut-mac", Label: "cut-mac", Profile: "ios"}
	second := cutEntry()
	cfg := config(first, second)
	gh := newFakeGitHub(&fakeClock{t: t0})
	gh.members["cut-watch\x00someone"] = true
	gh.notInstalled["cut-watch/cut-docs"] = true
	fk := &fakeKeyHolder{gh: gh, cfg: cfg}
	k := &KeyHolder{Path: keyHolderPath, Run: fk, Entries: cfg.Entries, Timeout: keyHolderTimeout, RunnersTimeout: keyHolderRunnersTimeout}

	if m, err := k.IsOrgMember(ctx, anyIn, second.repo(), "someone"); err != nil || !m {
		t.Fatalf("the second entry's member read: %v, %v", m, err)
	}
	_, err := k.IsOrgMember(ctx, anyIn, first.repo(), "someone")
	if err == nil || !strings.Contains(err.Error(), "member cut-watch/cut-docs: the App is not installed there") {
		t.Fatalf("the uninstalled entry's member read: %v", err)
	}
	if want := []string{"member cut-watch/cut someone", "member cut-watch/cut-docs someone"}; !slices.Equal(fk.calls, want) {
		t.Fatalf("calls %q, want %q", fk.calls, want)
	}
}

// An organisation's runner list names the group's first entry and, when
// the key holder answers not_installed for it, the next, in the config's
// order; delete still names the first. A refusal or a rate limit for one
// entry is not asked again with another, and a target whose every entry
// is not installed fails.
func TestKeyHolderRunnersTryTheGroupsEntries(t *testing.T) {
	ctx := context.Background()
	first := Entry{Name: "cut-docs", Owner: "cut-watch", Repo: "cut-docs", Scope: ScopeOrganization, Group: "cut-mac", Label: "cut-mac", Profile: "ios"}
	other := Entry{Name: "cut-other", Owner: "cut-watch", Repo: "cut-other", Scope: ScopeOrganization, Group: "cut-other", Label: "cut-other", Profile: "ios"}
	second := cutEntry()
	cfg := config(first, other, second)
	setup := func() (*fakeGitHub, *fakeKeyHolder, *KeyHolder) {
		gh := newFakeGitHub(&fakeClock{t: t0})
		gh.runners[second.target()] = []Runner{{ID: 1, Name: "mac-studio-0-x"}}
		gh.notInstalled["cut-watch/cut-docs"] = true
		fk := &fakeKeyHolder{gh: gh, cfg: cfg}
		return gh, fk, &KeyHolder{Path: keyHolderPath, Run: fk, Entries: cfg.Entries, Timeout: keyHolderTimeout, RunnersTimeout: keyHolderRunnersTimeout}
	}

	t.Run("not_installed asks the next entry", func(t *testing.T) {
		_, fk, k := setup()
		rs, err := k.ListRunners(ctx, anyIn, second.target())
		if err != nil || len(rs) != 1 || rs[0].ID != 1 {
			t.Fatalf("runners %v, %v", rs, err)
		}
		if err := k.DeleteRunner(ctx, anyIn, second.target(), 1); err != nil {
			t.Fatal(err)
		}
		want := []string{"runners cut-watch/cut-docs", "runners cut-watch/cut", "delete cut-watch/cut-docs 1"}
		if !slices.Equal(fk.calls, want) {
			t.Fatalf("calls %q, want %q", fk.calls, want)
		}
	})
	t.Run("a refusal is not asked again", func(t *testing.T) {
		_, fk, k := setup()
		fk.refuse = map[string]bool{"cut-watch/cut-docs": true}
		if _, err := k.ListRunners(ctx, anyIn, second.target()); err == nil || !strings.Contains(err.Error(), "refused runners cut-watch/cut-docs") {
			t.Fatalf("err %v", err)
		}
		if want := []string{"runners cut-watch/cut-docs"}; !slices.Equal(fk.calls, want) {
			t.Fatalf("calls %q, want %q", fk.calls, want)
		}
	})
	t.Run("a rate limit is not asked again", func(t *testing.T) {
		gh, fk, k := setup()
		delete(gh.notInstalled, "cut-watch/cut-docs")
		gh.runnersErr = &RateLimitError{Until: t0.Add(time.Hour)}
		var rl *RateLimitError
		if _, err := k.ListRunners(ctx, anyIn, second.target()); !errors.As(err, &rl) {
			t.Fatalf("err %v, want a rate limit", err)
		}
		if want := []string{"runners cut-watch/cut-docs"}; !slices.Equal(fk.calls, want) {
			t.Fatalf("calls %q, want %q", fk.calls, want)
		}
	})
	t.Run("a failure is not asked again", func(t *testing.T) {
		gh, fk, k := setup()
		delete(gh.notInstalled, "cut-watch/cut-docs")
		gh.runnersErr = errors.New("a 502")
		if _, err := k.ListRunners(ctx, anyIn, second.target()); err == nil {
			t.Fatal("no error")
		}
		if want := []string{"runners cut-watch/cut-docs"}; !slices.Equal(fk.calls, want) {
			t.Fatalf("calls %q, want %q", fk.calls, want)
		}
	})
	t.Run("no entry installed fails", func(t *testing.T) {
		gh, fk, k := setup()
		gh.notInstalled["cut-watch/cut"] = true
		_, err := k.ListRunners(ctx, anyIn, second.target())
		if !errors.Is(err, errNotInstalled) || !strings.Contains(err.Error(), "runners cut-watch/cut:") {
			t.Fatalf("err %v", err)
		}
		if want := []string{"runners cut-watch/cut-docs", "runners cut-watch/cut"}; !slices.Equal(fk.calls, want) {
			t.Fatalf("calls %q, want %q", fk.calls, want)
		}
	})
}

// Each call's context has its limit, runners its own longer one; a key
// holder that never answers is stopped at the limit, and the call fails.
func TestKeyHolderTimeLimit(t *testing.T) {
	ctx := context.Background()
	c := &scriptedCommand{stdout: `{"answer":"ok","runners":[],` + okRate + `}`}
	k := testKeyHolder(c)
	k.Timeout, k.RunnersTimeout = time.Hour, 2*time.Hour
	if _, err := k.ListRunners(ctx, anyIn, cutEntry().target()); err != nil {
		t.Fatal(err)
	}
	c.stdout = "deleted\n"
	if err := k.DeleteRunner(ctx, anyIn, cutEntry().target(), 1); err != nil {
		t.Fatal(err)
	}
	if len(c.left) != 2 || c.left[0] <= time.Hour || c.left[0] > 2*time.Hour || c.left[1] > time.Hour {
		t.Fatalf("time left %v: want runners under 2h but over 1h, the delete under 1h", c.left)
	}
	if keyHolderTimeout < 41*time.Second || keyHolderRunnersTimeout < 61*time.Second {
		t.Fatal("a limit under the key holder's own: 4 calls of 10 seconds, runners 6")
	}

	hang := &scriptedCommand{hang: true}
	k = testKeyHolder(hang)
	k.Timeout = time.Millisecond
	_, err := k.ForkApprovalPolicy(ctx, anyIn, prBar)
	if err == nil || !strings.Contains(err.Error(), "did not answer fork-approval ky1ejs/pr-bar within 1ms") {
		t.Fatalf("a key holder that never answers: %v", err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := testKeyHolder(&scriptedCommand{hang: true}).ForkApprovalPolicy(cancelled, anyIn, prBar); err == nil {
		t.Fatal("a call whose context had ended")
	}
}

// An answer over 64 KB stops the key holder the moment it passes the cap,
// and the call fails.
func TestKeyHolderCapsTheAnswer(t *testing.T) {
	c := &scriptedCommand{flood: true}
	_, err := testKeyHolder(c).ListRuns(context.Background(), anyIn, prBar, StatusQueued, "")
	if err == nil || !strings.Contains(err.Error(), "answered runs ky1ejs/pr-bar with over 65536 bytes") {
		t.Fatalf("an answer without end: %v", err)
	}
	if !c.cancelled {
		t.Fatal("the key holder was not stopped when its answer passed the cap")
	}
}

// stderr goes to the log, a line each, with paths and anything shaped like
// a token taken out, and never into an error.
func TestKeyHolderLogsStderrRedacted(t *testing.T) {
	var logged bytes.Buffer
	k := testKeyHolder(&scriptedCommand{exit: 1, stderr: "key-holder: no client ID at /var/db/ci-key-holder/client-id\n" +
		"key-holder: said ghs_ABC123def and github_pat_XYZ and eyJhbGciOi.x.y in '/var/db/ci-key-holder/tokens/a+b'\n\x1b[31mred\n"})
	k.Log = slog.New(slog.NewTextHandler(&logged, nil))
	_, err := k.ForkApprovalPolicy(context.Background(), anyIn, prBar)
	if err == nil || strings.Contains(err.Error(), "client") {
		t.Fatalf("error %v", err)
	}
	log := logged.String()
	for _, secret := range []string{"/var/db", "ci-key-holder/", "ghs_", "github_pat_", "eyJ", "\x1b"} {
		if strings.Contains(log, secret) {
			t.Fatalf("the log carries %q: %s", secret, log)
		}
	}
	for _, want := range []string{"no client ID at <path>", "said <token> and <token> and <token> in '<path>'", "?[31mred", "request=\"fork-approval ky1ejs/pr-bar\""} {
		if !strings.Contains(log, want) {
			t.Fatalf("the log lacks %q: %s", want, log)
		}
	}
	if n := strings.Count(log, "\n"); n != 3 {
		t.Fatalf("%d log lines, want 3: %s", n, log)
	}
}

// The answers mac/ci/test-key-holder checks the key holder prints, from
// the files both tests read, the reads' and the delete's: each is parsed into exactly what the
// scheduler should get. A change to the key holder's answers changes a
// file, and fails here unless the parser follows; a change to the parser
// fails here unless the key holder follows.
func TestKeyHolderRecordedAnswers(t *testing.T) {
	dir := filepath.Join("..", "testdata", "key-holder")
	ctx := context.Background()
	rate := Rate{Remaining: 4999, Limit: 5000}
	etag := `W/"abc123"`
	cases := map[string]func(*KeyHolder) (any, any, error){
		"runs.json": func(k *KeyHolder) (any, any, error) {
			got, err := k.ListRuns(ctx, anyIn, prBar, StatusQueued, "")
			return got, Page[Run]{Items: []Run{
				{ID: 30433642, Event: "push", HeadRepository: "ky1ejs/pr-bar", Actor: "ky1ejs", TriggeringActor: "ky1ejs", Private: true,
					HeadSHA: "acb5820ced9479c074f688cc328bf03f341a511d", PullRequest: 52},
				{ID: 30433643, Event: "pull_request", Actor: "someone", TriggeringActor: "dependabot[bot]"},
			}, ETag: etag, Rate: rate}, err
		},
		"jobs.json": func(k *KeyHolder) (any, any, error) {
			got, err := k.ListJobs(ctx, anyIn, cutRepo, 29679449, "")
			return got, Page[Job]{Items: []Job{
				{ID: 399444496, RunID: 29679449, Status: "queued", Labels: []string{"cut-mac"}, CreatedAt: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)},
				{ID: 399444497, RunID: 29679449, Status: "in_progress", Labels: []string{"self-hosted", "cut-mac"}, CreatedAt: time.Date(2026, 12, 19, 10, 0, 1, 0, time.UTC), RunnerName: "mac-studio-1-20261219100002"},
			}, ETag: etag, Rate: rate}, err
		},
		"not-modified.json": func(k *KeyHolder) (any, any, error) {
			got, err := k.ListRuns(ctx, anyIn, prBar, StatusQueued, etag)
			return got, Page[Run]{NotModified: true, ETag: `"def456"`, Rate: Rate{Remaining: 4990, Limit: 5000}}, err
		},
		"rate-limited.json": func(k *KeyHolder) (any, any, error) {
			_, err := k.ListRuns(ctx, anyIn, prBar, StatusQueued, "")
			var rl *RateLimitError
			if !errors.As(err, &rl) {
				return err, "a rate limit", nil
			}
			return rl.Until.Unix(), int64(1798000002), nil
		},
		"not-installed.json": func(k *KeyHolder) (any, any, error) {
			_, err := k.ForkApprovalPolicy(ctx, anyIn, prBar)
			return fmt.Sprint(err), "the key holder answered fork-approval ky1ejs/pr-bar: the App is not installed there", nil
		},
		"fork-approval.json": func(k *KeyHolder) (any, any, error) {
			got, err := k.ForkApprovalPolicy(ctx, anyIn, prBar)
			return got, "first_time_contributors", err
		},
		"permission.json": func(k *KeyHolder) (any, any, error) {
			got, err := k.CollaboratorPermission(ctx, anyIn, prBar, "Some-User1")
			return got, "write", err
		},
		"member.json": func(k *KeyHolder) (any, any, error) {
			got, err := k.IsOrgMember(ctx, anyIn, cutRepo, "someone")
			return got, true, err
		},
		"member-false.json": func(k *KeyHolder) (any, any, error) {
			got, err := k.IsOrgMember(ctx, anyIn, cutRepo, "someone")
			return got, false, err
		},
		"member-personal.json": func(k *KeyHolder) (any, any, error) {
			got, err := k.IsOrgMember(ctx, anyIn, prBar, "someone")
			return got, false, err
		},
		"deleted.txt": func(k *KeyHolder) (any, any, error) {
			return k.DeleteRunner(ctx, anyIn, cutEntry().target(), 888), nil, nil
		},
		"gone.txt": func(k *KeyHolder) (any, any, error) {
			return k.DeleteRunner(ctx, anyIn, repoEntry("pr-bar", 0).target(), 777), nil, nil
		},
		"busy.txt": func(k *KeyHolder) (any, any, error) {
			err := k.DeleteRunner(ctx, anyIn, cutEntry().target(), 888)
			return fmt.Sprint(err), "the key holder answered delete cut-watch/cut: runner 888 is busy", nil
		},
		"runners.json": func(k *KeyHolder) (any, any, error) {
			got, err := k.ListRunners(ctx, anyIn, repoEntry("pr-bar", 0).target())
			return got, []Runner{{ID: 21, Name: "mac-studio-1-20261219100002", Online: true, Busy: true}, {ID: 24, Name: "mac-studio-2-20261219100004"}}, err
		},
	}
	files, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no recorded answers in %s: %v", dir, err)
	}
	for _, f := range files {
		name := filepath.Base(f)
		t.Run(name, func(t *testing.T) {
			check, ok := cases[name]
			if !ok {
				t.Fatalf("a recorded answer with no case here: add one")
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			got, want, err := check(testKeyHolder(&scriptedCommand{stdout: string(b)}))
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("got %#v, %v; want %#v", got, err, want)
			}
		})
	}
	if len(files) != len(cases) {
		t.Fatalf("%d recorded answers, %d cases: a case's file is gone", len(files), len(cases))
	}
}

// --- Exec, against a real process -------------------------------------------------

// TestKeyHolderHelperProcess is the process Exec runs in the tests below:
// this test binary, run again with -test.run naming this test and its
// mode after "--". Run as an ordinary test it does nothing.
func TestKeyHolderHelperProcess(t *testing.T) {
	args := flag.Args()
	if len(args) == 0 || args[0] != "keyholder-helper" {
		return
	}
	switch args[1] {
	case "report":
		in, err := io.ReadAll(os.Stdin)
		wd, _ := os.Getwd()
		json.NewEncoder(os.Stdout).Encode(map[string]any{
			"args": args[2:], "env": os.Environ(), "dir": wd, "stdin": string(in), "stdinErr": fmt.Sprint(err),
		})
		os.Exit(0)
	case "refuse":
		fmt.Fprintln(os.Stderr, "key-holder: refused: no")
		os.Exit(2)
	case "hang":
		// Until a TERM, at the call's limit, ends it. This sleep is in the
		// process the test runs, never in the test.
		time.Sleep(time.Hour)
	case "chatty":
		// Far past maxStderr and a pipe's buffer on stderr, then a good
		// answer: a write that failed would end it before the answer.
		line := append(bytes.Repeat([]byte("x"), 99), '\n')
		for range 1000 {
			if _, err := os.Stderr.Write(line); err != nil {
				os.Exit(4)
			}
		}
		fmt.Println("deleted")
		os.Exit(0)
	case "flood":
		chunk := bytes.Repeat([]byte("x"), 4096)
		for {
			if _, err := os.Stdout.Write(chunk); err != nil {
				os.Exit(3)
			}
		}
	}
	os.Exit(9)
}

func helperKeyHolder(t *testing.T, mode string) *KeyHolder {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	k, err := NewKeyHolder(self, config(cutEntry(), repoEntry("pr-bar", 0)), nil)
	if err != nil {
		t.Fatal(err)
	}
	// Each request's arguments follow these, so the helper sees them all.
	k.Run = prefixed{Exec{}, []string{"-test.run=^TestKeyHolderHelperProcess$", "--", "keyholder-helper", mode}}
	return k
}

// prefixed runs its Commander with arguments of its own first.
type prefixed struct {
	Commander
	first []string
}

func (p prefixed) Run(ctx context.Context, path string, args []string, stdout, stderr io.Writer) (int, error) {
	return p.Commander.Run(ctx, path, append(slices.Clone(p.first), args...), stdout, stderr)
}

// Exec runs the command with its arguments as they are, no shell, nothing
// on stdin, in /, and PATH alone in its environment, whatever the
// scheduler's holds.
func TestExecArgumentsOnly(t *testing.T) {
	t.Setenv("CI_STATE", "/Users/worker/Library/Caches/ci")
	t.Setenv("HOME", "/Users/worker")
	var out, errOut bytes.Buffer
	k := helperKeyHolder(t, "report")
	args := []string{"permission", "ky1ejs/pr-bar", "$(touch /tmp/x); `id` * ; | > ~ \"'"}
	exit, err := k.Run.Run(context.Background(), k.Path, args, &out, &errOut)
	if err != nil || exit != 0 {
		t.Fatalf("exit %d, %v: %s", exit, err, errOut.String())
	}
	var got struct {
		Args     []string
		Env      []string
		Dir      string
		Stdin    string
		StdinErr string
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if !slices.Equal(got.Args, args) {
		t.Fatalf("args %q, want %q", got.Args, args)
	}
	if !slices.Equal(got.Env, keyHolderEnv) {
		t.Fatalf("environment %q, want only %q", got.Env, keyHolderEnv)
	}
	if got.Dir != "/" || got.Stdin != "" || got.StdinErr != "<nil>" {
		t.Fatalf("dir %q, stdin %q (%s)", got.Dir, got.Stdin, got.StdinErr)
	}
}

// A real process: its exit status comes back; one past its limit is
// ended; one that writes without end is ended once it passes the cap.
func TestExecEndsTheProcess(t *testing.T) {
	ctx := context.Background()
	_, err := helperKeyHolder(t, "refuse").ForkApprovalPolicy(ctx, anyIn, prBar)
	if err == nil || err.Error() != "the key holder refused fork-approval ky1ejs/pr-bar" {
		t.Fatalf("a refusal: %v", err)
	}

	k := helperKeyHolder(t, "hang")
	k.Timeout = 200 * time.Millisecond
	start := time.Now()
	_, err = k.ForkApprovalPolicy(ctx, anyIn, prBar)
	if err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("a process that never answers: %v", err)
	}
	if d := time.Since(start); d > killGrace {
		t.Fatalf("ended after %v: the TERM did not end it", d)
	}

	_, err = helperKeyHolder(t, "flood").ListRuns(ctx, anyIn, prBar, StatusQueued, "")
	if err == nil || !strings.Contains(err.Error(), "over 65536 bytes") {
		t.Fatalf("a process that writes without end: %v", err)
	}
}

// A key holder that writes far more than maxStderr on stderr and then a
// good answer is neither stopped nor failed: the rest of its stderr is
// read and dropped, the first maxStderr bytes logged, and a line says so.
func TestExecDrainsALongStderr(t *testing.T) {
	var logged bytes.Buffer
	k := helperKeyHolder(t, "chatty")
	k.Log = slog.New(slog.NewTextHandler(&logged, nil))
	if err := k.DeleteRunner(context.Background(), anyIn, cutEntry().target(), 888); err != nil {
		t.Fatalf("a good answer after a long stderr: %v", err)
	}
	log := logged.String()
	if n := strings.Count(log, `msg="the key holder said"`); n != 1+maxStderr/100 {
		t.Fatalf("%d stderr lines logged, want the first %d bytes' %d", n, maxStderr, 1+maxStderr/100)
	}
	if !strings.Contains(log, "the key holder said more, dropped") {
		t.Fatalf("no line saying the rest was dropped: %s", log)
	}
}
