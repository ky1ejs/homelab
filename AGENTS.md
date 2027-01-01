# AGENTS.md

Instructions for agents working in this repository.

Settled choices that hold across the repo are records in
[`docs/decisions/`](docs/decisions/README.md): read its index and open the
records your change touches.

## Every code change must carry its documentation with it

Before finishing any change to code or configuration, **check what documentation
that change has just made wrong** and update it in the same commit. Stale docs
here are not cosmetic: this repo's prose is load-bearing operational knowledge,
and a runbook that no longer matches the scripts is discovered during a restore.

Treat this as part of the change, not a follow-up. A change is not complete while
a document still describes the old behaviour.

### Look in both places

**Markdown files** — the obvious half:

| File | Carries |
|---|---|
| `README.md` (root) | The landing page: what the homelab is, what each stack is for, and where every other document lives. Deliberately short, and deliberately silent on deploy state — see DECISIONS.md. Operational detail belongs in `docs/`, not here |
| `docs/system-diagram.md` | The one-page map of both hosts, every stack, the ways in and the outside services: a PNG that `docs/system-diagram/build.py` generates. See [Keep the system diagram current](#keep-the-system-diagram-current) |
| `docs/host.md` | The NAS itself: Tailscale, the QPKG upgrade chore, the `PATH`, login-profile and volume traps. Every line was checked against the host — correct it only against the host |
| `docs/shared-contract.md` | The rules every stack honours. Cited by name from `vault-mcp/vault.go`, `vault-mcp/stamp.go`, `obsidian-vault/scripts/hook-stamp.sh` and `bin/homelab`, so a row and its implementations change together |
| `docs/operating.md` | `bin/homelab`'s command set, `homelab autorun` and what it leaves untested, and the initial clone onto a NAS with no host `git` |
| `docs/mac-studio.md` | The Mac Studio: what `mac/` sets and leaves out, the day-one runbook, its network and FileVault. Correct it only against the host, the same rule as `docs/host.md` |
| `docs/unifi.md` | The UniFi gateway: networks, zones, hand-made policies, and the read-first loop for changing them through the API. Correct it only against the gateway. Its policy table and `docs/mac-studio.md`'s The network section describe the same rules, so a policy change is a change to both |
| `dotfiles/profile.sh` | Login-shell setup that `homelab install` sources from the NAS profile: `PATH`, `hl`, `homelab cd`. POSIX sh, for busybox `ash` |
| `docs/macos-signing.md` | Developer ID signing and notarization for macOS apps from the laptop: the two steps left on Apple's websites, the commands, the `release` environment's secrets, which `mac/macos-signing/release.yml` reads by name |
| `docs/ci.md` | The per-stack workflows and what each publishes. A new workflow or a new published image belongs in its table |
| `docs/decisions/` | Settled choices that hold across the repo, one numbered record each, listed in its `README.md`. A changed decision is a new record that supersedes the old |
| `api/README.md` | The API schemas, which side serves and calls each, how `api/generate` makes their code and how a breaking change is passed |
| `obsidian-vault/README.md` | Operating runbook — numbered setup steps, restore procedure, service table |
| `obsidian-vault/ARCHITECTURE.md` | Mermaid diagrams, component tables, data flow |
| `obsidian-vault/DECISIONS.md` | *Why* each choice was made, including rejected alternatives |
| `obsidian-vault/.env.example` | Every tunable, with the reasoning for its default |
| `obsidian-vault/research-CLAUDE.md` | The research agent's standing instructions, installed into the scratch volume |
| `vault-mcp/README.md` | MCP server behaviour, auth flow, tool surface |
| `gmail-mcp/README.md` | Gmail connector: tools, the send-as rule, auth, the `-login` flow |
| `fly-mcp/README.md` | Fly connector: tools, bounds, the read-only token check, setup, what is not tested |
| `fly-mcp/.env.example` | The Fly token, the app allowlist and the OAuth pins |
| `agent-runs/README.md` | Agent run records: the bucket and its two tokens, the key, hooking the exporter in on each runner, backfill, which copy of a session counts, the tables, what is not tested |
| `agent-runs/.env.example` | The data and identity paths, the bucket and its read-only token, the pull interval |
| `mailer/README.md` | Mailer: the reply contract callers depend on (an unknown outcome is a closed connection, never a guess), its trust boundary, the one Google client, adding a sender |
| `mailer/.env.example` | The mailer's account, recipient list, Google client and send limits. A new sender's From must be `MAILER_ACCOUNT` and its recipients on `MAILER_ALLOW_TO` |
| `daily-brief/README.md` | Daily brief: the five containers and their trust boundary table, the setup steps, what is not tested |
| `daily-brief/.env.example` | Every daily-brief tunable. Like monitoring's, its compose file names each variable per service, and the writer's service must never be given a publisher one |
| `daily-brief/agent-instructions.md` | The writing agent's standing instructions, shipped in the image. Its JSON schema and rules must match the validator in `daily-brief/issue.go` |
| `pillar/README.md` | Pillar's service on the NAS: how a merge reaches it, the deploy agent's decisions and emails, the secrets, the tailnet policy lines for `tag:pillar`, rolling back by hand, the trust boundary. Its decision tables match `decide()`, `deploy()` and `rollBack()` in `pillar/agent.go` |
| `pillar/.env.example` | Every pillar tunable and where its value comes from. Its compose file names each variable per container: the agent's GitHub tokens never reach the service, the service's Google client never reaches the agent |
| `dashboard/README.md` | Dashboard design, its trust boundary, and what it deliberately cannot do |
| `monitoring/README.md` | Monitoring stack: the setup steps, the report's thresholds table, the socket proxy's verified allowlist |
| `monitoring/.env.example` | Every monitoring tunable. Note that its compose file names each variable per service, so a new one does nothing until a service names it |

**Comments in code** — the half that gets missed. In this repo, script and Go
header comments carry the rationale, not just the mechanics:

- `obsidian-vault/scripts/*.sh` — header blocks explain why the approach was
  chosen over the alternative, and inline comments guard specific traps.
  `scratch-sweep.sh` is the only script here that deletes anything, so its
  guards are documented individually rather than as a group
- `obsidian-vault/vault-{claude,research}-settings.json` — the `_comment` array
  at the top of each is the real documentation for that agent's tool policy, and
  the two are deliberately asymmetric: one denies the web and reads the vault,
  the other has the web and cannot see the vault. A change that makes them look
  more alike is almost certainly wrong in one of them
- `vault-mcp/*.go`, `gmail-mcp/*.go`, `fly-mcp/*.go`, `dashboard/*.go` — same convention.
  `fly-mcp/oauth.go` is `mac/diag-mcp/oauth.go`'s, so a fix to one is a
  fix to both, as for gmail-mcp's. In `dashboard/` the
  tests are part of the documentation too: `agent_test.go` states, in executable
  form, exactly what the socket-holding process will refuse
- `agent-runs/*.go` and `agent-runs/export/agent-run-export` — same convention.
  The exporter and `archive.go` share one archive format, and
  `export/test.sh` checks them against each other when `AGENT_RUNS_BIN` is
  set, so a change to either is a change to both. Derive must never write
  transcript text, a prompt or a tool's input or output into `tables/`: the
  raw archives stay the only copy, encrypted. `views.sql`'s column lists are
  `derive.go`'s row types
- `daily-brief/agent-settings.json` — its `_comment` is the documentation for
  the writing agent's tool policy, as the vault agents' are. `scripts/write.sh`
  passes it with `--restricted` and deletes planted instruction files around
  every session; `test/test-write.sh` checks both, so a change to the flags or
  the deletions is a change to the test. The writer must never mount `/state`,
  `/podcast` or `/audio`: `write.sh` refuses to start if it does, and the
  README's trust boundary table says why
- `daily-brief/records.go` — why a day's small records may only go after
  its issue: they are also what stops a second email, upload or render. A
  new per-day file in any of the four volumes needs deleting under
  `RECORD_RETENTION_DAYS` by the job that owns it, only once that day's issue
  is gone, with a test that runs days forward and checks nothing is redone
- `daily-brief/issue.go` — the validator both the writer and the publisher
  run. A rule added here is a rule `agent-instructions.md` must state, or the
  agent learns it only from a refused draft
- `mailer/*.go` — its replies are a contract: `250` sent, `451` certainly
  not sent, `550`/`552` refused, and a closed connection with no reply when
  Gmail's answer was lost. `daily-brief/mailer.go` maps those onto sent, retry
  and never-resend, so a change to when the mailer replies is a change to both,
  and to `mailer/README.md`'s reply table. A new sender is a container on
  one of the mailer's internal networks, never a new credential
- `monitoring/hosts.go` — each machine's threshold constants and advice are
  the report's judgement, and `monitoring/README.md` repeats them in tables
  (the NAS's, then the mac studio's). Change one, change both.
  `monitoring/alerts.json` must match their ACT lines too, per host, and
  `alerts_test.go` enforces that one. The email's wording lives in
  `evaluate()` in `report.go`, the per-host sentences in `hosts.go`, and its
  layout in `render.go` and `report.html`; all
  are pinned by the sample emails in `monitoring/testdata/`, which
  `go test -run TestSamples -update` rewrites. `monitoring/beszel.go`'s struct tags and
  `monitoring/setup.go`'s endpoints are Beszel's internals at the pinned
  version, so a Beszel upgrade in `monitoring/docker-compose.yml` is a change
  to both
- `monitoring/docker-compose.yml` — the socket proxy's `-allowGET` regex is the
  security boundary for the third-party agent, and the verified table in
  `monitoring/README.md` is its evidence. `monitoring/scripts/e2e.sh` asserts
  every row of that table in CI, so a change to the regex or to the table is
  a change to the script too
- `mac/hosts/mac-studio.nix` — its header lists what the Mac's config deliberately
  leaves out, and the "Left out, on purpose" table in `docs/mac-studio.md` says the
  same with reasons. Setting one of those (FileVault, auto-login, an Apple
  Account) is a decision recorded in both, not a one-line addition. GUI apps
  are Homebrew casks, never `environment.systemPackages` entries: nix-darwin
  puts those in `/Applications/Nix Apps`, and its check of that folder then
  stops every apply over SSH
- `mac/console-heartbeat` — the one heartbeat that runs as root, outside
  worker's session, so it still reports when worker is logged out. It pings
  a Healthchecks.io check of its own: pinging the host check from root would
  hide that check's silence. Root hands its ping URL to curl, so the URL
  lives in a root-only file and the script refuses one anyone else can
  write; keep both. The URL goes to curl on standard input (`-K -`), never
  as an argument, which `ps` shows to every user, so the script refuses one
  holding a quote or a backslash; `mac/test-console-heartbeat`'s curl
  stand-in fails when a URL is in argv. `hl status` parses its log line (`status_heartbeats()`),
  so a format change is a change there and to `mac/cli/test-homelab`. CI
  runs `mac/test-console-heartbeat`, under bash 3.2 too, and the script goes
  in `check-mac.yml`'s two lists
- `mac/apply` — like `bin/homelab`, its usage block is printed with
  `sed -n '3,9p'`, so a new argument means moving that range too. The
  activation script runs with an empty environment, so apply passes it
  settings through a root-only file in `/var/run`, not variables. It
  reads `--pull` in a first pass, pulls, and runs the pulled copy of itself
  with the other arguments before it checks them, so only that copy's parser
  needs to know a new one; `mac/test-apply` checks this. `hl apply`
  (`mac/cli/homelab`) adds `--pull` unless given `--no-pull`
- On the Mac Studio, use iPhone 18 Pro across projects for iOS development,
  tests and screenshots unless the user explicitly requests another device.
  Keep `mac/ios-runtimes`, `mac/test-ios-runtimes`, the models
  `mac/ci/image-setup` keeps in the CI image, both shared instruction
  files in `mac/claude/` and the runbook in sync when changing this default.
- `mac/bootstrap` — day one fetches it from `main` by URL, so a merge
  changes what a fresh Mac runs. It runs under macOS's `/bin/bash` 3.2,
  before Nix or Homebrew exist, and every part must be safe to repeat when
  already done, because the runbook says to run it again after a failure
- `mac/claude/` — the `worker` user's Remote Control servers, heartbeat and
  sign-in scripts. The heartbeat's `send_ping` gives each ping URL to curl on
  standard input (`-K -`), never as an argument, which `ps` shows to every
  user, and `read_url` refuses a URL holding a quote or a backslash;
  `mac/claude/test-claude`'s curl stand-in fails when a URL is in argv. nix-darwin installs launchd agents only for kylejs, so its
  activation script installs worker's itself. Its scripts run under macOS's
  `/bin/bash` 3.2, and a new one goes in `check-mac.yml`'s shellcheck and
  executable-bit lists. Servers are only for repos with an iOS app. No Bash
  sandbox: it blocks CoreSimulator, which Cut needs. No worker GitHub token
  with write access may reach this repo or kylejs-macOS-bootstrap, which the
  Studio and the NAS deploy as root. How `github-token` picks a repo's token
  is described in its header, `docs/mac-studio.md` and `worker-CLAUDE.md`'s
  "GitHub"; a change to one is a change to all three. The same holds for
  how sessions get the tool versions a repo pins with mise: `default.nix`,
  `docs/mac-studio.md`'s "Tool versions a repo pins", `worker-CLAUDE.md`'s
  "Tool versions" and `any-AGENTS.md`, and for Xcode's MCP tools:
  `xcode-plugin/`, `default.nix`'s `xcodePlugin`, its Xcode deny rules and
  autoMode,
  `docs/mac-studio.md`'s and `worker-CLAUDE.md`'s "Xcode's tools" and
  `any-AGENTS.md`. CI runs
  `mac/claude/test-github-token`, and `mac/claude/test-worker-tmux`, which
  types mouse events at worker-shell's tmux settings. `default.nix`'s
  `disabledAppleAgents`, the Apple agents the apply disables in worker's
  session, and `heartbeat`'s `watched_apple_agents`, which it checks, are
  one list; change both. `adminDisabledAppleAgents` is the same for kylejs's
  session, which the heartbeat doesn't check. A finding there that lasts until someone acts goes
  through `report_lasting`, with text that stays the same from run to run: a
  changed line counts as new and pings `/fail` again
- `mac/codex/` — Codex's Remote Control server for `worker`, beside Claude's.
  `requirements.toml`'s sandbox lists what may be read, and never what may
  not: a deny entry there stops Codex running anything outside the sandbox.
  Never add worker's home, `~/.config` or `~/.codex` whole to it. The
  reviewer's policy there and `homelab.rules` carry the same limits as
  `mac/claude/default.nix`'s `sessionSettings`; a change to one is a change
  to the other. Put no "allow" in the rules: it skips the sandbox and the
  reviewer for any file of that name, one a chat wrote included. Let the
  sandbox write nothing another session trusts, such as Go's build cache.
  Codex skips a rules file that is a link without saying so, which is why
  `default.nix` links the folder, and on macOS starts no chat in a folder
  reached through a link. `chat-AGENTS.md` goes before
  `mac/claude/worker-CLAUDE.md` in every chat's guidance, so a change to the
  shared file has to hold for Codex too, or be put right in the first. Its
  chats' folders are `~/code/codex/DATE/NAME`, or `~/Documents/Codex/DATE/NAME`
  if a phone puts them there. `sweep-sessions`, `session-cleanup` and
  `mac-usage`'s session IDs know both; `heartbeat`'s mise check and
  `diskscan.py` know only the first, to keep them out of `~/Documents`, where
  macOS can hold them up with a prompt. What runs outside the sandbox treats
  a chat's folder, `/tmp` and Codex's `$TMPDIR` as hostile: it runs no file
  from there and no git, whose config can name commands, reads no names from
  there by the line, and never checks a file there and then reads it again. The server
  listens on a socket file only: never give it a port. `test-codex` runs the
  pinned Codex, on a macOS runner in CI, where its sandbox is the Studio's
  kind: Linux passes what macOS refuses
- `mac/ci/` — the Studio's shared CI, Cut's iOS jobs and any repository
  onboarded since: worker's runner slots, the VM image script, the CI
  heartbeat and the workflow template consumers copy. Its agents go in `homelab.worker.agents`, which
  `mac/claude`'s activation script installs. A slot's restart drains it
  first through `homelab.worker.drain` (`mac/ci/drain`): a change to the
  runner must keep writing its phase file, or applies wait out their
  timeout. The slot count stays at 2 or
  below: Apple's licence allows two macOS VMs at once. A VM reaches only the
  internet, through Softnet's default; never add `--net-softnet-allow` for a
  private range, which would let a pull request's code reach the LAN or the
  tailnet. Its scripts go in `check-mac.yml`'s two lists, like `mac/claude`'s.
  Each run that took a job appends one line to `~/Library/Caches/ci/usage.jsonl`
  (repository, slot, two timestamps, two durations, and the job's result as
  one of five fixed words, nothing else), which
  `mac/usage`'s `parse_ci_records` reads for `hl ci usage`: a change to its
  fields is a change to the parser, `test-runner` and `docs/mac-studio.md`'s
  "Usage and cost".
  CI runs `mac/ci/test-runner`, under bash 3.2 too, which runs the runner
  unchanged against stand-ins and records what one slot's run does: its
  key holder requests (it makes no GitHub call), its tart calls in order,
  the cache copies and the cleanup.
  A change to what the runner calls or when is a change to that test.
  A run serves only the entry its scheduler assignment names, after
  waiting in phase `idle`, which `mac/ci/drain` counts safe to restart
  (`mac/ci/test-drain`); no slot's environment carries one entry's values,
  and `test-config` checks an entry sorting before `cut` leaves the slots'
  agents alone. A taken assignment file that is not one is moved aside,
  never read twice.
  At either scope it never reads a key, mints a token or calls GitHub's
  API, and asks the key holder (`CI_KEY_HOLDER`, in every slot's
  environment) only for the three runner requests of
  `mac/ci/DESIGN.md` section 1: `jitconfig` and `delete`, answered as decision
  HOMELAB-D8 settled: the runner's ID and its config, and nothing else; a
  delete unless busy, answered deleted, busy or gone; and `default-push`,
  for a public entry's caches. It takes nothing but deleted or gone for removed. Each request runs in its
  own process group with a limit, 90 seconds or 12 in cleanup: the runner
  sends the group TERM, then KILL, kills what it left once it ends, reads
  at most 64 KB of its answer, and gives up on an answer still held open a
  second later, so it never waits on a process it can't signal. At
  either scope, cleanup's waits must add up to under launchd's
  60-second `ExitTimeOut`; `remove_runner` tallies them and
  `test-runner` checks the exit path at both scopes, so a new wait there
  changes both. The runner reads nothing under `~/.config/ci/`, and no
  entry names an App: there is one, `ci-der`, and `repositories.nix`
  refuses an entry's `app` with a message naming Orca HOMELAB-D9;
  `test-runner`'s record of a Cut run shows the
  key holder's requests and no GitHub call, and `test-config` that no
  slot or heartbeat names a path there.
  The key holder (`mac/ci/key-holder`, installed by `key-holder.nix`) runs
  as its own hidden user, `_cikeys`, through one sudo rule, and holds the
  CI App's key in a folder worker can't enter. It is installed whenever
  the config has an entry, so always on the Studio, and the apply that
  first installs it creates a user, so it must come from a desktop
  session; turning it off is refused while the config has an entry. It
  answers the requests of `mac/ci/DESIGN.md`
  section 1's interface that are built, for its allowlist (every entry,
  with its scope and group, never this repo or kylejs-macOS-bootstrap),
  and refuses everything else: `jitconfig` and `delete` at either scope,
  an organisation's config in the runner group whose ID it looks up itself
  by the entry's group name, refused when the organisation has none of
  that name, and the reads `runs`, `jobs`, `fork-approval`, `permission`,
  `member` and `runners` at either, and `default-push`, which answers one
  word about a runner's job. A read prints only the fields the
  scheduler's `GitHub` interface returns for it, built by jq from named
  fields, and `runners` only this Studio's runners. A read's token has
  only the read permissions its endpoint needs, never a write, narrowed to
  the one repository, or to none for an organisation's `member` and
  `runners`, and is cached in the key's folder under the key's rule, one
  file per repository or organisation and permission set; `jitconfig` and
  `delete` mint their own write token every time, Administration: write
  for the repository or organisation Self-hosted runners: write and no
  repository, and never use a cached one. No answer or log line carries a
  token or any path in its key folder, the folder's own included, and each
  failure, a read of its own files included, says in words what is wrong.
  Its GitHub host, its curl, jq and openssl and
  its key folder and allowlist are fixed lines, never read from the
  environment or the request. It unsets every variable the caller exported
  before anything else, and its header names what each tool it runs reads
  by default and how that is shut out, so a new tool there is a new line
  in that list; its sudo rule keeps no variable either.
  `mac/ci/test-key-holder`, under bash 3.2 too, checks each fixed line,
  rewrites exactly the ones that are paths and fails if one changes, tests
  each refusal, counts token mints across requests, runs reads in parallel
  against one cache, and runs every case with a hostile HOME (a `.jq`, a
  `.curlrc`), PATH, proxies and openssl config. A new request is a new set
  of those cases, and a new token permission set a new cache file name.
  The answers it checks, the scheduler's reads' and the delete's, are the files in
  `mac/ci/testdata/key-holder/`, which the scheduler's `keyholder_test.go`
  parses too, so a change to what the key holder prints is a change to
  those files and to the scheduler's parser, `mac/ci/scheduler/keyholder.go`.
  `mac/ci/heartbeat` is what sends Cut's jobs to GitHub's runners when the
  Studio can't serve them: it fails the *Mac CI* check on the scheduler's
  `scheduler.health` (missing, an old pass, Cut not polled for 10
  minutes, or Cut wanting a runner for 10 minutes while a slot idles) and
  on Cut's image, by the rules in DESIGN.md section 7. It checks no App's
  files: nothing reads them since HOMELAB-30. The same rules, for every entry, fail the scheduler's own
  check, *Mac CI scheduler*, pinged only while the scheduler's agent is
  installed, from `~/.config/ci/scheduler-ping-url`; a missing URL file
  is a logged note. It is an email alert: no workflow reads it, and only
  Cut's reads *Mac CI* (DESIGN.md, D10). Neither ping URL goes on curl's command line: `ping()`
  hands it to curl on standard input. A change to that file's lines
  (`mac/ci/scheduler/health.go`) is a change to the heartbeat, to
  `mac/ci/test-heartbeat`, which runs under bash 3.2 too, and to `hl ci`.
  The scheduler check also fails on the queue (DESIGN.md, D11): an
  entry's oldest queued job in `scheduler.queue` waiting over 30 minutes,
  or 8 or more queued, its part clearing only at 20 minutes and 5 or
  fewer, lines `docs/mac-studio.md`'s "The queue lines",
  `monitoring/README.md`'s mac studio table and `dashboard/overview.go`'s
  navigation flag repeat. Its `queue-alert`
  file in `CI_STATE` is the heartbeat's only state. The queue never moves
  *Mac CI*: a long queue must not send Cut to GitHub's runners.
  Its two log lines a run are what `hl status` reads.
  An entry's caches are `swiftpm-<entry>-<slot>` and
  `compilation-<entry>-<slot>`, so an entry's name is a
  plain name in `repositories.nix` and the runner both (`test-config` and
  `test-runner` have a case per bad name). A public entry's are in
  `store-<entry>`: its jobs get a read-only copy, and `save_public` in the
  runner writes the store only after the key holder's `default-push`
  answers `yes`. Never give a public entry's VM a writable share, or read
  anything the VM said to decide what is saved (DESIGN.md section 10, D13).
  The images are profiles in `mac/ci/settings.nix`, each with its own
  Xcode; `build-image <profile>` builds one and keeps the image it replaces
  as `-prev`. `mac/ci/test-build-image`, under bash 3.2 too, runs
  `image-setup` for Cut's `ios` profile against stand-ins and compares its
  commands with `mac/ci/testdata/image-setup-ios.log`: a change to what
  Cut's image gets, a tool version included, changes that file in the same
  commit. A tool `image-setup` adds
  goes in `mac/ci/repositories.nix`'s `profileTools` too. Its `simslim`
  tool runs the host's watch agent in the VMs, from `mac/simslim`'s
  `release.nix` and `settings.nix`: `docs/mac-studio.md`'s "Slim simulators
  in CI" and DESIGN.md section 9 describe it. The slots' JSON
  file (`CI_REPOSITORIES`) is named in their plists, so it holds only what a
  slot reads; a build-only setting, such as a profile's Xcode, goes in the
  builders' file (`CI_BUILD_CONFIG`), or every Xcode bump restarts both
  slots. `test-config` checks both files' contents and fails when a
  build-only edit moves the slots' file. The slots' file carries
  `allowRepositoryScope`, true on main since Pillar's entry (Orca
  HOMELAB-D18 option B), which the scheduler checks a
  repository-scope entry against as the assertions do; setting it true
  onboards nothing, and `ky1ejs/homelab` and kylejs-macOS-bootstrap stay
  refused whatever it says, by the assertions, the allowlist, the key
  holder and the scheduler each.
  `mac/ci/workflow-template.yml` is the workflow a repository copies to
  use the Studio, and `docs/mac-studio.md`'s "Workflow template" and
  "Trust model" describe its runner choice: only the four events DESIGN.md
  section 6 trusts, no fork and no bot reach the Studio's label, whatever
  the override says. It reads no health check, only Cut's workflow does
  (DESIGN.md, D10), and needs no secret and no write token; keep all
  three so. `mac/ci/test-workflow-template` runs its script as written
  with stand-ins that record any network call, so a change to a rule is a
  change to that test and to those sections. `check-mac` runs that test
  and actionlint on the template, and its shellcheck and executable-bit
  lists name the test. `test-config.nix`'s cases start from
  Cut alone, so onboarding a repository changes only the testdata files
  and `config_test.go`'s `want`; its `example` entry is the one
  "Onboarding a repository" step 4 shows, and the two change together,
  as the template's `example-mac` label does with both.
  `mac/ci/DESIGN.md` is the design record for sharing the slots across
  repositories: registration, the scheduler, the config, image profiles,
  caches, the trust model, and section 11's removal of the switch, which
  makes rolling back a revert. A change that departs from one of
  its decisions changes the record in the same commit, and every GitHub
  claim in it keeps its docs link and read date
