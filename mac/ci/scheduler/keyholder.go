package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// KeyHolder is the scheduler's GitHub (the GitHub and Remover interfaces):
// it asks mac/ci/key-holder for every read and every deletion, one process
// per call, and parses its typed answers (DESIGN.md section 1, "The key
// holder's interface to worker"; Orca HOMELAB-D9). The key holder, run as
// its own user through sudo, is the only thing on the Studio that holds
// the App's key or mints a token, so the scheduler holds neither, at
// either scope, and never reaches GitHub itself.
//
// Each call runs Path, the command CI_KEY_HOLDER names (worker's
// `ci-key-holder`, which runs the key holder through its one sudo rule),
// with arguments alone: no shell, stdin from /dev/null, and an environment
// of its own (keyHolderEnv), never the scheduler's. Every argument is
// either the entry's owner and repository from the config, a status, an
// ID, a login from GitHub's answer or an ETag the key holder gave; the key
// holder checks each against its own pattern and refuses the rest (exit
// 2), so a login GitHub spells oddly is a refused read, which fails the
// trust check, never a different request.
//
// Each call has a time limit (Timeout, or RunnersTimeout for `runners`,
// which reads up to 3 pages), after which the process gets a TERM, which
// sudo passes on, then a KILL killGrace later, and the call fails. What
// it prints is read up to maxAnswer bytes, the most the key holder prints
// (its MAX_BYTES); one byte more kills it and fails the call. Its stderr
// is kept up to maxStderr bytes, and the rest read and dropped, so a long
// stderr never stops the process or fails a good answer; what is kept
// goes to Log only, with paths and
// anything shaped like a token taken out (logged), never into an error:
// errors reach scheduler.health, which the heartbeat sends to
// Healthchecks.io, and which carries no text from GitHub (AGENTS.md).
//
// The answers, and what each becomes (key-holder's header):
//   - exit 0 and {"answer":"ok",...}: the method's value, with the ETag and
//     the rate the key holder read from GitHub's headers;
//   - exit 0 and {"answer":"not_modified",...}, for runs and jobs sent an
//     ETag only: Page.NotModified, so the caller keeps what it had;
//   - exit 0 and {"answer":"rate_limited","until":<epoch>}: a
//     *RateLimitError, so the scheduler waits that installation out;
//   - exit 0 and {"answer":"not_installed"}: an error, which for an
//     organisation's runners sends the request again with the group's
//     next entry (ListRunners);
//   - exit 0 and deleted, gone or busy, for delete: removed, removed, and
//     an error, which leaves the runner for the next cleanup;
//   - exit 2 (refused), exit 1 (failed), any other exit, a time limit, an
//     answer too long, or one that is not exactly the request's shape: an
//     error naming the request and the entry, and nothing else.
//
// The parse is strict: an unknown key, a missing one, a value of the
// wrong type or outside its pattern, or anything after the line fails
// the call. keyholder_test.go feeds it the answers mac/ci/test-key-holder
// checks the key holder prints, mac/ci/testdata/key-holder/, so a change
// to either side fails a test.
type KeyHolder struct {
	// Path is the key holder's command, absolute.
	Path string
	// Run runs it. Exec is the real one; the tests pass a fake.
	Run Commander
	// Entries name the entry a request is for: the key holder takes an
	// entry's <owner>/<repo>, never an organisation alone.
	Entries []Entry
	// Timeout limits each call but runners, RunnersTimeout runners.
	Timeout        time.Duration
	RunnersTimeout time.Duration
	// Log gets the key holder's stderr, redacted. Nil logs nothing.
	Log *slog.Logger
}

// Each read makes at most 4 GitHub calls of 10 seconds, and runners 6, in
// the key holder (DESIGN.md section 1, "Time"): these leave each its
// process start and sudo besides.
const (
	keyHolderTimeout        = 50 * time.Second
	keyHolderRunnersTimeout = 70 * time.Second
	// killGrace is the wait between the TERM and the KILL, as the runner's
	// key_holder_grace.
	killGrace = 3 * time.Second
	// maxAnswer is the key holder's MAX_BYTES, and the runner's
	// key_holder_max_bytes.
	maxAnswer = 65536
	maxStderr = 4096
)

// keyHolderEnv is the whole environment the key holder's command starts
// with. ci-key-holder is a script that runs /usr/bin/sudo by its full
// path, and the key holder sets its own (key-holder's header), so it
// needs nothing from the scheduler's.
var keyHolderEnv = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"}

