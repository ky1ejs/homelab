package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// The trust test (DESIGN.md section 6). Every queued job that a runner
// registered for an entry could be given is tested: one whose labels are
// all the entry's label or GitHub's default runner labels (reachable, in
// scheduler.go), a wider set than the jobs counted as demand. While any one
// fails, the entry is on hold:
// nothing is registered for it, because a runner registered for the
// trusted job could take the untrusted one instead (section 4), and its
// idle runners are released at once.
//
// Section 6 lists the events and the head repository test with the public
// repositories, but also says "The event and head repository tests apply
// to every run, private included", and gives the actor check under
// serving a public repository. So: the event and head repository tests
// apply to every run, private included; the flag, the fork-approval check
// and the actor check to every run that reports itself public
// (repository.private false), whatever the entry's own `public` says.

// trustedEvents are the members' own events (section 6). Anything else,
// pull_request_target and issue_comment among them, is untrusted.
var trustedEvents = map[string]bool{
	"push":              true,
	"pull_request":      true,
	"workflow_dispatch": true,
	"schedule":          true,
}

// The fork-approval policy a public repository must have before it is
// served at all (section 6).
const requiredForkApproval = "all_external_contributors"

// trustChecks holds one pass's answers, so a run's actors are asked about
// once per pass and never longer: a removed collaborator stops passing at
// the next poll (section 6).
type trustChecks struct {
	forkPolicy map[string]bool // repo -> policy is the required one
	actor      map[string]bool // repo + "\x00" + login -> passes
	calls      int             // requests made, for the interval's R
	// limited are installations that answered with a rate limit: nothing
	// more is sent to them, and Pass stops them until the reset.
	limited map[Installation]time.Time
}

func newTrustChecks() *trustChecks {
	return &trustChecks{forkPolicy: map[string]bool{}, actor: map[string]bool{}, limited: map[Installation]time.Time{}}
}

// failed notes a rate limit, if err is one. Any error fails the check
// either way: a read that did not answer is never a pass.
func (t *trustChecks) failed(in Installation, err error) {
	var rl *RateLimitError
	if errors.As(err, &rl) {
		t.limited[in] = rl.Until
	}
}

// trusted returns "" when the run may be served, or why not.
func (t *trustChecks) trusted(ctx context.Context, gh GitHub, e Entry, run Run) string {
	if !trustedEvents[run.Event] {
		return fmt.Sprintf("run %d: event %q is not a member's own event", run.ID, run.Event)
	}
	if !e.repo().Is(run.HeadRepository) {
		return fmt.Sprintf("run %d: head repository %q is not %s", run.ID, run.HeadRepository, e.repo())
	}
	if run.Private {
		return ""
	}
	if !e.AllowPublicRepositories {
		return fmt.Sprintf("run %d: the repository reports itself public and the entry does not allow it", run.ID)
	}
	if _, ok := t.limited[e.installation()]; ok {
		return fmt.Sprintf("run %d: its installation is rate limited, so it cannot be checked", run.ID)
	}
	if !t.forkApprovalOK(ctx, gh, e) {
		return fmt.Sprintf("run %d: fork-approval policy is not %s, or could not be read", run.ID, requiredForkApproval)
	}
	// Both actors: a re-run keeps the first actor's privileges (section 6).
	for _, login := range []string{run.Actor, run.TriggeringActor} {
		if !t.actorOK(ctx, gh, e, login) {
			return fmt.Sprintf("run %d: actor %q has no write access and is not a member", run.ID, login)
		}
	}
	return ""
}

func (t *trustChecks) forkApprovalOK(ctx context.Context, gh GitHub, e Entry) bool {
	key := strings.ToLower(e.repo().String())
	if ok, seen := t.forkPolicy[key]; seen {
		return ok
	}
	t.calls++
	policy, err := gh.ForkApprovalPolicy(ctx, e.installation(), e.repo())
	if err != nil {
		t.failed(e.installation(), err)
	}
	ok := err == nil && policy == requiredForkApproval
	t.forkPolicy[key] = ok
	return ok
}

// actorOK passes a user with admin or write on the repository, or a member
// of the owning organisation. Anything else fails, an error or a rate limit
// included. For a personal account the membership check answers no, with
// no membership read (the key holder's member request), so only the
// permission counts there; which accounts are organisations is GitHub's to
// say, not the config's.
//
// trusted never calls it once the installation is rate limited, and a
// limit met in the permission read stops the membership read here.
func (t *trustChecks) actorOK(ctx context.Context, gh GitHub, e Entry, login string) bool {
	if login == "" {
		return false
	}
	key := strings.ToLower(e.repo().String() + "\x00" + login)
	if ok, seen := t.actor[key]; seen {
		return ok
	}
	in := e.installation()
	t.calls++
	perm, err := gh.CollaboratorPermission(ctx, in, e.repo(), login)
	if err != nil {
		t.failed(in, err)
	}
	ok := err == nil && (perm == "admin" || perm == "write")
	if _, limited := t.limited[in]; !ok && !limited {
		t.calls++
		member, err := gh.IsOrgMember(ctx, in, e.repo(), login)
		if err != nil {
			t.failed(in, err)
		}
		ok = err == nil && member
	}
	t.actor[key] = ok
	return ok
}