- `mac/ci/scheduler/` — the scheduler `mac/ci/DESIGN.md` section 7
  describes, as a Go package: polling, the demand count, the trust test and
  hold, fairness, backoff and its state file, with `files.go`, `vms.go`
  and `keyholder.go` its real slot files, VMs and GitHub, and
  `cmd/ci-scheduler` the program. `mac/ci/default.nix` builds it from
  `package.nix` and installs it as worker's agent
  `dev.kylejs.ci-scheduler`, the only way a slot gets a job: there is no
  switch (DESIGN.md section 11). It writes `scheduler.health` after every
  pass, which `mac/ci/heartbeat` and `hl ci` read, and `scheduler.queue`
  (`queue.go`), each entry's queued job count and oldest job's creation
  time, which `hl ci queue`, `mac/ci/heartbeat`'s queue lines and
  `mac/diag-mcp/mac-diag`'s `ci_queue` read, and `scheduler.running`
  (`running.go`), each slot's running job's repository, run ID, commit and
  pull request number, which `mac-diag`'s `ci_running` reads into the CI
  feed for the dashboard's links. A change to any of these files' lines is
  a change to their readers and to `test-homelab`'s, `test-heartbeat`'s or
  `test_mac_diag.py`'s fixtures. None may carry text copied from GitHub:
  a commit is 40 hex digits, and the rest are numbers and the config's
  names. It has no drain: a restart must keep every
  taken assignment and kill no job (`TestRestartOverRealFilesKillsNoJob`).
  The slot files it writes are `mac/ci/runner`'s, so a change to their
  names or fields is a change to both and to `mac/ci/test-runner`'s
  scheduler cases. It reaches GitHub only through the key holder
  (`keyholder.go`, the command `CI_KEY_HOLDER` names), one process per
  call, with arguments alone, nothing on stdin and `PATH` its only
  variable, each call under a time limit and its answer capped at 64 KB;
  it holds no App key and no token and reads nothing in `~/.config/ci`.
  The key holder's stderr goes to its log with paths and token-shaped
  words taken out, never into an error, since errors reach
  `scheduler.health`. Its parse of the answers is strict, and
  `keyholder_test.go` runs it on `mac/ci/testdata/key-holder/`, the
  answers `mac/ci/test-key-holder` checks the key holder prints, so a
  change to either side is a change to those files and both tests.
  `package.nix`'s `vendorHash` covers `go.sum`, so
  a `go.mod` change moves it; `check-mac`'s `nix-build` job builds it on
  Linux. Go 1.27 from `mac/flake.lock`, standard library
  only; `deadcode` is its one dependency, a pinned `tool` in `go.mod`,
  never linked in (D4). GitHub, the slots' files and the clock are
  interfaces with fakes in `fakes_test.go`, so no test reaches the network
  or sleeps. Each of its numbers (the backoffs, the interval, the 60-second
  untaken limit, the two-poll surplus, the cleanup ages) is the record's,
  so a change to one is a change to the record. An installation is the
  one App, always `ci-der` (`appName` in `config.go`), and an owner. Each
  installation's rate-limit wait is saved in its state file with the backoffs, so a
  restart sends nothing before the reset. `config.go` reads the
  repositories file `mac/ci/repositories.nix` writes, key for key, and
  `config_test.go` loads `mac/ci/testdata/repositories.json`, so a change
  to that file's shape is a change to `config.go`. It refuses a
  repository-scope entry unless that file's `allowRepositoryScope` is
  true. It never registers a runner
  or holds the App's key: deletions go through `Remover`, the key holder at
  either scope. CI runs gofmt,
  `go vet`, `go test -race` (and the tests again in three time zones,
  since runner names carry the Mac's local time), `deadcode -test` and a
  darwin/arm64 build on it in `check-mac`'s `go` job
- `mac/cli/` — `homelab` (`hl`) on the mac studio. It wraps the other
  modules' commands. `default.nix` fills its user names, paths, CI slots,
  drain minutes and the slots' JSON file (the scheduler agent's
  `CI_REPOSITORIES`) from the config. It copies a few facts by hand, each marked
  at its source: the 50 GB the runners stop at (`mac/ci`'s `minFreeGB`), the
  heartbeat's 150 GB and 8 GB swap (`mac/claude/heartbeat`), the heartbeats'
  5-minute interval, `mac/ci/heartbeat`'s scheduler limits (a pass older
  than 3 intervals and at least 300 seconds, a poll over 600, a want over
  600, in `ci_status()` and `ci_queue()`), and the root daemons and their
  `/var/log` names
  (`status_daemons()`, `ROOT_LOGS`). A change to one is a change here. A new command
  goes in its `usage()` heredoc, its `main()` and the command table in
  `docs/mac-studio.md`. `hl status` parses the files `mac/ci/runner`,
  `mac/ci/drain` and both heartbeats write, so a change to one of those
  formats is a change to `status_ci()` or `status_heartbeats()` and to
  `test-homelab`'s fixtures, which copy them. `hl ci` reads the
  scheduler's files too (`scheduler.health`, `scheduler.queue`, `assign-`/`assigned-<n>.json`,
  `hold-<owner>--<repo>`) and the slots' JSON file, so a change to any of
  those is a change to its `ci_*` functions and those fixtures. With no
  entry or no `scheduler.health` it says so and exits 0, and drain and
  resume still run `ci-drain`; a file jq cannot read is an error. Runs under
  macOS's `/bin/bash` 3.2, ASCII only, with jq from its placeholder