// NewKeyHolder is a KeyHolder for the entries in cfg, run for real.
func NewKeyHolder(path string, cfg Config, log *slog.Logger) (*KeyHolder, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("the key holder's command %q is not an absolute path", path)
	}
	return &KeyHolder{
		Path: path, Run: Exec{}, Entries: cfg.Entries,
		Timeout: keyHolderTimeout, RunnersTimeout: keyHolderRunnersTimeout, Log: log,
	}, nil
}

// Commander runs a command with arguments alone, its stdout and stderr to
// the writers given, and returns its exit status. A context that ends
// stops it. Exec is the real one.
type Commander interface {
	Run(ctx context.Context, path string, args []string, stdout, stderr io.Writer) (exit int, err error)
}

// Exec runs the command with no shell, stdin from /dev/null, in /, with
// keyHolderEnv alone. When ctx ends it sends a TERM, which sudo passes on
// to the key holder (key-holder.nix), and a KILL killGrace later; after
// that it stops waiting for the output, which a process sudo left behind
// could hold open.
type Exec struct{}

func (Exec) Run(ctx context.Context, path string, args []string, stdout, stderr io.Writer) (int, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = keyHolderEnv
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = killGrace
	err := cmd.Run()
	if ctx.Err() != nil {
		return -1, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	if err != nil {
		return -1, err
	}
	return 0, nil
}

// limited keeps up to max bytes. Past that it keeps nothing more, notes
// it, and calls over, if set. Write then fails, so the copy stops, unless
// drain is set: then it takes and drops the rest, so a process that says
// too much on stderr is neither stopped by a closed pipe nor failed for
// it, and only stdout's cap ends a call.
type limited struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	max   int
	full  bool
	drain bool
	over  func()
}

var errTooLong = errors.New("too long")

func (l *limited) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.full {
		if l.drain {
			return len(p), nil
		}
		return 0, errTooLong
	}
	if l.buf.Len()+len(p) > l.max {
		l.buf.Write(p[:l.max-l.buf.Len()])
		l.full = true
		if l.over != nil {
			l.over()
		}
		if l.drain {
			return len(p), nil
		}
		return 0, errTooLong
	}
	return l.buf.Write(p)
}

func (l *limited) result() ([]byte, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Bytes(), l.full
}

// call runs one request and returns its stdout, once it exited 0 within
// its limit. what names the request and entry for an error.
func (k *KeyHolder) call(ctx context.Context, limit time.Duration, args ...string) ([]byte, error) {
	what := args[0] + " " + args[1]
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	out := &limited{max: maxAnswer, over: cancel}
	errOut := &limited{max: maxStderr, drain: true}
	exit, err := k.Run.Run(ctx, k.Path, args, out, errOut)
	stdout, tooLong := out.result()
	stderr, cut := errOut.result()
	k.logStderr(what, exit, stderr, cut)
	switch {
	case tooLong:
		return nil, fmt.Errorf("the key holder answered %s with over %d bytes", what, maxAnswer)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, fmt.Errorf("the key holder did not answer %s within %s", what, limit)
	case err != nil:
		return nil, fmt.Errorf("the key holder failed %s: %w", what, err)
	case exit == 2:
		return nil, fmt.Errorf("the key holder refused %s", what)
	case exit != 0:
		return nil, fmt.Errorf("the key holder failed %s: exit %d", what, exit)
	}
	return stdout, nil
}

// redact takes out of a stderr line every word that is a path (the key
// holder names its key's folder in some failures) and anything shaped
// like a GitHub token or a JWT, and keeps printable ASCII alone. The key
// holder prints no token (its header); this is so a change there cannot
// put one in worker's log.
var (
	pathWord  = regexp.MustCompile(`(^|[\s'"(])/[^\s'")]*`)
	tokenWord = regexp.MustCompile(`\b(gh[a-z]_|github_pat_|eyJ)[A-Za-z0-9_.-]*`)
)

func redact(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return '?'
		}
		return r
	}, s)
	s = pathWord.ReplaceAllString(s, "$1<path>")
	return tokenWord.ReplaceAllString(s, "<token>")
}

func (k *KeyHolder) logStderr(what string, exit int, stderr []byte, cut bool) {
	if k.Log == nil {
		return
	}
	for line := range strings.Lines(string(stderr)) {
		if line = strings.TrimSpace(line); line != "" {
			k.Log.Warn("the key holder said", "request", what, "exit", exit, "line", redact(line))
		}
	}
	if cut {
		k.Log.Warn("the key holder said more, dropped", "request", what, "exit", exit, "kept", maxStderr)
	}
}

// --- what a request is for -----------------------------------------------------

func entryArg(owner, repo string) string { return owner + "/" + repo }

