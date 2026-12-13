package main

// The deploy agent's decisions, and nothing else. Everything that touches the
// outside (the registry, gh, Docker, the health check, the mailer) is behind
// the interfaces below, so agent_test.go can drive every path with stand-ins
// and no NAS.
//
// One tick:
//
//  0. If the agent was stopped while it restarted the service (inflight is
//     set), finish that first: start the recorded digest again and check
//     it, as below.
//  1. Read the digest behind :main. Unreachable registry: log, try again
//     next tick, change nothing.
//  2. Nothing to do when that digest is the one running, one already
//     started, or one refused before.
//  3. A digest seen for the first time is noted as pending and left until
//     :main has stayed on it for two checks and settleTime: pillar's
//     image.yml pushes the attestation a step after the image.
//  4. Then, with up to maxAttempts tries, one per check, at a and b:
//     a. verify its attestation; it is never pulled until that passes;
//     b. pull it by digest;
//     after the last failed try it is refused and you get an email.
//  5. Record it as tried, so it is never started again automatically, copy
//     the database aside (when the service is healthy and this is a new
//     build), tag it pillar-service:running and recreate the pillar
//     service alone.
//  6. Wait for /healthz to answer 200. Healthy: record it as running and
//     healthy. Not: refuse it, put the last healthy digest back, check that
//     one, and email what happened either way.
//  7. When PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN is set, record the outcome
//     of 6 on GitHub as a deployment of the commit the attestation named
//     (github.go). Best effort: a failure there is logged, nothing more.
//
// A stop (SIGTERM) at any step is not a failure: nothing is refused, rolled
// back or emailed for it, and step 0 finishes the job on the next start.
//
// `pillar-deploy install DIGEST` runs steps 4 to 6 for a digest you name,
// with one try, past the tried and refused checks. That is how a refused
// digest is retried and how a roll back by hand works, and it verifies like
// the automatic path does.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

// The image the agent deploys and the rules its attestation must meet. Fixed
// here rather than read from .env: a setting that can point the agent at
// another image or loosen the rules is a setting someone can get wrong.
const (
	serviceImage   = "ghcr.io/ky1ejs/pillar-service"
	serviceTag     = "main"
	sourceRepo     = "ky1ejs/pillar"
	signerWorkflow = "ky1ejs/pillar/.github/workflows/image.yml"
	sourceRef      = "refs/heads/main"
	// What compose runs: docker-compose.yml names this tag, and only the
	// agent moves it.
	localTag = "pillar-service:running"
	// How long :main must stay on one digest before it is deployed, at
	// least one check apart: pillar's image.yml pushes the attestation in a
	// step after the image.
	settleTime = 2 * time.Minute
	// Tries at the verify and the pull, one per check, before a digest is
	// refused.
	maxAttempts = 3
)

type registry interface {
	// Digest returns the digest :main points at now.
	Digest(ctx context.Context) (string, error)
}

type verifier interface {
	// Verify checks the attestation of serviceImage@digest. commit is the
	// pillar commit the attestation says built it, or "" when that cannot
	// be read. The output is gh's, for the email when it fails.
	Verify(ctx context.Context, digest string) (commit, output string, err error)
}

type engine interface {
	Pull(ctx context.Context, ref string) error
	// Present says whether the image is in the local store.
	Present(ctx context.Context, ref string) bool
	Tag(ctx context.Context, ref, tag string) error
	// Up recreates the pillar service from localTag, and nothing else.
	Up(ctx context.Context) error
	// Stop stops the pillar service, and nothing else.
	Stop(ctx context.Context) error
	// Retire removes the pillar container and the local tag, after a
	// failure with nothing healthy to put back, so that no restart or
	// redeploy can start the failed build again unchecked.
	Retire(ctx context.Context) error
}

type prober interface {
	// Healthy waits for /healthz to answer 200, until its own timeout.
	Healthy(ctx context.Context) error
}

