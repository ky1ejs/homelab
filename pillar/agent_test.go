package main

// The agent's decisions, driven end to end with stand-ins for the registry,
// gh, Docker, the health check and the mailer. No network, no Docker, no NAS:
// `go test ./...` in this folder, or the Dockerfile's build, runs them.
//
// Each test names the brief's case it covers: new digest, verification
// fails, health check fails, roll back, nothing new.

import (
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"testing"
	"time"
)

func dg(c byte) string { return "sha256:" + strings.Repeat(string(c), 64) }

var (
	digA = dg('a')
	digB = dg('b')
	digC = dg('c')
)

type fakeRegistry struct {
	digest string
	err    error
}

func (f *fakeRegistry) Digest(context.Context) (string, error) { return f.digest, f.err }

type fakeVerifier struct {
	bad   map[string]bool
	calls []string
}

func (f *fakeVerifier) Verify(_ context.Context, d string) (string, error) {
	f.calls = append(f.calls, d)
	if f.bad[d] {
		return "x509: certificate signed by an unknown workflow", errors.New("exit status 1")
	}
	return "Verification succeeded!", nil
}

// fakeEngine is a Docker with an image store and one container. The health
// check asks it which digest the container is running.
type fakeEngine struct {
	present  map[string]bool
	pullFail map[string]bool
	tagged   string // digest localTag points at
	up       string // digest the container was last started from; "" stopped
	log      []string
}

func (f *fakeEngine) Pull(_ context.Context, r string) error {
	f.log = append(f.log, "pull "+r)
	d := strings.TrimPrefix(r, serviceImage+"@")
	if f.pullFail[d] {
		return errors.New("toomanyrequests")
	}
	f.present[d] = true
	return nil
}

func (f *fakeEngine) Present(_ context.Context, r string) bool {
	return f.present[strings.TrimPrefix(r, serviceImage+"@")]
}

func (f *fakeEngine) Tag(_ context.Context, r, tag string) error {
	if tag != localTag {
		return errors.New("wrong tag " + tag)
	}
	d := strings.TrimPrefix(r, serviceImage+"@")
	if !f.present[d] {
		return errors.New("no such image " + r)
	}
	f.tagged = d
	f.log = append(f.log, "tag "+short(d))
	return nil
}

func (f *fakeEngine) Up(context.Context) error {
	f.up = f.tagged
	f.log = append(f.log, "up "+short(f.tagged))
	return nil
}

func (f *fakeEngine) Stop(context.Context) error {
	f.up = ""
	f.log = append(f.log, "stop")
	return nil
}

type fakeProber struct {
	engine *fakeEngine
	sick   map[string]bool
}

func (f *fakeProber) Healthy(context.Context) error {
	if f.engine.up == "" {
		return errors.New("connection refused")
	}
	if f.sick[f.engine.up] {
		return errors.New("/healthz did not answer 200 3 times in a row within 90s; last: HTTP 503")
	}
	return nil
}

type sentMail struct{ subject, body string }

type fakeMailer struct{ sent []sentMail }

func (f *fakeMailer) Send(subject, body string) error {
	f.sent = append(f.sent, sentMail{subject, body})
	return nil
}

type rig struct {
	t      *testing.T
	a      *agent
	reg    *fakeRegistry
	verify *fakeVerifier
	docker *fakeEngine
	health *fakeProber
	mail   *fakeMailer
}

func newRig(t *testing.T) *rig {
	t.Helper()
	e := &fakeEngine{present: map[string]bool{}, pullFail: map[string]bool{}}
	r := &rig{
		t:      t,
		reg:    &fakeRegistry{},
		verify: &fakeVerifier{bad: map[string]bool{}},
		docker: e,
		health: &fakeProber{engine: e, sick: map[string]bool{}},
		mail:   &fakeMailer{},
	}
	r.a = &agent{
		reg: r.reg, verify: r.verify, docker: r.docker, health: r.health, mail: r.mail,
		store: store{dir: t.TempDir()},
		now:   func() time.Time { return time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC) },
		log:   log.New(io.Discard, "", 0),
	}
	return r
}

