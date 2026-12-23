// The agent role: the only process in this repo that can act through the Docker
// socket. (monitoring/'s docker-proxy also mounts it, to forward four GET routes
// to Beszel's agent, and can do nothing else with it.)
//
// It exists so that the process rendering HTML does not. Everything the browser
// can cause to happen arrives here as one of the verbs in actionSpecs, and this
// file builds the argv itself -- the request contributes at most a stack name
// and a service name, both checked against what is actually on disk and running
// before they are allowed near exec. There is deliberately no passthrough, no
// "extra args" field and no shell: exec.Command with an explicit argv means a
// service name of `; rm -rf /` is a name that fails validation, not a command.
//
// It delegates to bin/homelab rather than reimplementing deploys against the
// Engine API. That CLI is already the sanctioned entry point, it is linted in
// CI, and it carries behaviour a reimplementation would silently lose --
// provenance verification, the obsidian-vault deploy.sh delegation, and the
// re-pair warning. The dashboard is a front-end for it, not a second way to do
// the same job.
package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// nameRe is what a stack or service name may look like. Compose itself is more
// permissive, but everything in this repo is lower-kebab and the narrow rule is
// the one worth enforcing: it admits no path separator, no whitespace, no shell
// metacharacter and no leading dash that could be read as a flag.
var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

type actionSpec struct {
	// args builds the argv after the bin/homelab path. Constants only, plus the
	// already-validated stack and service.
	args func(stack, service string) []string
	// mutating actions require the caller to have proved the token AND are
	// refused against the dashboard's own stack.
	mutating bool
	// sensitive actions change nothing but hand back content, so they need the
	// token too. The distinction matters because the page itself is open: what
	// is ungated has to be no more than the page already shows.
	sensitive bool
	// allowService permits an optional per-service target.
	allowService bool
	// onlyStack restricts a verb to one stack, for options that only exist there.
	onlyStack string
	timeout   time.Duration
	// repoWide verbs act on the checkout, not a stack: the request must name
	// no stack and no service. Today that is only the update verbs.
	repoWide bool
	// updaterPath sends the verb to the updater role instead of exec'ing
	// bin/homelab. args is nil for these.
	updaterPath string
	// takesCommit permits, and requires, ActionRequest.Commit.
	takesCommit bool
}