type mailer interface {
	Send(subject, body string) error
}

type agent struct {
	reg    registry
	verify verifier
	docker engine
	health prober
	mail   mailer
	store  store
	now    func() time.Time
	log    *log.Logger
	// The service's /data, read-only, for the copy of its database taken
	// before a new digest starts. Empty: no copy.
	dataDir string
	// Where deploys are recorded on GitHub. nil: they are not.
	github deployments
}

func ref(digest string) string { return serviceImage + "@" + digest }

// decide is the whole "is there anything to do" rule, kept apart so it can be
// read, and tested, on its own.
func decide(latest string, st state) (install bool, why string) {
	switch {
	case latest == st.Running:
		return false, "already running"
	case latest == st.Tried:
		return false, "tried before; install it by hand to try again"
	case st.Refused[latest] != "":
		return false, "refused before (" + st.Refused[latest] + ")"
	}
	return true, "new"
}

// tick is one check of the registry, and a deploy if :main moved and has
// stayed put. It finishes an interrupted deploy first.
func (a *agent) tick(ctx context.Context) error {
	unlock, err := a.store.lock()
	if err != nil {
		return fmt.Errorf("lock the state folder: %w", err)
	}
	defer unlock()

	st, err := a.store.load()
	if err != nil {
		return fmt.Errorf("read the state folder: %w", err)
	}
	if st.Inflight != "" {
		// The agent stopped partway through starting a digest: a stop, a
		// reboot, a crash. The container may run either image, or none.
		// Start the recorded one again and check it, as the deploy would
		// have.
		a.log.Printf("finishing the interrupted start of %s", short(st.Inflight))
		return a.resume(ctx, st.Inflight, st)
	}

	latest, err := a.reg.Digest(ctx)
	if err != nil {
		// Not a deploy failure: nothing was tried. The next tick reads
		// again, and `pillar-deploy status` shows how long ago the last
		// good read was.
		return fmt.Errorf("read %s:%s: %w", serviceImage, serviceTag, err)
	}
	if err := a.store.checked(a.now()); err != nil {
		a.log.Printf("could not record the check time: %v", err)
	}
	install, why := decide(latest, st)
	if !install {
		a.log.Printf(":%s is %s: %s", serviceTag, short(latest), why)
		return nil
	}
	// pillar's image.yml pushes :main and then, in a later step, the
	// attestation. A digest seen for the first time may not have its
	// attestation yet, so it waits one check, and at least settleTime.
	p := st.Pending
	if p.Digest != latest {
		if err := a.store.setPending(pending{Digest: latest, Since: a.now()}); err != nil {
			return fmt.Errorf("record %s as pending: %w", short(latest), err)
		}
		a.log.Printf(":%s moved to %s; deploying it on the next check", serviceTag, short(latest))
		return nil
	}
	if a.now().Sub(p.Since) < settleTime {
		a.log.Printf(":%s moved to %s %s ago; waiting for it to settle", serviceTag, short(latest), a.now().Sub(p.Since).Round(time.Second))
		return nil
	}
	a.log.Printf(":%s is %s; deploying", serviceTag, short(latest))
	return a.deploy(ctx, latest, st, "automatic")
}

// installByHand is `pillar-deploy install DIGEST`.
func (a *agent) installByHand(ctx context.Context, digest string) error {
	if !validDigest(digest) {
		return fmt.Errorf("%q is not a digest: want sha256: and 64 hex characters", digest)
	}
	unlock, err := a.store.lock()
	if err != nil {
		return fmt.Errorf("lock the state folder: %w", err)
	}
	defer unlock()
	st, err := a.store.load()
	if err != nil {
		return fmt.Errorf("read the state folder: %w", err)
	}
	return a.deploy(ctx, digest, st, "by hand")
}

// errInterrupted is what a deploy returns when the agent was told to stop
// partway. Nothing is refused, rolled back or emailed for it: the next start
// finishes the job (tick's Inflight check), or tries the digest again.
var errInterrupted = errors.New("interrupted; the next start finishes it")

