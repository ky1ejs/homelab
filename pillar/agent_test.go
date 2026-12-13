package main

// The agent's decisions, driven end to end with stand-ins for the registry,
// gh, Docker, the health check and the mailer. No network, no Docker, no NAS:
// `go test ./...` in this folder, or the Dockerfile's build, runs them.
//
// Each section names the brief's case it covers: new digest, verification
// fails, health check fails, roll back, nothing new; and two more, a stop
// partway through and the database copy.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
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

// interrupt stands for a SIGTERM arriving at one step: the fake whose step
// it names cancels the context and fails the way a killed command does.
type interrupt struct {
	at     string // "verify", "up", or "pull " or "health " + a short digest
	cancel context.CancelFunc
}

func (i *interrupt) hit(step string) bool {
	if i.cancel != nil && i.at == step {
		i.cancel()
		return true
	}
	return false
}

// commitOf is the commit the fake attestation of d names: d's letter, 40
// times.
func commitOf(d string) string { return strings.Repeat(d[len("sha256:"):len("sha256:")+1], 40) }

type fakeVerifier struct {
	bad      map[string]bool
	noCommit map[string]bool // verifies, but names no commit
	calls    []string
	stop     *interrupt
}

func (f *fakeVerifier) Verify(_ context.Context, d string) (string, string, error) {
	f.calls = append(f.calls, d)
	if f.stop.hit("verify") {
		return "", "", context.Canceled
	}
	if f.bad[d] {
		return "", "x509: certificate signed by an unknown workflow", errors.New("exit status 1")
	}
	if f.noCommit[d] {
		return "", "", nil
	}
	return commitOf(d), "", nil
}

// fakeEngine is a Docker with an image store and one container. The health
// check asks it which digest the container is running.
type fakeEngine struct {
	present  map[string]bool
	pullFail map[string]bool
	tagged   string // digest localTag points at
	up       string // digest the container was last started from; "" stopped
	log      []string
	stop     *interrupt
}

func (f *fakeEngine) Pull(_ context.Context, r string) error {
	f.log = append(f.log, "pull "+r)
	d := strings.TrimPrefix(r, serviceImage+"@")
	if f.stop.hit("pull " + short(d)) {
		return context.Canceled
	}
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
	if f.stop.hit("up") {
		return context.Canceled
	}
	f.up = f.tagged
	f.log = append(f.log, "up "+short(f.tagged))
	return nil
}

func (f *fakeEngine) Stop(context.Context) error {
	f.up = ""
	f.log = append(f.log, "stop")
	return nil
}

func (f *fakeEngine) Retire(context.Context) error {
	f.up, f.tagged = "", ""
	f.log = append(f.log, "retire")
	return nil
}

type fakeProber struct {
	engine *fakeEngine
	sick   map[string]bool
	stop   *interrupt
}

func (f *fakeProber) Healthy(context.Context) error {
	if f.engine.up == "" {
		return errors.New("connection refused")
	}
	if f.stop.hit("health " + short(f.engine.up)) {
		return context.Canceled
	}
	if f.sick[f.engine.up] {
		return errors.New("/healthz did not answer 200 3 times in a row within 90s; last: HTTP 503")
	}
	return nil
}

// fakeDeployments is GitHub's deployments API: each call is logged as
// "<commit's letter> <state>" or "inactive <id>".
type fakeDeployments struct {
	calls []string
	descs []string
	last  int64
	fail  bool
	hang  bool // wait for the context, as a GitHub that never answers
	// The emails sent when each call was made, to check the email goes
	// first.
	mail       *fakeMailer
	mailsAtNth []int
}

func (f *fakeDeployments) Record(ctx context.Context, commit, digest, state, desc string) (int64, error) {
	f.mailsAtNth = append(f.mailsAtNth, len(f.mail.sent))
	if f.hang {
		<-ctx.Done()
		return 0, ctx.Err()
	}
	if commit != commitOf(digest) {
		return 0, errors.New("commit " + commit + " is not the one " + digest + " was built from")
	}
	if f.fail {
		return 0, errors.New("HTTP 401 Bad credentials")
	}
	f.last++
	f.calls = append(f.calls, commit[:1]+" "+state)
	f.descs = append(f.descs, desc)
	return f.last, nil
}