// running puts the rig in the state of a NAS already running d, healthy.
func (r *rig) running(d string) {
	r.t.Helper()
	r.docker.present[d] = true
	r.docker.tagged, r.docker.up = d, d
	for _, f := range []string{"running", "healthy", "tried"} {
		if err := r.a.store.set(f, d); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *rig) state() state {
	r.t.Helper()
	st, err := r.a.store.load()
	if err != nil {
		r.t.Fatal(err)
	}
	return st
}

func (r *rig) wantState(running, healthy, tried string) {
	r.t.Helper()
	st := r.state()
	if st.Running != running || st.Healthy != healthy || st.Tried != tried {
		r.t.Fatalf("state: running %s healthy %s tried %s; want %s %s %s",
			short(st.Running), short(st.Healthy), short(st.Tried), short(running), short(healthy), short(tried))
	}
}

func (r *rig) wantMail(n int, subject string) {
	r.t.Helper()
	if len(r.mail.sent) != n {
		r.t.Fatalf("sent %d emails, want %d: %+v", len(r.mail.sent), n, r.mail.sent)
	}
	if n > 0 && !strings.Contains(r.mail.sent[n-1].subject, subject) {
		r.t.Fatalf("last subject %q, want it to contain %q", r.mail.sent[n-1].subject, subject)
	}
}

// --- new digest ------------------------------------------------------------

func TestFirstDeploy(t *testing.T) {
	r := newRig(t)
	r.reg.digest = digA
	if err := r.a.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.wantState(digA, digA, digA)
	r.wantMail(0, "")
	if r.docker.up != digA {
		t.Fatalf("container runs %s", short(r.docker.up))
	}
}

func TestNewDigestReplacesRunningOne(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	if err := r.a.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.wantState(digB, digB, digB)
	if got := strings.Join(r.docker.log, ","); got != "pull "+ref(digB)+",tag "+short(digB)+",up "+short(digB) {
		t.Fatalf("docker did %s", got)
	}
	r.wantMail(0, "")
}

func TestVerifiesBeforePulling(t *testing.T) {
	r := newRig(t)
	r.reg.digest = digA
	if err := r.a.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.verify.calls) != 1 || r.verify.calls[0] != digA {
		t.Fatalf("verified %v", r.verify.calls)
	}
	if !strings.HasPrefix(r.docker.log[0], "pull ") {
		t.Fatalf("first docker step %q", r.docker.log[0])
	}
}

// --- nothing new -----------------------------------------------------------

func TestNothingNew(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digA
	if err := r.a.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.verify.calls)+len(r.docker.log)+len(r.mail.sent) != 0 {
		t.Fatalf("acted: verify %v docker %v mail %v", r.verify.calls, r.docker.log, r.mail.sent)
	}
	if _, err := r.a.store.lastCheck(); err != nil {
		t.Fatalf("last-check not written: %v", err)
	}
}

func TestRegistryDownChangesNothing(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.err = errors.New("dial tcp: i/o timeout")
	if err := r.a.tick(context.Background()); err == nil {
		t.Fatal("want an error")
	}
	r.wantState(digA, digA, digA)
	if len(r.verify.calls)+len(r.docker.log)+len(r.mail.sent) != 0 {
		t.Fatal("acted on a failed registry read")
	}
	if _, err := r.a.store.lastCheck(); err == nil {
		t.Fatal("a failed read must not count as a check, or the healthcheck hides it")
	}
}

func TestDecide(t *testing.T) {
	st := state{Running: digA, Tried: digB, Refused: map[string]string{digC: "verification failed"}}
	for _, c := range []struct {
		latest string
		want   bool
	}{{digA, false}, {digB, false}, {digC, false}, {dg('d'), true}} {
		if got, why := decide(c.latest, st); got != c.want {
			t.Errorf("decide(%s) = %v (%s), want %v", short(c.latest), got, why, c.want)
		}
	}
}

// --- verification fails ----------------------------------------------------

func TestVerificationFails(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.verify.bad[digB] = true
	if err := r.a.tick(context.Background()); err == nil {
		t.Fatal("want an error")
	}
	if len(r.docker.log) != 0 {
		t.Fatalf("docker ran after a failed verification: %v", r.docker.log)
	}
	r.wantState(digA, digA, digB)
	if r.state().Refused[digB] != "verification failed" {
		t.Fatalf("refused: %v", r.state().Refused)
	}
	r.wantMail(1, "attestation failed")
	body := r.mail.sent[0].body
	for _, want := range []string{"unknown workflow", "still running " + ref(digA), "pillar-deploy install " + digB} {
		if !strings.Contains(body, want) {
			t.Errorf("email body lacks %q:\n%s", want, body)
		}
	}

	// The next tick sees the same :main and does nothing: no loop.
	if err := r.a.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.verify.calls) != 1 || len(r.mail.sent) != 1 {
		t.Fatalf("retried: %d verifies, %d emails", len(r.verify.calls), len(r.mail.sent))
	}
}

func TestPullFails(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.docker.pullFail[digB] = true
	if err := r.a.tick(context.Background()); err == nil {
		t.Fatal("want an error")
	}
	r.wantState(digA, digA, digB)
	r.wantMail(1, "pull failed")
	if r.docker.up != digA {
		t.Fatal("the running container was touched")
	}
}

// --- health check fails, roll back -----------------------------------------