// actionSpecs is the closed set. Adding a verb is a deliberate act with a
// review; there is no map lookup that falls through to "run whatever was asked".
var actionSpecs = map[Action]actionSpec{
	ActionStatus:    {args: func(s, _ string) []string { return []string{"status", s} }, timeout: 60 * time.Second},
	ActionPs:        {args: func(s, _ string) []string { return []string{"ps", s} }, timeout: 60 * time.Second},
	ActionEnvCheck:  {args: func(s, _ string) []string { return []string{"env", "check", s} }, timeout: 30 * time.Second},
	ActionPreflight: {args: func(s, _ string) []string { return []string{"preflight", s} }, timeout: 2 * time.Minute},
	// Sensitive: this is the public hostname of vault-mcp, one of the two
	// services in this repo reachable from the internet. The status page
	// deliberately does not print it, so neither should an ungated button.
	// gmail-mcp's is not offered here at all: `homelab url gmail-mcp` from
	// SSH is the only way to print it.
	ActionURL: {args: func(_, _ string) []string { return []string{"url"} }, onlyStack: "vault-mcp", sensitive: true, timeout: 30 * time.Second},

	// Sensitive, and this is the one that matters. `logs obsidian-vault
	// vault-claude` returns the output of an always-on Claude agent -- note
	// contents, file paths, what it has been doing. That is inside the trust
	// boundary obsidian-vault/ARCHITECTURE.md exists to protect, and nothing
	// like the container list the page already shows.
	//
	// THERE ARE NOW TWO SUCH AGENTS, and this gate covers both without naming
	// either: sensitivity is a property of the VERB, not of a service name, so
	// vault-research -- whose logs carry fetched web content rather than vault
	// content -- is gated by the same line. Do not narrow this to a list of
	// container names; the next agent added to that stack would not be on it.
	//
	// --timestamps because the page shows output with no clock beside it, and
	// many services print no time of their own: without it "is this from the
	// deploy a minute ago or from last night" has no answer. A constant, like
	// --sync-only, so nothing the request supplies becomes a flag.
	ActionLogs: {
		sensitive:    true,
		allowService: true,
		timeout:      60 * time.Second,
		args: func(s, svc string) []string {
			if svc == "" {
				return []string{"logs", s, "--timestamps"}
			}
			return []string{"logs", s, svc, "--timestamps"}
		},
	},

	ActionRestart: {
		mutating:     true,
		allowService: true,
		// Recreating one service of a stack is the common case -- restarting
		// vault-claude must not interrupt vault-sync, which is the whole reason
		// obsidian-vault splits them.
		timeout: 5 * time.Minute,
		args: func(s, svc string) []string {
			if svc == "" {
				return []string{"restart", s}
			}
			return []string{"restart", s, svc}
		},
	},

	// Long because it pulls. A cold pull of the agent image over a domestic
	// connection is minutes, and a deploy killed halfway is worse than a slow one.
	ActionDeploy: {
		mutating: true,
		timeout:  20 * time.Minute,
		args:     func(s, _ string) []string { return []string{"deploy", s} },
	},

	// A separate verb rather than a free-form flag, so the "no arguments from
	// the browser" property holds. It exists because deploy.sh's --sync-only is
	// the option you want when an agent container is holding a live tmux session
	// you would rather not interrupt -- vault-claude, and since 2026-09-04
	// vault-research too. --sync-only recreates vault-sync alone, so it spares
	// both.
	ActionDeploySyncOnly: {
		mutating:  true,
		onlyStack: "obsidian-vault",
		timeout:   20 * time.Minute,
		args:      func(s, _ string) []string { return []string{"deploy", s, "--sync-only"} },
	},

	// The checkout itself, through the updater role. Preview is sensitive
	// rather than open because it is not free: it makes the updater fetch, and
	// an open verb that does network I/O on every press is a lever anyone on
	// the page can lean on. Apply is mutating, so it takes the same lock as a
	// deploy: the checkout cannot move under a deploy that is reading it.
	//
	// Neither is refused for the dashboard's own stack, because neither takes
	// a stack. Moving the checkout changes what the NEXT deploy of this stack
	// would do, over SSH, as before; it recreates nothing.
	ActionUpdatePreview: {
		repoWide:    true,
		sensitive:   true,
		updaterPath: "/v1/preview",
		timeout:     150 * time.Second,
	},
	ActionUpdateApply: {
		repoWide:    true,
		mutating:    true,
		takesCommit: true,
		updaterPath: "/v1/apply",
		timeout:     210 * time.Second,
	},
}

type agent struct {
	repoDir   string
	selfStack string
	docker    *dockerClient
	dockerErr string
	token     string

	// selfService is the compose service of the container that SERVES THE PAGE,
	// as opposed to selfStack which is the whole project. exposure() needs the
	// distinction: the premise it checks is about the web listener specifically,
	// and the agent's own container publishes nothing.
	selfService string

	// allowUnverified suppresses ONLY the "could not determine how this stack is
	// published" refusal, never the "it is definitely published to the LAN" one.
	// See exposure().
	allowUnverified bool

	// One mutation at a time, host-wide. Two concurrent deploys against the same
	// daemon is not a case worth reasoning about, and the second tab that tries
	// gets a clear "busy with X" rather than an interleaved log.
	mu sync.Mutex

	// busy is read by the goroutine that FAILED to take mu, precisely while
	// another goroutine holds mu and is writing it -- so it cannot be guarded by
	// mu itself. Its own mutex, and never touched directly.
	busyMu sync.Mutex
	busy   string

	// updater is nil when DASH_UPDATER_URL is unset, and the update verbs then
	// say so instead of failing to connect.
	updater *updaterClient

	// Bounds concurrent read commands. Reads are deliberately not serialised
	// behind mu, so without this a loop of requests spawns unbounded bash and
	// docker compose children inside the one container on this host that holds
	// the daemon socket. The cap is generous for a single-user dashboard and
	// still finite.
	reads chan struct{}
}

func (a *agent) setBusy(what string) {
	a.busyMu.Lock()
	a.busy = what
	a.busyMu.Unlock()
}

func (a *agent) loadBusy() string {
	a.busyMu.Lock()
	defer a.busyMu.Unlock()
	return a.busy
}