- `mac/usage/` — the usage collector and cost report. Python standard
  library only, because nothing installs packages for it. Its prices and the
  purchase are constants at the top of `mac-usage`, each with its source and
  the date it was read; update both together. It never stores command lines
  or transcript text, so a change that reads more needs a reason in its
  header. Run its tests with `python3 -m unittest discover -s mac/usage`
- `mac/diag-mcp/` — the diagnostics connector: `mac-diag`, root collectors
  (`run` every 5 minutes, `run-disk` for the slow disk scan) that write one
  JSON snapshot under a lock, and a Go MCP server, run as `_macdiag`, that
  reads it and serves fixed tools behind WorkOS sign-in through Funnel. The
  server runs no command and takes no path; a new question is a new field in
  the snapshot and a tool or key that serves it, never a tool that runs
  something. The collector reuses `mac/usage`'s samples rather than copying
  them, and its Cut database patterns copy `mac/claude/sweep-sessions`'s.
  `diskscan.py`, which it loads as a module, is the disk scan, and
  `ROUTINE.md` the standing instructions for the scheduled agent that turns
  the figures into a PR here. The one history the collector keeps of its
  own is `ci-history.jsonl` beside the snapshot, root's alone, a line of
  numbers and entry names a fast run, trimmed to 8 days; `get_ci`'s day
  and week figures come from it, and `ci-daily.json`, the same summed up
  by the Studio's own days and kept for 400, which the CI feed's history
  and the dashboard's graphs read. The scan's categories and ROUTINE.md's table
  are one list, and its tests fail when a category has no row. It names only
  folders whose names are not session or branch names, so a new category
  that lists children needs that check. Its `WORKTREE_REPOS` copies
  `mac/claude/default.nix`'s `repos` (a test compares them). Names in the
  snapshot pass a name filter. Root never follows a symlink into, or walks a
  folder in, what `_macdiag` or `worker` own. `oauth.go` is
  `gmail-mcp/oauth.go`'s, so a fix to one is a fix to both. `default.nix`
  fills every `"@name@"` placeholder in `mac-diag`, and a test checks the
  two lists match. Run its tests with
  `python3 -m unittest discover -s mac/diag-mcp`, and the server's with
  `go test -race ./...` from `mac/diag-mcp` under Go 1.27. Beside each
  snapshot it writes `mac/ci-feed`'s `feed.json`, cut to
  `api/ci-feed.yaml`'s schema; its tests check it writes
  `mac/ci-feed/testdata/feed.json` from their fixture, so a change to the
  feed's shape is a change to the schema, that file and both sides' tests