func TestUnhealthyRollsBack(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.health.sick[digB] = true
	if err := r.a.tick(context.Background()); err == nil {
		t.Fatal("want an error")
	}
	r.wantState(digA, digA, digB)
	if r.docker.up != digA {
		t.Fatalf("container runs %s, want the previous one", short(r.docker.up))
	}
	if !strings.HasPrefix(r.state().Refused[digB], "unhealthy") {
		t.Fatalf("refused: %v", r.state().Refused)
	}
	r.wantMail(1, "rolled back to "+short(digA))
	if !strings.Contains(r.mail.sent[0].body, "HTTP 503") {
		t.Errorf("email does not say what failed:\n%s", r.mail.sent[0].body)
	}

	// No loop: the bad digest is not tried again.
	if err := r.a.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.verify.calls) != 1 || len(r.mail.sent) != 1 {
		t.Fatalf("retried: %d verifies, %d emails", len(r.verify.calls), len(r.mail.sent))
	}

	// The next merge is.
	r.reg.digest = digC
	if err := r.a.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.wantState(digC, digC, digC)
}

func TestRollBackPullsAPrunedImage(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.docker.present[digA] = false // pruned since
	r.reg.digest = digB
	r.health.sick[digB] = true
	r.a.tick(context.Background())
	r.wantState(digA, digA, digB)
	if r.docker.up != digA {
		t.Fatalf("container runs %s", short(r.docker.up))
	}
	// Not verified again: it was verified when first installed, and a pull
	// by digest fetches the same bytes.
	if len(r.verify.calls) != 1 {
		t.Fatalf("verified %v", r.verify.calls)
	}
}

func TestRollBackTargetUnhealthyToo(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.health.sick[digA] = true
	r.health.sick[digB] = true
	if err := r.a.tick(context.Background()); err == nil {
		t.Fatal("want an error")
	}
	r.wantMail(1, "is not healthy either")
	// It is put back regardless and left running: it is the best there is,
	// and the email says to look at the NAS rather than the image.
	r.wantState(digA, digA, digB)
}

func TestRollBackPullFails(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.docker.present[digA] = false
	r.docker.pullFail[digA] = true
	r.reg.digest = digB
	r.health.sick[digB] = true
	r.a.tick(context.Background())
	r.wantMail(1, "roll back to "+short(digA)+" failed")
	r.wantState("", digA, digB)
}

func TestFirstDeployUnhealthyStops(t *testing.T) {
	r := newRig(t)
	r.reg.digest = digA
	r.health.sick[digA] = true
	if err := r.a.tick(context.Background()); err == nil {
		t.Fatal("want an error")
	}
	if r.docker.up != "" {
		t.Fatal("left an unhealthy container running")
	}
	r.wantMail(1, "nothing to roll back to")
	r.wantState("", "", digA)
}

// --- by hand ---------------------------------------------------------------

func TestInstallByHandRetriesARefusedDigest(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.verify.bad[digB] = true
	r.a.tick(context.Background())

	r.verify.bad[digB] = false // say gh failed on a network error
	if err := r.a.installByHand(context.Background(), digB); err != nil {
		t.Fatal(err)
	}
	r.wantState(digB, digB, digB)
	// And the agent leaves it be.
	if err := r.a.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.verify.calls) != 2 {
		t.Fatalf("verified %d times", len(r.verify.calls))
	}
}

func TestRollBackByHandStaysPut(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.a.tick(context.Background())
	r.wantState(digB, digB, digB)

	// A bad build that passes its health check: put A back by hand.
	if err := r.a.installByHand(context.Background(), digA); err != nil {
		t.Fatal(err)
	}
	if r.docker.up != digA {
		t.Fatalf("container runs %s", short(r.docker.up))
	}
	// :main is still B, which was tried: the agent does not undo the roll back.
	if err := r.a.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.wantState(digA, digA, digB)
	if len(r.verify.calls) != 2 {
		t.Fatalf("verified %d times, want B once and A once", len(r.verify.calls))
	}
}

func TestInstallByHandVerifiesToo(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.verify.bad[digC] = true
	if err := r.a.installByHand(context.Background(), digC); err == nil {
		t.Fatal("want an error")
	}
	if len(r.docker.log) != 0 {
		t.Fatalf("docker ran: %v", r.docker.log)
	}
	// By hand leaves tried alone: the agent's own record of :main.
	r.wantState(digA, digA, digA)
}

func TestInstallByHandRejectsNonDigests(t *testing.T) {
	r := newRig(t)
	for _, bad := range []string{"main", "sha256:abc", "ghcr.io/ky1ejs/pillar-service@" + digA, digA + "\n"} {
		if err := r.a.installByHand(context.Background(), bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if len(r.verify.calls) != 0 {
		t.Fatal("verified a non-digest")
	}
}