func (f *fakeDeployments) Deactivate(ctx context.Context, id int64, desc string) error {
	f.mailsAtNth = append(f.mailsAtNth, len(f.mail.sent))
	if f.hang {
		<-ctx.Done()
		return ctx.Err()
	}
	if f.fail {
		return errors.New("HTTP 401 Bad credentials")
	}
	f.calls = append(f.calls, fmt.Sprintf("inactive %d", id))
	f.descs = append(f.descs, desc)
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
	github *fakeDeployments
	stop   *interrupt
	clock  time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	stop := &interrupt{}
	e := &fakeEngine{present: map[string]bool{}, pullFail: map[string]bool{}, stop: stop}
	r := &rig{
		t:      t,
		reg:    &fakeRegistry{},
		verify: &fakeVerifier{bad: map[string]bool{}, noCommit: map[string]bool{}, stop: stop},
		docker: e,
		health: &fakeProber{engine: e, sick: map[string]bool{}, stop: stop},
		mail:   &fakeMailer{},
		stop:   stop,
		clock:  time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC),
	}
	r.github = &fakeDeployments{mail: r.mail}
	r.a = &agent{
		reg: r.reg, verify: r.verify, docker: r.docker, health: r.health, mail: r.mail, github: r.github,
		store: store{dir: t.TempDir()},
		now:   func() time.Time { return r.clock },
		log:   log.New(io.Discard, "", 0),
	}
	return r
}

// tick is one check, five minutes after the last.
func (r *rig) tick() error {
	r.clock = r.clock.Add(5 * time.Minute)
	return r.a.tick(context.Background())
}

// deploy is the two checks a new :main takes: the one that first sees it,
// and the one after it has settled. It returns the second's error.
func (r *rig) deploy() error {
	r.t.Helper()
	if err := r.tick(); err != nil {
		r.t.Fatalf("the check that first sees :main: %v", err)
	}
	return r.tick()
}

// interruptAt makes the next run stop at step, as a SIGTERM would, and
// returns the context to run with.
func (r *rig) interruptAt(step string) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	r.stop.at, r.stop.cancel = step, cancel
	return ctx
}

// interrupted runs one check that is stopped at step.
func (r *rig) interrupted(step string) error {
	r.clock = r.clock.Add(5 * time.Minute)
	err := r.a.tick(r.interruptAt(step))
	r.stop.cancel = nil
	return err
}

// running puts the rig in the state of a NAS already running d, healthy,
// with its commit known and its GitHub deployment live as id 100.
func (r *rig) running(d string) {
	r.t.Helper()
	r.docker.present[d] = true
	r.docker.tagged, r.docker.up = d, d
	for _, f := range []string{"running", "healthy", "tried"} {
		if err := r.a.store.set(f, d); err != nil {
			r.t.Fatal(err)
		}
	}
	if err := r.a.store.setCommit(d, commitOf(d)); err != nil {
		r.t.Fatal(err)
	}
	if err := r.a.store.setDeployment(100); err != nil {
		r.t.Fatal(err)
	}
}

// wantGitHub checks what was recorded on GitHub, in order.
func (r *rig) wantGitHub(calls ...string) {
	r.t.Helper()
	if strings.Join(r.github.calls, ", ") != strings.Join(calls, ", ") {
		r.t.Fatalf("GitHub calls: %q, want %q", r.github.calls, calls)
	}
}