- `api/` — the schemas for the APIs between this repo's services, each
  with its server's and clients' code generated by `api/generate`
  (oapi-codegen, pinned in `api/tools/go.mod` with `oasdiff`). Change the
  schema first, then regenerate; never edit an `api.gen.go`. The generated
  code is standard library only: `api/oapi/imports.tmpl` drops
  oapi-codegen's runtime import and each module's `internal/oapiruntime`
  stands in, so a new oapi-codegen means comparing that template with its
  own. `check-api` fails when generated code is stale, and on a breaking
  change unless a person adds the `breaking-api` label; the two sides
  deploy apart, so add a field and remove the old one later
- `mac/ci-feed/` — the CI feed's server, which the NAS dashboard pulls
  from as the Beszel hub pulls `mac/beszel`'s agent (decision 0002). It
  listens on the LAN address alone, runs as `_cifeed` (uid 473), reads
  only `feed.json` and answers only callers whose key is in
  `mac/keys/dashboard-ci.pub`, over TLS 1.3 with pinned keys on both sides;
  nothing is installed while that file holds no key. A change that widens
  any of these, or a schema field that could carry free text, is a change
  to decision 0002. `settings.nix` holds its folders, address and port,
  and `mac/diag-mcp/default.nix` reads it for the collector. Go 1.27,
  standard library only; `deadcode` is its one dependency, a `tool` in
  `go.mod`, so `package.nix`'s `vendorHash` moves with `go.sum`. CI runs
  gofmt, vet, `go test -race`, `deadcode -test` and a darwin/arm64 build in
  `check-mac`'s `go` job, and a Nix build in its `nix-build` job