func (a *agent) deploy(ctx context.Context, d string, st state, how string) error {
	// An automatic deploy gets maxAttempts at the verify and the pull, one
	// per check, before the digest is refused: a gh, ghcr or Sigstore
	// outage is not the image's fault. The count is written before trying,
	// so a crash counts too and cannot make an endless loop.
	attempt := 0
	if how == "automatic" {
		attempt = 1
		if st.Pending.Digest == d {
			attempt = st.Pending.Attempts + 1
		}
		since := st.Pending.Since
		if st.Pending.Digest != d {
			since = a.now()
		}
		if err := a.store.setPending(pending{Digest: d, Since: since, Attempts: attempt}); err != nil {
			return fmt.Errorf("record the attempt at %s: %w", short(d), err)
		}
	}
	// Called when the verify or the pull fails: try again next check, or
	// refuse for good once out of attempts.
	retry := func(reason string) bool {
		if attempt == 0 || attempt >= maxAttempts {
			a.refuse(d, reason)
			if attempt > 0 {
				a.store.setPending(pending{})
			}
			return false
		}
		a.log.Printf("%s: %s, attempt %d of %d; trying again on the next check", short(d), reason, attempt, maxAttempts)
		return true
	}
	tries := ""
	if attempt > 0 {
		tries = fmt.Sprintf(" It was tried %d times, one check apart.", attempt)
	}

	commit, out, err := a.verify.Verify(ctx, d)
	if ctx.Err() != nil {
		a.unattempt(d, attempt)
		return errInterrupted
	}
	if err != nil {
		if retry("verification failed") {
			return fmt.Errorf("%s did not verify: %w", short(d), err)
		}
		a.send(
			fmt.Sprintf("Pillar: %s not deployed, attestation failed", short(d)),
			fmt.Sprintf("The %s deploy of %s stopped before the pull: its build attestation did not verify, so the image was not pulled or run.%s\n\n"+
				"Nothing changed on the NAS. %s\n\n"+
				"If this was a network failure rather than a bad image, try it again by hand:\n\n"+
				"  docker exec pillar-deploy pillar-deploy install %s\n\n"+
				"gh said:\n\n%s\n", how, ref(d), tries, stillRunning(st), d, indent(out)),
		)
		return fmt.Errorf("%s did not verify: %w", short(d), err)
	}
	a.log.Printf("%s verified", short(d))
	a.noteCommit(d, commit)

	if err := a.docker.Pull(ctx, ref(d)); err != nil {
		if ctx.Err() != nil {
			a.unattempt(d, attempt)
			return errInterrupted
		}
		if retry("pull failed") {
			return fmt.Errorf("pull %s: %w", short(d), err)
		}
		a.send(
			fmt.Sprintf("Pillar: %s not deployed, pull failed", short(d)),
			fmt.Sprintf("The %s deploy of %s verified, but the pull failed, so nothing was restarted.%s\n\n%s\n\n"+
				"Try it again by hand:\n\n  docker exec pillar-deploy pillar-deploy install %s\n\nDocker said: %v\n", how, ref(d), tries, stillRunning(st), d, err),
		)
		return fmt.Errorf("pull %s: %w", short(d), err)
	}

	// From here the digest is tried once, whatever happens: what follows
	// restarts the service, and a loop of restarts is what this prevents.
	if how == "automatic" {
		if err := a.store.set("tried", d); err != nil {
			return fmt.Errorf("record %s as tried: %w", short(d), err)
		}
		if err := a.store.setPending(pending{}); err != nil {
			a.log.Printf("could not clear the pending digest: %v", err)
		}
	}
	if err := a.store.set("inflight", d); err != nil {
		return fmt.Errorf("record %s as starting: %w", short(d), err)
	}
	a.snapshot(ctx, d, st)
	if err := a.start(ctx, d); err != nil {
		if ctx.Err() != nil {
			return errInterrupted
		}
		a.refuse(d, "unhealthy: "+err.Error())
		return a.rollBack(ctx, d, st, how, err)
	}
	a.record(d, d)
	a.log.Printf("%s is running and healthy", short(d))
	a.onGitHub(ctx, func(ctx context.Context) {
		a.report(ctx, d, deploySuccess, fmt.Sprintf("Healthy on the NAS (%s deploy of %s)", how, short(d)))
	})
	return nil
}