// wantLive checks the id in github-deployment; 0 is none.
func (r *rig) wantLive(id int64) {
	r.t.Helper()
	got, err := r.a.store.deployment()
	if err != nil || got != id {
		r.t.Fatalf("live deployment %d (%v), want %d", got, err, id)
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
	if err := r.deploy(); err != nil {
		t.Fatal(err)
	}
	r.wantState(digA, digA, digA)
	r.wantMail(0, "")
	if r.docker.up != digA {
		t.Fatalf("container runs %s", short(r.docker.up))
	}
	if st := r.state(); st.Pending.Digest != "" || st.Inflight != "" {
		t.Fatalf("left pending %s inflight %s", short(st.Pending.Digest), short(st.Inflight))
	}
}

func TestNewDigestReplacesRunningOne(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	if err := r.deploy(); err != nil {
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
	if err := r.deploy(); err != nil {
		t.Fatal(err)
	}
	if len(r.verify.calls) != 1 || r.verify.calls[0] != digA {
		t.Fatalf("verified %v", r.verify.calls)
	}
	if !strings.HasPrefix(r.docker.log[0], "pull ") {
		t.Fatalf("first docker step %q", r.docker.log[0])
	}
}

// pillar's image.yml pushes :main a step before it pushes the attestation,
// so the agent waits for :main to stay on one digest across two checks.
func TestWaitsForMainToSettle(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	if err := r.tick(); err != nil {
		t.Fatal(err)
	}
	if len(r.verify.calls) != 0 {
		t.Fatal("verified a digest on the check that first saw it")
	}
	if p := r.state().Pending; p.Digest != digB || p.Attempts != 0 {
		t.Fatalf("pending %+v", p)
	}
	// :main moves again before the next check: the wait starts over.
	r.reg.digest = digC
	if err := r.tick(); err != nil {
		t.Fatal(err)
	}
	if len(r.verify.calls) != 0 || r.state().Pending.Digest != digC {
		t.Fatalf("did not start the wait over: verified %v, pending %s", r.verify.calls, short(r.state().Pending.Digest))
	}
	// Even a second check waits until settleTime has passed.
	r.clock = r.clock.Add(-4 * time.Minute)
	if err := r.tick(); err != nil {
		t.Fatal(err)
	}
	if len(r.verify.calls) != 0 {
		t.Fatal("deployed before settleTime")
	}
	if err := r.tick(); err != nil {
		t.Fatal(err)
	}
	r.wantState(digC, digC, digC)
}

// --- nothing new -----------------------------------------------------------

func TestNothingNew(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digA
	if err := r.tick(); err != nil {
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
	if err := r.tick(); err == nil {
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
	// Tried once a check, maxAttempts times: a gh or Sigstore outage is not
	// the image's fault, and only the last failure refuses it and emails.
	if err := r.deploy(); err == nil {
		t.Fatal("want an error")
	}
	for i := 2; i <= maxAttempts; i++ {
		if len(r.mail.sent) != 0 || len(r.state().Refused) != 0 {
			t.Fatalf("refused after %d of %d tries", i-1, maxAttempts)
		}
		if err := r.tick(); err == nil {
			t.Fatal("want an error")
		}
	}
	if len(r.verify.calls) != maxAttempts {
		t.Fatalf("verified %d times, want %d", len(r.verify.calls), maxAttempts)
	}
	if len(r.docker.log) != 0 {
		t.Fatalf("docker ran after a failed verification: %v", r.docker.log)
	}
	// Never pulled, so never tried: tried still names A.
	r.wantState(digA, digA, digA)
	if r.state().Refused[digB] != "verification failed" {
		t.Fatalf("refused: %v", r.state().Refused)
	}
	r.wantMail(1, "attestation failed")
	body := r.mail.sent[0].body
	for _, want := range []string{"unknown workflow", "still running " + ref(digA), "pillar-deploy install " + digB, "tried 3 times"} {
		if !strings.Contains(body, want) {
			t.Errorf("email body lacks %q:\n%s", want, body)
		}
	}

	// The next check sees the same :main and does nothing: no loop.
	if err := r.tick(); err != nil {
		t.Fatal(err)
	}
	if len(r.verify.calls) != maxAttempts || len(r.mail.sent) != 1 {
		t.Fatalf("retried: %d verifies, %d emails", len(r.verify.calls), len(r.mail.sent))
	}
}

// An attestation that is late, or a gh that cannot reach Sigstore once,
// costs one check and no email.
func TestVerificationRecovers(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.verify.bad[digB] = true
	if err := r.deploy(); err == nil {
		t.Fatal("want an error")
	}
	r.verify.bad[digB] = false
	if err := r.tick(); err != nil {
		t.Fatal(err)
	}
	r.wantState(digB, digB, digB)
	r.wantMail(0, "")
	if len(r.state().Refused) != 0 {
		t.Fatalf("refused: %v", r.state().Refused)
	}
}

func TestPullFails(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.docker.pullFail[digB] = true
	if err := r.deploy(); err == nil {
		t.Fatal("want an error")
	}
	for i := 2; i <= maxAttempts; i++ {
		r.wantMail(0, "")
		r.tick()
	}
	r.wantState(digA, digA, digA)
	r.wantMail(1, "pull failed")
	if r.docker.up != digA {
		t.Fatal("the running container was touched")
	}
	if r.state().Refused[digB] != "pull failed" {
		t.Fatalf("refused: %v", r.state().Refused)
	}
}

// --- health check fails, roll back -----------------------------------------

func TestUnhealthyRollsBack(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.health.sick[digB] = true
	if err := r.deploy(); err == nil {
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
	if err := r.tick(); err != nil {
		t.Fatal(err)
	}
	if len(r.verify.calls) != 1 || len(r.mail.sent) != 1 {
		t.Fatalf("retried: %d verifies, %d emails", len(r.verify.calls), len(r.mail.sent))
	}

	// The next merge is.
	r.reg.digest = digC
	if err := r.deploy(); err != nil {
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
	r.deploy()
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
	if err := r.deploy(); err == nil {
		t.Fatal("want an error")
	}
	r.wantMail(1, "is not healthy either")
	// It is put back regardless and left running: it is the best there is,
	// and the email says to look at the NAS, the settings and the database.
	r.wantState(digA, digA, digB)
	if r.docker.up != digA {
		t.Fatalf("container runs %s", short(r.docker.up))
	}
	// Marked, so `homelab status` does not show it green.
	if r.state().Unhealthy != digA {
		t.Fatalf("unhealthy %q, want A", short(r.state().Unhealthy))
	}
	if !strings.Contains(r.mail.sent[0].body, "database") {
		t.Errorf("email does not name the database as a suspect:\n%s", r.mail.sent[0].body)
	}
	// A later healthy deploy clears the mark.
	r.reg.digest = digC
	if err := r.deploy(); err != nil {
		t.Fatal(err)
	}
	if r.state().Unhealthy != "" {
		t.Fatal("unhealthy mark outlived a healthy deploy")
	}
}

func TestRollBackPullFails(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.docker.present[digA] = false
	r.docker.pullFail[digA] = true
	r.reg.digest = digB
	r.health.sick[digB] = true
	r.deploy()
	r.wantMail(1, "roll back to "+short(digA)+" failed")
	r.wantState("", digA, digB)
	// The unhealthy build is not left running, as with nothing to roll back
	// to, nor tagged for a restart to start it again.
	if r.docker.up != "" || r.docker.tagged != "" {
		t.Fatalf("left %s running, %s tagged", short(r.docker.up), short(r.docker.tagged))
	}
	if !strings.Contains(r.mail.sent[0].body, "stopped") {
		t.Errorf("email does not say the service is stopped:\n%s", r.mail.sent[0].body)
	}
}

func TestFirstDeployUnhealthyStops(t *testing.T) {
	r := newRig(t)
	r.reg.digest = digA
	r.health.sick[digA] = true
	if err := r.deploy(); err == nil {
		t.Fatal("want an error")
	}
	if r.docker.up != "" || r.docker.tagged != "" {
		t.Fatal("left an unhealthy container running or tagged")
	}
	r.wantMail(1, "nothing to roll back to")
	r.wantState("", "", digA)
}

// --- interrupted (docker stop, homelab deploy, a reboot) --------------------

// A stop mid-verify costs nothing: no try used, no refusal, no email.
func TestInterruptedVerifyIsNotATry(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.tick()
	if err := r.interrupted("verify"); !errors.Is(err, errInterrupted) {
		t.Fatalf("got %v, want errInterrupted", err)
	}
	if p := r.state().Pending; p.Digest != digB || p.Attempts != 0 {
		t.Fatalf("pending %+v, want B with no tries used", p)
	}
	r.wantMail(0, "")
	if err := r.tick(); err != nil {
		t.Fatal(err)
	}
	r.wantState(digB, digB, digB)
}

// A stop during the health check neither refuses the digest nor rolls back;
// the next start checks it again.
func TestInterruptedHealthCheckResumes(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.tick()
	if err := r.interrupted("health " + short(digB)); !errors.Is(err, errInterrupted) {
		t.Fatalf("got %v, want errInterrupted", err)
	}
	st := r.state()
	if st.Inflight != digB || len(st.Refused) != 0 || st.Running != digA {
		t.Fatalf("after the stop: inflight %s refused %v running %s", short(st.Inflight), st.Refused, short(st.Running))
	}
	r.wantMail(0, "")

	// Started again: finishes B without verifying or pulling it again.
	r.docker.log = nil
	if err := r.tick(); err != nil {
		t.Fatal(err)
	}
	r.wantState(digB, digB, digB)
	if r.state().Inflight != "" {
		t.Fatal("inflight left behind")
	}
	if len(r.verify.calls) != 1 || strings.Contains(strings.Join(r.docker.log, ","), "pull") {
		t.Fatalf("redid the verify or the pull: verify %v docker %v", r.verify.calls, r.docker.log)
	}
	r.wantMail(0, "")
}

// Resuming a start that then fails its health check rolls back as usual.
func TestInterruptedThenUnhealthyRollsBack(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.tick()
	r.interrupted("up")
	r.health.sick[digB] = true
	if err := r.tick(); err == nil {
		t.Fatal("want an error")
	}
	r.wantState(digA, digA, digB)
	r.wantMail(1, "rolled back to "+short(digA))
}

// A stop during the roll back's own health check: the next start puts the
// healthy digest back and checks it, rather than reporting it down.
func TestInterruptedRollBackResumes(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.health.sick[digB] = true
	r.tick()
	if err := r.interrupted("health " + short(digA)); !errors.Is(err, errInterrupted) {
		t.Fatalf("got %v, want errInterrupted", err)
	}
	if r.state().Inflight != digA {
		t.Fatalf("inflight %s, want A", short(r.state().Inflight))
	}
	r.wantMail(0, "")
	// The roll back's email is sent once it finishes, not lost to the stop.
	if err := r.tick(); err == nil {
		t.Fatal("want an error: B failed")
	}
	r.wantState(digA, digA, digB)
	if r.docker.up != digA {
		t.Fatalf("container runs %s", short(r.docker.up))
	}
	r.wantMail(1, short(digB)+" failed its health check, rolled back to "+short(digA))
	if !strings.Contains(r.mail.sent[0].body, "HTTP 503") {
		t.Errorf("email does not say what failed:\n%s", r.mail.sent[0].body)
	}
	if st := r.state(); st.Inflight != "" || st.RollbackFrom != "" {
		t.Fatalf("left inflight %s rollback-from %s", short(st.Inflight), short(st.RollbackFrom))
	}
	// And the next check is an ordinary one.
	if err := r.tick(); err != nil {
		t.Fatal(err)
	}
	r.wantMail(1, "")
}

// A stop during the roll back's pull of a pruned image, then a pull that
// keeps failing: the agent takes the service down, says so, and goes back
// to reading :main rather than retrying the pull every check.
func TestInterruptedRollBackPullThenPullFails(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.docker.present[digA] = false
	r.reg.digest = digB
	r.health.sick[digB] = true
	r.tick()
	if err := r.interrupted("pull " + short(digA)); !errors.Is(err, errInterrupted) {
		t.Fatalf("got %v, want errInterrupted", err)
	}
	r.docker.pullFail[digA] = true
	r.tick()
	r.wantMail(1, "roll back to "+short(digA)+" failed")
	r.wantState("", digA, digB)
	if r.docker.up != "" || r.state().Inflight != "" {
		t.Fatalf("up %s inflight %s", short(r.docker.up), short(r.state().Inflight))
	}
	// The next merge deploys.
	r.reg.digest = digC
	if err := r.deploy(); err != nil {
		t.Fatal(err)
	}
	r.wantState(digC, digC, digC)
}

// --- the database copy -----------------------------------------------------

func TestDatabaseCopiedBeforeANewDigest(t *testing.T) {
	r := newRig(t)
	r.a.dataDir = t.TempDir()
	for _, f := range []string{"pillar.db", "pillar.db-wal"} {
		if err := os.WriteFile(filepath.Join(r.a.dataDir, f), []byte("A's "+f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.running(digA)
	r.reg.digest = digB
	r.health.sick[digA] = true // say B migrated the database and A cannot open it
	r.health.sick[digB] = true
	r.deploy()

	// Stopped before the copy, so the copy is whole.
	if got := strings.Join(r.docker.log, ","); !strings.HasPrefix(got, "pull "+ref(digB)+",stop,tag "+short(digB)) {
		t.Fatalf("docker did %s", got)
	}
	copyDir := filepath.Join(r.a.store.dir, "db-before")
	for _, f := range []string{"pillar.db", "pillar.db-wal"} {
		b, err := os.ReadFile(filepath.Join(copyDir, f))
		if err != nil || string(b) != "A's "+f {
			t.Fatalf("%s: %q %v", f, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(copyDir, "pillar.db-shm")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("copied a file that was not there")
	}
	from, _ := os.ReadFile(filepath.Join(copyDir, "FROM"))
	if !strings.Contains(string(from), digA) {
		t.Fatalf("FROM says %q", from)
	}
	if !strings.Contains(r.mail.sent[0].body, "db-before") {
		t.Errorf("email does not point at the copy:\n%s", r.mail.sent[0].body)
	}

	// Putting A back by hand takes no copy, so the one from before B stays.
	os.WriteFile(filepath.Join(r.a.dataDir, "pillar.db"), []byte("B's"), 0o600)
	r.health.sick[digA] = false
	if err := r.a.installByHand(context.Background(), digA); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(copyDir, "pillar.db")); string(b) != "A's pillar.db" {
		t.Fatalf("the copy was replaced: %q", b)
	}
}

// After a build that broke the database, the next build is copied from
// nothing new: the copy from before the breakage is the one that matters.
func TestNoCopyWhileUnhealthy(t *testing.T) {
	r := newRig(t)
	r.a.dataDir = t.TempDir()
	db := filepath.Join(r.a.dataDir, "pillar.db")
	os.WriteFile(db, []byte("A's"), 0o600)
	r.running(digA)
	r.reg.digest = digB
	r.health.sick[digA] = true
	r.health.sick[digB] = true
	r.deploy() // B migrates and fails; A will not start on it
	os.WriteFile(db, []byte("B's"), 0o600)

	r.reg.digest = digC // the revert
	r.health.sick[digA] = false
	if err := r.deploy(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(r.a.store.dir, "db-before", "pillar.db")); string(b) != "A's" {
		t.Fatalf("the copy from before B was replaced: %q", b)
	}
}

func TestNoDatabaseNoCopy(t *testing.T) {
	r := newRig(t)
	r.a.dataDir = t.TempDir()
	r.reg.digest = digA
	if err := r.deploy(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.a.store.dir, "db-before")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("made a copy of nothing")
	}
}

// --- by hand ---------------------------------------------------------------

func TestInstallByHandRetriesARefusedDigest(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.verify.bad[digB] = true
	r.deploy()
	for i := 2; i <= maxAttempts; i++ {
		r.tick()
	}
	if r.state().Refused[digB] == "" {
		t.Fatal("not refused")
	}

	r.verify.bad[digB] = false
	if err := r.a.installByHand(context.Background(), digB); err != nil {
		t.Fatal(err)
	}
	// By hand leaves tried alone: the agent's own record of :main.
	r.wantState(digB, digB, digA)
	// And the agent leaves it be.
	if err := r.tick(); err != nil {
		t.Fatal(err)
	}
	if len(r.verify.calls) != maxAttempts+1 {
		t.Fatalf("verified %d times", len(r.verify.calls))
	}
}

func TestRollBackByHandStaysPut(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.deploy()
	r.wantState(digB, digB, digB)

	// A bad build that passes its health check: put A back by hand.
	if err := r.a.installByHand(context.Background(), digA); err != nil {
		t.Fatal(err)
	}
	if r.docker.up != digA {
		t.Fatalf("container runs %s", short(r.docker.up))
	}
	// :main is still B, which was tried: the agent does not undo the roll back.
	if err := r.tick(); err != nil {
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
	// By hand gets one try, and a failure says so at once.
	r.wantMail(1, "attestation failed")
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

// --- recorded on GitHub ----------------------------------------------------

func TestGitHubHealthyDeploy(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	if err := r.deploy(); err != nil {
		t.Fatal(err)
	}
	// One deployment, of the commit the attestation named. GitHub itself
	// marks A's older deployment inactive (auto_inactive).
	r.wantGitHub("b success")
	r.wantLive(1)
	if !strings.Contains(r.github.descs[0], short(digB)) {
		t.Errorf("description %q does not name the digest", r.github.descs[0])
	}
}

func TestGitHubRollBack(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.health.sick[digB] = true
	r.deploy()
	// B failed; A, put back and healthy, is the live one again.
	r.wantGitHub("b failure", "a success")
	r.wantLive(2)
}

func TestGitHubRollBackTargetUnhealthyToo(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.health.sick[digA] = true
	r.health.sick[digB] = true
	r.deploy()
	// Both failed, and A's deployment that showed as live is not any more.
	r.wantGitHub("inactive 100", "b failure", "a failure")
	r.wantLive(0)
}

func TestGitHubRollBackPullFails(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.docker.present[digA] = false
	r.docker.pullFail[digA] = true
	r.reg.digest = digB
	r.health.sick[digB] = true
	r.deploy()
	r.wantGitHub("inactive 100", "b failure")
	r.wantLive(0)
}

func TestGitHubFirstDeployUnhealthy(t *testing.T) {
	r := newRig(t)
	r.reg.digest = digA
	r.health.sick[digA] = true
	r.deploy()
	// Nothing was live, so nothing goes inactive.
	r.wantGitHub("a failure")
	r.wantLive(0)
}

// A failed verify records nothing on GitHub: the attestation is what names
// the commit, and an image that fails it names none the agent can trust.
// The email still goes.
func TestGitHubNothingOnAFailedVerify(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.verify.bad[digB] = true
	r.tick()
	for i := 0; i < maxAttempts; i++ {
		r.tick()
	}
	r.wantMail(1, "attestation failed")
	r.wantGitHub()
	r.wantLive(100)
}

// A pull that fails after the verify changes nothing on the NAS, so nothing
// is recorded either.
func TestGitHubNothingOnAFailedPull(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.docker.pullFail[digB] = true
	r.tick()
	for i := 0; i < maxAttempts; i++ {
		r.tick()
	}
	r.wantMail(1, "pull failed")
	r.wantGitHub()
}

// A digest put back that was verified before its commit was kept (before
// reporting existed) is skipped; the failed one is still recorded.
func TestGitHubUnknownCommitSkipped(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	os.Remove(filepath.Join(r.a.store.dir, "commits"))
	r.reg.digest = digB
	r.health.sick[digB] = true
	r.deploy()
	r.wantGitHub("b failure")
	r.wantLive(100)
}

// gh's answer naming no commit stops nothing: the deploy goes ahead and is
// not recorded.
func TestGitHubNoCommitStillDeploys(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.verify.noCommit[digB] = true
	if err := r.deploy(); err != nil {
		t.Fatal(err)
	}
	r.wantState(digB, digB, digB)
	r.wantGitHub()
}

// GitHub failing is logged, and the deploy is as it would have been.
func TestGitHubFailureChangesNothing(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.github.fail = true
	r.reg.digest = digB
	if err := r.deploy(); err != nil {
		t.Fatal(err)
	}
	r.wantState(digB, digB, digB)
	r.wantMail(0, "")
	r.wantLive(100)
}

// Off when the token is blank: no calls, but commits are still kept, so a
// roll back after turning it on can name the commit it puts back.
func TestGitHubOff(t *testing.T) {
	r := newRig(t)
	r.a.github = nil
	r.reg.digest = digA
	if err := r.deploy(); err != nil {
		t.Fatal(err)
	}
	r.wantGitHub()
	if c, err := r.a.store.commit(digA); err != nil || c != commitOf(digA) {
		t.Fatalf("commit of A %q, %v", c, err)
	}
}

// A stop mid-health-check records nothing; the resumed start does.
func TestGitHubInterruptedThenResumed(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	r.reg.digest = digB
	r.tick()
	r.interrupted("health " + short(digB))
	r.wantGitHub()
	if err := r.tick(); err != nil {
		t.Fatal(err)
	}
	r.wantGitHub("b success")
	if !strings.Contains(r.github.descs[0], "resumed") {
		t.Errorf("description %q", r.github.descs[0])
	}
}

func TestGitHubInstallByHand(t *testing.T) {
	r := newRig(t)
	r.running(digA)
	if err := r.a.installByHand(context.Background(), digC); err != nil {
		t.Fatal(err)
	}
	r.wantGitHub("c success")
	if !strings.Contains(r.github.descs[0], "by hand") {
		t.Errorf("description %q", r.github.descs[0])
	}
}

// Every outcome, with GitHub answering and with GitHub refusing every call:
// the NAS, the state folder and the emails must come out the same. And on
// every outcome that emails, the email goes before the first GitHub call.
func TestGitHubNeverChangesAnOutcome(t *testing.T) {
	outcomes := []struct {
		name  string
		setup func(r *rig)
	}{
		{"healthy", func(r *rig) { r.running(digA) }},
		{"rolled back", func(r *rig) { r.running(digA); r.health.sick[digB] = true }},
		{"put back unhealthy", func(r *rig) {
			r.running(digA)
			r.health.sick[digA], r.health.sick[digB] = true, true
		}},
		{"put back pull fails", func(r *rig) {
			r.running(digA)
			r.docker.present[digA], r.docker.pullFail[digA] = false, true
			r.health.sick[digB] = true
		}},
		{"first deploy unhealthy", func(r *rig) { r.health.sick[digB] = true }},
	}
	type result struct {
		state             state
		up, tagged, mails string
		err               bool
	}
	run := func(t *testing.T, setup func(*rig), fail bool) (result, *rig) {
		r := newRig(t)
		setup(r)
		r.github.fail = fail
		r.reg.digest = digB
		err := r.deploy()
		subjects := make([]string, len(r.mail.sent))
		for i, m := range r.mail.sent {
			subjects[i] = m.subject
		}
		return result{r.state(), r.docker.up, r.docker.tagged, strings.Join(subjects, " | "), err != nil}, r
	}
	for _, o := range outcomes {
		t.Run(o.name, func(t *testing.T) {
			working, r := run(t, o.setup, false)
			failing, _ := run(t, o.setup, true)
			if fmt.Sprint(working) != fmt.Sprint(failing) {
				t.Fatalf("GitHub failing changed the outcome:\n  working %+v\n  failing %+v", working, failing)
			}
			if len(r.github.mailsAtNth) == 0 {
				t.Fatal("nothing recorded on GitHub")
			}
			if len(r.mail.sent) > 0 && r.github.mailsAtNth[0] == 0 {
				t.Fatal("GitHub was called before the email")
			}
		})
	}
}

// A GitHub that never answers costs one budget for all of an outcome's
// calls, not one timeout each.
func TestGitHubHangingCostsOneBudget(t *testing.T) {
	old := githubBudget
	githubBudget = 50 * time.Millisecond
	defer func() { githubBudget = old }()
	r := newRig(t)
	r.running(digA)
	r.health.sick[digA], r.health.sick[digB] = true, true
	r.github.hang = true
	r.reg.digest = digB
	start := time.Now()
	r.deploy()
	if took := time.Since(start); took > time.Second {
		t.Fatalf("took %s", took)
	}
	r.wantMail(1, "is not healthy either")
	// Three calls, all inside the one budget.
	if len(r.github.mailsAtNth) != 3 {
		t.Fatalf("%d calls", len(r.github.mailsAtNth))
	}
}

// When the budget allows only one call, it is the one that stops GitHub
// showing an unhealthy build as live, on every path that has one.
func TestGitHubInactiveComesFirst(t *testing.T) {
	for name, setup := range map[string]func(r *rig){
		"put back unhealthy": func(r *rig) { r.health.sick[digA], r.health.sick[digB] = true, true },
		"put back pull fails": func(r *rig) {
			r.docker.present[digA], r.docker.pullFail[digA] = false, true
			r.health.sick[digB] = true
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.running(digA)
			setup(r)
			r.reg.digest = digB
			r.deploy()
			if len(r.github.calls) == 0 || r.github.calls[0] != "inactive 100" {
				t.Fatalf("calls %q: the live deployment must go inactive first", r.github.calls)
			}
		})
	}
}
