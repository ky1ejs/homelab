# Shared Mac Studio CI: design record

`mac/ci` runs Cut's iOS jobs, one job per fresh Tart VM, in two slots
(docs/mac-studio.md, "iOS CI"). This record decides how the same slots serve
any repository listed in the config, across GitHub owners, without losing
what Cut's CI has now: the two-VM cap, Softnet's internet-only network, the
drain contract, the heartbeat and Cut's fallback to GitHub's runners. Every
later task of goal HOMELAB-1 builds on it; a change that departs from a
decision here changes this record in the same commit.

Written 2026-12-17 for HOMELAB-2. Nothing here changes a script, a Nix file
or a workflow.

**Sources.** Each GitHub claim names the docs.github.com page it comes from
and the date it was read. docs.github.com itself did not resolve from the
session that wrote this, so every page was read on 2026-12-17 from GitHub's
own source for it, the `github/docs` repository's `main` branch (the page's
Markdown, its reusables, and the REST and permission data the reference
pages are built from). The link given is the published page. A claim marked
**unverified** is not stated on any page read; it is listed again in section
12 when only the Studio can settle it.

## 1. Just-in-time registration and the permission it needs

| | Organisation | Repository |
|---|---|---|
| Endpoint | `POST /orgs/{org}/actions/runners/generate-jitconfig` | `POST /repos/{owner}/{repo}/actions/runners/generate-jitconfig` |
| Body | `name` (required), `runner_group_id` (required), `labels` (required, 1 to 100 custom labels), `work_folder` | the same four fields, `runner_group_id` required here too |
| App permission | Organization: Self-hosted runners, write | Repository: Administration, write |
| Read and delete the runner | `GET`/`DELETE /orgs/{org}/actions/runners/{runner_id}`: Self-hosted runners, read/write | `GET`/`DELETE /repos/{owner}/{repo}/actions/runners/{runner_id}`: Administration, read/write |