func newAgentServer() (*http.Server, error) {
	// The CI feed's key is the web role's (cifeed.go). docker-compose.yml
	// blanks it here, because env_file hands every service the whole .env;
	// this turns a lost override into a refusal to start, as the web role
	// does for the updater's token.
	if strings.TrimSpace(os.Getenv("DASH_CI_FEED_KEY")) != "" {
		return nil, errors.New("DASH_CI_FEED_KEY is set in the agent's environment: it must not be. See dashboard/docker-compose.yml")
	}

	repoDir := envOr("REPO_DIR", "/repo")
	if _, err := os.Stat(filepath.Join(repoDir, "bin", "homelab")); err != nil {
		return nil, fmt.Errorf("REPO_DIR=%s does not look like the checkout: %w", repoDir, err)
	}

	token := strings.TrimSpace(os.Getenv("DASH_AGENT_TOKEN"))
	if token == "" {
		// Refuse to start rather than run open. The agent has no published port,
		// but "unreachable from outside" is a property of the compose file, and a
		// compose file is exactly the thing this dashboard makes easy to change.
		return nil, errors.New("DASH_AGENT_TOKEN is empty: the agent will not run without one")
	}

	a := &agent{
		repoDir:         repoDir,
		selfStack:       envOr("DASH_SELF_STACK", "dashboard"),
		selfService:     envOr("DASH_SELF_SERVICE", "homelab-dash"),
		token:           token,
		allowUnverified: envBool("DASH_ALLOW_UNVERIFIED_EXPOSURE"),
		reads:           make(chan struct{}, envIntOr("DASH_MAX_READS", 4)),
	}

	d, err := newDockerClient(envOr("DOCKER_HOST", "unix:///var/run/docker.sock"))
	if err != nil {
		return nil, err
	}
	a.docker = d

	if u := strings.TrimSpace(os.Getenv("DASH_UPDATER_URL")); u != "" {
		ut := strings.TrimSpace(os.Getenv("DASH_UPDATER_TOKEN"))
		if ut == "" {
			return nil, errors.New("DASH_UPDATER_URL is set but DASH_UPDATER_TOKEN is empty")
		}
		if ut == token {
			// One token for both hops would let anything holding the agent's
			// token -- which includes the web role -- talk to the updater
			// directly, skipping the lock and the checks here.
			return nil, errors.New("DASH_UPDATER_TOKEN must differ from DASH_AGENT_TOKEN")
		}
		a.updater = newUpdaterClient(u, ut)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("/v1/state", a.requireToken(a.handleState))
	mux.HandleFunc("/v1/action", a.requireToken(a.handleAction))

	return &http.Server{
		Addr:    agentAddr(),
		Handler: mux,
		// No WriteTimeout: a deploy legitimately holds the response open for
		// minutes, and the per-action timeout above is the real bound.
		ReadHeaderTimeout: 10 * time.Second,
	}, nil
}

func (a *agent) requireToken(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// CutPrefix, not TrimPrefix: TrimPrefix leaves a header that is just the
		// bare token unchanged, which quietly accepts a second credential format
		// nobody designed. Require the scheme.
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(a.token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// --- state ------------------------------------------------------------------

func (a *agent) handleState(w http.ResponseWriter, r *http.Request) {
	st := a.state(r.Context())
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(st)
}

func (a *agent) state(ctx context.Context) State {
	st := State{TakenAt: time.Now().UTC()}

	containers, dockerErr := a.docker.containers(ctx)
	if dockerErr != nil {
		st.DockerErr = dockerErr.Error()
	}

	byStack := map[string][]Container{}
	for _, c := range containers {
		byStack[c.Stack] = append(byStack[c.Stack], c)
	}

	names, err := a.stackNames()
	if err != nil {
		st.StacksErr = err.Error()
	}

	for _, name := range names {
		s := Stack{Name: name, Self: name == a.selfStack}
		envPath := filepath.Join(a.repoDir, name, ".env")
		if info, err := os.Stat(envPath); err == nil {
			s.EnvPresent = true
			s.EnvMode = fmt.Sprintf("%03o", info.Mode().Perm())
			s.Image = envValue(envPath, "IMAGE")
		}
		if _, err := os.Stat(filepath.Join(a.repoDir, name, "scripts", "preflight.sh")); err == nil {
			s.HasPreflight = true
		}
		s.Containers = byStack[name]
		sort.Slice(s.Containers, func(i, j int) bool { return s.Containers[i].Name < s.Containers[j].Name })
		st.Stacks = append(st.Stacks, s)
	}

	// Everything Container Station runs that this repo does not own. The root
	// README is explicit that `docker ps` is the ground truth for the host, so a
	// dashboard that only showed this repo's stacks would be quietly wrong about
	// what is running.
	known := map[string]bool{}
	for _, n := range names {
		known[n] = true
	}
	for _, c := range containers {
		if !known[c.Stack] {
			st.Unmanaged = append(st.Unmanaged, c)
		}
	}
	sort.Slice(st.Unmanaged, func(i, j int) bool { return st.Unmanaged[i].Name < st.Unmanaged[j].Name })

	// A second, cheap GET rather than reusing `containers`: exposure() reads the
	// daemon's own shape so that the one place this premise is judged is the
	// same code on the page path and the action path. Divergence between those
	// two is exactly the bug this check exists to prevent.
	listing, listErr := a.docker.listing(ctx)
	if dockerErr != nil {
		listing, listErr = nil, dockerErr
	}
	st.Exposure = a.exposure(listing, listErr)
	st.Checkout = readCheckout(a.repoDir)
	st.UpdaterConfigured = a.updater != nil

	return st
}

// --- exposure ---------------------------------------------------------------

// exposure decides whether the identity header auth.go trusts is trustworthy.
//
// THE PREMISE. auth.go treats Tailscale-User-Login as a credential. It is one
// only while `tailscale serve` is the sole route to the web listener, because
// any client that can open a socket to that listener can send the header
// itself. So the premise has to be checked, and checked against the daemon
// rather than against the compose file: a compose file is exactly the kind of
// thing this dashboard makes it easy to change, and the failure mode of getting
// it wrong is not a broken page, it is an open deploy button on the LAN.
//
// WHY NOT r.RemoteAddr IN THE WEB ROLE. That was the obvious design and it does
// not work, which is worth recording so it is not "simplified" back in. The web
// role runs in a container behind Docker's port publishing. With the userland
// proxy, every client appears as the bridge gateway; with iptables DNAT, an
// external client's real address is preserved. So the source address a request
// arrives with tells you nothing reliable about whether it came from
// `tailscale serve` on the host or from a laptop on the LAN -- and the CIDR you
// would have to trust to accommodate the gateway is RFC1918, which is also
// where the LAN lives. Asking the daemon how the port is actually bound is the
// question that has an answer.
//
// FAIL CLOSED, IN TWO DIFFERENT WAYS:
//
//   - Positively published beyond loopback: refuse, always, with no override.
//     The repo's own rule is that the cheapest way to honour a rule is to make
//     the wrong thing unexpressible, and "deploy button open to the LAN" is the
//     wrong thing.
//   - Could not be determined at all: refuse, unless DASH_ALLOW_UNVERIFIED_EXPOSURE
//     says otherwise out loud. That knob exists because "the daemon is
//     unreachable" should not be indistinguishable from "you are exposed", and
//     it deliberately cannot unlock the case above.
func (a *agent) exposure(containers []apiContainer, dockerErr error) Exposure {
	if dockerErr != nil {
		return a.unverified(fmt.Sprintf("cannot ask the daemon how %s is published: %v", a.selfStack, dockerErr))
	}

	var (
		sawWeb   bool
		bindings []string
		bad      []string
	)
	for _, c := range containers {
		if c.Labels[labelProject] != a.selfStack {
			continue
		}
		if c.Labels[labelService] == a.selfService {
			sawWeb = true
		}
		name := containerName(c.Names)
		for _, p := range published(c.Ports) {
			bindings = append(bindings, name+" "+p.String())
			if !p.Loopback() {
				bad = append(bad, name+" "+p.String())
			}
		}
	}

	// A bad binding is reported first and unconditionally, even if the web
	// container is missing too: "something in this project is open to the LAN"
	// is the more urgent of the two answers, and it is not softened by also
	// being unverifiable.
	if len(bad) > 0 {
		return Exposure{
			Reason: "this stack publishes a port beyond loopback, so anyone who can reach it " +
				"can send a Tailscale-User-Login header of their choosing. Bind it to 127.0.0.1 " +
				"and put `tailscale serve` in front",
			Bindings: bad,
		}
	}

	// THE CHECK MUST HAVE SEEN THE WEB CONTAINER, and this used to be the hole.
	//
	// The original guard asked whether ANY container of this project was in the
	// listing, which is a different question and a weaker one. homelab-dashd
	// publishes nothing, so a listing containing only the agent passed with a
	// clean verdict having never examined a web listener at all -- and a web
	// role started outside compose, unlabelled and published on 0.0.0.0, would
	// not appear in this loop to contradict it. "I did not find the thing I
	// exist to inspect" is an unverifiable state, not a clean one.
	if !sawWeb {
		return a.unverified(fmt.Sprintf(
			"no container for the %q service of the %q stack is in the daemon's listing, "+
				"so the listener that serves this page was never examined",
			a.selfService, a.selfStack))
	}

	return Exposure{OK: true, Bindings: bindings}
}

func (a *agent) unverified(reason string) Exposure {
	if a.allowUnverified {
		return Exposure{OK: true, Reason: reason + " (allowed by DASH_ALLOW_UNVERIFIED_EXPOSURE)"}
	}
	return Exposure{Reason: reason + ". Set DASH_ALLOW_UNVERIFIED_EXPOSURE=1 to act anyway"}
}

// exposureVerdict is exposure() for the action path, which has no container list
// to hand. One extra daemon round trip per mutating action is a price worth
// paying to check the premise at the moment it is relied on rather than at the
// moment the page was last rendered.
func (a *agent) exposureVerdict(ctx context.Context) Exposure {
	listing, err := a.docker.listing(ctx)
	return a.exposure(listing, err)
}

// stackNames asks bin/homelab which stacks it will accept.
//
// It used to scan the checkout for docker-compose.yml instead, and that was a
// bug: the CLI gates every command on its own STACKS list, so a directory could
// have a compose file, appear here, and then have every button fail with
// "unknown stack". Two answers to one question, and the dashboard was drawing
// buttons from the wrong one.
//
// Asking is slower than a readdir by about a bash startup, on a call made once
// per page load. Worth it to have a single list: adding a stack is one edit to
// STACKS, and this follows automatically.
//
// A failure here is deliberately NOT softened into an empty list that renders as
// "no stacks". If the CLI cannot be run, every button was going to fail anyway,
// and saying so is the useful answer.
func (a *agent) stackNames() ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, filepath.Join(a.repoDir, "bin", "homelab"), "stacks")
	cmd.Dir = a.repoDir
	cmd.Env = a.childEnv()

	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("cannot list stacks: %w", err)
	}

	var names []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		// Skip anything that is not a plain name rather than trusting the
		// output wholesale: this list decides what reaches exec.
		if line == "" || !nameRe.MatchString(line) {
			continue
		}
		names = append(names, line)
	}
	sort.Strings(names)
	return names, nil
}

