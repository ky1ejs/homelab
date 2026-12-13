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

// tick is one check of the registry, and a deploy if :main moved.
func (a *agent) tick(ctx context.Context) error {
	unlock, err := a.store.lock()
	if err != nil {
		return fmt.Errorf("lock the state folder: %w", err)
	}
	defer unlock()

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
	st, err := a.store.load()
	if err != nil {
		return fmt.Errorf("read the state folder: %w", err)
	}
	install, why := decide(latest, st)
	if !install {
		a.log.Printf(":%s is %s: %s", serviceTag, short(latest), why)
		return nil
	}
	a.log.Printf(":%s moved to %s; deploying", serviceTag, short(latest))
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

func (a *agent) deploy(ctx context.Context, d string, st state, how string) error {
	// Recorded before anything else, so a crash, a failed pull or a bad
	// image cannot bring this digest round again on the next tick. A digest
	// installed by hand that is not :main leaves tried alone: what you put
	// back by hand stays until :main moves again.
	if how == "automatic" {
		if err := a.store.set("tried", d); err != nil {
			return fmt.Errorf("record %s as tried: %w", short(d), err)
		}
	}

	out, err := a.verify.Verify(ctx, d)
	if err != nil {
		a.refuse(d, "verification failed")
		a.send(
			fmt.Sprintf("Pillar: %s not deployed, attestation failed", short(d)),
			fmt.Sprintf("The %s deploy of %s stopped before the pull: its build attestation did not verify, so the image was not pulled or run.\n\n"+
				"Nothing changed on the NAS. %s\n\n"+
				"If this was a network failure rather than a bad image, try it again by hand:\n\n"+
				"  docker exec pillar-deploy pillar-deploy install %s\n\n"+
				"gh said:\n\n%s\n", how, ref(d), stillRunning(st), d, indent(out)),
		)
		return fmt.Errorf("%s did not verify: %w", short(d), err)
	}
	a.log.Printf("%s verified", short(d))

	if err := a.docker.Pull(ctx, ref(d)); err != nil {
		a.refuse(d, "pull failed")
		a.send(
			fmt.Sprintf("Pillar: %s not deployed, pull failed", short(d)),
			fmt.Sprintf("The %s deploy of %s verified, but the pull failed, so nothing was restarted.\n\n%s\n\n"+
				"Try it again by hand:\n\n  docker exec pillar-deploy pillar-deploy install %s\n\nDocker said: %v\n", how, ref(d), stillRunning(st), d, err),
		)
		return fmt.Errorf("pull %s: %w", short(d), err)
	}

	if err := a.start(ctx, d); err != nil {
		a.refuse(d, "unhealthy: "+err.Error())
		return a.rollBack(ctx, d, st, how, err)
	}
	a.record(d, d)
	a.log.Printf("%s is running and healthy", short(d))
	return nil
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
		stopErr := a.docker.Stop(ctx)
		a.record("", st.Healthy)
		stopped := "It has been stopped."
		if stopErr != nil {
			stopped = fmt.Sprintf("Stopping it failed too (%v), so it may still be restarting.", stopErr)
		}
		a.send(
			fmt.Sprintf("Pillar: %s failed its health check, nothing to roll back to", short(bad)),
			fmt.Sprintf("The %s deploy of %s started, but %v.\n\nThere is no earlier healthy image to put back. %s The app cannot reach the service until a good image is installed.\n\n"+
				"See why: homelab logs pillar pillar\n", how, ref(bad), cause, stopped),
		)
		return fmt.Errorf("%s unhealthy and no healthy image to go back to: %w", short(bad), cause)
	}

	a.log.Printf("%s unhealthy (%v); putting %s back", short(bad), cause, short(prev))
	if !a.docker.Present(ctx, ref(prev)) {
		// Pruned since it last ran. It was verified when it was first
		// installed, and a pull by digest fetches exactly those bytes.
		if err := a.docker.Pull(ctx, ref(prev)); err != nil {
			a.record("", prev)
			a.send(
				fmt.Sprintf("Pillar: %s failed, and the roll back to %s failed too", short(bad), short(prev)),
				fmt.Sprintf("The %s deploy of %s started, but %v.\n\nPutting back %s failed: it is no longer on the NAS and the pull failed (%v). The service is down.\n\n"+
					"See why: homelab logs pillar pillar\n", how, ref(bad), cause, ref(prev), err),
			)
			return fmt.Errorf("roll back to %s: %w", short(prev), err)
		}
	}
	if err := a.start(ctx, prev); err != nil {
		a.record(prev, prev)
		a.send(
			fmt.Sprintf("Pillar: %s failed, and %s is not healthy either", short(bad), short(prev)),
			fmt.Sprintf("The %s deploy of %s started, but %v.\n\n%s was put back, the last image that answered its health check, and it does not answer now either: %v. "+
				"That points at the NAS, the data volume or the settings rather than the image.\n\n"+
				"See why: homelab logs pillar pillar\n", how, ref(bad), cause, ref(prev), err),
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