- `mac/app-store/` — `app-store`, which signs and ships the sessions' apps
  with an App Store Connect key in worker's home. The key and its IDs never
  go in this repo, which is public; the script holds only their path. Its
  usage block, `docs/mac-studio.md`'s command table and
  `mac/claude/worker-CLAUDE.md`'s "Shipping apps" describe the same commands,
  so a new one changes all three. The key's folder is set in
  `mac/app-store/default.nix` and named in `mac/claude/default.nix`'s
  autoMode, so a move changes both. The API host and the paths of curl,
  xcodebuild and plutil are fixed lines in the script, never read from the
  environment or PATH, so no caller can redirect the token; the test
  rewrites exactly those lines and fails if one changes. Its script runs
  under macOS's `/bin/bash` 3.2 and goes in `check-mac.yml`'s two lists. CI
  runs `mac/app-store/test-app-store`
- `mac/builds/` — the ad hoc builds server: `builds`, its launchd agents,
  and a Compose project of a read-only nginx and a Tailscale sidecar,
  `tag:builds`, that serves `app-store adhoc`'s builds to the tailnet with
  `tailscale serve`, never Funnel. `settings.nix` holds the folder, the
  node's name, the tailnet and the days a build is kept, and both
  `mac/builds/default.nix` and `mac/app-store/default.nix` read it, so the
  link `app-store adhoc` prints and the name the sidecar logs in as change
  together. The auth key never goes in this repo or on disk: `builds login`
  takes it by hand. A change that publishes a port, adds Funnel or gives
  `tag:builds` a grant is a change to the trust boundary in
  `docs/mac-studio.md`'s "Ad hoc builds" and to the tailnet policy's tests.
  Its sessions' rules are in `mac/claude/worker-CLAUDE.md`'s "Shipping apps"
  and `mac/claude/default.nix`'s autoMode. Its scripts run under macOS's
  `/bin/bash` 3.2 and go in `check-mac.yml`'s two lists. CI runs
  `mac/builds/test-builds`, under bash 3.2 too