// unattempt takes back the attempt an interruption used, so stopping the
// agent never counts against a digest.
func (a *agent) unattempt(d string, attempt int) {
	if attempt == 0 {
		return
	}
	st, err := a.store.load()
	if err != nil || st.Pending.Digest != d {
		return
	}
	st.Pending.Attempts = attempt - 1
	if err := a.store.setPending(st.Pending); err != nil {
		a.log.Printf("could not record the attempt at %s: %v", short(d), err)
	}
}

// resume finishes a start that was interrupted. The digest was verified
// before it was first started, and a pull by digest fetches the same bytes.
func (a *agent) resume(ctx context.Context, d string, st state) error {
	if d == st.Healthy {
		// A roll back was interrupted. Finish it, and send the email the
		// roll back would have sent.
		bad := st.RollbackFrom
		cause := errors.New("it failed its health check")
		if why := st.Refused[bad]; why != "" {
			cause = errors.New(why)
		}
		return a.putBack(ctx, bad, d, st, "resumed", cause)
	}
	if !a.docker.Present(ctx, ref(d)) {
		if err := a.docker.Pull(ctx, ref(d)); err != nil {
			if ctx.Err() != nil {
				return errInterrupted
			}
			// Treated as a failed start, so the agent moves on rather than
			// trying the same pull every check.
			a.refuse(d, "pull failed when resuming: "+err.Error())
			return a.rollBack(ctx, d, st, "resumed", fmt.Errorf("pulling it again after the agent was stopped failed: %w", err))
		}
	}
	if err := a.start(ctx, d); err != nil {
		if ctx.Err() != nil {
			return errInterrupted
		}
		a.refuse(d, "unhealthy: "+err.Error())
		return a.rollBack(ctx, d, st, "resumed", err)
	}
	a.record(d, d)
	a.log.Printf("%s is running and healthy", short(d))
	a.onGitHub(ctx, func(ctx context.Context) {
		a.report(ctx, d, deploySuccess, fmt.Sprintf("Healthy on the NAS (resumed deploy of %s)", short(d)))
	})
	return nil
}

// snapshot copies the service's database aside before a new build starts,
// with the service stopped so the copy is whole. A build that migrates the
// database and then fails leaves a file the previous build refuses (pillar's docs/service.md, Database), and this copy is how you put
// it back (README.md#rolling-back-by-hand). A failure is logged, not fatal:
// a deploy is not held up for a backup.
func (a *agent) snapshot(ctx context.Context, d string, st state) {
	// Only from a healthy service, and only for a new build. Going back to
	// the last healthy digest needs no copy. And while the service is
	// stopped or unhealthy after a failure, the database may be the one the
	// failed build migrated: a copy then would replace the good one.
	if a.dataDir == "" || d == st.Healthy || st.Running == "" || st.Running != st.Healthy || st.Unhealthy != "" {
		return
	}
	if err := a.docker.Stop(ctx); err != nil {
		a.log.Printf("no database copy: could not stop the service: %v", err)
		return
	}
	n, err := a.store.snapshot(a.dataDir, st.Running, a.now())
	if err != nil {
		a.log.Printf("no database copy: %v", err)
		return
	}
	if n > 0 {
		a.log.Printf("copied the database aside (%d files) before the start", n)
	}
}