// envValue reads one key out of a .env without sourcing it.
//
// Never returns anything but the requested key's value, and the only key any
// caller asks for is IMAGE. This file also holds MCP_TOKEN and TS_AUTHKEY, so
// "read the whole file into a map and hand it to the template" is a shape worth
// not having available at all.
func envValue(path, key string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != key {
			continue
		}
		return strings.Trim(strings.TrimSpace(v), `"'`)
	}
	return ""
}

// --- actions ----------------------------------------------------------------

func (a *agent) handleAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req ActionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	res, status := a.run(r.Context(), req)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(res)
}

// validate is the gate. It is a separate function from run so the tests can
// hammer it directly with everything a browser could send.
func (a *agent) validate(ctx context.Context, req ActionRequest) (actionSpec, error) {
	spec, ok := actionSpecs[req.Action]
	if !ok {
		return spec, fmt.Errorf("unknown action %q", req.Action)
	}

	// Commit is accepted by exactly one verb and required by it. Checked before
	// anything else, so no verb can be handed a ref it was never built to take.
	if spec.takesCommit {
		if !commitRe.MatchString(req.Commit) {
			return spec, fmt.Errorf("%s needs the full 40-character commit the preview showed", req.Action)
		}
	} else if req.Commit != "" {
		return spec, fmt.Errorf("%s does not take a commit", req.Action)
	}

	if spec.repoWide {
		if req.Stack != "" || req.Service != "" {
			return spec, fmt.Errorf("%s acts on the checkout, not on a stack", req.Action)
		}
		if spec.updaterPath != "" && a.updater == nil {
			return spec, errors.New("the updater is not configured: set DASH_UPDATER_URL and DASH_UPDATER_TOKEN, see dashboard/README.md#updating-the-checkout")
		}
		if ex := a.exposureVerdict(ctx); !ex.OK {
			return spec, fmt.Errorf("refusing %s: %s", req.Action, ex.Reason)
		}
		return spec, nil
	}

	if !nameRe.MatchString(req.Stack) {
		return spec, fmt.Errorf("invalid stack name %q", req.Stack)
	}

	names, err := a.stackNames()
	if err != nil {
		return spec, err
	}
	known := false
	for _, n := range names {
		if n == req.Stack {
			known = true
			break
		}
	}
	if !known {
		return spec, fmt.Errorf("bin/homelab does not know a stack called %q", req.Stack)
	}

	if spec.onlyStack != "" && spec.onlyStack != req.Stack {
		return spec, fmt.Errorf("%s is not available for %s", req.Action, req.Stack)
	}

	// The dashboard does not manage the dashboard. A deploy of this stack
	// recreates the very container running the deploy, so the command is killed
	// partway through and the result is unknowable -- did it pull? did it
	// recreate the agent but not the web? Rather than special-case a
	// self-restart that cannot report its own outcome, the verb is simply not
	// available for this stack. Deploy the dashboard over SSH, like everything
	// else in this repo was deployed before it existed.
	if spec.mutating && req.Stack == a.selfStack {
		return spec, fmt.Errorf("%s manages the other stacks, not itself: run `homelab %s %s` over SSH",
			a.selfStack, req.Action, req.Stack)
	}

	// The gate that makes the header in auth.go a credential. Checked here, in
	// the agent, rather than in the web role -- the web role can be lied to
	// about its own reachability, and this process can ask the daemon.
	//
	// It covers sensitive actions as well as mutating ones, because the reason
	// `logs obsidian-vault <agent>` needs authentication at all is that it
	// returns what that agent has been doing -- vault content from vault-claude,
	// fetched web content from vault-research -- and unverifiable authentication
	// is not authentication.
	if spec.mutating || spec.sensitive {
		if ex := a.exposureVerdict(ctx); !ex.OK {
			return spec, fmt.Errorf("refusing %s: %s", req.Action, ex.Reason)
		}
	}

	if req.Service != "" {
		if !spec.allowService {
			return spec, fmt.Errorf("%s does not take a service", req.Action)
		}
		if !nameRe.MatchString(req.Service) {
			return spec, fmt.Errorf("invalid service name %q", req.Service)
		}
		if !a.serviceExists(req.Stack, req.Service) {
			return spec, fmt.Errorf("no service %q running in %s", req.Service, req.Stack)
		}
	}

	return spec, nil
}