// targets are the entries a Target's requests may name: its repository,
// or at organisation scope every entry, in the config's order, in that
// organisation and group. The key holder lists and deletes at the
// organisation's own paths. A delete mints from the organisation's
// installation whatever entry it names, so it names the first. A list
// finds its installation from the entry's repository, so it answers
// not_installed when that one repository is not in the installation, and
// ListRunners then asks with the next (DESIGN.md section 1).
func (k *KeyHolder) targets(t Target) ([]string, error) {
	if t.Repo != "" {
		return []string{entryArg(t.Owner, t.Repo)}, nil
	}
	var out []string
	for _, e := range k.Entries {
		if strings.EqualFold(e.Owner, t.Owner) && e.Scope == ScopeOrganization && e.Group == t.Group {
			out = append(out, entryArg(e.Owner, e.Repo))
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no entry of %s's in group %s for the key holder to name", t.Owner, t.Group)
	}
	return out, nil
}

// errNotInstalled is in the error a not_installed answer becomes, so
// ListRunners can tell it from every other failure.
var errNotInstalled = errors.New("the App is not installed there")

// keyHolderETag is the pattern the key holder takes and gives: (W/)?"<1
// to 128 letters and digits>". One outside it is not sent: the key holder
// would refuse the request.
var keyHolderETag = regexp.MustCompile(`^(W/)?"[A-Za-z0-9]{1,128}"$`)

// --- the answers ----------------------------------------------------------------

type answerRate struct {
	Remaining *int `json:"remaining"`
	Limit     *int `json:"limit"`
}

type answerRun struct {
	ID              *int64  `json:"id"`
	Event           *string `json:"event"`
	HeadRepository  *string `json:"head_repository"`
	Actor           *string `json:"actor"`
	TriggeringActor *string `json:"triggering_actor"`
	Private         *bool   `json:"private"`
	HeadSHA         *string `json:"head_sha"`
	PullRequest     *int64  `json:"pull_request"`
}

type answerJob struct {
	ID         *int64    `json:"id"`
	RunID      *int64    `json:"run_id"`
	Status     *string   `json:"status"`
	Labels     *[]string `json:"labels"`
	CreatedAt  *string   `json:"created_at"`
	RunnerName *string   `json:"runner_name"`
}

type answerRunner struct {
	ID     *int64  `json:"id"`
	Name   *string `json:"name"`
	Online *bool   `json:"online"`
	Busy   *bool   `json:"busy"`
}

// answer is every key any read's answer has; parse checks each request
// gets only its own.
type answer struct {
	Answer         *string         `json:"answer"`
	Runs           *[]answerRun    `json:"runs"`
	Jobs           *[]answerJob    `json:"jobs"`
	ApprovalPolicy *string         `json:"approval_policy"`
	Permission     *string         `json:"permission"`
	Member         *bool           `json:"member"`
	Runners        *[]answerRunner `json:"runners"`
	ETag           *string         `json:"etag"`
	Rate           *answerRate     `json:"rate"`
	Until          *int64          `json:"until"`
}

// The fields an ok answer has besides answer, etag and rate, by request.
var okField = map[string]string{
	"runs": "runs", "jobs": "jobs", "fork-approval": "approval_policy",
	"permission": "permission", "member": "member", "runners": "runners",
}

// keyHolderWord is the key holder's pattern for a policy or a permission:
// 1 to 64 of a-z and _, as GitHub's values are.
var keyHolderWord = regexp.MustCompile(`^[a-z_]{1,64}$`)

// commitSHA and maxPullRequest are the key holder's patterns for a run's
// head_sha and pull_request: 40 lower-case hex digits, and a whole number
// under a billion.
var commitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

const maxPullRequest = 999999999

// read is one read's answer, parsed and checked against its request.
// notModifiedOK is whether the request sent an ETag.
type read struct {
	a           answer
	notModified bool
	etag        string
	rate        Rate
}

func parseRead(request, what string, out []byte, sentETag bool) (read, error) {
	bad := func(why string) (read, error) {
		return read{}, fmt.Errorf("the key holder's answer to %s is not one: %s", what, why)
	}
	line, rest, _ := bytes.Cut(out, []byte("\n"))
	if len(bytes.TrimSpace(rest)) != 0 {
		return bad("more than one line")
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(line, &keys); err != nil {
		return bad("not a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	var a answer
	if err := dec.Decode(&a); err != nil {
		return bad(err.Error())
	}
	if _, err := dec.Token(); err != io.EOF {
		return bad("more after the object")
	}
	if a.Answer == nil {
		return bad("no answer")
	}
	has := func(want ...string) bool {
		if len(keys) != len(want) {
			return false
		}
		for _, k := range want {
			if v, ok := keys[k]; !ok || string(v) == "null" {
				return false
			}
		}
		return true
	}
	r := read{a: a}
	switch *a.Answer {
	case "ok":
		if !has("answer", okField[request], "etag", "rate") {
			return bad("not the fields of an ok answer to " + request)
		}
	case "not_modified":
		if (request != "runs" && request != "jobs") || !sentETag {
			return bad("not_modified, though no ETag was sent")
		}
		if !has("answer", "etag", "rate") {
			return bad("not the fields of a not_modified answer")
		}
		r.notModified = true
	case "rate_limited":
		if !has("answer", "until") || *a.Until < 1 {
			return bad("not the fields of a rate_limited answer")
		}
		return read{}, &RateLimitError{Until: time.Unix(*a.Until, 0)}
	case "not_installed":
		if !has("answer") {
			return bad("not the fields of a not_installed answer")
		}
		return read{}, fmt.Errorf("the key holder answered %s: %w", what, errNotInstalled)
	default:
		return bad("an unknown answer")
	}
	if *a.ETag != "" && !keyHolderETag.MatchString(*a.ETag) {
		return bad("an ETag outside its pattern")
	}
	if a.Rate.Remaining == nil || a.Rate.Limit == nil || *a.Rate.Remaining < 0 || *a.Rate.Limit < 0 {
		return bad("no rate")
	}
	r.etag, r.rate = *a.ETag, Rate{Remaining: *a.Rate.Remaining, Limit: *a.Rate.Limit}
	return r, nil
}

// --- GitHub ------------------------------------------------------------------------

func (k *KeyHolder) read(ctx context.Context, request string, args ...string) (read, error) {
	limit := k.Timeout
	if request == "runners" {
		limit = k.RunnersTimeout
	}
	all := append([]string{request}, args...)
	what := request + " " + args[0]
	sentETag := (request == "runs" || request == "jobs") && len(args) == 3
	out, err := k.call(ctx, limit, all...)
	if err != nil {
		return read{}, err
	}
	return parseRead(request, what, out, sentETag)
}

// etagArgs is the ETag argument, when there is one the key holder takes.
func etagArgs(etag string) []string {
	if keyHolderETag.MatchString(etag) {
		return []string{etag}
	}
	return nil
}

func (k *KeyHolder) ListRuns(ctx context.Context, _ Installation, repo Repo, status, etag string) (Page[Run], error) {
	r, err := k.read(ctx, "runs", append([]string{entryArg(repo.Owner, repo.Name), status}, etagArgs(etag)...)...)
	if err != nil {
		return Page[Run]{}, err
	}
	page := Page[Run]{ETag: r.etag, Rate: r.rate, NotModified: r.notModified}
	if r.notModified {
		return page, nil
	}
	for _, a := range *r.a.Runs {
		if a.ID == nil || *a.ID < 1 || a.Event == nil || a.HeadRepository == nil || a.Actor == nil || a.TriggeringActor == nil || a.Private == nil ||
			a.HeadSHA == nil || a.PullRequest == nil {
			return Page[Run]{}, fmt.Errorf("the key holder's answer to runs %s is not one: a run without its fields", repo)
		}
		if (*a.HeadSHA != "" && !commitSHA.MatchString(*a.HeadSHA)) || *a.PullRequest < 0 || *a.PullRequest > maxPullRequest {
			return Page[Run]{}, fmt.Errorf("the key holder's answer to runs %s is not one: a run's commit or pull request is not its pattern", repo)
		}
		page.Items = append(page.Items, Run{
			ID: *a.ID, Event: *a.Event, HeadRepository: *a.HeadRepository,
			Actor: *a.Actor, TriggeringActor: *a.TriggeringActor, Private: *a.Private,
			HeadSHA: *a.HeadSHA, PullRequest: *a.PullRequest,
		})
	}
	return page, nil
}

func (k *KeyHolder) ListJobs(ctx context.Context, _ Installation, repo Repo, runID int64, etag string) (Page[Job], error) {
	r, err := k.read(ctx, "jobs", append([]string{entryArg(repo.Owner, repo.Name), strconv.FormatInt(runID, 10)}, etagArgs(etag)...)...)
	if err != nil {
		return Page[Job]{}, err
	}
	page := Page[Job]{ETag: r.etag, Rate: r.rate, NotModified: r.notModified}
	if r.notModified {
		return page, nil
	}
	for _, a := range *r.a.Jobs {
		if a.ID == nil || *a.ID < 1 || a.RunID == nil || *a.RunID < 1 || a.Status == nil || a.Labels == nil || a.CreatedAt == nil || a.RunnerName == nil {
			return Page[Job]{}, fmt.Errorf("the key holder's answer to jobs %s is not one: a job without its fields", repo)
		}
		created, err := time.Parse(time.RFC3339, *a.CreatedAt)
		if err != nil {
			return Page[Job]{}, fmt.Errorf("the key holder's answer to jobs %s is not one: a job's created_at", repo)
		}
		page.Items = append(page.Items, Job{
			ID: *a.ID, RunID: *a.RunID, Status: *a.Status, Labels: *a.Labels,
			CreatedAt: created, RunnerName: *a.RunnerName,
		})
	}
	return page, nil
}

func (k *KeyHolder) ForkApprovalPolicy(ctx context.Context, _ Installation, repo Repo) (string, error) {
	r, err := k.read(ctx, "fork-approval", entryArg(repo.Owner, repo.Name))
	if err != nil {
		return "", err
	}
	if !keyHolderWord.MatchString(*r.a.ApprovalPolicy) {
		return "", fmt.Errorf("the key holder's answer to fork-approval %s is not one: a policy outside its pattern", repo)
	}
	return *r.a.ApprovalPolicy, nil
}

func (k *KeyHolder) CollaboratorPermission(ctx context.Context, _ Installation, repo Repo, user string) (string, error) {
	r, err := k.read(ctx, "permission", entryArg(repo.Owner, repo.Name), user)
	if err != nil {
		return "", err
	}
	if !keyHolderWord.MatchString(*r.a.Permission) {
		return "", fmt.Errorf("the key holder's answer to permission %s is not one: a permission outside its pattern", repo)
	}
	return *r.a.Permission, nil
}

// IsOrgMember asks for the entry whose run is checked, never another of
// its owner's: the key holder finds the installation from that entry's
// repository, so one entry whose repository the App is not installed on
// fails only its own member reads (DESIGN.md section 1). It answers
// false, with no membership read, when the owner is a personal account.
func (k *KeyHolder) IsOrgMember(ctx context.Context, _ Installation, repo Repo, user string) (bool, error) {
	r, err := k.read(ctx, "member", entryArg(repo.Owner, repo.Name), user)
	if err != nil {
		return false, err
	}
	return *r.a.Member, nil
}

// ListRunners is this Studio's runners at the target: the key holder
// lists the repository's, or the whole organisation's, and leaves out
// every runner whose name is not the Studio's. At organisation scope it
// asks with the group's first entry and, on not_installed alone, with the
// next, in the config's order: the list is the organisation's whichever
// entry names it, and only the entry's repository decides whether the key
// holder finds the installation. Any other failure, a refusal or a rate
// limit included, ends the list there, as another entry would meet it too.
func (k *KeyHolder) ListRunners(ctx context.Context, _ Installation, t Target) ([]Runner, error) {
	entries, err := k.targets(t)
	if err != nil {
		return nil, err
	}
	var r read
	var entry string
	for _, entry = range entries {
		r, err = k.read(ctx, "runners", entry)
		if !errors.Is(err, errNotInstalled) {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	var out []Runner
	for _, a := range *r.a.Runners {
		if a.ID == nil || *a.ID < 1 || a.Name == nil || a.Online == nil || a.Busy == nil {
			return nil, fmt.Errorf("the key holder's answer to runners %s is not one: a runner without its fields", entry)
		}
		out = append(out, Runner{ID: *a.ID, Name: *a.Name, Online: *a.Online, Busy: *a.Busy})
	}
	return out, nil
}

// DeleteRunner asks the key holder to delete the runner unless it is
// busy. deleted and gone are removed; busy is an error, which leaves the
// runner for the next cleanup. The key holder counts a rate limit to a
// delete as a failure (DESIGN.md section 1), so one comes back as an
// error, not a *RateLimitError; the next pass's reads meet the limit.
func (k *KeyHolder) DeleteRunner(ctx context.Context, _ Installation, t Target, runnerID int64) error {
	entries, err := k.targets(t)
	if err != nil {
		return err
	}
	entry := entries[0]
	out, err := k.call(ctx, k.Timeout, "delete", entry, strconv.FormatInt(runnerID, 10))
	if err != nil {
		return err
	}
	switch string(out) {
	case "deleted\n", "gone\n":
		return nil
	case "busy\n":
		return fmt.Errorf("the key holder answered delete %s: runner %d is busy", entry, runnerID)
	}
	return fmt.Errorf("the key holder's answer to delete %s is not one", entry)
}