- `mac/beszel/` — the Beszel agent the NAS's monitoring hub pulls from.
  `release.nix` pins it, and `check-mac.yml` fails until that version matches
  the hub's tag in `monitoring/docker-compose.yml`, so bump them together.
  It listens on the LAN address alone and runs as `nobody`; a change that
  widens either is a change to the trust boundary in `monitoring/README.md`
  too. `mac/keys/beszel-hub.pub` holds the hub's public key, and nothing is
  installed while it holds none. `package.nix` builds the agent from the
  tag's source with `patches/` applied, so a version bump moves
  `release.nix`'s `hash` and `vendorHash` too, and each patch is dropped
  or checked as `package.nix`'s header says. `check-mac`'s `nix-build` job
  builds it on Linux and runs its CPU tests
- `mac/simslim/` — simslim, which slims worker's simulators, its watch
  agent and `sim-full`. `release.nix` pins the release by hand, and
  `settings.nix` holds the categories left on and the scan interval; the CI
  image reads both files too, so a change to either needs `build-image`
  after the apply. `sim-full`
  reads the agent's events file, set in `default.nix`, and gets its wait
  from the scan interval, so a change to either is a change to
  the script. The
  categories the agent leaves on, the services a slim simulator loses and the
  `sim-full` usage are in `mac/claude/worker-CLAUDE.md` for the sessions and
  in `docs/mac-studio.md`'s "Slim simulators"; a change to one is a change
  to both. Its scripts run under macOS's `/bin/bash` 3.2 and go in
  `check-mac.yml`'s two lists. CI runs `mac/simslim/test-sim-full`