// start points localTag at d, recreates the service and waits for health.
func (a *agent) start(ctx context.Context, d string) error {
	if err := a.docker.Tag(ctx, ref(d), localTag); err != nil {
		return fmt.Errorf("tag: %w", err)
	}
	if err := a.docker.Up(ctx); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	if err := a.health.Healthy(ctx); err != nil {
		return fmt.Errorf("health check: %w", err)
	}
	return nil
}

func (a *agent) rollBack(ctx context.Context, bad string, st state, how string, cause error) error {
	prev := st.Healthy
	if prev == "" || prev == bad {
		// Nothing healthy to go back to: the first deploy, or the healthy
		// one is the one that just failed. Stop it rather than leave it
		// restarting, and say so.
		stopped := a.stop(ctx, st)
		a.send(
			fmt.Sprintf("Pillar: %s failed its health check, nothing to roll back to", short(bad)),
			fmt.Sprintf("The %s deploy of %s started, but %v.\n\nThere is no earlier healthy image to put back. %s The app cannot reach the service until a good image is installed.\n\n"+
				"See why: homelab logs pillar pillar\n", how, ref(bad), cause, stopped),
		)
		a.onGitHub(ctx, func(ctx context.Context) {
			a.deactivate(ctx, "No longer running on the NAS")
			a.report(ctx, bad, deployFailure, "Did not start healthy on the NAS; there was nothing healthy to put back, so it was stopped")
		})
		return fmt.Errorf("%s unhealthy and no healthy image to go back to: %w", short(bad), cause)
	}

	a.log.Printf("%s unhealthy (%v); putting %s back", short(bad), cause, short(prev))
	// Kept until the roll back ends, so a stop partway through it still
	// ends in the email below (resume).
	if err := a.store.set("rollback-from", bad); err != nil {
		a.log.Printf("could not record the roll back from %s: %v", short(bad), err)
	}
	return a.putBack(ctx, bad, prev, st, how, cause)
}

// putBack starts prev, the last healthy digest, after bad failed, and emails
// how that went. bad may be "" when a resumed roll back lost track of it.
func (a *agent) putBack(ctx context.Context, bad, prev string, st state, how string, cause error) error {
	failed := "a new build"
	if bad != "" {
		failed = ref(bad)
	}
	name := short(bad)
	if bad == "" {
		name = "a new build"
	}
	if err := a.store.set("inflight", prev); err != nil {
		a.log.Printf("could not record %s as starting: %v", short(prev), err)
	}
	if !a.docker.Present(ctx, ref(prev)) {
		// Pruned since it last ran. It was verified when it was first
		// installed, and a pull by digest fetches exactly those bytes.
		if err := a.docker.Pull(ctx, ref(prev)); err != nil {
			if ctx.Err() != nil {
				return errInterrupted
			}
			stopped := a.stop(ctx, st)
			a.send(
				fmt.Sprintf("Pillar: %s failed, and the roll back to %s failed too", name, short(prev)),
				fmt.Sprintf("The %s deploy of %s started, but %v.\n\nPutting back %s failed: it is no longer on the NAS and the pull failed (%v). %s The app cannot reach the service.\n\n"+
					"Try the roll back again by hand:\n\n  docker exec pillar-deploy pillar-deploy install %s\n\n"+
					"See why it failed: homelab logs pillar pillar\n", how, failed, cause, ref(prev), err, stopped, prev),
			)
			a.onGitHub(ctx, func(ctx context.Context) {
				a.deactivate(ctx, "No longer running on the NAS")
				a.report(ctx, bad, deployFailure, fmt.Sprintf("Did not start healthy on the NAS; putting %s back failed, so nothing runs", short(prev)))
			})
			return fmt.Errorf("roll back to %s: %w", short(prev), err)
		}
	}
	if err := a.start(ctx, prev); err != nil {
		if ctx.Err() != nil {
			return errInterrupted
		}
		// Left running: it is the best there is. Recorded as running, and
		// as unhealthy, so `homelab status` does not show it green.
		a.record(prev, prev)
		a.unhealthy(prev)
		a.send(
			fmt.Sprintf("Pillar: %s failed, and %s is not healthy either", name, short(prev)),
			fmt.Sprintf("The %s deploy of %s started, but %v.\n\n%s was put back, the last image that answered its health check, and it does not answer now either: %v.\n\n"+
				"%s\n\nSee why: homelab logs pillar pillar\n", how, failed, cause, ref(prev), err, a.dbNote()),
		)
		a.onGitHub(ctx, func(ctx context.Context) {
			// The live deployment goes inactive first: if the budget runs
			// out, GitHub must not go on showing an unhealthy build as live.
			a.deactivate(ctx, "Not healthy on the NAS any more")
			a.report(ctx, bad, deployFailure, fmt.Sprintf("Did not start healthy on the NAS; %s was put back and is not healthy either", short(prev)))
			a.report(ctx, prev, deployFailure, fmt.Sprintf("Put back on the NAS after %s failed, and not healthy either", name))
		})
		return fmt.Errorf("%s unhealthy; %s back but unhealthy: %w", name, short(prev), err)
	}
	a.record(prev, prev)
	a.send(
		fmt.Sprintf("Pillar: %s failed its health check, rolled back to %s", name, short(prev)),
		fmt.Sprintf("The %s deploy of %s started, but %v.\n\n%s is back and answering its health check. "+
			"%s will not be tried again; the next merge to main is.\n\n"+
			"See why it failed: homelab logs pillar pillar\n", how, failed, cause, ref(prev), name),
	)
	a.onGitHub(ctx, func(ctx context.Context) {
		a.report(ctx, bad, deployFailure, fmt.Sprintf("Did not start healthy on the NAS; rolled back to %s", short(prev)))
		a.report(ctx, prev, deploySuccess, fmt.Sprintf("Put back on the NAS after %s failed; healthy", name))
	})
	return fmt.Errorf("%s unhealthy, rolled back to %s: %w", name, short(prev), cause)
}