Sources: [REST: self-hosted runners](https://docs.github.com/en/rest/actions/self-hosted-runners#create-configuration-for-a-just-in-time-runner-for-a-repository)
and [Permissions required for GitHub Apps](https://docs.github.com/en/rest/authentication/permissions-required-for-github-apps#repository-permissions-for-administration),
both read 2026-12-17. [Self-hosted runners reference, Authentication
requirements](https://docs.github.com/en/actions/reference/runners/self-hosted-runners#authentication-requirements)
(read 2026-12-17) says the same: `administration` for repositories,
`organization_self_hosted_runners` for organisations. The delete endpoint
"forces the removal" of a runner; whether it refuses a busy one, which
`./runner`'s drain relies on, is **unverified**.

`runner_group_id` is required at repository level as well, though a
personal account has no groups (section 5). Which value a repository-level
registration takes (the Default group's ID, believed to be 1) is
**unverified**: section 12.

**What a leaked key can do.** The org App's key can register and remove
runners in cut-watch, which is all `cut-mac-runners` can do today. A key for
an App with repository Administration: write can, on every repository the
App is installed on (the permissions page lists 109 write operations it grants): delete the
repository, change its visibility and settings, add collaborators, add a
deploy key with write access (so push code), delete branch protection and
rulesets, change its Actions settings including the fork approval policy,
and create environments. That is owner-level control; worker already holds it over cut-watch
through its `cut-watch` token, but over `ky1ejs` repositories its token is read and write without
Administration (docs/mac-studio.md, "worker's GitHub tokens"), so this is new there. An
installation token can be narrowed to some repositories and permissions
when it is minted, but the key can mint an unnarrowed one
([Create an installation access token](https://docs.github.com/en/rest/apps/apps#create-an-installation-access-token-for-an-app),
read 2026-12-17), so the narrowing protects against a leaked token, not a
leaked key. The key is a file in worker's home, which worker's Remote
Control sessions can read (docs/mac-studio.md, "Accepted risks").

Consequence: an App with Administration is never installed on
`ky1ejs/homelab` or `kylejs-macOS-bootstrap`, which the Studio and the NAS
deploy as root, and the config refuses either repository (section 8).
Whether repository-level registration happens at all is decision D1.

**Builds:** HOMELAB-5 registers either way, by the repository entry's
`scope`, with the label and group from the entry, and reads and deletes the
runner at the same scope.

## 2. One App or two

`cut-mac-runners` is owned by cut-watch and set to "Only on this account".
A private App "can only be installed on the account that owns the app";
installing it on `ky1ejs` would mean making it public, which lets "any user
on GitHub" install it
([Making a GitHub App public or private](https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/making-a-github-app-public-or-private),
read 2026-12-17). It would also need the Administration permission added,
and a new repository permission must be approved by each account it is
installed on, cut-watch included
([Modifying a GitHub App registration](https://docs.github.com/en/apps/maintaining-github-apps/modifying-a-github-app-registration#changing-the-permissions-of-a-github-app),
read 2026-12-17).

Decision: **two Apps**. `cut-mac-runners` stays private to cut-watch with
its organisation permission, plus Actions: read (section 3). A second App,
owned by `ky1ejs`, private, with Administration: write and Actions: read,
is installed on **Only select repositories**
([Installing your own GitHub App](https://docs.github.com/en/apps/using-github-apps/installing-your-own-github-app),
read 2026-12-17), never on the two deployed repositories. Each key reaches
one account; a leak of the second does not reach cut-watch, and cut-watch's
App never gains Administration. The second App exists only if D1 says yes.

**Public entries need Administration: read, for each App.** The fork-approval
check of section 6 (`GET /repos/{owner}/{repo}/actions/permissions/fork-pr-contributor-approval`)
is served to an App with repository Administration: read
([Permissions required for GitHub Apps](https://docs.github.com/en/rest/authentication/permissions-required-for-github-apps#repository-permissions-for-administration),
read 2026-12-17, from `src/github-apps/data/fpt-2022-11-28/server-to-server-permissions.json`
and `src/rest/data/fpt-2022-11-28/actions.json` in `github/docs`). The
second App already holds Administration: write, which GitHub lists beside the
same endpoints. That write includes read for them is **unverified**: the data
lists each endpoint at one level. A public repository of `ky1ejs` is served
by that App. If write includes read, it gains nothing; if not, it needs
read added, and gains the list below on the repositories it is installed
on, including traffic and rule suites, which no write endpoint in the data
changes.

**The rule stays as written.** "cut-watch's App never gains Administration"
covers every level, read included, and nothing in this section changes it.
`cut-mac-runners` would be the App for a public repository of cut-watch, and it
holds Actions: read on `cut` (section 3, D3), so it must stay installed on
`cut`, which is private. Installing an App grants the repository permissions
it requested, and the installer chooses which repositories it can access
([Reviewing and modifying installed GitHub Apps](https://docs.github.com/en/apps/using-github-apps/reviewing-and-modifying-installed-github-apps),
read 2026-12-17). That page offers no choice of permissions per repository;
that none exists is not said in those words, so it is **unverified**. A
token minted for the public repository alone would carry the read only
there, but the key can mint one for `cut` too (section 1). Administration: read
on `cut-mac-runners` would therefore reach `cut` as well as the public
repository, and the rule forbids it. So serving a public repository of
cut-watch needs a permission the record has not agreed to, and the choice
is part of D2 (option B), not made here: until Kyle answers, no public
repository of cut-watch is served. A new repository permission is also
approved by cut-watch, as above.

What Administration: read exposes, on each repository an App is installed on
(45 endpoints in the data read, each a read; none changes anything): the
check itself; the repository's Actions settings (permissions, allowed
actions, workflow permissions, cache retention limit, artifact and log
retention, fork-approval policies); its runners, their labels and download
list; branch protection and rule suites; autolinks; deploy keys;
collaborator invitations and the user's own repository invitations; teams;
interaction limits; code scanning default setup, code security
configuration, Dependabot runner settings, Copilot code review settings,
deployment protection rule apps and immutable releases settings;
vulnerability-alert and automated-security-fix settings; and traffic
(clones, views, popular paths and referrers). The permissions page has the
full list. On `cut` that would be all of the above, including its deploy
keys, branch protection and traffic, none of which D3 gives the App today.

Each App's files live beside today's: `~/.config/ci/<app>/client-id` and
`<app>.pem`, mode 600, with today's `github-app-client-id` and
`github-app.pem` read as cut-watch's until HOMELAB-12 moves them.

**Builds:** HOMELAB-4 names the App per repository entry (`app`);
HOMELAB-5 picks the key by it.

## 3. Finding queued jobs by polling

Per repository, with an installation token:

1. `GET /repos/{owner}/{repo}/actions/runs?status=queued` and
   `?status=in_progress`, `per_page=100`. A run in progress can hold queued
   jobs that waited on `needs`.
2. For each such run, `GET /repos/{owner}/{repo}/actions/runs/{run_id}/jobs?filter=latest`,
   keeping jobs whose `status` is `queued` and whose `labels` (the job's
   `runs-on`) match an entry.

Both need repository Actions: read
([List workflow runs](https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository),
[List jobs for a workflow run](https://docs.github.com/en/rest/actions/workflow-jobs#list-jobs-for-a-workflow-run),
read 2026-12-17). A job's `runner_name`, `runner_id` and `runner_group_id`
are null until a runner is assigned. A run carries `event`,
`head_repository` and `triggering_actor`, which section 6 uses.

For Cut, `cut-mac-runners` needs Actions: read on `cut`, a new repository
permission cut-watch approves, and its installation's repository access
changed from *No repositories* to `cut` only: without that, the permission
reaches no repository. It gives the org App's key read access to `cut`'s
workflow runs, logs and artifacts, which adds nothing worker cannot already
read: worker's `cut-watch` token reads every cut-watch repository.

**Rate limits.** An installation token gets 5,000 requests an hour,
growing by 50 per repository over 20 (and per organisation user over 20)
to at most 12,500; a GitHub Enterprise Cloud organisation's installation
gets 15,000. Secondary limits: 100 concurrent requests, 900 points a minute
per REST endpoint (a GET is 1 point, a POST or DELETE 5), 80 content-creating
requests a minute. A rate-limited request gets 403 or 429; wait for
`retry-after`, or `x-ratelimit-reset` when `x-ratelimit-remaining` is 0
([Rate limits for the REST API](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api),
read 2026-12-17). A conditional GET that returns `304 Not Modified` does
not count against the primary limit
([Best practices: use conditional requests](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api#use-conditional-requests),
read 2026-12-17). Limits are per installation, so each App's installation
on each account has its own.

**Interval.** Each poll is 2 list calls per repository plus one jobs call
per active run, `2N + R` for N repositories and R active runs on one
installation. ETags make an idle poll free, but not a busy one: a jobs list
carries each step's status and times, and the in-progress runs list moves
with `updated_at`, so while runs are active nearly every call is a full
200. Polled every I seconds, that is `(2N + R) * 3600 / I` an hour; keeping
it under half of 5,000 gives `I >= 1.44 * (2N + R)`. The scheduler
recomputes the interval each poll as `max(15, ceil(1.5 * (2N + R)))`
seconds, with R from the last poll, and doubles it while
`x-ratelimit-remaining` is under a quarter of `x-ratelimit-limit`. One Cut
push starting 15 runs gives `I = 26` seconds. Webhooks would be cheaper but
need an inbound endpoint, which the Studio has no way in for.

**Not the Runner Scale Set Client.** GitHub documents a third way: the
Runner Scale Set Client, "a standalone Go-based module" for autoscaling
outside Kubernetes, macOS included
([Self-hosted runners reference, GitHub Actions Runner Scale Set Client](https://docs.github.com/en/actions/reference/runners/self-hosted-runners#github-actions-runner-scale-set-client),
read 2026-12-17), whose source is `actions/scaleset` (read at `v0.5.0` and
`main` at f7a32d4, 2026-12-17). What it would and would not change:

- **Permissions: none saved.** It registers at organisation or repository
  scope with the same grants as section 1: Self-hosted runners: write, or
  Administration: write
  ([Authenticating ARC to the GitHub API](https://docs.github.com/en/actions/how-tos/manage-runners/use-actions-runner-controller/authenticate-to-the-api),
  which its README cites, read 2026-12-17). It parses an `owner/repo` URL
  as repository scope and fetches that repository's registration token,
  but whether a scale set works on a personal account's repository is
  **unverified**, so D1 stands either way. The sources lean against it:
  that page describes only an App "owned by an organization", and a scale
  set belongs to a runner group (`RunnerGroupID`), which section 5 says a
  personal account lacks. The example maps the `default` group to ID 1,
  which bears on section 1's "believed to be 1" but is no documentation.
- **Outbound only: yes.** It long-polls GitHub's message API (held about 50
  seconds), with one session per scale set.
- **Binding: to the scale set, not the runner.** A scale set is a named set
  of runners in one runner group at one scope; its name is its label, and
  more labels are allowed. A queued job arrives as a `JobAvailable` message, and "Every
  JobAvailable the implementation wants must be passed to
  Client.AcquireJobs, or the job stays unassigned" (`listener/listener.go`).
  An acquired job still goes to any idle runner of the set. So section 4's
  demand count becomes the set's `TotalAssignedJobs`, and section 6's hold
  becomes a refusal to acquire. But the message carries the job's event,
  owner, repository and run ID, not `head_repository`, so the fork test of
  sections 6 and 10 still reads the run with Actions: read. Whether a job
  left unacquired still reaches other runners with its labels, and how long
  an acquired job waits for a runner before GitHub requeues it (the README
  says only "in time", up to 3 times), against a Tart clone and boot, are
  **unverified**.
- **Maturity.** The README's first line is "Public Preview": "While the API
  is stable, interfaces and examples in this repository may change". Five
  tags, `v0.1.0` (2026-02-05) to `v0.5.0` (2026-10-23), MIT licence. The
  message API it wraps (`_apis/runtime/runnerscalesets`) is on no REST
  docs page. Its `go.mod` needs Go 1.27.3 and lists 7 direct and 259
  indirect requirements, mostly its own lint tools; a module importing
  `scaleset` and `scaleset/listener` at `v0.5.0` gets 3 `require` lines
  (it, `golang-jwt/jwt/v5`, `google/uuid`) and links only those.
- **Replaces:** section 3's run and job polling and its rate arithmetic,
  section 4's count, section 6's hold. **Keeps:** the slots and their file
  protocol, VMs, drain, fairness across entries (each set acquires on its
  own, so the scheduler still decides which set gets a free slot), caches,
  health, the switch, and Actions: read (D3) for the fork test.

Decision: **keep polling**. The client's gain is a cleaner trust gate,
which matters for public repositories, and D2 keeps those off the Studio.
For the private entries it saves polls that the interval above holds
under half the hourly limit, at the price of a pre-1.0 dependency in preview over an undocumented
API, which reverses section 7's standard-library rule and needs Kyle's
answer, and it leaves two timing questions open that decide whether it
works with VMs that take minutes to boot. Revisit when D2 lets a public
repository in or the client leaves preview (D5); until then HOMELAB-7 builds
on polling.

**Builds:** HOMELAB-7, with a fake GitHub serving ETags and 304s.

## 4. How GitHub matches a job to a runner

A job goes to "an online and idle runner that matches the job's `runs-on`
labels and groups"; a runner must have all the job's labels. If the runner
does not pick the job up within 60 seconds, the job is queued again; with
no match the job waits, and fails after 24 hours queued
([Self-hosted runners reference, Routing precedence](https://docs.github.com/en/actions/reference/runners/self-hosted-runners#routing-precedence-for-self-hosted-runners),
[Using self-hosted runners in a workflow](https://docs.github.com/en/actions/how-tos/manage-runners/self-hosted-runners/use-in-a-workflow),
read 2026-12-17). A JIT runner takes at most one job and is then removed
([Secure use reference, Using just-in-time runners](https://docs.github.com/en/actions/reference/security/secure-use#using-just-in-time-runners),
read 2026-12-17). Whether a JIT runner also gets the default labels
(`self-hosted`, `macOS`, `ARM64`) is **unverified**.

What this means for the scheduler:

- **A runner serves a demand, not a job.** It registers for "one more job
  with these labels at this scope", and GitHub picks which. So it counts
  demand per target (organisation and group, or repository) and label set:
  queued matching jobs, minus assignments not yet registered, minus
  registered idle runners. It never ties a runner to a job ID.
- **A repository-level runner takes only that repository's jobs.** An
  organisation runner takes any job from a repository its group allows.
- **Cancelled and superseded runs** (a newer push with
  `cancel-in-progress`) leave a runner with no job. When registered idle
  runners exceed demand for two polls in a row, the scheduler asks the
  slot to release its runner (section 7), which removes it only once
  GitHub says it is not busy, as a drain does today.
- **A runner no job takes** is released the same way, and in any case by
  the runner's own idle limit (`maxIdleSeconds`), lowered in scheduler mode
  to 15 minutes, since a runner is registered only against demand.
- **Labels are unique per repository entry**: a consumer's workflow names
  exactly its entry's label, so two entries never compete for a runner.

**Builds:** HOMELAB-7 (the demand count and its tests: cancellation,
surplus, unique labels).

## 5. Runner groups

"All organizations have a single default runner group"; additional groups
are for organisations, and a group can be limited to selected repositories
and kept off public ones (`allows_public_repositories`)
([Managing access to self-hosted runners using groups](https://docs.github.com/en/actions/how-tos/manage-runners/self-hosted-runners/manage-access),
[Runner groups](https://docs.github.com/en/actions/concepts/runners/runner-groups),
[REST: self-hosted runner groups](https://docs.github.com/en/rest/actions/self-hosted-runner-groups),
read 2026-12-17). Which plans may make more than the default group is
inconsistent in GitHub's docs: the how-to says organisations on the Free or
Team plan, the concept page says the Team plan. Treat a Free organisation's
extra groups as **unverified**; cut-watch has `cut-mac`, so its plan allows
it.

**Personal accounts have no runner groups.** Every group endpoint is under
`/orgs/{org}` or an enterprise, and "To add a self-hosted runner to a user
repository, you must be the repository owner": a personal account's runners
are repository-level
([Adding self-hosted runners](https://docs.github.com/en/actions/how-tos/manage-runners/self-hosted-runners/add-runners),
read 2026-12-17). No page says "personal accounts have no groups" in those
words; it follows from the two above. So a `ky1ejs` repository can only be
served at repository scope, which is what needs Administration (section 1).

## 6. Public repositories

**What can queue a job a repository-level runner takes.** Any run whose job
names the runner's label. On a public repository:

- **`pull_request` from a fork.** The run uses the merge commit's workflow
  files (`GITHUB_SHA` is the merge commit), so a fork can add a job naming
  our label. Whether it runs at once depends on the repository's "Approval
  for running fork pull request workflows from contributors": by default
  only first-time contributors wait for approval, and anyone with one merged
  commit no longer does; "Require approval for all external contributors"
  holds every non-member
  ([Events that trigger workflows, pull_request](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#pull_request),
  [Managing GitHub Actions settings for a repository](https://docs.github.com/en/repositories/managing-your-repositorys-settings-and-features/enabling-features-for-your-repository/managing-github-actions-settings-for-a-repository#controlling-changes-from-forks-to-workflows-in-public-repositories),
  [Approving workflow runs from forks](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/approve-runs-from-forks),
  read 2026-12-17). GitHub warns that on self-hosted runners an approved or
  exempt contributor's code "will execute automatically".
- **`pull_request_target`, `issue_comment`, `issues`, `fork`, `watch` and the
  like.** Anyone can trigger them on a public repository; they run the
  default branch's workflow, and `pull_request_target` runs "regardless of
  approval settings" (same pages). The label is the maintainer's choice
  there, but a workflow that checks out the pull request's head runs the
  fork's code on our runner.
- **Members' own events** (`push`, `pull_request` from a branch of the
  repository, `workflow_dispatch`, `schedule`): trusted, as for Cut.

GitHub's own advice: self-hosted runners "should almost never be used for
public repositories", and destroying the runner after each job "might not
be as effective as intended"
([Secure use reference, Hardening for self-hosted runners](https://docs.github.com/en/actions/reference/security/secure-use#hardening-for-self-hosted-runners),
read 2026-12-17; it replaced the page "Security hardening for GitHub
Actions").

**What the scheduler can check.** Before serving a public repository at
all, its approval policy, `GET /repos/{owner}/{repo}/actions/permissions/fork-pr-contributor-approval`,
must be `all_external_contributors`; this needs Administration: read
([REST: GitHub Actions permissions](https://docs.github.com/en/rest/actions/permissions#get-fork-pr-contributor-approval-permissions-for-a-repository),
read 2026-12-17). Then, per queued matching job, its run's `event` must be
`push`, `pull_request`, `workflow_dispatch` or `schedule` and its
`head_repository` the repository itself. While any matching job fails that
test, the repository is on hold: the scheduler registers **nothing** for
it, because it cannot steer a runner away from the untrusted job (section
4), and it writes `release-<slot>` at once for every slot holding an idle
runner of that repository, without waiting for section 4's two polls. It
also writes `hold-<owner>--<repo>` while the hold lasts; the runner checks
for that marker and for a `release-<slot>` naming its assignment just before
`generate-jitconfig`, minutes after the poll that justified the
assignment, and registers nothing if either is there.

| Control | Enforced by | Residual risk |
|---|---|---|
| Approval for all external contributors | GitHub (repository setting), checked by the scheduler | A maintainer approves a bad run; anyone with write access is exempt |
| Hold: no registration, and idle runners released, while an untrusted job is queued | Scheduler and runner | Any untrusted job queued while one of the repository's runners is idle takes it, until the next poll releases it |
| Hold's cost: the whole repository waits while any untrusted job is queued | The consumer's workflow, which routes untrusted events to GitHub's runners | A fork run whose workflow the fork edited to name the Studio's label, once a maintainer approves it, or any `issue_comment` or `pull_request_target` job a workflow wrongly routes there, fails the trust test and never gets a runner. It stays queued until someone cancels it or GitHub fails it after 24 hours (section 4), and none of the repository's trusted Studio jobs run meanwhile: those queued during the hold fail at their own 24 hours if it lasts that long |
| Repository-level runner, unique label | GitHub | None across repositories; within the repository, see above |
| Fresh VM per job, deleted after | VM (`./runner`) | GitHub's own caveat: a compromised job sees what the VM holds during that job |
| Internet only, no LAN or tailnet | VM (Softnet's default) | The VM reaches the Mac's bridge address, as today ("Accepted risks") |
| No secrets in jobs from forks | GitHub | Secrets of trusted jobs are in the VM while they run |
| Cache copied back only from trusted jobs | Runner, from the scheduler's record (section 10) | A trusted job's own dependencies can still poison the cache |
| No App key, token or credential in the VM | Runner | The JIT config is in the VM; it registers one runner once |

**What the hold costs the consumer.** An untrusted queued job blocks its
repository until it is cancelled or fails at 24 hours, and the trusted jobs
queued behind it can fail at their own 24 hours. The consumer's workflow
therefore routes the events that run the default branch's workflow
(`pull_request_target`, `issue_comment` and the rest of the list above) to
GitHub's runners by its own `runs-on`, and names the Studio's label only for
the members' events. For `pull_request` it routes by head repository: the
Studio's label only when `github.event.pull_request.head.repo.full_name`
is `github.repository`, GitHub's runners otherwise. `runs-on` can read the
`github` context
([Contexts reference, Context availability](https://docs.github.com/en/actions/reference/workflows-and-actions/contexts#context-availability),
read 2026-12-17). HOMELAB-12's template does all of this. A fork's run
uses the merge commit's workflow files (above), so a fork that leaves the
workflow alone runs on GitHub's runners, and only a fork that edits
`runs-on` to name the label can reach the Studio. Three things keep that
run off it. The approval setting: the run needs a maintainer's approval
first, and its procedure has the maintainer inspect the change
([Approving workflow runs from forks](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/approve-runs-from-forks),
read 2026-12-17). The scheduler's trust test: once approved, its
`head_repository` is the fork, so no runner is registered for it. The
hold: the maintainer cancels it, because it holds the repository until
then, so cancelling is part of approving such a run. Whether a run waiting
for approval already lists its jobs as `queued`, and so starts the hold
before anyone approves it, is **unverified**: the approval page says only
that it waits and expires after 30 days. It is to be checked on the Studio
before D2 B is turned on.
The scheduler sees jobs, never workflow files, so keeping a workflow that
routes wrongly off the Studio is the admission rule below, applied when an
entry is added.

**A public repository stays on GitHub's runners** unless D2 allows it, and
even then when it cannot set "Require approval for all external
contributors", or has a `pull_request_target` or comment-triggered workflow
on the Studio's label, or needs secrets in pull request jobs.

**Builds:** HOMELAB-7 (the trust check and the hold, tested with fork,
`pull_request_target` and mixed queues); HOMELAB-12 (the table in
docs/mac-studio.md and the template's rules).

## 7. Scheduler

**Go, standard library only.** It polls several installations with ETags,
signs JWTs, keeps a state machine across restarts, and must pass
`go test -race` for the cap, dedupe, fairness, cancellation and restart
(HOMELAB-1's done-when 3). bash 3.2 can do none of that testably. No new Go
dependency, which this repo asks about first. It lives in
`mac/ci/scheduler/`, built by Nix, and `check-mac`'s `go` job runs its
tests as it does `mac/diag-mcp`'s. The engineering rules require a dead
code check from a new module's first pull request; HOMELAB-7 adds
`deadcode` (from `golang.org/x/tools`) to that job for this module, which
needs `deadcode` pinned as a tool in its `go.mod`. That is a new Go
dependency, a build tool only, so it waits on D4.

**Shape.** One launchd agent in worker's session,
`dev.kylejs.ci-scheduler`, installed only when the switch is on. The slots
stay `./runner` under launchd, so the drain contract, the phase file, the
heartbeat and `hl status` keep working. The scheduler never boots a VM and
never removes a runner a slot owns.

**Handing a job to a slot.** Through files in `~/Library/Caches/ci`, each
written to a temporary name and renamed:

1. In scheduler mode a run starts in phase `idle`: no VM, no runner. Every
   5 seconds it checks for a drain request (then parks, as today) or an
   assignment.
2. The scheduler writes `assign-<slot>.json` only to a slot whose phase is
   `idle`: an assignment ID, the entry's name, owner, repository, scope,
   group, labels, profile, cache namespace and whether it wants Docker.
3. The runner takes it by renaming it to `assigned-<slot>.json`, so a
   scheduler that withdraws it (renaming it away after 60 seconds untaken)
   and a runner that takes it cannot both win. Then it boots the profile's
   image and copies the cache in. It chooses the runner's name and writes
   it into `assigned-<slot>.json` **before** calling `generate-jitconfig`,
   so cleanup (below) never mistakes a runner mid-registration for an
   orphan, then registers with that scope and labels.
4. To release a runner whose demand went away, the scheduler writes
   `release-<slot>` holding the assignment's ID; the runner obeys only a release matching its `assigned-<slot>.json`, and its watcher treats it like a drain: removes
   the runner only if GitHub says it is not busy, stops the VM, exits 0.
5. When the run ends, the runner deletes `assigned-<slot>.json` and `release-<slot>`. The scheduler deletes a slot's `release-` file before writing it an assignment, and on start removes every `release-` and `hold-` file, rewriting holds from its first poll.

**State.** In memory: per repository, the ETags, its backoff and when it
was last served; per slot, its assignment. Saved to `scheduler.json` after
each change, but only as a cache. On start the scheduler rebuilds from the
truth: phase files and `assign-`/`assigned-` files, then each target's
runner list, matching runners named `mac-studio-<slot>-...` to slots. An
`assign-` file left from before the restart is withdrawn and recounted.

**Dedupe** is section 4's count: a demand is provisioned only when queued
matching jobs exceed assignments in flight plus registered idle runners.
The tests run two polls against one queued job and expect one assignment.

**Fairness.** Each entry has a `priority` (integer) and `maxSlots`. A freed
slot goes to the entry with demand, under its `maxSlots`, that has waited longest since it was last served; `priority` breaks ties, then the oldest
queued job's `created_at`; inside an entry, jobs go oldest first. So with E entries with demand, each other entry is served at most once before
an entry is: its wait is at most `ceil(E / slots)` jobs' running time, whatever the priorities or backlogs. `maxSlots` (default `slots - 1`, so 1) caps an entry while another has demand; an entry alone still uses both slots. HOMELAB-7's tests check the bound with three entries, two with 20-job backlogs.

**Backoff.** A failed poll backs that repository off 30 seconds, doubling
to 15 minutes; a 403 or 429 waits as section 3 says. A slot that fails a
registration (phase `failed` with an assignment) backs its repository off 2
minutes, doubling to 30, so one broken repository cannot hold a slot in a
loop. Successes reset both.

**Cleanup.** Every 10 minutes, per target, the scheduler lists runners and
deletes those named `mac-studio-` that are offline, not busy, named in no
`assign-` or `assigned-` file, and whose name's timestamp is over 10
minutes old. The runner already deletes its slot's VMs left by an earlier
run when it starts; the scheduler deletes no VM.

**Health, and Cut's fallback.** Cut's workflows go to GitHub's runners
only when the *Mac CI* check is down, and today's heartbeat counts any
running slot that is not parked and has no recent error as healthy, which
an `idle` slot is. So with the switch on, a dead scheduler must take the
check down, or Cut's jobs wait on the Studio until GitHub fails them after
24 hours. After each pass of its poll loop, whatever each entry returned or however long another entry is backed off, the scheduler writes
`scheduler.health`: the epoch the pass ended, the interval it chose, the epoch of the Cut entry's last successful poll, and the last error.
In scheduler mode the heartbeat pings `/fail` when that file is missing, when its pass is older than 3 of its own intervals and at least 5
minutes, or when Cut's last successful poll is over 10 minutes old; another entry's backoff never ages the file. An `idle` slot counts as healthy only
while the scheduler is. Its other fatal checks read the Cut entry's files:
the image of Cut's profile (`cut-ci`, section 9) and the key files of Cut's
App (section 2). A missing image or key of any other entry is a note, not a
failure, since it leaves Cut served.

**Draining** is unchanged: a slot parks on a drain request in every phase
it has today, and `idle` holds no VM and no runner, so `ci-drain` counts it
safe to restart alongside `parked` and `failed`. A parked slot gets no
assignment. `build-image` borrows the last slot as today.

**Builds:** HOMELAB-7 (the core, against fakes for GitHub and the slots);
HOMELAB-8 (the agent, the runner's `idle` phase and file protocol,
`ci-drain`'s `idle`); HOMELAB-10 (`hl ci`, `hl status` for the new phases
and files, and the heartbeat's scheduler-mode rules above, with a test that
a stale `scheduler.health` pings `/fail` while both slots are `idle`).

## 8. `ci.repositories` in `mac/ci/default.nix`

A plain attribute set in the file's `let`, like `ci` today, checked by
assertions. Cut's values are today's, so with the switch off the runner's
environment is unchanged.

```nix
ci = {
  scheduler = false;          # section 11's switch
  slots = 2;                  # Apple's licence: two macOS VMs
  repositories = {
    cut = {
      owner = "cut-watch";
      repo = "cut";
      app = "cut-mac-runners";
      scope = "organization";  # or "repository"
      group = "cut-mac";       # organization scope only
      label = "cut-mac";       # unique across entries
      profile = "ios";
      priority = 10;
      maxSlots = 1;            # while another entry has demand (section 7)
      public = false;
      caches = [ "swiftpm" ];
      services = { ports = [ 2375 5432 6379 9000 ]; composeFile = "backend/docker-compose.yaml"; };
    };
  };
};
```

Assertions: `slots <= 2`; labels unique; `group` set exactly when the scope
is `organization`; no entry for `ky1ejs/homelab` or
`kylejs-macOS-bootstrap`; `public = true` only with
`allowPublicRepositories` (D2); `scope = "repository"` only with
`allowRepositoryScope` (D1); service ports under 10000; `services` set on
the Cut entry alone; with the scheduler off, exactly one entry, whose values
feed today's `CI_*` variables.

Only Cut gets Docker for now. There is one services image, `cut-services`,
built from Cut's Compose file in worker's `~/code/cut`, with Cut's images
preloaded; a second entry booting it would get Cut's services, not its own.
A per-entry services image (its naming, rebuild and disk cost, about 5 GB
each by the 2026-12-17 diagnostics) is a decision for when a second
consumer needs Docker, and changes this record.

An entry may also carry `disabled = true` (default false): kept in the
config, never polled or served. HOMELAB-7's criteria name "configured,
enabled" repositories, and the scheduler's `Entry.Disabled` is that switch;
HOMELAB-4 passes it through.

**Builds:** HOMELAB-4, with a test that the switch-off environment and
GitHub calls match today's.

## 9. Image profiles

A profile is an image the slots clone: a source, an Xcode version, whether
it carries an iOS simulator runtime, and which extra tools it bakes.

| Profile | Xcode | Simulator runtime | Extra tools | Today |
|---|---|---|---|---|
| `ios` | `mac/xcode-version` (27 now) | iOS | Cut's (XcodeGen, Apollo CLI, Periphery), Docker CLI, socat | `cut-ci` |
| `macos` | per profile, e.g. 26.6 for a macOS app | none | Docker CLI, socat | none |

Consumers install their own tools in their workflows; the image bakes only
what every job of the profile needs, and `ios` keeps Cut's because Cut is
its only user.

**Naming.** Each profile names its image in the config. The `ios`
profile's image is `cut-ci`, today's, in both modes: turning the switch on
neither renames nor rebuilds it, so the switch-off path always finds it.
New profiles are `ci-<profile>`. While building, an image is `<image>-new`;
after, the one it replaced is `<image>-prev`.

**Rebuild and rollback.** `build-image <profile>` builds into `-new`, then
renames the current image to `-prev` (deleting the older `-prev`) and `-new`
to the current name. Rollback is `build-image --rollback <profile>`, the
renames reversed. Jobs already running keep their clones.

**Disk.** The Studio's diagnostics on 2026-12-17 show `cut-ci` at 84.6 GB
and each slot's clone at 86 GB, logical sizes; clones are copy-on-write, so
a slot's own use is far smaller. Each profile adds about 85 GB, and its
`-prev` up to as much again until the next rebuild. Two profiles with their
`-prev`s are about 340 GB before slot clones, against the 50 GB the runners
stop at. Whether that fits is a Studio check (section 12).

The Cirrus Labs image for a given Xcode version is named
`ghcr.io/cirruslabs/macos-<macos>-xcode:<version>` today; whether a tag
exists for each version a profile wants (26.6 on the Golden Gate host) is
**unverified**, so each profile names its `source` in the config, and the
guest's macOS must not be newer than the host's.

**Builds:** HOMELAB-9.

## 10. Caches

Today: one SwiftPM cache per slot, `swiftpm-<slot>`, copied into the VM
before the job and back after. New namespace:

```
~/Library/Caches/ci/cache/<owner>/<repo>/<profile>-xcode<version>/<kind>/slot-<n>
```

Per repository, so one repository's job never reads another's; per
profile and Xcode version, so a toolchain change starts a fresh cache; per
slot, so two jobs of one repository never write one folder at once.
`<kind>` is from the entry's `caches` (`swiftpm` only for now). On the
first scheduler-mode run, Cut's `swiftpm-<n>` is copied, not moved, into
its namespace rather than rebuilt. The switch-off path keeps using
`swiftpm-<n>`, so after a rollback Cut's cache is as it was when the switch
went on: older, never missing, and `Package.resolved` pins what is built.

**Not copied back** when:

- the copy in failed or was cut short (today's rule: the folder is deleted);
- the runner exited with an error, or a limit stopped the VM;
- the scheduler has no record of which job the runner took, or that job
  was not trusted by section 6's test (event and head repository). The
  scheduler sees the job's `runner_name` once it is in progress and writes
  `job-<slot>.json`; no record means no copy back;
- for a public repository, the job was not a `push` to its default branch.

With the switch off, Cut keeps today's behaviour: always copied back after
a finished job, an accepted risk because only Cut's private branches run.

**Builds:** HOMELAB-6, with the runner's test showing separate paths per
repository and toolchain.

## 11. The switch and the rollback to Cut-only

`ci.scheduler = false` is the default. Off: no scheduler agent, one entry
(Cut), and the runner runs exactly today's path: a warm VM per slot, a JIT
runner in `cut-mac` waiting for any `cut-mac` job. On: the scheduler agent
is installed and the runner starts in `idle`. Cut's workflows name
`{ group: cut-mac, labels: cut-mac }` in both modes, so they need no change
either way.

Rollback to Cut-only: set `ci.scheduler = false` (and remove the other
entries, which the assertion requires), then `hl apply`. The plists change,
so the apply drains each slot before restarting it; no running job is
killed. Other repositories' jobs would then queue until GitHub fails them
after 24 hours, so set each one's runner override (the workflow template's
equivalent of Cut's `IOS_RUNNER`, HOMELAB-12) to `github` first. The second
App can stay installed: with no entry, nothing reads its key. To withdraw it
fully, uninstall it on `ky1ejs`.

What the switch-off path needs is untouched by scheduler mode, so the
rollback restores nothing by hand: the image is still `cut-ci` (section 9,
never renamed), its `cut-ci-prev` too if a rebuild ran, and the SwiftPM
cache is still `swiftpm-<n>` (section 10, copied, never moved). If
`build-image --rollback ios` ran while the switch was on, `cut-ci` is the
older image, which is what that rollback asked for. Other profiles' images
and caches stay on disk until deleted; they do not stop Cut's path.

**Builds:** HOMELAB-8 (the switch), HOMELAB-12 (the rollback in
docs/mac-studio.md).

## 12. What only the Studio can test

For Kyle, after the tasks merge:

1. With the switch off, after `hl apply`: a Cut PR's iOS jobs pass and the
   runner logs read as before (HOMELAB-1's done-when 6).
2. `DELETE` of a busy runner: refused or not (`./runner` assumes refused).
3. A repository-level JIT registration on a `ky1ejs` repository: which
   `runner_group_id` it accepts, and whether the runner also carries the
   default labels.
4. `cut-mac-runners` with Actions: read approved and its installation's
   repository access set to `cut` only: the scheduler's
   polls return Cut's queued jobs, and the rate-limit headers show 304s not
   counted.
5. With the switch on: one queued job gives one assignment and one runner;
   cancelling the run releases the runner within two polls; two repositories'
   jobs take turns at the slots.
6. A scheduler restart mid-job: the slot's job finishes, no duplicate runner
   appears, no orphan stays in the runner list.
7. A drain (`hl drain wait 1`) on an `idle` slot returns at once, and on a
   slot with an assignment waits for the job.
8. The `macos` profile image builds from its source, and both profiles with
   their `-prev`s leave more than 50 GB free.
9. Cache folders appear per repository and profile; a job from an untrusted
   run (a test fork PR, on a test repository) is not copied back.
10. Softnet's checks from docs/mac-studio.md, step 7, pass in a `macos`
    profile VM too.
11. With the switch on, stopping the scheduler (`launchctl bootout` of
    `dev.kylejs.ci-scheduler`) takes the *Mac CI* check down within 15
    minutes while both slots are `idle`, and the next Cut push runs on
    GitHub's runner. Removing another entry's image or key leaves the check
    up, with a note.
12. The round trip: switch on, a Cut job passes; switch off and `hl apply`,
    the runner logs show `cut-ci` and `swiftpm-<n>` in use and a Cut job
    passes.

## Open decisions for Kyle

**D1. Repository-level registration for personal repositories.**
It needs an App with Administration: write, whose key in worker's home is
owner-level control of each installed repository (section 1).

- A. Yes: the second App, installed on selected repositories only, never
  the two deployed ones; the key stays in worker's home.
- B. Yes, but with the key out of worker's reach: a separate user holds it
  and hands worker only JIT configs and runner deletions. A new task.
- C. No: move personal repositories that want the Studio into an
  organisation, served at organisation scope with a group and no
  Administration.

Recommend **C**, then B; A only for repositories whose loss would be cheap.
Until decided, `allowRepositoryScope` stays false and only organisation
entries are accepted.

**D2. Public repositories on the Studio at all.**

- A. Never: public repositories stay on GitHub's runners.
- B. Only with section 6's controls, and no secrets in pull request jobs.
  Its cost is Administration: read on the App that serves a public
  repository (section 2). Under A or B of D1 the second App holds
  Administration: write, which may include it (unverified, section 2).
  Under C of D1 a public repository moved into an organisation is served
  by that organisation's App, which then needs Administration: read too, so
  C's "no Administration" holds for private repositories only. For a
  public repository of cut-watch it would be on `cut-mac-runners`, which the
  record's rule forbids and which would reach the private `cut` too. B
  also accepts that one approved fork run that names the Studio's label
  can hold a repository for up to 24 hours (section 6).

Recommend **A** for now; `ky1ejs/pr-bar` and `ky1ejs/orca` are public, so
B (or making them private, or C of D1 plus a private group) is what lets
them in. `allowPublicRepositories` stays false until decided.

**D3. Actions: read for `cut-mac-runners` on `cut`.**
Needed for the scheduler to see Cut's queue (section 3), together with
setting the installation's repository access to `cut` only (it is *No
repositories* now). It reads Cut's workflow runs, logs and artifacts, which
worker's `cut-watch` token already can. Recommend **yes**, approved before
the switch is turned on; with the switch off nothing uses it.

**D4. `deadcode` for the scheduler's module.**
The dead code rule needs a checker in CI from the module's first pull
request (section 7), and `deadcode` comes from `golang.org/x/tools`, a new
Go dependency.

- A. Yes: pinned as a `tool` in the scheduler's `go.mod`, run in
  `check-mac`'s `go` job.
- B. No: record the departure from the rule here, with the reason.

Recommend **A**: a build tool only, never linked into the scheduler.

**D5 (deferred). The Runner Scale Set Client.** Not asked now: section 3
keeps polling. Choosing B in D2 reopens it, since its acquire gate is the
reason to revisit, and adopting it is a new Go dependency decided here.
