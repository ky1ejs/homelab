package scheduler

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// What the scheduler asks GitHub, as an interface, so the tests run against
// a fake and no test reaches the network. The real one is KeyHolder
// (keyholder.go), which asks mac/ci/key-holder for each read and each
// deletion: the scheduler holds no key and no token (DESIGN.md section 1,
// Orca HOMELAB-D9).
//
// Discovery is outbound polling of runs and jobs (DESIGN.md section 3,
// decision HOMELAB-D7, option A): no webhook, no Runner Scale Set Client.
// The interface is the seam where another source could replace it, as D5
// allows: whatever finds the queue still hands the scheduler runs and jobs.

// Installation is one App's installation on one account. GitHub's rate
// limits are per installation (DESIGN.md section 3), so a rate-limit answer
// stops every entry that shares one.
type Installation struct {
	App   string
	Owner string
}

// Repo is one repository, owner and name as GitHub spells them.
type Repo struct {
	Owner string
	Name  string
}

func (r Repo) String() string { return r.Owner + "/" + r.Name }

// Is compares as GitHub does: owner and repository names are not case
// sensitive, and a run's head_repository may spell them differently.
func (r Repo) Is(fullName string) bool {
	return strings.EqualFold(r.String(), fullName)
}

// Run is the part of a workflow run the trust test reads (DESIGN.md section
// 6): the event, the head repository's full name, both actors' logins, and
// whether the repository reports itself private. HeadSHA and PullRequest
// are for running.go alone: the run's commit, 40 lower-case hex digits or
// "", and the highest number of its pull requests from and into the repository, or
// 0.
type Run struct {
	ID              int64
	Event           string
	HeadRepository  string
	Actor           string
	TriggeringActor string
	Private         bool
	HeadSHA         string
	PullRequest     int64
}

// Job is one job of a run. Labels are its runs-on labels; RunnerName is
// empty until a runner takes it (section 3).
type Job struct {
	ID         int64
	RunID      int64
	Status     string
	Labels     []string
	CreatedAt  time.Time
	RunnerName string
}

// The run statuses the scheduler lists (section 3): a run in progress can
// hold queued jobs that waited on `needs`.
const (
	StatusQueued     = "queued"
	StatusInProgress = "in_progress"
)

// Rate is the primary limit's state from a response's x-ratelimit headers.
// Limit 0 means the response carried none.
type Rate struct {
	Remaining int
	Limit     int
}

// Page is one list answer. With NotModified set the caller's ETag matched,
// GitHub answered 304, and Items is empty: the caller keeps what it had.
// A 304 does not count against the primary limit (section 3).
type Page[T any] struct {
	Items       []T
	ETag        string
	NotModified bool
	Rate        Rate
}

// RateLimitError is a 403 or 429 that GitHub marked as a rate limit. Until
// is from retry-after, or x-ratelimit-reset when x-ratelimit-remaining is 0
// (section 3). The scheduler sends nothing to that installation before it.
type RateLimitError struct {
	Until time.Time
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("rate limited until %s", e.Until.UTC().Format(time.RFC3339))
}

// Runner is one self-hosted runner from a target's runner list.
type Runner struct {
	ID     int64
	Name   string
	Online bool
	Busy   bool
}

// Target is where a runner is registered: an organisation's group, or one
// repository (section 4). Repo is empty at organisation scope.
type Target struct {
	Owner string
	Repo  string
	Group string
}

// GitHub is every read the scheduler makes. The key holder answers each,
// at either scope, with a token narrowed to that read's permission
// (section 1, "The key holder's interface to worker"): the runs and jobs
// need Actions: read and Metadata: read; ForkApprovalPolicy and a
// repository's runners Administration: read; CollaboratorPermission
// Metadata: read; IsOrgMember Members: read on the repository's owner,
// asked through the entry whose run is checked, and it answers no for a
// personal account, which has no members (section 6); an organisation's
// runners Self-hosted runners: read, the whole organisation's.
type GitHub interface {
	ListRuns(ctx context.Context, in Installation, repo Repo, status, etag string) (Page[Run], error)
	ListJobs(ctx context.Context, in Installation, repo Repo, runID int64, etag string) (Page[Job], error)
	ForkApprovalPolicy(ctx context.Context, in Installation, repo Repo) (string, error)
	CollaboratorPermission(ctx context.Context, in Installation, repo Repo, user string) (string, error)
	IsOrgMember(ctx context.Context, in Installation, repo Repo, user string) (bool, error)
	ListRunners(ctx context.Context, in Installation, t Target) ([]Runner, error)
}

// Remover deletes a runner, the one write the scheduler makes to GitHub
// (section 7, "Cleanup"). It never registers one: the slot's runner does
// that, from the assignment (section 7, step 3).
//
// It is the key holder at either scope (section 1, decisions D1 B and
// Orca HOMELAB-D8 and HOMELAB-D9): the scheduler names the entry and the
// runner's ID, the key holder deletes the runner unless it is busy, and
// the scheduler never holds the App's key.
type Remover interface {
	DeleteRunner(ctx context.Context, in Installation, t Target, runnerID int64) error
}