// stop takes the service down after a failed start with nothing to put
// back, and records that nothing runs. It removes the container and the
// local tag as well as stopping it, so `homelab restart` or `homelab deploy`
// cannot start the failed build again without a health check. It returns a
// sentence for the email.
func (a *agent) stop(ctx context.Context, st state) string {
	err := a.docker.Retire(ctx)
	a.record("", st.Healthy)
	if err != nil {
		return fmt.Sprintf("Taking it down failed too (%v), so it may still be running.", err)
	}
	return "It has been stopped and removed; the next good image installed starts it again."
}

// dbNote says what to suspect when an image that was healthy before is not
// healthy now.
func (a *agent) dbNote() string {
	s := "An image that answered before and does not now points at the NAS, the settings or the data volume rather than the image. " +
		"One cause is a database the failed build migrated: the earlier build refuses a file a newer one has changed."
	if a.store.hasSnapshot() {
		s += " A copy of the database, taken while the service was last healthy and before a new build started, is in PILLAR_HOME/deploy/db-before (FROM there says when): README.md#rolling-back-by-hand says how to put it back."
	}
	return s
}

// record writes running and healthy, logging rather than failing: the
// container is already what it is, and a state file that could not be
// written is a smaller problem than a deploy reported as failed when it
// worked.
func (a *agent) record(running, healthy string) {
	if err := a.store.set("running", running); err != nil {
		a.log.Printf("could not record the running digest: %v", err)
	}
	if healthy != "" {
		if err := a.store.set("healthy", healthy); err != nil {
			a.log.Printf("could not record the healthy digest: %v", err)
		}
	}
	// What runs now is either the healthy digest or nothing; unhealthy()
	// marks the one case where it is neither.
	if err := a.store.set("unhealthy", ""); err != nil {
		a.log.Printf("could not clear the unhealthy mark: %v", err)
	}
	if err := a.store.set("inflight", ""); err != nil {
		a.log.Printf("could not clear the starting digest: %v", err)
	}
	if err := a.store.set("rollback-from", ""); err != nil {
		a.log.Printf("could not clear the roll back record: %v", err)
	}
}