- `mac/iphone/` — `iphone`, which shares the iPhone cabled to the mac
  studio between worker's sessions with an flock in worker's home. The
  phone's UDID is pinned in `default.nix`. Its commands are in `iphone`'s
  usage block, `docs/mac-studio.md`'s "The iPhone" and
  `mac/claude/worker-CLAUDE.md`'s "The iPhone"; a change to one is a change
  to all three, and the lock's folder is named in `mac/claude/default.nix`'s
  autoMode too. Its script runs under macOS's `/bin/bash` 3.2 and goes in
  `check-mac.yml`'s two lists. CI runs `mac/iphone/test-iphone` with
  util-linux's flock, Nix's and under bash 3.2
- `mac/wallpaper/mac-studio-dark.png` — generated by the scripts beside it
  from kylejs-site's tokens, marks and fonts. Change it by changing them and
  remaking it, as its README says, not by editing the image
- `docs/mac-studio.md` — the tailnet policy snippet carries `tests` and
  `sshTests`. A change to its grants or `ssh` rule changes those too
- `mac/` holds no dotfiles. The Studio links kylejs-macOS-bootstrap's, the
  same files the laptop uses, so a shell or git change belongs in that repo.
  A copy here would drift from the laptop's
- `bin/homelab` — the usage block at the top is parsed by `usage()` with
  `sed -n '3,26p'`, so adding a command means editing that block AND moving
  the range, which is easy to forget and silently truncates `--help`
