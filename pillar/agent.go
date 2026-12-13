package main

// The deploy agent's decisions, and nothing else. Everything that touches the
// outside (the registry, gh, Docker, the health check, the mailer) is behind
// the interfaces below, so agent_test.go can drive every path with stand-ins
// and no NAS.
//
// One tick:
//
//  1. Read the digest behind :main. Unreachable registry: log, try again
//     next tick, change nothing.
//  2. Nothing to do when that digest is the one running, the last one tried,
//     or one refused before.
//  3. Otherwise record it as tried FIRST, so whatever happens next it is
//     never tried again automatically. Then:
//     a. verify its attestation; a failure is refused and emailed, and the
//        image is never pulled;
//     b. pull it by digest; a failure is refused and emailed;
//     c. tag it pillar-service:running and recreate the pillar service alone;
//     d. wait for /healthz to answer 200. Healthy: record it as running and
//        healthy. Not: refuse it, put the last healthy digest back, check
//        that one, and email what happened either way.
//
// `pillar-deploy install DIGEST` runs step 3 for a digest you name, past the
// tried and refused checks. That is how a refused digest is retried and how a
// roll back by hand works, and it verifies like the automatic path does.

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
	// Verify checks the attestation of serviceImage@digest. The output is
	// gh's, for the email when it fails.
	Verify(ctx context.Context, digest string) (output string, err error)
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
	// Whether the current deploy took that copy, for the emails.
	snapshotted bool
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

	out, err := a.verify.Verify(ctx, d)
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
	// Whether a database copy was taken before the stop is not recorded, so
	// the emails do not promise one.
	a.snapshotted = false
	if !a.docker.Present(ctx, ref(d)) {
		if err := a.docker.Pull(ctx, ref(d)); err != nil {
			if ctx.Err() != nil {
				return errInterrupted
			}
			return fmt.Errorf("pull %s to finish its start: %w", short(d), err)
		}
	}
	if err := a.start(ctx, d); err != nil {
		if ctx.Err() != nil {
			return errInterrupted
		}
		if d == st.Healthy {
			// It was a roll back that was interrupted: there is nothing
			// further back to go to.
			a.record(d, d)
			a.unhealthy(d)
			a.send(
				fmt.Sprintf("Pillar: %s is not healthy after a restart of the agent", short(d)),
				fmt.Sprintf("The agent was stopped while it put back %s, the last image that answered its health check. Started again, it does not answer now: %v.\n\n%s\n\n"+
					"See why: homelab logs pillar pillar\n", ref(d), err, dbNote(a.snapshotted)),
			)
			return fmt.Errorf("%s unhealthy after resuming: %w", short(d), err)
		}
		a.refuse(d, "unhealthy: "+err.Error())
		return a.rollBack(ctx, d, st, "resumed", err)
	}
	a.record(d, d)
	a.log.Printf("%s is running and healthy", short(d))
	return nil
}

// snapshot copies the service's database aside before a digest other than
// the last healthy one starts, with the service stopped so the copy is whole. A build that
// migrates the database and then fails leaves a file the previous build
// refuses (pillar's docs/service.md, Database), and this copy is how you put
// it back (README.md#rolling-back-by-hand). A failure is logged, not fatal:
// a deploy is not held up for a backup.
func (a *agent) snapshot(ctx context.Context, d string, st state) {
	a.snapshotted = false
	if a.dataDir == "" || d == st.Healthy {
		// Going back to the last healthy digest needs no copy, and taking
		// one would overwrite the copy made before the build that failed.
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
	a.snapshotted = n > 0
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
		return fmt.Errorf("%s unhealthy and no healthy image to go back to: %w", short(bad), cause)
	}

	a.log.Printf("%s unhealthy (%v); putting %s back", short(bad), cause, short(prev))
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
				fmt.Sprintf("Pillar: %s failed, and the roll back to %s failed too", short(bad), short(prev)),
				fmt.Sprintf("The %s deploy of %s started, but %v.\n\nPutting back %s failed: it is no longer on the NAS and the pull failed (%v). %s The app cannot reach the service.\n\n"+
					"Try the roll back again by hand:\n\n  docker exec pillar-deploy pillar-deploy install %s\n\n"+
					"See why it failed: homelab logs pillar pillar\n", how, ref(bad), cause, ref(prev), err, stopped, prev),
			)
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
			fmt.Sprintf("Pillar: %s failed, and %s is not healthy either", short(bad), short(prev)),
			fmt.Sprintf("The %s deploy of %s started, but %v.\n\n%s was put back, the last image that answered its health check, and it does not answer now either: %v.\n\n"+
				"%s\n\nSee why: homelab logs pillar pillar\n", how, ref(bad), cause, ref(prev), err, dbNote(a.snapshotted)),
		)
		return fmt.Errorf("%s unhealthy; %s back but unhealthy: %w", short(bad), short(prev), err)
	}
	a.record(prev, prev)
	a.send(
		fmt.Sprintf("Pillar: %s failed its health check, rolled back to %s", short(bad), short(prev)),
		fmt.Sprintf("The %s deploy of %s started, but %v.\n\n%s is back and answering its health check. "+
			"%s will not be tried again; the next merge to main is.\n\n"+
			"See why it failed: homelab logs pillar pillar\n", how, ref(bad), cause, ref(prev), short(bad)),
	)
	return fmt.Errorf("%s unhealthy, rolled back to %s: %w", short(bad), short(prev), cause)
}

// stop stops the service after a failed start with nothing to put back, and
// records that nothing runs. It returns a sentence for the email.
func (a *agent) stop(ctx context.Context, st state) string {
	err := a.docker.Stop(ctx)
	a.record("", st.Healthy)
	if err != nil {
		return fmt.Sprintf("Stopping it failed too (%v), so it may still be restarting.", err)
	}
	return "It has been stopped."
}

// dbNote says what to suspect when an image that was healthy before is not
// healthy now.
func dbNote(snapshotted bool) string {
	s := "An image that answered before and does not now points at the NAS, the settings or the data volume rather than the image. " +
		"One cause is a database the failed build migrated: the earlier build refuses a file a newer one has changed."
	if snapshotted {
		s += " The database as it was before that build started is in PILLAR_HOME/deploy/db-before: README.md#rolling-back-by-hand says how to put it back."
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