// serviceExists checks the name against the compose labels of containers that
// actually exist, rather than parsing docker-compose.yml.
//
// That means a service which has never been created cannot be targeted
// individually -- deploy the stack instead. Accepted deliberately: it keeps a
// YAML parser out of the process holding the Docker socket, and the failure mode
// is a missing button, not a wrong one.
func (a *agent) serviceExists(stack, service string) bool {
	containers, err := a.docker.containers(context.Background())
	if err != nil {
		return false
	}
	for _, c := range containers {
		if c.Stack == stack && c.Service == service {
			return true
		}
	}
	return false
}

// childEnv is the environment every bin/homelab invocation gets.
//
// Deliberately tiny. The CLI needs docker on PATH and nothing else; inheriting
// this process's environment would hand every child DASH_AGENT_TOKEN for no
// reason, which TestChildEnvironmentDoesNotLeakTheToken asserts against.
//
// NO_COLOR and TERM=dumb: bin/homelab drops ANSI when stdout is not a terminal,
// but it is cheaper to state it than to depend on it, and the output goes
// straight into an HTML page.
func (a *agent) childEnv() []string {
	return []string{
		"PATH=" + envOr("HOMELAB_PATH", "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"),
		"HOME=/tmp",
		"NO_COLOR=1",
		"TERM=dumb",
		"DOCKER_HOST=" + envOr("DOCKER_HOST", "unix:///var/run/docker.sock"),
	}
}