- `pages/obsidian/` — its `index.html` header is the documentation: why the
  page exists, the link format and its encoding, and why the values go in the
  fragment. A change to the format is a change to anything that builds the
  links, including any vault AGENTS.md that states it
- `obsidian-vault/docker-compose.yml`, `Dockerfile` — comments justify mounts,
  pins, and the absence of published ports
- `dashboard/cifeed.go` — the CI card's fetch from `mac/ci-feed`: the keys,
  the cache and the staleness rules. `cifeed/api.gen.go` is generated from
  `api/ci-feed.yaml` and never edited by hand. The key it holds reads the
  CI figures alone and is the web role's; the agent's environment blanks
  it and refuses to start with it, so a change that hands it to another
  container is a change to `README.md`'s trust table and decision 0002. The module stays standard
  library only: `internal/oapiruntime` stands in for oapi-codegen's
  runtime, and the dead code check runs by `go run` at a pinned version,
  not as a `tool` in `go.mod`
- `dashboard/docker-compose.yml` — justifies the two mounts that are exceptions
  to this repo's usual posture: the Docker socket, and the checkout bound at its
  own host path
- `pillar/*.go` — the deploy agent, the homelab's second socket holder. Its
  header comments say what it refuses to act on, and `agent_test.go` states
  each decision in executable form, so a change to when it pulls, restarts or
  rolls back is a change to those tests and to `pillar/README.md`'s decision
  tables. The repository, workflow and branch it verifies against are
  constants in `agent.go`, never settings, and every Docker command it may
  run is in `exec.go`, and every GitHub API call in `github.go`; keep all
  three that way. From the network it reads a digest (`sha256:` and 64
  hex), only the status code of `/healthz`, and from gh's verified JSON
  one commit (40 hex). With the optional deployments token set, it reads
  from GitHub's answers only the new deployment's id (a positive integer)
  and a refusal's message for its log, and follows no redirect. A GitHub
  call never changes a deploy and comes after the email
- `pillar/docker-compose.yml` — justifies `pillar-deploy`'s root user, its
  socket, its one capability and its read-only mount of this folder at its
  own host path

### Keep the system diagram current

`docs/system-diagram.md` is the map of the whole homelab, so it goes stale
from changes far from it. Update it in the same commit when a change:

- adds, removes or renames a stack, or a service on the Mac Studio;
- adds or removes a way in: a Funnel, a `tailscale serve`, a published port,
  a Remote Control server;
- gives a stack a new outside service, or takes one away;
- changes who touches the Docker socket, holds a credential the diagram
  names, or sends mail through `mailer`;
- moves a host to another VLAN, address or tailnet name.

A change inside one stack that none of those describe, such as a new
container that talks to nothing new, leaves the diagram alone. Its boxes are
stacks, not containers.

The diagram's source is `docs/system-diagram/build.py`, not the PNG: never
edit the image. Change the script's cards and arrows, run it, look at the
PNG it writes, and commit the script and the PNG together. Rendering needs
Node with Playwright. The script's header has its rules. An arrow is a flow
between two parts of the homelab and runs along a row or a column, never
across a card. A way in from outside is a chip on a card, never an arrow. A
new mark is a new row in the page's "Reading it" table.

`build.py --canvas DIR` writes the same diagram as a Claude design canvas's
files, where each card can be dragged and retyped. The canvas is a copy for
looking at, not a second source: a change made there goes back into
`build.py` by hand.

### What to check for

1. **Contradiction.** Does any document now state something the code no longer
   does? Diagrams and tables date fastest — they encode counts, names and
   retention numbers that a one-line change can falsify.
2. **Invalidated rationale.** A comment saying "X because Y" is wrong when Y
   stops being true, even if X is still what the code does. This is the most
   damaging kind of stale doc, because it reads as verified reasoning. If a
   change undercuts a recorded decision, correct the record rather than leaving
   two claims standing.
3. **Defaults.** Changing a default means updating `.env.example` *and* any
   prose quoting the old value.
4. **New tunables.** A new environment variable is undocumented until it appears
   in `.env.example` with its reasoning, not just its name.
5. **Reversals.** When a change undoes an earlier decision, say so in
   `DECISIONS.md` with the date and what changed the answer. Do not silently
   delete the old rationale — the rejected alternatives are the point.

### Scope

Update what the change actually touched. This is not licence for a documentation
sweep: unrelated staleness found along the way should be mentioned, not fixed
silently inside someone else's change.