// unhealthy marks d, which runs, as having failed its last health check.
func (a *agent) unhealthy(d string) {
	if err := a.store.set("unhealthy", d); err != nil {
		a.log.Printf("could not record %s as unhealthy: %v", short(d), err)
	}
}

func (a *agent) refuse(d, reason string) {
	if err := a.store.refuse(a.now(), d, reason); err != nil {
		a.log.Printf("could not record %s as refused: %v", short(d), err)
	}
}

// noteCommit keeps the commit d was built from, for report. It is kept
// whether or not reporting is on, so turning it on later can still name the
// commit of a digest a roll back puts back.
func (a *agent) noteCommit(d, commit string) {
	if commit == "" {
		a.log.Printf("%s: gh's answer names no single commit, so its deploy is not recorded on GitHub", short(d))
		return
	}
	if err := a.store.setCommit(d, commit); err != nil {
		a.log.Printf("could not record the commit of %s: %v", short(d), err)
	}
}

// githubBudget is how long one outcome's GitHub calls get between them, so
// a GitHub that hangs costs one wait, not one per call. A variable so the
// tests can shorten it.
var githubBudget = 30 * time.Second

// onGitHub runs one outcome's GitHub calls under githubBudget. Each failure
// path calls it after its email, so GitHub can never hold an alert back.
func (a *agent) onGitHub(ctx context.Context, calls func(context.Context)) {
	if a.github == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, githubBudget)
	defer cancel()
	calls(ctx)
}

// report records on GitHub how deploying d went, as a deployment of the
// commit its attestation named. Nothing happens when reporting is off, d is
// "", or no commit is known for d (a digest verified before this existed).
// A failure is logged and changes nothing else.
func (a *agent) report(ctx context.Context, d, state, description string) {
	if a.github == nil || d == "" {
		return
	}
	commit, err := a.store.commit(d)
	if err != nil {
		a.log.Printf("GitHub: not recorded: could not read the commit of %s: %v", short(d), err)
		return
	}
	if commit == "" {
		a.log.Printf("GitHub: not recorded: no commit is known for %s", short(d))
		return
	}
	id, err := a.github.Record(ctx, commit, d, state, description)
	if err != nil {
		a.log.Printf("GitHub: recording %s as %s: %v", commit[:12], state, err)
		return
	}
	a.log.Printf("GitHub: %s recorded as %s (deployment %d)", commit[:12], state, id)
	if state == deploySuccess {
		if err := a.store.setDeployment(id); err != nil {
			a.log.Printf("could not record GitHub deployment %d: %v", id, err)
		}
	}
}

// deactivate marks the GitHub deployment last recorded as success inactive,
// when what runs is no longer healthy.
func (a *agent) deactivate(ctx context.Context, description string) {
	if a.github == nil {
		return
	}
	id, err := a.store.deployment()
	if err != nil || id == 0 {
		return
	}
	if err := a.github.Deactivate(ctx, id, description); err != nil {
		a.log.Printf("GitHub: marking deployment %d inactive: %v", id, err)
		return
	}
	if err := a.store.setDeployment(0); err != nil {
		a.log.Printf("could not clear GitHub deployment %d: %v", id, err)
	}
}

func (a *agent) send(subject, body string) {
	a.log.Printf("%s", subject)
	if err := a.mail.Send(subject, body); err != nil {
		a.log.Printf("could not email %q: %v", subject, err)
	}
}

func stillRunning(st state) string {
	if st.Running == "" {
		return "The pillar service is not running."
	}
	return "The pillar service is still running " + ref(st.Running) + "."
}

func indent(s string) string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return "  (no output)"
	}
	return "  " + strings.ReplaceAll(s, "\n", "\n  ")
}