func (a *agent) run(ctx context.Context, req ActionRequest) (ActionResult, int) {
	res := ActionResult{Action: req.Action, Stack: req.Stack, Service: req.Service}

	spec, err := a.validate(ctx, req)
	if err != nil {
		res.Err = err.Error()
		res.ExitCode = -1
		return res, http.StatusBadRequest
	}

	if spec.mutating {
		if !a.mu.TryLock() {
			res.Err = fmt.Sprintf("busy: %s is still running", a.loadBusy())
			res.ExitCode = -1
			return res, http.StatusConflict
		}
		a.setBusy(strings.TrimSpace(fmt.Sprintf("%s %s", req.Action, req.Stack)))
		defer func() {
			a.setBusy("")
			a.mu.Unlock()
		}()
	} else {
		// Reads run concurrently with each other and with a mutation, which is
		// what makes "watch the logs during a deploy" work. Bounded, though:
		// see the note on the reads field.
		select {
		case a.reads <- struct{}{}:
			defer func() { <-a.reads }()
		default:
			res.Err = "too many commands running at once, try again in a moment"
			res.ExitCode = -1
			return res, http.StatusTooManyRequests
		}
	}

	// DETACH A MUTATION FROM THE CALLER.
	//
	// ctx arrives from the HTTP request, and net/http cancels it the moment the
	// client connection goes away. Left attached it reaches exec.CommandContext
	// below, so closing the browser tab -- or a phone locking and dropping the
	// connection -- SIGKILLs `docker compose` partway through a pull or a
	// recreate. That is exactly the outcome ActionDeploy's long timeout exists
	// to avoid, and a half-finished deploy is worse than a slow one.
	//
	// So a mutation is bounded by its own timeout and nothing else. A read stays
	// attached: nobody is harmed by cancelling a `logs` nobody is waiting for.
	if spec.mutating {
		ctx = context.WithoutCancel(ctx)
	}

	ctx, cancel := context.WithTimeout(ctx, spec.timeout)
	defer cancel()

	if spec.updaterPath != "" {
		return a.runUpdater(ctx, spec, req, res)
	}

	argv := spec.args(req.Stack, req.Service)
	start := time.Now()

	cmd := exec.CommandContext(ctx, filepath.Join(a.repoDir, "bin", "homelab"), argv...)
	cmd.Dir = a.repoDir
	cmd.Env = a.childEnv()
	// Stdin is deliberately left as the zero value: os/exec gives a nil Stdin
	// the null device, so a script that ever tries to prompt reads EOF and fails
	// immediately instead of blocking. Do not "fix" this by wiring os.Stdin --
	// there is no terminal on the other end of an HTTP request.

	out, err := cmd.CombinedOutput()
	res.Duration = time.Since(start)
	res.Output = string(out)

	// err first. A command that ran to completion is a success even if the
	// context expired immediately afterwards -- checking ctx.Err() ahead of err
	// reported a finished deploy as a timeout, with its own successful output
	// printed underneath the failure line.
	//
	// And a cancelled context is not a timeout: with the detach above only a
	// read can be cancelled, but reporting "timed out after 60s" three seconds
	// in sends you looking at the wrong thing entirely.
	switch {
	case err == nil:
		// Ran, exited 0.
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		res.ExitCode = -1
		res.Err = fmt.Sprintf("timed out after %s", spec.timeout)
	case errors.Is(ctx.Err(), context.Canceled):
		res.ExitCode = -1
		res.Err = "cancelled before it finished"
	default:
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			res.ExitCode = ee.ExitCode()
			res.Err = fmt.Sprintf("exited %d", ee.ExitCode())
		} else {
			res.ExitCode = -1
			res.Err = err.Error()
		}
	}

	log.Printf("action=%s stack=%s service=%s exit=%d took=%s",
		req.Action, req.Stack, req.Service, res.ExitCode, res.Duration.Round(time.Millisecond))

	return res, http.StatusOK
}

// runUpdater sends one update verb to the updater role and folds its answer
// into the same ActionResult shape every other verb returns. Called with the
// lock or read slot already held and the timeout already applied.
func (a *agent) runUpdater(ctx context.Context, spec actionSpec, req ActionRequest, res ActionResult) (ActionResult, int) {
	start := time.Now()
	out, err := a.updater.Do(ctx, spec.updaterPath, req.Commit)
	res.Duration = time.Since(start)
	switch {
	case err != nil:
		res.ExitCode = -1
		res.Err = err.Error()
	case out.Err != "":
		res.ExitCode = 1
		res.Err = out.Err
	}
	if err == nil {
		res.Update = &out
		res.Output = out.Text()
	}
	log.Printf("action=%s commit=%s status=%s exit=%d took=%s",
		req.Action, req.Commit, res.Update.statusOrEmpty(), res.ExitCode, res.Duration.Round(time.Millisecond))
	return res, http.StatusOK
}
