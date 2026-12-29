# Shared Mac Studio CI: design record

`mac/ci` runs Cut's iOS jobs, one job per fresh Tart VM, in two slots
(docs/mac-studio.md, "Shared CI"). This record decides how the same slots serve
any repository listed in the config, across GitHub owners, without losing
what Cut's CI has now: the two-VM cap, Softnet's internet-only network, the
drain contract, the heartbeat and Cut's fallback to GitHub's runners. Every
later task of goal HOMELAB-1 builds on it; a change that departs from a
decision here changes this record in the same commit.

Written 2026-12-17 for HOMELAB-2; Kyle's answers to D1, D2 and D4 recorded
the same day for HOMELAB-15, and to D6 (Orca HOMELAB-D8) for HOMELAB-17.
Corrected for HOMELAB-23 to match the runner and config of PR 181 and the
scheduler's wider hold of PR 183. Section 1 records the key holder as
HOMELAB-18 built it. Kyle's answer to D3, through Orca HOMELAB-D7 (option
A, 2026-12-17), recorded for HOMELAB-24, which also corrected what PR
184's reviews noted and the lines PR 186 left.
Rewritten 2026-12-19 for HOMELAB-26 to Kyle's answer to Orca HOMELAB-D9
(the record's D8): one GitHub App, `ci-der`, for every owner the Studio
serves, its key held by the key holder alone. That reverses section 2's
two Apps and the token worker minted under D3 (Orca HOMELAB-D7). Sections
1, 2, 3, 7, 8 and 12 say what the later tasks (HOMELAB-27 to HOMELAB-32)
build, each marked **not yet built** where main does not do it yet.
Nothing here changes a script, a Nix file or a workflow.
Updated 2026-12-19 for HOMELAB-31, which moved Cut's runner onto the key
holder: sections 1, 2, 3, 7, 8 and 12 now mark it built.
Updated 2026-12-19 for HOMELAB-32, which dropped each entry's `app` and
accepted `allowRepositoryScope`: sections 1, 2, D1 and 8.

**Sources.** Each GitHub claim names the docs.github.com page it comes from
and the date it was read. docs.github.com itself did not resolve from the
session that wrote this, so every page was read on 2026-12-17 from GitHub's
own source for it, the `github/docs` repository's `main` branch (the page's
Markdown, its reusables, and the REST and permission data the reference
pages are built from). The pages HOMELAB-26 added were read the same way,
on 2026-12-19, and say so. The link given is the published page. A claim marked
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
`./runner`'s drain relies on at organisation scope, is **unverified**. At
repository scope the drain relies on the key holder's "delete unless busy"
instead (D6, Orca HOMELAB-D8).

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
leaked key. A key kept as a file in worker's home is readable by worker's
Remote Control sessions (docs/mac-studio.md, "Accepted risks"), which is
why D1 puts this one elsewhere. Since Orca HOMELAB-D9 (2026-12-19, section
2) one App, `ci-der`, holds both permissions on every account it is
installed on, so its key can do both lists, on `cut` too. That is why only
the key holder holds it.

Consequence: an App with Administration is never installed on
`ky1ejs/homelab` or `kylejs-macOS-bootstrap`, which the Studio and the NAS
deploy as root, and the config refuses either repository (section 8).

**Registration goes through the key holder** (D1, B; at both scopes since
Orca HOMELAB-D9). The App's key (section 2) is held by a separate macOS
user, the key holder, never by worker. Kyle's answer to D1 gave it two
requests from worker, for a repository on an allowlist worker cannot
change:

- give a JIT config: worker names the repository, the runner's name and
  labels, and gets back the encoded JIT config and the runner's numeric ID,
  and nothing else;
- delete a runner unless it is busy: worker names the repository and the
  runner's ID; the key holder reads the runner's status itself and answers
  deleted, busy or gone.

Worker gets no read through these two requests, not even the status read
the busy check needs. Kyle answered D6 with A (Orca
HOMELAB-D8), which settled the runner's busy check and its deletion at
repository scope. The scheduler's reads were left open, and Kyle settled
them on 2026-12-19 through Orca HOMELAB-D9 (the record's D8): one App,
its key with the key holder only, so the key holder answers every read
the scheduler makes, and both requests at organisation scope too.
"The key holder's interface to worker", below, is the whole of it.

It must refuse: a repository not on its allowlist; `ky1ejs/homelab` and
`kylejs-macOS-bootstrap` whatever the allowlist says; a runner whose name
is not one of the Studio's (`mac-studio-`, section 7); labels other than
the entry's; and any other request, including one for the key or for a
token. `allowRepositoryScope` (section 8) may be true only when
registration goes through it.

**How it is built** (HOMELAB-18, `mac/ci/key-holder`,
`mac/ci/key-holder.nix`), as merged; what HOMELAB-27 to HOMELAB-29 add is
in the interface below. A bash script that runs as its own hidden macOS
user, `_cikeys` (uid 472, no login shell, no home), declared in Nix as
`mac/diag-mcp`'s `_macdiag` is. Worker reaches it through one sudo rule,
`worker ALL = (_cikeys) NOPASSWD: <its store path>`, by the command
`ci-key-holder`, which the slots' `CI_KEY_HOLDER` names. Since
HOMELAB-27 the user, its folder, the rule and the command are installed
whenever the config has an entry (`homelab.ci.keyHolder.enable`'s
default), Cut's included, since every entry will need the key holder; so
the first apply after it creates `_cikeys`, and must come from a desktop
session (docs/mac-studio.md, "The key holder"). Setting
`homelab.ci.keyHolder.enable = false` leaves them out, and an assertion
refuses that while the config has an entry, since every entry's runner
registers through it. `CI_KEY_HOLDER` is in every slot's environment, at
either scope. (Changed 2026-12-19: this record had HOMELAB-27 install
`CI_KEY_HOLDER` with the rest; HOMELAB-27 left it with repository scope,
so the key holder's arrival changed nothing Cut's slots ran, and the
assertion refused turning it off only while an entry had repository
scope. HOMELAB-31 moved Cut's runner onto the key holder, put
`CI_KEY_HOLDER` in every slot's environment and widened the assertion to
any entry.) With no key in its folder, every request that
is not refused fails, "no key", and changes nothing. A launchd daemon
behind a socket was the alternative: a second program to write, bound and
test for two short requests, where sudo passes the runner's TERM on, its
rule can keep none of worker's environment, and it has the Studio's
precedent in Softnet's rule.

- **Its environment** is its own. macOS's stock sudoers keeps HOME, and
  jq loads `$HOME/.jq` into every program, where a definition replaces a
  builtin: PR 187's review showed a planted one making the delete remove a
  busy runner that wasn't this Studio's. So the script unsets every
  exported variable before anything else and sets PATH, `HOME=/var/empty`,
  `LC_ALL=C` and IFS, and its header names what each tool it runs would
  otherwise read. The sudo rule's own Defaults keep no variable
  (`env_reset, !env_keep, !setenv`), which covers what acts before the
  script's first line, such as `BASH_ENV` (sudo strips those anyway).

- **The key** is `/var/db/ci-key-holder/app.pem`, with `client-id` beside
  it, in a folder root makes `_cikeys`'s, mode 700, and never looks
  inside. The script refuses to run while anything there is not
  `_cikeys`'s, can be read, written or entered by anyone else, or is a
  symlink. Kyle puts the key in by hand.
- **The allowlist** is a JSON file in the Nix store, so root's and
  read-only, that `mac/ci/repositories.nix` writes from every entry since
  HOMELAB-27, organisation scope included: each one's owner, repository,
  label, scope and group (null at repository scope), and the slot count.
  Its path is written into the script at build time; nothing a
  request says can add to it. It leaves out the two deployed repositories
  even if an assertion is bypassed, and the script refuses both again.
- **The request** is data: a fixed grammar of `jitconfig <owner>/<repo>
  <name> <label>`, `delete <owner>/<repo> <id>`, and since HOMELAB-27
  `runs <owner>/<repo> <status> [<ETag>]` and `jobs <owner>/<repo> <run
  id> [<ETag>]`, each name through a strict pattern, a runner name of
  `mac-studio-<slot>-<14 digits>` with a slot the config has, and an ID of
  1 to 19 digits. GitHub's paths are built from the allowlist's spelling
  and the ID. A delete reads the runner first and refuses one whose name
  GitHub gives is not this Studio's. Since HOMELAB-29 `jitconfig` and
  `delete` serve an organisation-scope entry too, as the interface below
  sets out.
- **GitHub**: the App's JWT, `GET /repos/{owner}/{repo}/installation`, an
  installation token narrowed to the one repository and Administration:
  write, then the runner endpoints of the table above and no other; at
  organisation scope (HOMELAB-29) `GET /orgs/{org}/installation`, a token
  narrowed to organisation Self-hosted runners: write and no repository,
  the group list for a config, then the organisation's runner endpoints;
  for a
  read, a token narrowed to the repository and Actions: read and
  Metadata: read, cached (below), then the read. A read's installation
  lookup is the repository's at either scope, since its token is narrowed
  to that repository. curl and the tools that see the key or a token are
  fixed paths; curl runs with an empty environment, https only, no
  redirect, 10 seconds and 64 KB a call, 4 MB for a read's answer. The
  token goes to curl in a file and is never printed. A config takes 3
  calls, a delete 4 and a read at most 4, so the key holder ends by
  itself within 40 seconds of network (`runners` 60 and `default-push` 70,
  "Time" below), and a TERM kills its call and
  exits at once, leaving no child.
- **The runner group** sent with a repository-level registration is 1,
  the Default group's ID as believed above; still **unverified**.

Each key holder request has 90 seconds (`key_holder_seconds`) while the
run goes on, and 12 (`key_holder_exit_seconds`) in cleanup, after which the
runner counts it as failed: no config at registration, which fails the run,
and not removed on the other paths. The request runs in a process group of
its own: at the limit the runner sends the group TERM, then KILL 3 seconds
later (`key_holder_grace`), and once the request ends, in time or not, it
kills whatever the request left in its group. The answer goes through a
FIFO to `head`, in a group of its own, capped at 64 KB; a longer one fails
the request. `head` ends only when every writer has closed the FIFO, so
once the request has ended it gets one more second
(`key_holder_drain_steps`); if a writer the runner can't signal still holds
the FIFO, `head` is killed and the request fails. So a key holder that
ignores TERM, leaves a child in its group or out of it, or writes without
end holds a run at most its limit, the grace and that second, and the
runner waits on nothing it can't kill. At repository scope, cleanup's 12
seconds keep the whole cleanup inside the slot agents' 60-second
`ExitTimeOut`; `mac/ci/runner`'s `remove_runner` adds the waits up (54
seconds). Since HOMELAB-31 that holds at organisation scope too. Before
it, Cut's organisation-scope cleanup was not counted there: its GitHub
sign-in and delete went through `api()`'s retried 30-second calls.

The bound the runner can't give: the real key holder's processes are
`_cikeys`'s, which worker cannot signal. sudo passes the TERM on
(unverified on macOS, section 12); if it does not, or sudo is KILLed
first, the key holder runs on by itself and can still register or delete
after the runner gave up. Its own limits bound that: at most 4 calls of 10
seconds, so 40 seconds from the request's start; `default-push`, which
changes nothing, ends within 70. That is under the 90 a
config gets, so no config arrives after its run gave up, but over
cleanup's 12, so cleanup's delete can still go through after cleanup
logged the runner as not removed, which leaves it removed.

What it does not remove: worker can still ask for a JIT config for an
allowlisted repository, so a compromised worker can register a runner that
takes that repository's next job, secrets included. That is what worker can
do in cut-watch with `cut-mac-runners`' key while that key stays in its home
(until Orca HOMELAB-D13 retires the App). What it removes is
the rest of the list above: no deleted repository, deploy key or changed
setting through this key.

**The reads: closed 2026-12-19** (this paragraph was "Open: the reads").
Kyle's answer to D1 names JIT configs and runner deletions,
and D6 (Orca HOMELAB-D8) puts the busy check a deletion needs inside the
delete request, so worker's runner needs no read of a runner's status:
the key holder's delete reads it. At repository scope the scheduler still
reads: the runner list (Administration: read, the table above), the queue
(Actions: read, section 3), the fork-approval policy (Administration: read,
section 6) and the actor check (section 6). The key holder answering those
too, or minting worker an installation token narrowed to read permissions
on the allowlisted repositories (the narrowing above), were the two ways
seen. HOMELAB-18 built the key holder without either and put the choice to
Kyle as Orca HOMELAB-D9, which also offered a third, read-only App for
worker. A narrowed token with Administration: read would expose section
2's list of reads to worker on those repositories. Kyle chose none of the
options and answered with one App whose key only the key holder holds
(section 2), so the key holder answers every read: the first of the two
ways, at both scopes. Those requests are built (HOMELAB-27,
HOMELAB-28) and the scheduler uses them (HOMELAB-30), so HOMELAB-32
accepted `allowRepositoryScope` (section 8).

**The key holder's interface to worker** (Orca HOMELAB-D9, 2026-12-19).
This replaces "two requests". Worker's whole surface on the key holder is
the nine requests below, and the key holder refuses anything else. On
main `jitconfig` and `delete` at repository scope (HOMELAB-18), the
token cache, the allowlist of every entry and `runs` and `jobs`
(HOMELAB-27), `fork-approval`, `permission`, `member` and `runners`
(HOMELAB-28), and `jitconfig` and `delete` at organisation scope
(HOMELAB-29) exist, and `default-push` (D13, 2026-12-27). HOMELAB-31 moved Cut's runner onto `jitconfig` and
`delete`, and since HOMELAB-30 the scheduler sends every read and
deletion through them (`mac/ci/scheduler/keyholder.go`).

Every request is arguments only, `ci-key-holder <request> <owner>/<repo>
...`, through the fixed grammar and patterns HOMELAB-18 set. The
`<owner>/<repo>` names an entry on the allowlist, which from HOMELAB-27
lists every entry of `mac/ci/settings.nix`, organisation scope included,
with its scope, group and label. The entry's scope picks the endpoint;
the owner, repository, group and label in GitHub's paths and bodies come
from the allowlist, never the request's spelling.

| Request | Arguments after the entry | GitHub | Token narrowed to | Answer |
|---|---|---|---|---|
| `jitconfig` | runner name, label | repository: `POST /repos/{owner}/{repo}/actions/runners/generate-jitconfig`. Organisation: `GET /orgs/{org}/actions/runner-groups`, for the ID of the group the entry names, then `POST /orgs/{org}/actions/runners/generate-jitconfig` | the repository and Administration: write; at organisation scope, organisation Self-hosted runners: write and no repository permission | `runner_id`, `encoded_jit_config` |
| `delete` | runner ID | `GET` then `DELETE` `.../actions/runners/{runner_id}` at the entry's scope | as `jitconfig` | `deleted`, `busy` or `gone` |
| `runs` | `queued` or `in_progress`, optional ETag | `GET /repos/{owner}/{repo}/actions/runs?status=...&per_page=100` | the repository, Actions: read and Metadata: read | per run `id`, `event`, `head_repository` (its full name), `actor` and `triggering_actor` (logins), `private`, `head_sha` (40 lower-case hex digits, or empty) and `pull_request` (the highest number of the run's pull requests whose head and base are both this repository, or 0; a fork's pull request is left out), the last two for section 7's running file |
| `jobs` | run ID, optional ETag | `GET /repos/{owner}/{repo}/actions/runs/{run_id}/jobs?filter=latest&per_page=100` | as `runs` | per job `id`, `run_id`, `status`, `labels`, `created_at`, `runner_name` (empty while GitHub's is null) |
| `fork-approval` | none | `GET /repos/{owner}/{repo}/actions/permissions/fork-pr-contributor-approval` | the repository, Administration: read | `approval_policy` |
| `permission` | login | `GET /repos/{owner}/{repo}/collaborators/{username}/permission` | the repository, Metadata: read | `permission`; any status but 200 is a failure |
| `member` | login | an organisation owner: `GET /orgs/{org}/members/{username}`. A personal account: only the `GET /repos/{owner}/{repo}/installation` every request makes, whose account type says it is one; no membership call and no token | organisation Members: read | `member`: true for 204, false for 404 or 302; false, with no membership call, when the installation's account is a user |
| `runners` | none | repository: `GET /repos/{owner}/{repo}/actions/runners?per_page=100&page=N`. Organisation: `GET /orgs/{org}/actions/runners?per_page=100&page=N`. Pages until a short one, at most 3; a fourth is a failure | repository: the repository, Administration: read. Organisation: Self-hosted runners: read | per runner whose name is this Studio's (`mac-studio-<slot>-<14 digits>`) only: `id`, `name`, `online` (GitHub's `status` is `online`), `busy` |
| `default-push` | runner name | `GET /repos/{owner}/{repo}` for the default branch, `GET .../actions/runs?event=push&branch={default}&per_page=100` and, when no push has the job, the same with `event=schedule`, `GET .../actions/runs/{run_id}/jobs` for at most 50 of those runs, both lists together, that are unfinished or ended in the last 30 minutes, and `GET .../activity?ref=refs/heads/{default}&per_page=100`, the branch's history. A run's attempt, commit, time and called workflows come from its list | as `runs`; the history needs Contents: read except on a public repository | `default_push`: `yes`, `no` or `running` (section 10) |

The endpoints' permissions are from [Permissions required for GitHub
Apps](https://docs.github.com/en/rest/authentication/permissions-required-for-github-apps),
read 2026-12-19 from `src/github-apps/data/fpt-2022-11-28/server-to-server-permissions.json`
in `github/docs`; the run and job fields are section 3's. Each maps to one
method on main: `runs` to `GitHub.ListRuns`, `jobs` to `ListJobs`,
`fork-approval` to `ForkApprovalPolicy`, `permission` to
`CollaboratorPermission`, `member` to `IsOrgMember`, `runners` to
`ListRunners`, and `delete` to `Remover.DeleteRunner`, all in
`mac/ci/scheduler/github.go`; `jitconfig` and `default-push` are the
runner's alone. The
organisation runner list is the organisation's, not the group's: a runner
of this Studio's in another group is still this Studio's to clean up, and
it needs no group lookup. `DeleteRunner` counts `deleted` and `gone` as
removed and `busy` as not, which leaves the runner for the next cleanup.
`IsOrgMember` names the entry whose run is being checked, never another
entry of the same owner's: the key holder finds the installation from the
entry's repository, so an entry whose repository the App is not
installed on answers `not_installed` to its own member reads alone, and
the owner's other entries are unaffected. At organisation scope `runners`
and `delete` name an entry of the target's group and go to the
organisation's own paths, but only `runners` depends on which entry. It
is a read, so the key holder finds its installation from the entry's
repository, and an entry whose repository is not in the installation
answers `not_installed`. `ListRunners` names the group's first entry, in
the config's order, and on `not_installed` alone asks again with the
next, until one answers or the group has none left; the list is the
organisation's whichever entry names it. Any other answer ends it there:
a refusal (exit 2), a failure or a rate limit would meet the next entry
too, and a rate limit is the installation's to wait out (Orca
HOMELAB-66). `delete` names the first entry: it is a write, which at
organisation scope mints from the organisation's installation
(`GET /orgs/{org}/installation`), whatever entry it names.

**Answers.** On stdout, one line of JSON with fixed keys, built by jq from
the named fields alone, so a field GitHub adds (a job's `steps`, a run's
`repository` object) is never printed. `jitconfig` and `delete` keep
HOMELAB-18's answers. A read answers one of:

- `{"answer":"ok", <its fields>, "etag":..., "rate":{"remaining":N,"limit":N}}`;
- `{"answer":"not_modified","etag":...,"rate":{...}}` for a 304 to the
  ETag it was given, and nothing else, so the scheduler keeps what it had
  (`Page.NotModified`);
- `{"answer":"rate_limited","until":<epoch seconds>}` for a 403 or 429
  GitHub marked as a rate limit, `until` from `retry-after`, or
  `x-ratelimit-reset` when `x-ratelimit-remaining` is 0, or a minute on for
  a 429 with neither, as the scheduler's own client did before HOMELAB-30
  (section 3), so the
  scheduler waits as `RateLimitError.Until` says;
- `{"answer":"not_installed"}` when GitHub has no installation of the App
  for the entry's repository or organisation.

`etag` is the answer's ETag header, empty when it has none. `rate` is its
`x-ratelimit-remaining` and `x-ratelimit-limit`, 0 when absent, as `Rate`
holds them. `jitconfig` and `delete` treat a rate
limit as a failure, as now: the runner counts it as no config, or not
removed. Exit status 0 is an answer, 2 a refusal and 1 a failure, the last
two with nothing on stdout, as HOMELAB-18 set.

**ETags.** Only `runs` and `jobs` take one, as an optional last argument
matching `(W/)?"<1 to 128 letters and digits>"`, sent as `If-None-Match`.
The key holder keeps no ETag: the scheduler keeps them (section 7, State)
and hands each back.

**Refused** (exit 2), beyond HOMELAB-18's list (an entry not on the
allowlist, the two deployed repositories, a runner name not this
Studio's, a label not the entry's, any other request): a status other
than `queued` or `in_progress`; a run or runner ID that is not 1 to 19
digits; an ETag outside its pattern; a login outside GitHub's pattern (a
letter or digit, then up to 38 letters, digits or hyphens, with an
optional `[bot]` suffix, since Dependabot's runs have `dependabot[bot]` as
actor, section 6), which goes into the path percent-encoded, so curl reads
no `[` as a glob; and an organisation-scope `jitconfig` for an
organisation with no group of the entry's name.

**Time.** Each GitHub call keeps HOMELAB-18's 10 seconds. A read whose
token is cached makes one call (`runners` up to 3); minting one adds two
(the installation lookup, then the token), and a 401 to a cached token
adds those two and the read again. So a read ends within 40 seconds of
network (`runners` 60). `jitconfig` and `delete` stay within 4 calls, 40
seconds, at either scope: an organisation's registration is the lookup,
the token, the group list and the registration; a delete the lookup, the
token, the read and the delete. `default-push` makes as many calls as it
needs to find the job, and starts none 60 seconds after the request began,
so it ends within 70. That keeps the runner's 90 seconds;
cleanup's 12 are short of it at both scopes, as section 1 already counts
at repository scope. GitHub's answer to a read is read up to 4 MB, since
100 runs each carry the repository twice (about 1.5 MB a page, estimated,
not measured); the key holder's own answer stays under the 64 KB the
runner reads, and the scheduler reads at most those 64 KB too, stopping
the key holder past them (HOMELAB-30, section 3, "A process per
request").

**Installation tokens.** The key holder mints them itself, as HOMELAB-18
does: the App's JWT, the installation lookup (`GET
/repos/{owner}/{repo}/installation`, or `GET /orgs/{org}/installation`),
then `POST /app/installations/{installation_id}/access_tokens` with
`repositories` and `permissions`. A token "cannot be granted permissions
that the app was not granted", and "will expire after 1 hour"
([Generating an installation access token for a GitHub App](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-an-installation-access-token-for-a-github-app),
read 2026-12-19 from its source and the reusable
`data/reusables/apps/generate-installation-access-token.md`). Built in
HOMELAB-27:

- **Read tokens are cached** in `/var/db/ci-key-holder/tokens/`, a folder
  inside the key's, `_cikeys`'s, mode 700, one file per token, mode 600,
  written to a temporary name there and renamed, so two requests at once
  never read half a token; two that both miss each mint one, which costs a
  mint, not a wrong answer. The cache is under the key's rule: anything
  there not `_cikeys`'s alone, or a symlink, and the key holder refuses to
  run. Worker cannot enter `/var/db/ci-key-holder` at all ("The key",
  above).
- **Each is keyed and narrowed** to one repository and one permission set
  of the table: Actions: read and Metadata: read for `runs` and `jobs`;
  Administration: read for `fork-approval` and the repository `runners`;
  Metadata: read for `permission`; at organisation scope, no repository
  and Self-hosted runners: read for `runners`, or Members: read for
  `member`. The file's name comes from the allowlist's spelling and the
  set's name, never the request's: `tokens/<owner>+<repo>+<set>`, or
  `tokens/<owner>+<set>` for a token that names no repository, `+`
  being in no GitHub name, and `actions-read` the set of `runs` and
  `jobs` (HOMELAB-28 added `administration-read`, `metadata-read`,
  `members-read` and `runners-read`). It holds the token's expiry in
  epoch seconds, then the token. The installation lookup is the
  repository's for every read; for a token that names no repository its
  answer must give the account's type as `Organization`, and for
  `member` a `User` answers false with no further call.
- **For how long**: reused until 5 minutes before the `expires_at` GitHub
  gave with it, held to an hour from the mint whatever GitHub says, so at
  most 55 minutes; replaced at once when GitHub answers 401 to it, and the
  read sent again once. A token with no `expires_at` that parses is used
  for its request alone, as is one the key holder cannot write to the
  cache, which it logs as `could not cache the token for <owner>/<repo>`.
- **What a token may hold**: letters, digits, `_`, `.` and `-`, and
  nothing else, since it is written into the request's header file and
  the cache file a line each; any other character, or none, fails the
  request (`is not one`) or misses the cache. GitHub's stateless tokens,
  which every installation now gets, are `ghs_<App ID>_<JWT>`: about
  520 characters, varying as the claims do, with the JWT's two dots and
  base64url `-` and `_`. The key holder checks no length; the answer
  that carries a token is at most 64 KB. ("Stateless GitHub App
  installation tokens rolled out",
  <https://github.blog/changelog/2026-10-02-stateless-github-app-installation-tokens-rolled-out/>,
  and "Notice about upcoming new format for GitHub App installation
  tokens",
  <https://github.blog/changelog/2026-04-24-notice-about-upcoming-new-format-for-github-app-installation-tokens/>,
  GitHub changelog. A web search on 2026-12-19 returned both URLs and
  summaries giving this format: `ghs_<APPID>_<JWT>`, about 520
  characters, variable length, two dots. github.blog was outside the
  session's network, so neither page has been read in full.)
  The key holder refused them until HOMELAB-67.
- **Write tokens are never cached.** `jitconfig` and `delete` mint a fresh
  token each, Administration: write or Self-hosted runners: write, keep it
  only in the request's own temporary folder, as HOMELAB-18 does, and
  never use a read token. They run a few times a job; a cached write token
  would outlive the request that needed it.

**Why worker never receives a token.** A token is a bearer credential for
every endpoint its permissions open, on every repository it names, for up
to an hour. Actions: read reads a repository's logs and artifacts, and
Administration: read section 2's list (deploy keys, rulesets, settings,
traffic). A typed answer carries only the fields the scheduler uses.
Whatever worker can read, its Remote Control sessions, which run other
people's code, can read (docs/mac-studio.md, "Accepted risks"). That was
Orca HOMELAB-D9's option C, which Kyle did not choose.

**Builds:** HOMELAB-5 registers either way, by the repository entry's
`scope`, with the label and group from the entry, and deletes the runner
at the same scope: at organisation scope with the org App's key, at
repository scope through the key holder's delete request (D6, Orca
HOMELAB-D8; HOMELAB-18), sending no read there. HOMELAB-27 to HOMELAB-29
build the rest of the interface above, and HOMELAB-31 moved Cut's runner
onto it: since HOMELAB-31 `./runner` registers and deletes through the key
holder at either scope, and reads no key, mints no token and calls no
GitHub API. HOMELAB-30 moved the scheduler's reads and deletions onto it,
so no process of worker's reads a key or mints a token at either scope.

Before HOMELAB-31, at organisation scope `./runner` deleted on three paths
with the org App's key (`mac/ci/runner` on main at 66efb5a). The drain
watcher (`watch_for_drain`) and the idle limit (`watch_idle`), through
`remove_if_idle`, read the runner's `busy` first and deleted only when it
was false. The exit path (`cleanup`'s `remove_runner`, on every exit)
deleted without reading it: a runner that ran its job has removed itself,
and that delete is a 404. At repository scope, and since HOMELAB-31 at
organisation scope too, all three send the key holder's "delete unless
busy" and nothing else, and only `deleted` or `gone` counts as removed; a failure or any
other answer counts as not removed. On the drain and idle paths `busy`
leaves the runner to its job. The exit path's delete can come back busy
where the organisation path's had no check before HOMELAB-31, for example for a slot whose
VM a limit stopped mid-job, while GitHub still reports its runner busy
(whether it does for an offline runner is **unverified**). The runner
logs that answer, or a failure, and ends as it would have, never retrying
or waiting, so the runner stays registered, offline. A `jitconfig`
request killed at its limit (below) after GitHub registered the runner
leaves one too, whose ID the run never learns. Section 7's cleanup, the
record's backstop for a runner left registered, removes such a runner:
the key holder's `runners` request, which Orca HOMELAB-D9 settled and
HOMELAB-28 built, followed by its `delete`, which HOMELAB-29 extended to
organisation scope, both of which the scheduler's cleanup sends since
HOMELAB-30 (the runner has called `delete` at both scopes since
HOMELAB-31). HOMELAB-32 accepted `allowRepositoryScope` (section 8),
and it is true on main since Pillar's entry, the first with repository
scope (Orca HOMELAB-D18 option B, HOMELAB-72).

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

**Decision, 2026-12-19: one App** (Orca HOMELAB-D9, the record's D8).
Kyle answered with none of its options: "I don't fully understand the
question, but I don't want to have to go through like 3 apps to get Mac
Studio CI to work. It should work through one app for ease of management
and installation." Asked in the session the same day who holds that one
App's key, he chose "Key holder only". So one GitHub App serves every
owner the Studio serves, cut-watch and ky1ejs; only the key holder holds
its key; worker holds no App key and asks the key holder for
registrations, deletions and every read the scheduler makes (section 1,
"The key holder's interface to worker"). Orca HOMELAB-D10 then asked
Kyle to make the App, owned by `ky1ejs`, set to "Any account", with the
permissions below, installed on cut-watch with `cut` selected and on
ky1ejs with only the repositories to serve. He answered it "Done" the
same day, in his words: "Made an app called "ci-der" and installed on
both Pillar and Cut. I have the pem on my laptop." So the App is
`ci-der`, installed on Pillar and on Cut; its owner, visibility and
permissions are what D10 asked for, which his words do not confirm
(section 12, item 15). Cut's runner moved off
`cut-mac-runners` to it with HOMELAB-31, and Cut's scheduler polls with
it since HOMELAB-30. Putting its key on the Studio (Orca
HOMELAB-D11) and retiring `cut-mac-runners` (Orca HOMELAB-D13) stay open:
Kyle takes both at deploy time, since moving Cut breaks its CI until the
new App is set up on the Studio. This record decides neither.

What changed the answer: the two Apps below left the scheduler's reads
with no answer, and Orca HOMELAB-D9's ways to give them one were a third
App or a wider key holder. Kyle put one App, for ease of management and
installation, above the two-App design's separation of keys between
accounts. The two-App decision and its reasons follow as they were
weighed, each paragraph marked where it is reversed.

**`ci-der`'s permissions**, each with the requests of section 1 that need
it ([Permissions required for GitHub Apps](https://docs.github.com/en/rest/authentication/permissions-required-for-github-apps),
read 2026-12-19 from `src/github-apps/data/fpt-2022-11-28/server-to-server-permissions.json`):

- Repository **Administration: write**: `jitconfig` and `delete` at
  repository scope (`POST .../actions/runners/generate-jitconfig`, `GET`
  and `DELETE .../actions/runners/{runner_id}`). GitHub lists
  `fork-approval` and the repository's `runners` at Administration: read;
  whether a token narrowed to read is minted from this write, and serves
  them, is **unverified** (section 12, item 17).
- Repository **Actions: read**: `runs` and `jobs`.
- Repository **Metadata: read**: `permission`
  (`GET .../collaborators/{username}/permission`).
- Organisation **Self-hosted runners: write**: `jitconfig` and `delete` at
  organisation scope (`POST /orgs/{org}/actions/runners/generate-jitconfig`,
  `GET` and `DELETE /orgs/{org}/actions/runners/{runner_id}`), and at read
  the group lookup (`GET /orgs/{org}/actions/runner-groups`) and the
  organisation's `runners` (`GET /orgs/{org}/actions/runners`), which
  GitHub lists at read; whether a token narrowed to read serves them is
  section 12, item 17.

Not asked for now: organisation **Members: read**, which `member` needs
for a public repository an organisation owns (`GET
/orgs/{org}/members/{username}`, section 6). No such entry exists. Adding
it later is a new organisation permission each organisation approves (the
page above), and until then a `member` request for an organisation fails,
since the key holder cannot mint a token with it, so the actor check fails
and holds such an entry. On a personal account the organisation
permissions reach nothing: they "allow your app to access resources
related to the organization where the app is installed, if it is installed
on an organization account"
([Choosing permissions for a GitHub App](https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/choosing-permissions-for-a-github-app),
read 2026-12-19).

**What follows from one App on two accounts.**

- **It must be public.** A private App "can only be installed on the
  account that owns the app" (above); `ci-der` is installed on Cut, in
  cut-watch, and on Pillar, in ky1ejs, so it must be set to **Any
  account** under
  "Where can this GitHub App be installed?"
  ([Registering a GitHub App](https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/registering-a-github-app),
  read 2026-12-19). A public App has "a landing page with an **Install**
  button, so that other people can install the app on their accounts"
  ([Making a GitHub App public or private](https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/making-a-github-app-public-or-private),
  read 2026-12-19). What that lets a stranger do: see the page, and install
  `ci-der` on their own account, which gives the App, so whoever holds its
  key, access to the stranger's repositories, not the stranger access to
  ours. What it does not let them do: get the key or a token (the key
  holder hands neither to anyone, section 1); have the Studio serve their
  repository (the key holder answers only its allowlist, which
  `mac/ci/settings.nix` writes, and the scheduler polls only those
  entries, section 8); or change the App's permissions or settings, which
  only its owner can (Modifying a GitHub App registration, above). Their
  installation is never used.
- **Its permissions are the same on every installation.** "When a user
  installs an app on their user account or organization, they see and
  grant the repository and organization permissions that the app
  requested" (Choosing permissions for a GitHub App, above); the installer
  chooses the repositories, not the permissions (Reviewing and modifying
  installed GitHub Apps, below; that there is no per-repository choice is
  still **unverified**, as below). So `ci-der` holds repository
  Administration: write on `cut` as well as on `pillar`, and the rule
  "cut-watch's App never gains Administration" is **reversed**. A leaked
  key now reaches `cut` with Administration: write: section 1's list
  (delete the repository, change its settings, add a deploy key with write
  access, delete its branch protection), which narrowing a token does not
  stop, since the key can mint an unnarrowed one (section 1).
- **Why the key holder is the answer.** The key is the one thing that
  grants that, and it is a file only `_cikeys` can read, in a folder
  worker cannot enter (section 1). Worker, whose Remote Control sessions
  run other people's code, gets JIT configs and typed answers, never the
  key and never a token. What worker can still do is section 1's "What it
  does not remove", now at both scopes: ask for a JIT config for an
  allowlisted repository, whose runner takes that repository's next job.
- **Rate limits** stay per installation (section 3): `ci-der`'s on
  cut-watch and its on ky1ejs each have their own.

*Reversed 2026-12-19 (Orca HOMELAB-D9, above); kept for its reasoning:*

Decision: **two Apps**. `cut-mac-runners` stays private to cut-watch with
its organisation permission, plus Actions: read (section 3). A second App,
owned by `ky1ejs`, private, with Administration: write and Actions: read,
is installed on **Only select repositories**
([Installing your own GitHub App](https://docs.github.com/en/apps/using-github-apps/installing-your-own-github-app),
read 2026-12-17), never on the two deployed repositories. Each key reaches
one account; a leak of the second does not reach cut-watch, and cut-watch's
App never gains Administration. Kyle answered D1 with B, so the second App
exists, and its key is held by the key holder (section 1, HOMELAB-18), not
by worker.

*Written for two Apps. Since 2026-12-19 one App, `ci-der`, would serve
every entry, and it holds Administration: write on every installation,
so serving a public entry grants it nothing new. Kyle accepted serving
Pillar through `ci-der` on 2026-12-19 by installing `ci-der` on
`ky1ejs/pillar` and choosing Orca HOMELAB-D18 option B (section 6, D2).
Members: read for an organisation's entry stays open; Pillar, on a
personal account, does not need it. Kyle answered Orca
HOMELAB-D10 "Done"; before asking, D10's text set out what Administration:
write on `cut` means (whoever holds the key could delete `cut`, change
its settings or add a deploy key). Whether that write serves the read
endpoints is still the open question below (section 12, item 17); if
the narrowed read token does not get the fork-approval policy, the trust
test holds Pillar's runs:*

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

*Reversed 2026-12-19: one App holds Administration on `cut` (above), so
the rule this paragraph keeps is gone. Kept for its reasoning:*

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
cut-watch needs a permission the record has not agreed to. Kyle's answer to
D2 admits public repositories he hooks up, but does not settle this: he has
not been asked to accept Administration: read for a specific App, on
`cut-mac-runners` or on the second App. Until he accepts it for the App
that would serve it, no public repository is served by that App. A new
repository permission is also approved by cut-watch, as above.

**Serving a public repository still costs Administration: read.** D2's
answer does not remove the fork-approval check, so this section's cost
stands for every public entry, and section 6's actor check adds its own
(Members: read, for an organisation's repository).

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

`cut-mac-runners`' files are `~/.config/ci/<app>/client-id` and
`<app>.pem`, mode 600. From HOMELAB-8 the runner and the scheduler read an
App's files from its own folder only, until they moved to the key
holder. The shared `github-app-client-id` and
`github-app.pem` in `~/.config/ci` are read by nothing. They stay on disk
for a revert of HOMELAB-8 (docs/mac-studio.md, "Rolling back"). The second
App's key is never in worker's home: it is the key holder's, in
`/var/db/ci-key-holder`, which only `_cikeys` can enter (section 1).
With one App, `ci-der`'s key is that key. Since HOMELAB-31 the runner
reads nothing under `~/.config/ci/`, and since HOMELAB-30 neither does
the scheduler, nor does the heartbeat check `cut-mac-runners`' files
there: nothing reads an App's files in `~/.config/ci/`, so deleting them
takes nothing down. Deleting `cut-mac-runners`' files from worker's home
is part of retiring that App, Orca HOMELAB-D13, which Kyle takes at
deploy time, once a Cut job has passed through `ci-der`.

**Builds:** HOMELAB-4 names the App per repository entry (`app`);
HOMELAB-5 picks the key by it, or the key holder for the second App.
Since the one App: HOMELAB-27 to HOMELAB-29 (the key holder's requests),
HOMELAB-30 (the scheduler through them), HOMELAB-31 (Cut's runner through
them, built, and the docs for setting up `ci-der` and retiring
`cut-mac-runners`, in docs/mac-studio.md), HOMELAB-32 (`app` dropped,
built: an entry that sets it fails evaluation naming Orca HOMELAB-D9).

## 3. Finding queued jobs by polling

Per repository, with an installation token. Since Orca HOMELAB-D9 the
scheduler sends both reads through the key holder, as section 1's `runs`
and `jobs`, and the key holder holds the token. The key holder answers
both since HOMELAB-27, and the scheduler asks it for them since
HOMELAB-30 (`mac/ci/scheduler/keyholder.go`), with `ci-der`'s
installation: the scheduler mints no token and reads no key.

1. `GET /repos/{owner}/{repo}/actions/runs?status=queued` and
   `?status=in_progress`, `per_page=100`. A run in progress can hold queued
   jobs that waited on `needs`.
2. For each such run, `GET /repos/{owner}/{repo}/actions/runs/{run_id}/jobs?filter=latest`,
   keeping jobs whose `status` is `queued` and whose `labels` (the job's
   `runs-on`) a runner registered for the entry could be given: every
   label the entry's or one of GitHub's default labels, or none (section
   6). Only those that name the entry's label and nothing else are demand
   (section 4);
   the rest are there for section 6's trust test.

Both need repository Actions: read
([List workflow runs](https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository),
[List jobs for a workflow run](https://docs.github.com/en/rest/actions/workflow-jobs#list-jobs-for-a-workflow-run),
read 2026-12-17). A job's `runner_name`, `runner_id` and `runner_group_id`
are null until a runner is assigned. A run carries `event`,
`head_repository`, `actor`, `triggering_actor` and `repository.private`,
which section 6 uses.

For Cut, `cut-mac-runners` needs Actions: read on `cut`, a new repository
permission cut-watch approves, and its installation's repository access
changed from *No repositories* to `cut` only: without that, the permission
reaches no repository. It gives the org App's key read access to `cut`'s
workflow runs, logs and artifacts, which adds nothing worker cannot already
read: worker's `cut-watch` token reads every cut-watch repository.
Changed 2026-12-19 with section 2: `ci-der` holds Actions: read on `cut`,
and on every repository it serves. The scheduler reads Cut's queue with
it since HOMELAB-30, through the key holder, so `ci-der` must be
installed on cut-watch with `cut` in its repositories, and its key in the
key holder's folder, before the apply that carries HOMELAB-30
(docs/mac-studio.md, "Before the first apply"). `cut-mac-runners`' Actions: read is unused from then on,
and Cut's runner has registered through `ci-der` since HOMELAB-31.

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
on each account has its own: with one App (section 2), `ci-der`'s
installation on cut-watch and its installation on ky1ejs.

**Interval.** Each poll is 2 list calls per repository plus one jobs call
per active run, `2N + R` for N repositories and R active runs on one
installation; a public entry's actor checks (section 6) are counted in R
too. ETags make an idle poll free, but not a busy one: a jobs list
carries each step's status and times, and the in-progress runs list moves
with `updated_at`, so while runs are active nearly every call is a full
200. Polled every I seconds, that is `(2N + R) * 3600 / I` an hour; keeping
it under half of 5,000 gives `I >= 1.44 * (2N + R)`. The scheduler
recomputes the interval each poll as `max(15, ceil(1.5 * (2N + R)))`
seconds, with R from the last poll, and doubles it while
`x-ratelimit-remaining` is under a quarter of `x-ratelimit-limit`. One Cut
push starting 15 runs gives `I = 26` seconds. Webhooks would be cheaper but
need an inbound endpoint, which the Studio has no way in for.

**A process per request** (through the key holder, section 1; built in
HOMELAB-30). The arithmetic above counts GitHub calls, and it
holds unchanged: with its token cached, each of the `2N + R` reads is
still one GitHub call, and the cache adds at most two calls (the lookup
and the mint) per repository and permission set every 55 minutes, which
is a handful an hour against the 2,500 the interval keeps to. So the
interval stays `max(15, ceil(1.5 * (2N + R)))`. What changes is how long
a pass takes. Each read is now a sudo, a bash, jq and curl starting, and
the round trip, say p seconds, so a pass takes about `(2N + R) * p`. The
scheduler sleeps the interval after a pass ends (`mac/ci/scheduler/run.go`),
so a slower pass lowers the rate of calls, never raises it, but a queued
job can wait up to `I + (2N + R) * p` for its assignment. For one Cut push
of 15 runs that is `17 * p` on top of the 26 seconds; p is **unmeasured**
(section 12, item 19). The heartbeat calls a pass stale when the last one
ended over 3 intervals and at least 5 minutes ago (section 7); passes end
`I` plus a pass apart, so a healthy scheduler stays clear of it while a
pass takes under `max(3 * I, 300) - I` seconds, 274 for that push.

Each request has a limit of its own, 50 seconds, and 70 for `runners`:
the key holder's 40 and 60 of network (section 1, "Time") and the
process's start and sudo. Past it the scheduler sends the command a TERM,
which sudo passes on to the key holder, then a KILL 3 seconds later, and
the call fails, as any failure does. It reads the answer up to 64 KB, the
key holder's own limit, and stops the command at the byte past it. So a
key holder that hangs on every call stretches a pass to `(2N + R) * 50`
seconds, which the stale-pass rule above takes down once it passes
`max(3 * I, 300) - I`. The command runs with arguments alone (no shell,
nothing on stdin, `PATH` its only variable), and what it writes on
stderr goes to the scheduler's log with paths and anything shaped like a
token taken out, never into an error, which reaches `scheduler.health`
and Healthchecks.io; past 4 KB the rest of stderr is read and dropped,
so a long stderr never stops the key holder or fails a good answer. Its
answers are parsed strictly: an unknown key, a missing one, or a value
outside the key holder's pattern fails the call.
`mac/ci/test-key-holder` checks the key holder prints the answers in
`mac/ci/testdata/key-holder/`, the reads' and delete's `deleted`, `busy`
and `gone`, and the scheduler's tests parse the same files.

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
  **unverified**, so D1's answer stands either way. The sources lean against it:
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
  health, the switch (removed 2026-12-17, section 11), and Actions: read
  (D3) for the fork test.

Decision: **keep polling**. The client's gain is a cleaner trust gate,
which matters for public repositories. When this was written D2 was open
and the record recommended keeping public repositories off the Studio;
Kyle has since admitted the public repositories he hooks up (D2), which is
the condition D5 named for revisiting. D5 has not been put to him, so
polling stands. For the private entries the client saves polls that the
interval above holds under half the hourly limit, at the price of a pre-1.0
dependency in preview over an undocumented API, which reverses section 7's
standard-library rule and needs Kyle's answer, and it leaves two timing
questions open that decide whether it works with VMs that take minutes to
boot. Until Kyle answers D5, or the client leaves preview and D5 is asked
again, HOMELAB-7 builds on polling.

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
  slot to release its runner (section 7), which removes it only once it
  is not busy (section 7, step 4), as a drain does today.
- **A runner no job takes** is released the same way, and in any case by
  the runner's own idle limit (`maxIdleSeconds`). This record planned to
  lower it to 15 minutes once the scheduler ran, since a runner is
  registered only against demand. HOMELAB-8 keeps it at 2 hours, so the
  cutover changes no limit a Cut job has (section 11); lowering it is a
  change to `mac/ci/settings.nix` of its own.
- **Labels are unique per repository entry**: a consumer's workflow names
  exactly its entry's label, so no two entries count the same job as
  demand. That does not keep every job apart. A job with no labels can go
  to any runner at that target, and one whose labels are only default ones
  (`self-hosted`, `macOS`, `ARM64`) can too if a JIT runner carries them
  (unverified, above), whichever
  entry it was registered for: at organisation scope, any runner in the
  group. Such a job is never demand, but when its run is untrusted it
  holds the entry whose repository queued it (section 6). What that leaves
  open in a shared group is the record's D7, below, which is not Orca
  decision HOMELAB-D7 (discovery, under D3).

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
names the runner's label, or no label at all, and, if a JIT runner also
carries GitHub's default labels (unverified, section 4), any run whose job
names only the label and those, or only those (`self-hosted`, `macOS`,
`ARM64`). On a public repository:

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
read 2026-12-17). Then, per queued job that a runner registered for the
entry could be given, its run's `event` must be
`push`, `pull_request`, `workflow_dispatch` or `schedule`, its
`head_repository` the repository itself, and its actors must pass the actor
check below. Those jobs are the scheduler's `reachable` ones: every label
the entry's or one of `self-hosted`, `macOS` and `ARM64`, compared without
case, or no label at all. That takes the cautious reading of section 4's
unverified default labels, the reverse of the demand count's, which counts
only jobs that name the entry's label and nothing else: here a wrong guess
would let an untrusted job onto a runner registered for a trusted one. So
the hold starts on an untrusted job on the label, alone or with any of the
default labels, on the default labels alone, or on none; a job a runner
already has is not tested. While any such job fails
that test, the repository is on
hold: the scheduler registers **nothing** for
it, because it cannot steer a runner away from the untrusted job (section
4), and it writes `release-<slot>` at once for every slot holding an idle
runner of that repository, without waiting for section 4's two polls. It
also writes `hold-<owner>--<repo>` while the hold lasts; the runner checks
for that marker and for a `release-<slot>` naming its assignment just before
`generate-jitconfig`, minutes after the poll that justified the
assignment, and registers nothing if either is there.

**The actor check** (D2: "gate them based on the user being a collaborator
or org member"). A run carries two users, both `Simple User` objects with a
`login`: `actor`, "the user that triggered the initial workflow run", whose
privileges every re-run uses, and `triggering_actor`, "the user that
initiated the workflow run", which differs from `actor` on a re-run
([Contexts reference, `github` context](https://docs.github.com/en/actions/reference/workflows-and-actions/contexts#github-context),
[Get a workflow run](https://docs.github.com/en/rest/actions/workflow-runs#get-a-workflow-run),
read 2026-12-17). Both must pass, so an outsider's run re-run by a
maintainer, which keeps the outsider's privileges, gets no runner. A user
passes when either holds:

- `GET /repos/{owner}/{repo}/collaborators/{username}/permission` returns
  200 with `permission` `admin` or `write`. `permission` is the legacy base
  role, with maintain mapped to write and triage to read, and is "the highest
  role assigned to the collaborator after considering all sources of
  grants, including: repo, teams, organization, and enterprise", so an
  organisation member with write through a team or the base role passes
  here. It needs repository Metadata: read
  ([Get repository permissions for a user](https://docs.github.com/en/rest/collaborators/collaborators#get-repository-permissions-for-a-user),
  [Permissions required for GitHub Apps, Metadata](https://docs.github.com/en/rest/authentication/permissions-required-for-github-apps#repository-permissions-for-metadata),
  read 2026-12-17, from `src/rest/data/fpt-2022-11-28/collaborators.json`
  and `src/github-apps/data/fpt-2022-11-28/server-to-server-permissions.json`).
  Both Apps already hold repository permissions; that every App with one is
  given Metadata: read is **unverified**.
- For a repository an organisation owns, `GET /orgs/{org}/members/{username}`
  returns 204. It needs organisation Members: read, a new organisation
  permission for that organisation's App, approved by the organisation
  ([Check organization membership for a user](https://docs.github.com/en/rest/orgs/members#check-organization-membership-for-a-user),
  [Permissions required for GitHub Apps, Members](https://docs.github.com/en/rest/authentication/permissions-required-for-github-apps#organization-permissions-for-members),
  read 2026-12-17). The page lists 204 for a member, 404 for a non-member
  and 302 "if requester is not an organization member"; what an
  installation token gets is **unverified** (section 12, item 13), so
  anything but 204 fails. A personal account has no members, so for a
  `ky1ejs` repository only the first test applies: the key holder answers
  `false` there after only its installation lookup, with no token and no
  membership call (section 1), which Pillar showed on 2026-12-19
  (below).

Anything else fails, including an error or a rate limit, and holds the
repository as any failed test does; the answer is cached per user for one
poll only, so a removed collaborator stops passing at the next poll. That is
one or two calls per distinct actor per poll, which section 3's interval
counts in R. Not
used: the pull request's `author_association` (`OWNER`, `MEMBER`,
`COLLABORATOR` and others, in
[Get a pull request](https://docs.github.com/en/rest/pulls/pulls#get-a-pull-request),
read 2026-12-17) describes the pull request's author, not the run's actors,
and a run's `pull_requests` are "open with a `head_sha` or `head_branch`
that matches the workflow run" and "do not necessarily indicate pull
requests that triggered the run", in a shape without that field (Get a
workflow run, above).

Two consequences. Dependabot's runs have `actor` `dependabot[bot]`
([Dependabot on GitHub Actions](https://docs.github.com/en/code-security/reference/supply-chain-security/dependabot-on-actions),
read 2026-12-17), and its pull requests come from branches of the
repository itself. The permission endpoint answers `none` for
`dependabot[bot]` on Pillar (checked 2026-12-19, below), so the actor check
fails it, and every Dependabot run on a public entry naming the Studio's
label, or only default labels, or none, holds the repository. The
consumer's workflow therefore routes
`github.actor == 'dependabot[bot]'` to GitHub's runners. And an approved
fork run's `actor` is the fork's author and its `triggering_actor` the
maintainer who approved it (checked on Pillar, below). So the rule that
both actors must pass is what stops a trusted approver carrying an
untrusted author's run; the head repository test refuses such a run
before the actor check is reached anyway. The actor check is a second
test beside the event and head repository tests, not a replacement for
them.

| Control | Enforced by | Residual risk |
|---|---|---|
| Approval for all external contributors | GitHub (repository setting), checked by the scheduler | A maintainer approves a bad run; anyone with write access is exempt |
| Hold: no registration, and idle runners released, while an untrusted job is queued | Scheduler and runner | Any untrusted job queued while one of the repository's runners is idle takes it, until the next poll releases it |
| Hold's cost: the whole repository waits while any untrusted job is queued | The consumer's workflow, which routes untrusted events to GitHub's runners | A fork run whose workflow the fork edited to name the Studio's label or only default labels (`self-hosted`, `macOS`, `ARM64`), once a maintainer approves it, or any job of an untrusted event (`issue_comment`, `pull_request_target`, `release`, `workflow_run`, `merge_group` and others) a workflow wrongly routes there or to those labels alone, on a private repository too, fails the trust test and never gets a runner from the scheduler. It holds the repository until another runner takes it, someone cancels it, or GitHub fails it after 24 hours (section 4), and none of the repository's trusted Studio jobs run meanwhile: those queued during the hold fail at their own 24 hours if it lasts that long |
| Actor check: `actor` and `triggering_actor` have write access, or are members of the owning organisation | Scheduler, per poll, with Metadata: read (and Members: read for an organisation) | A user with write access, or any member of the organisation even with read only, runs what they like; a stolen account of one does too; a removed user passes until the next poll; a bot actor without write access fails and holds the repository (Dependabot's answers `none`, above) |
| Entry admits a public repository only with `allowPublicRepositories`, set by Kyle | Config assertion (section 8) and scheduler, from each run's `repository.private` | The flag is a line in a reviewed file, not a signature: a pull request that sets it without Kyle is stopped only by review |
| Repository-level runner, unique label | GitHub | None across repositories; within the repository, see above |
| Fresh VM per job, deleted after | VM (`./runner`) | GitHub's own caveat: a compromised job sees what the VM holds during that job |
| Internet only, no LAN or tailnet | VM (Softnet's default) | The VM reaches the Mac's bridge address, as today ("Accepted risks") |
| No secrets in jobs from forks | GitHub | Secrets of trusted jobs are in the VM while they run |
| A public entry's caches are read-only to its jobs: a job gets a copy, shared read-only, and the store is saved only from a job GitHub's record shows succeeded in a push to the default branch or a scheduled run on it (D13) | Runner and key holder (section 10) | What is merged to the default branch, its dependencies included, fills the cache, and stays in it after a revert until the store is deleted. A private entry's cache is copied back from every job it serves, so a served job's own dependencies can poison that entry's cache |
| No App key, token or credential in the VM | Runner | The JIT config is in the VM; it registers one runner once |

**What the hold costs the consumer.** An untrusted queued job blocks its
repository until another runner takes it, it is cancelled or it fails at
24 hours, and the trusted jobs queued behind it can fail at their own 24
hours. The event and head repository tests apply to every run, private
included, so this holds on a private repository such as Cut too: an
untrusted event (`release`, `workflow_run`, `merge_group`, `issue_comment`
and others) whose job names bare `self-hosted` holds it. The consumer's
workflow therefore routes the events that run the default branch's workflow
(`pull_request_target`, `issue_comment` and the rest of the list above),
and every other event but the members' four, to
GitHub's runners by its own `runs-on`, and names the Studio's label only for
the members' events. It never sends an untrusted event to the Studio's
label, nor to `self-hosted`, `macOS` or `ARM64` alone, nor with no label:
a runner registered for the entry may be given any of those (section 4),
so each holds the repository. For `pull_request` it routes by head repository: the
Studio's label only when `github.event.pull_request.head.repo.full_name`
is `github.repository`, GitHub's runners otherwise. `runs-on` can read the
`github` context
([Contexts reference, Context availability](https://docs.github.com/en/actions/reference/workflows-and-actions/contexts#context-availability),
read 2026-12-17). HOMELAB-12's template does all of this. A fork's run
uses the merge commit's workflow files (above), so a fork that leaves the
workflow alone runs on GitHub's runners, and only a fork that edits
`runs-on` to name the label, or, if a JIT runner carries the default
labels, to name bare `self-hosted` (or the other default labels alone), can
reach the Studio. Its run holds the repository whichever it names, and
whether or not a JIT runner carries the default labels, since the trust
test assumes it does. Three things keep that run off it. The approval setting: the run needs a maintainer's approval
first, and its procedure has the maintainer inspect the change
([Approving workflow runs from forks](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/approve-runs-from-forks),
read 2026-12-17). The scheduler's trust test: once approved, its
`head_repository` is the fork, so no runner is registered for it. The
hold: the maintainer cancels it, because it holds the repository until
then, so cancelling is part of approving such a run. A run waiting for
approval starts no hold: it is not among the queued runs and lists no
job, so nobody's unreviewed fork can hold a repository (checked on
Pillar, below). Approving it does: the job is then `queued` on the
Studio's label with no runner, the trust test refuses it, and the
repository is on hold until that job is no longer queued: the maintainer
cancels the run, or GitHub fails it at 24 hours. The hold and its file go
at the entry's first successful poll after that; a poll that fails
changes neither.
The scheduler sees jobs, never workflow files, so keeping a workflow that
routes wrongly off the Studio is the admission rule below, applied when an
entry is added.

**Checked on Pillar, 2026-12-19** (section 12, items 13 and 14; Orca
HOMELAB-75). Kyle ran both on `ky1ejs/pillar`, public and on his personal
account, with its fork-approval policy `all_external_contributors`, with
`ci-key-holder` on the Studio. Fork pull request ky1ejs/pillar#97, from
`kylejsp/pillar` by `kylejsp`, an account with no write access, changed
`ci.yml`'s `test-ios` to `runs-on: pillar-mac`; its run was 50538892323.

- Waiting for approval: `jobs ky1ejs/pillar 50538892323` answered
  `"jobs":[]` and `runs ky1ejs/pillar queued` `"runs":[]`. No
  `hold-ky1ejs--pillar` was in `~/Library/Caches/ci` and the scheduler's
  log had no line for Pillar. So a waiting run holds nothing, and the
  approval page's 30-day wait costs the repository nothing.
- After Kyle (`ky1ejs`) approved it: the run's two Ubuntu jobs ran on
  GitHub's runners and job 155944063777 was `"status":"queued"`,
  `"labels":["pillar-mac"]`, with no runner. `runs ... queued` listed the
  run with `"event":"pull_request"`, `"head_repository":"kylejsp/pillar"`,
  `"actor":"kylejsp"`, `"triggering_actor":"ky1ejs"` and
  `"private":false`. `hold-ky1ejs--pillar` appeared, and the scheduler
  logged `entry on hold` with `why="run 50538892323: head repository
  \"kylejsp/pillar\" is not ky1ejs/pillar"`. The head repository test
  refused it, so the fork-approval and actor checks were not reached on
  that run, and item 17 is still open.
- `permission ky1ejs/pillar dependabot[bot]` answered
  `"permission":"none"`, and `permission ky1ejs/pillar kylejsp`
  `"permission":"read"`: both fail the actor check.
- `member ky1ejs/pillar kylejsp` answered `"member":false` with an empty
  ETag and a rate of 0 of 0. For a personal account's entry the key
  holder makes only the `GET /repos/{owner}/{repo}/installation` lookup,
  with the App's JWT, that every request makes; its account type `User`
  ends the request there, with no token and no membership call
  (`mint()` and `no_member()` in `mac/ci/key-holder`, section 1's
  table, and `actorOK` in `scheduler/trust.go`). That lookup's rate is
  not reported, so the answer carries 0 of 0. The scheduler takes only the
  member answer's value (`IsOrgMember` in `scheduler/keyholder.go`), and
  uses a rate only when its limit is above 0 (`noteRate` and
  `pollInterval` in `scheduler/scheduler.go`), so 0 of 0 slows nothing
  and is no rate limit. This matches the code. What an
  installation token gets from an organisation's membership check is not
  shown by this and stays item 13.

**Which public repositories are served** (D2: "Only public repos that I
hook up"). A public repository is served only when its entry has
`allowPublicRepositories = true` (section 8). That flag is per entry, and
only Kyle sets it: an agent may propose an entry, but the line that sets the
flag is his, in the pull request that adds or changes the entry. Nothing in
the config can tell who wrote a line, so this is a review rule, not a check
(the control table's residual risk). The scheduler also reads
`repository.private` on every run it polls, and holds an entry whose
repository reports `false` without the flag, so a private repository made
public stops being served at the next poll. "A public repository" in this
record means a run that reports `repository.private: false`, whatever the
entry's `public` or flag says: the fork-approval check and the actor check
apply to every such run. Only an entry with the flag can be given one, and
its `public` must equal the flag (section 8), so section 10's rule for a
public entry's caches covers every such run too. An entry with the flag still
stays on GitHub's runners when its repository cannot set "Require approval
for all external contributors", or has a `pull_request_target` or
comment-triggered workflow on the Studio's label, or on `self-hosted`,
`macOS` or `ARM64` alone, or needs secrets in pull
request jobs. And it costs Administration: read on the App that serves it
(section 2). The record had that waiting for Kyle to accept it for a
specific App, with no public entry served until he did. Since Orca
HOMELAB-D9 and HOMELAB-D10 that App is always `ci-der`, which holds
Administration: write on every installation, so a public entry asks for
no permission it does not already hold. Kyle accepted it for `ci-der` on
Pillar on 2026-12-19 by installing `ci-der` there and choosing Orca
HOMELAB-D18 option B, Pillar's entry with both flags (D2, section 8).
Whether the read token narrowed from that write gets the fork-approval
policy is still section 12's item 17; if it doesn't, the trust test
holds Pillar's runs rather than serving them unchecked.

**Builds:** HOMELAB-7 (the trust check, the actor check and the hold,
tested with fork, `pull_request_target`, re-run, outside-actor and mixed
queues); HOMELAB-12 (the table in
docs/mac-studio.md and the template's rules).

## 7. Scheduler

**Go, standard library only.** It polls several installations with ETags,
through the key holder (it signed JWTs itself until HOMELAB-30), keeps a
state machine across restarts, and must pass
`go test -race` for the cap, dedupe, fairness, cancellation and restart
(HOMELAB-1's done-when 3). bash 3.2 can do none of that testably. No new Go
dependency is linked into it, which this repo asks about first. It lives in
`mac/ci/scheduler/`, built by Nix, and `check-mac`'s `go` job runs its
tests as it does `mac/diag-mcp`'s. The engineering rules require a dead
code check from a new module's first pull request; HOMELAB-7 adds
`deadcode` (from `golang.org/x/tools`) to that job for this module, pinned
as a `tool` in its `go.mod`. That is a new Go dependency, a build tool only,
never linked into the scheduler, and Kyle approved it (D4, A).

**Shape.** One launchd agent in worker's session,
`dev.kylejs.ci-scheduler`, installed by every apply (section 11: there is
no switch). The slots
stay `./runner` under launchd, so the drain contract, the phase file, the
heartbeat and `hl status` keep working. The scheduler never boots a VM and
never removes a runner a slot owns.

**Handing a job to a slot.** Through files in `~/Library/Caches/ci`, each
written to a temporary name and renamed:

1. A run starts in phase `idle`: no VM, no runner. It first deletes any
   `assigned-<slot>.json` and `release-<slot>` an earlier run left, then
   every 5 seconds it checks for a drain request (then parks, as today) or an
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
   the runner only if it is not busy, stops the VM, exits 0. GitHub says
   whether it is at organisation scope; at repository scope the key
   holder's "delete unless busy" decides (section 1).
5. When the run ends, the runner deletes `assigned-<slot>.json` and `release-<slot>`. The scheduler deletes a slot's `release-` file before writing it an assignment. On start it removes no `release-` file and no `hold-` file of a configured entry. Each entry's hold is kept until that entry's first successful poll writes or removes it: that poll can wait out a saved backoff of up to 15 minutes, and a runner booting meanwhile checks for the hold just before it registers (section 6). A `hold-` file naming no configured entry's repository is never polled again, so the start removes it. `release-` files are kept too: the runner obeys only a release naming its own assignment, and the file goes when that run ends or before the slot's next assignment, so keeping it releases nothing the scheduler had not already released.

**State.** In memory: per repository, the ETags, its backoff and when it
was last served; per slot, its assignment. Saved to `scheduler.json` after
each change. On start the scheduler reads it back for the backoffs, the
rate-limit waits and when each entry was last served, then takes each
slot's assignment from the truth: its `assign-` and `assigned-` files. An
`assign-` file left from before the restart is withdrawn and recounted;
an `assigned-` file is kept, so its job is neither lost nor doubled. The
start lists no runners. The first pass's cleanup (below) lists each
target's, and spares any runner an `assigned-` file names.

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
run when it starts. The scheduler's start (HOMELAB-8) also deletes the VMs
no live slot owns: a slot's `<image>-<n>` and `<entry>-services-<n>` while
that slot is `idle` with no assignment, or numbered past `slots`. It never
touches an image, its `-new`, `-prev` or `-rollback`, or a VM a slot in
any other phase, or holding an assignment, owns.

Cleanup goes through the key holder since HOMELAB-30, at either scope:
a `runners` request (HOMELAB-28), which lists this Studio's runners only
(section 1), then `delete` (HOMELAB-29 at organisation scope) for each
one the rules above pick. `delete` is "delete unless busy": `deleted` and
`gone` count as removed, and `busy` leaves the runner for the next
cleanup. The key holder counts a rate limit to a `delete` as a failure
(section 1), so the scheduler goes on to the next runner rather than
stopping the installation, and the next pass's reads meet the limit and
stop it; a rate limit to `runners` stops it at once. That is what
removes a repository-scope runner the runner's exit path left registered
(section 1), but only once GitHub stops reporting it busy: whether GitHub
still reports an offline runner busy, for example one whose VM a limit
stopped mid-job, is **unverified** (section 1). If it does, cleanup leaves
that runner registered. Since HOMELAB-31 Cut's exit path also sends
"delete unless busy", so it gained the busy check at organisation scope,
and the same holds for Cut's runners.

**Health, and Cut's fallback.** Cut's workflows go to GitHub's runners only
when the *Mac CI* check is down, and the heartbeat before HOMELAB-8 counted
any running slot that is not parked and has no recent error as healthy,
which an `idle` slot is. So a dead scheduler must take the check down, or
Cut's jobs wait on the Studio until GitHub fails them after 24 hours. After each pass of
its poll loop, whatever each entry returned or however long another entry
is backed off, the scheduler writes `scheduler.health`: the epoch the pass
ended, the interval it chose, the epoch of each entry's last successful
poll, since when each entry has had more trusted queued jobs than runners
waiting for one, or a hold (polled without a break, whatever a backoff or
fairness did), and the last error. The heartbeat pings `/fail` when that file is
missing, when its pass is older than 3 of its own intervals and at least 5
minutes, when Cut's last successful poll is over 10 minutes old, or when
Cut has wanted a runner for over 10 minutes while a slot sat `idle` for as
long: a scheduler that polls but stops assigning, keeps Cut backed off
after failed registrations, or holds Cut for an untrusted run, sends Cut's
jobs to GitHub's runners too.
Another entry's backoff never ages the file. An `idle` slot counts as
healthy only while the scheduler is. Its other fatal check reads the Cut
entry's image, its profile's (`cut-ci`, section 9). A missing image of
any other entry is a note, not a failure, since it leaves Cut served. It
checks no App's key files: the runner (HOMELAB-31) and the scheduler
(HOMELAB-30) reach GitHub only through the key holder, so nothing in
worker's home needs them (section 2). The scheduler
reads through the key holder (HOMELAB-30), so a key holder that fails or
refuses Cut's reads is an error in the health file (`the key holder
failed runs cut-watch/cut: exit 1`, or `refused`, and never the key
holder's own words, which can carry GitHub's), and Cut's poll line ages
until the heartbeat fails, so Cut's jobs fall back to GitHub's runners.

The heartbeat also pings a second check, *Mac CI scheduler*, about the
scheduler (HOMELAB-10): *Mac CI* is Cut's routing, and a full disk or no
healthy slot takes it down as much as the scheduler does. The scheduler
check applies the pass, poll and want rules above to every entry, not
only Cut, and, since D11, the queue's lines, from its own ping URL in
worker's home. It is pinged while the scheduler's agent is installed; with no URL
file the heartbeat logs that it did not ping, and nothing fails. No
workflow reads it (D10): it is an email alert, so Kyle hears when the
scheduler stops serving an entry. Only Cut's workflow reads a check, *Mac
CI*. The workflow template's repositories read none and assume the Studio
is up, so in an outage their jobs wait queued for it until it recovers or
GitHub fails them after 24 hours, unless Kyle sets that repository's
`MAC_CI_RUNNER` to `github`. `hl ci
status` and `hl ci queue` read the same file, and the slots' `assign-`,
`assigned-` and `hold-` files.

**The running file.** After each pass the scheduler also writes
`scheduler.running`: a line `running <slot> <entry> <poll epoch>
<owner>/<repo> <run id> <commit, or -> <pull request, or ->` per slot, counted
from 1, whose runner held a job at its entry's last poll, matched by the
runner's name to an in-progress job of the poll's jobs lists. The run's
commit and pull request come with the `runs` read (section 1's table), so
it costs no call. A slot whose entry's poll failed keeps its line from
the poll before. The diagnostics collector carries it into the CI feed,
and the NAS dashboard links each running job's run, commit and pull
request. It is numbers, 40 hex digits and the config's names: a job's
name, branch and commit message never reach it, since the key holder
prints none of them.

**The queue file.** After each pass, beside `scheduler.health`, the
scheduler writes `scheduler.queue` for `hl ci queue` (HOMELAB-34): a line
`queue <entry> <poll epoch> <jobs> <oldest epoch, or ->` per entry polled
since it started, from that entry's last successful poll. `jobs` is the
number the demand count counts (trusted queued jobs on the entry's label)
and the last field is the oldest of them's creation time. An entry on
hold still counts its trusted jobs, all of them waiting on the hold, and
leaves out only the untrusted run's. Two other readers came later: the
heartbeat, whose *Mac CI scheduler* check also fails when an entry's
oldest queued job has waited over 30 minutes or 8 or more are queued
(D11), which moves no workflow's runner choice (D10 holds: no workflow
reads that check); and the diagnostics collector, which keeps a week's history of
it for `get_ci`. Nothing fails on the file itself: a write that fails is
logged. It holds
no text from GitHub, only the configured entry name, which is left out
unless it is one plain word, and numbers; `hl` reads it as untrusted all
the same, using a line only for a configured entry and only when its
fields are plain numbers.

**Draining** is unchanged: a slot parks on a drain request in every phase
it had before the scheduler, and `idle` holds no VM and no runner, so
`ci-drain` counts it safe to restart alongside `parked` and `failed`. A
parked slot gets no assignment, and a run that took one as the request
came gives it back by ending, before it boots a VM, so its next run parks.
`build-image` borrows the last slot as today.

**Builds:** HOMELAB-7 (the core, against fakes for GitHub and the slots);
HOMELAB-8 (the agent, the runner's `idle` phase and file protocol,
`ci-drain`'s `idle`, and, since the switch went (section 11), the
heartbeat's rules above, with a test per rule: a missing or stale
`scheduler.health` pings `/fail` while both slots are `idle`, and so do an
old or missing poll of Cut and Cut's unmet demand beside an idle slot);
HOMELAB-10 (`hl ci`, `hl status` for the new phases and files, and the
scheduler check). Until
2026-12-17 the heartbeat's rules were HOMELAB-10's, since nothing needed
them while the switch was off.

## 8. The repositories, in `mac/ci/settings.nix`

A plain attribute set in its own file, `mac/ci/settings.nix`, which
`mac/ci/default.nix` imports and `mac/ci/repositories.nix` checks with
assertions; `mac/ci/test-config` tests each assertion. Cut's values are
today's.

```nix
{
  slots = 2;                  # Apple's licence: two macOS VMs
  cpu = 6;                    # per VM, for every slot
  memoryMB = 8 * 1024;
  minFreeGB = 50;             # below it the runners stop taking jobs
  maxJobSeconds = 2 * 60 * 60;   # for every entry that sets none of its own
  maxIdleSeconds = 2 * 60 * 60;
  allowRepositoryScope = false;  # D1: registration through the key holder (HOMELAB-18, HOMELAB-32)
  profiles = {                # section 9; an entry names one by its key
    ios = {
      image = "cut-ci";
      xcode = "...";            # read from mac/xcode-version
      source = null;            # Cirrus Labs' image for the host's macOS and xcode
      tools = [ "metal" "ios-simulator" "xcodegen" "apollo-ios-cli" "periphery" "simslim" ];
    };
    macos = { image = "ci-macos"; xcode = "26.6"; source = "ghcr.io/cirruslabs/macos-tahoe-xcode:26.6"; tools = [ ]; };
  };
  repositories = {
    cut = {
      owner = "cut-watch";
      repo = "cut";
      scope = "organization";  # or "repository"
      group = "cut-mac";       # organization scope only
      label = "cut-mac";       # unique across entries
      profile = "ios";         # a key of profiles
      priority = 10;
      maxSlots = 1;            # while another entry has demand (section 7)
      public = false;
      allowPublicRepositories = false;  # only Kyle sets it (section 6)
      # maxJobSeconds = ...;   # optional, its own job limit
      caches = [ "swiftpm" "compilation" ];
      services = { ports = [ 2375 5432 6379 9000 ]; composeFile = "backend/docker-compose.yaml"; };
    };
  };
}
```

Not an option yet: `enabled`. The assertions refuse an entry or profile
attribute they do not know, so `enabled` on an entry fails the apply. They
refuse an unknown top-level attribute too, such as `enabled = false`
beside `slots`, or the removed `scheduler` (section 11). Adding it
changes `repositories.nix` and this record.

**`app` and `allowRepositoryScope` after the one App** (section 2;
built by HOMELAB-32). Before it each entry named its App in `app`, which
picked a key folder in worker's home. With one App whose key only the key
holder holds, the runner had not read it since HOMELAB-31 nor the
scheduler since HOMELAB-30, so HOMELAB-32 dropped it from every entry,
from the files `repositories.nix` writes and from
`mac/ci/scheduler/config.go`; an entry that still sets it fails
evaluation with a message naming Orca HOMELAB-D9. The scheduler keeps an
App name only for its rate-limit bookkeeping (an installation is an App
and an owner, section 3), and it is always `ci-der`.
`allowRepositoryScope` may be true since HOMELAB-32: the key holder
answers the scheduler's reads and its cleanup and the scheduler uses
them (HOMELAB-28, HOMELAB-30), so nothing else waited. The slots' file
carries it, and the scheduler refuses a repository-scope entry unless
the file says true, as the assertion does. `ky1ejs/homelab` and
`kylejs-macOS-bootstrap` are still refused whatever it says. It stayed
false on main, since setting it onboards nothing and a repository-scope
entry is Kyle's to add, until Pillar's entry (Orca HOMELAB-D18 option B,
HOMELAB-72) set it.

An entry's own job limit is an option since PR 181 (HOMELAB-5):
`maxJobSeconds`, optional and with no default, so an entry without it
writes the same JSON as before. `./runner` reads it only for a run that
names the entry, in place of the slots' `maxJobSeconds`. Until HOMELAB-8
removed the switch (section 11), a run that named none used the slots',
so an assertion refused it while the scheduler was off. Every run now
serves the entry its assignment names, so any entry may set it.

No assertion checks the values of `cpu`, `memoryMB`, `minFreeGB`, the
slots' `maxJobSeconds` or `maxIdleSeconds`. They reach the runner's `CI_*`
variables through `toString`, and `cpu` and `memoryMB` reach
`build-image`'s too. A value `toString` cannot convert, such as a set,
fails the apply; one it converts, such as `"six"`, fails, if at all, only
when a script reads it; and a wrong but valid number need not fail.

Assertions, all 32 of `repositories.nix`'s: `slots` 1 or 2; an entry
named `cut` for `cut-watch/cut`, whose health the heartbeat reports
(section 7); `allowRepositoryScope` true or false; no top-level setting
it does not know, `scheduler` included (section 11). Per entry: no
attribute the checks do not know; none of the required ones (`owner`,
`repo`, `scope`, `label`, `profile`, `priority`) missing or empty; no
`app`, refused with its own message naming Orca HOMELAB-D9, since there
is one App; `owner` and `repo` plain names, of letters, digits, `.`, `_`
and `-`, not `.` or `..` and not starting with `-`, since they go into
GitHub URLs and the key holder's requests (`./runner`'s `plain_name`
refuses the same); an entry's name a plain name too; no repository
listed twice; labels unique;
no entry for `ky1ejs/homelab` or `kylejs-macOS-bootstrap`; `scope`
`organization` or `repository`; `group` set exactly when the scope is
`organization`; `scope = "repository"` only with `allowRepositoryScope`
true (D1), registering through the key holder (section 1, HOMELAB-18);
`profile` a key of
`profiles`; `public` equal to `allowPublicRepositories` (D2, section 6), so
the two cannot disagree, the flag being a per-entry attribute, false by
default, that only Kyle sets; `priority` an integer; `maxSlots` from 1 to
`slots`; `maxJobSeconds`, where set, a whole number over 0; `caches` only
`swiftpm` and `compilation`, for a public entry too, whose jobs can't
write to them (section 10); `services` set on the Cut entry alone,
as `{ ports; composeFile; }` with at least one port and a non-empty
Compose file, each port under 10000. Per profile: a set; no attribute the
checks do not know; an `image` of its own, a Tart name ending in none of
the suffixes section 9 lists; an `xcode` of digits and dots; a `source`
that is an OCI image or null; only `tools` that `mac/ci/image-setup` has.
Repository names and labels are compared in lower case. The entries are
the key holder's allowlist, which `repositories.nix` writes to a third
JSON file in the Nix store, `ci-key-holder.json`, whose path is written into the key holder (section
1); `test-config` checks what it holds. Since HOMELAB-27 it lists every
entry, organisation scope included, with each one's scope and group, since
the key holder answers every entry (section 1).

`repositories.nix` writes two JSON files in the Nix store: the slots'
(`CI_REPOSITORIES`), with each entry and only the image of each profile an
entry uses, and the builders' (`ci-builds.json`, `CI_BUILD_CONFIG`), with
every profile in full, so a profile's Xcode bump restarts no slot (section
9).

Only Cut gets Docker for now. Since HOMELAB-9 the services image is per
entry: `<entry>-services`, which `build-services-image <entry>` builds from
that entry's Compose file on main in worker's `~/code/<repo>` (Cut's is
`cut-services`, from `~/code/cut`, as before), and an entry with
`services = null` has neither image nor VM. The assertion that only Cut's
entry sets `services` stays: letting a second consumer have Docker (its
rebuild and disk cost, about 5 GB each by the 2026-12-17 diagnostics) is
still a decision for when one needs it, and changes this record.

**Builds:** HOMELAB-4, with a test that the switch-off environment and
GitHub calls matched the runner's before it. HOMELAB-8 removed that path
with the switch (section 11), and its test with it.

## 9. Image profiles

A profile is an image the slots clone: a source, an Xcode version, whether
it carries an iOS simulator runtime, and which extra tools it bakes.

| Profile | Xcode | Simulator runtime | Extra tools | Today |
|---|---|---|---|---|
| `ios` | `mac/xcode-version` (27 now) | iOS, with the iPhone 18 Pro and the iPhone Duo, slim | Cut's (XcodeGen, Apollo CLI, Periphery), simslim, Docker CLI, socat | `cut-ci` |
| `macos` | per profile, e.g. 26.6 for a macOS app | none | Docker CLI, socat | none |

Consumers install their own tools in their workflows; the image bakes only
what every job of the profile needs, and `ios` keeps Cut's because Cut was
its first user.

**Slim simulators** (issue 253, 2026-12-29). A profile with the `simslim`
tool has simslim's watch agent in its image, so every simulator a job makes
has its widgets, wallpapers, Siri, push and the rest turned off, as the
sessions' simulators on the Mac have (`mac/simslim`): before its first
boot, or as it boots when the boot gets ahead of the agent, as Xcode's
parallel-testing clones can.
Before it, nothing in the image did this, and a stackshot of one Pillar
job's VM held 287 processes of one simulator (Pillar's decision 0163),
against about 75 for a slim one on the host.
- *Per profile, not per repository.* Cut and Pillar share `ios`, no workflow
  names it, and the next iOS repository gets it by choosing the profile.
  The release and the categories left on are `mac/simslim`'s own files, so a
  test meets the same services in a session and in CI.
- *In the image, not in the runner.* The agent starts when the clone logs
  in, before its runner registers. The slots' plists don't change, so
  applying it restarts no slot, and `build-image --rollback ios` undoes it.
- *Checked by the build.* `./image-setup` boots a new iPhone 18 Pro and
  iPhone Duo under the agent, and fails the build, which keeps the old
  image, unless simslim finds each slim. The build logs their process counts
  and memory.
- *Not chosen:* a step in each repository's workflow (`simslim on` after
  `simctl create`), which every repository would have to copy and which
  misses Xcode's parallel-testing clones, which xcodebuild makes and boots
  itself; and one simulator slimmed in the
  image for jobs to find, since Cut's and Pillar's scripts each create their
  own.

**Naming.** Each profile names its image in the config. The `ios`
profile's image is `cut-ci`, today's: the cutover neither renames nor
rebuilds it, so a revert (section 11) finds it.
New profiles are `ci-<profile>`. While building, an image is `<image>-new`;
after, the one it replaced is `<image>-prev`.

**Rebuild and rollback.** `build-image <profile>` builds into `-new`, then
renames the current image to `-prev` (deleting the older `-prev`) and `-new`
to the current name. Rollback is `build-image --rollback <profile>`, the
renames reversed. Jobs already running keep their clones. The swap goes
through a third name, `<image>-rollback`, so a failed rename leaves both
images on disk; `./repositories.nix` refuses an image name ending in any
suffix the scripts add (`-new`, `-prev`, `-rollback`, `-<slot>`). With no
profile, `build-image` builds Cut's (`ios`). A
rollback cut off part way is finished by the next one. One `build-image`
runs at a time, a rollback included, under a lock, since two would share
the slot it borrows. A failed build deletes its `-new` and the pulled
source. A profile's `xcode`, `source` and `tools` reach only the builders,
through a JSON file of their own: the slots' `CI_REPOSITORIES` file carries
just the image of each profile an entry uses, so an Xcode bump changes no
slot's plist and restarts no slot.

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

**What main does** (`./runner`; HOMELAB-6 recorded and tested it, after
Kyle's answer to Orca HOMELAB-D14, the record's D9):

- Each entry has its own SwiftPM cache on each slot,
  `~/Library/Caches/ci/swiftpm-<entry>-<slot>`. One repository's job never
  reads another's, and neither folder is inside the other's: the entry's
  name is a plain name (the runner's `plain_name`, and `repositories.nix`'s
  `plainName`, refuse `/`, `..`, a leading `-` and an empty name), and the
  slot is a number.
- Before the scheduler there was one cache per slot, `swiftpm-<slot>`. It
  seeds Cut's first job on a slot with no `swiftpm-cut-<slot>`: copied, not
  moved, and never changed, so rolling back HOMELAB-8's merge (section 11)
  finds it as it was, older and never missing. `Package.resolved` pins
  what is built. The copy happens once: a slot that has Cut's folder keeps
  it, and no other entry is seeded.
- A public entry's caches follow their own rules ("A public entry's
  caches", below). The folders here are private entries' alone. Pillar's
  is the one public entry (Orca HOMELAB-D18 option B).
- Otherwise a finished job's cache is copied back to the entry's folder
  for its next job on that slot. Not when the copy in failed or was cut
  short (the folder is deleted), when the runner exited with an error, or
  when a limit stopped the VM.
- An entry whose `caches` name `compilation` keeps a compile store too, one
  tar per slot, `~/Library/Caches/ci/compilation-<entry>-<slot>/store.tar`
  (D12). The rules above hold for it: it is the entry's own, and it is not
  saved when the runner exited with an error or a limit stopped the VM.
- Deleting a folder by hand resets that entry's cache on that slot
  (`docs/mac-studio.md`, "To reset a slot's package cache"). No `hl`
  command does it.

Cut is private and runs only Kyle's own branches, so copying its cache
back is an accepted risk (`docs/mac-studio.md`, "Accepted risks"). A
future private entry would join it.

**A public entry's caches** (D13, 2026-12-27, which reverses HOMELAB-35's
and Orca HOMELAB-D14's "a public entry keeps no cache"). A pull request's
code runs in these VMs, so the rule is that no job but a successful one of
a push to the default branch, or of a scheduled run on it, changes what a
later job starts from.

- **One store per entry**, `~/Library/Caches/ci/store-<entry>`, holding
  `swiftpm.tar` and `compilation.tar` for the kinds its `caches` name. Both
  slots use it: the jobs that may fill it are few, and a store per slot
  would be stale on whichever slot had none lately.
- **A job reads a copy.** The runner clones the tars to `given-<slot>`
  (APFS, no room and no time), shares that folder read-only (`tart run
  --dir caches:<folder>:ro`), and unpacks them on the VM's own disk before
  it registers the runner. It is the VM's only share. So a job has nothing
  on the Mac to write; were the read-only share ever to fail, it would
  write to a copy that goes with the run.
- **Nothing comes back until GitHub has answered.** Once the job has ended,
  the runner asks the key holder `default-push <owner>/<repo> <runner
  name>`. The key holder answers `yes` only when GitHub's records show all
  of:
  1. a run of event `push` or `schedule` whose `head_branch` is the
     repository's default branch and whose head repository is the repository
     itself, on its first attempt: a re-run runs its old commit again,
     whatever the branch has reverted since. Only the default branch has
     schedules: "Scheduled workflows will only run on the default branch",
     on its last commit
     ([Events that trigger workflows,
     `schedule`](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#schedule),
     read 2026-12-29 in `github/docs`);
  2. exactly one job of it given to a runner of that name. The runner made
     the name for this one job, and GitHub gives a just-in-time runner "at
     most one job"
     ([Secure use reference, Using just-in-time runners](https://docs.github.com/en/actions/reference/security/secure-use#using-just-in-time-runners),
     read 2026-12-27 in `github/docs`);
  3. that job `completed` with conclusion `success`;
  4. that the run came from `refs/heads/<default>`. A run's `head_branch`
     is only a name, and a pushed tag's too: a tag named `main` would run
     `main`'s code, but with what an earlier commit under that tag left in
     GitHub's own cache. The one place a run's record holds the ref is
     `referenced_workflows`, for a workflow of its own repository that it
     called by path (`uses: ./.github/workflows/...`), whose recorded path
     ends in the run's commit. [Get a workflow
     run](https://docs.github.com/en/rest/actions/workflow-runs#get-a-workflow-run)
     calls an entry "a workflow referenced/reused by the initial caller
     workflow" and doesn't say what its `ref` is for one called by path;
     its example has `refs/tags/v2` for one called at `@v2` (read
     2026-12-27 in `github/docs`). So **a workflow that is to fill a public
     entry's store must call one**, as Pillar's do to choose their runner;
     without it the answer is `no`, and the slot's log says why. Read
     2026-12-27 on Pillar's runs: `refs/heads/main` for each push to `main`
     and `refs/pull/<number>/merge` for a pull request; and 2026-12-29,
     `refs/heads/main` for each of its last 100 scheduled runs. That a tag's
     says `refs/tags/<name>` follows from that and has not been seen;
  5. in the default branch's own history (`GET .../activity`), a move that
     fits the run. This backs the fourth. That the commit is on the branch
     would not be enough: so is each commit of a merged pull request, one it
     later undid included.
     - For a push: a push or merge that moved the branch to the run's
       commit, no more than 10 minutes before GitHub created the run. Were a
       tag's ref ever recorded another way, the tag would still have to be
       on the branch's newest commit, minutes old. GitHub created all 500
       runs of Pillar's last 100 pushes within 5 seconds of them (read
       2026-12-27).
     - For a schedule, which starts long after the push whose commit it
       runs: the branch's last move by the second GitHub created the run was
       to that commit. So a run on a commit the branch had already gone past,
       or been taken back from, saves nothing. Pillar's last 138 scheduled
       runs all pass it (read 2026-12-29).

     [List repository
     activities](https://docs.github.com/en/rest/repos/repos#list-repository-activities)
     takes Contents: read, or no permission for a public repository
     (`allowsPublicRead` in `src/rest/data/fpt-2022-11-28/repos.json` in
     `github/docs`, read 2026-12-27).

  The fourth and the first's attempt came from reviews of
  ky1ejs/homelab#251, as did the fifth's timing for a push.

  The job's workflow, its environment and its VM have no part in the
  answer, and the runner reads no file of the VM's before it. A pull
  request's run is event `pull_request` whatever its workflow file says.
  `no`, a refusal, a rate limit, a time limit or any other answer saves
  nothing. `running`, which GitHub can show for a moment after a job ends,
  is asked again, up to 6 times 5 seconds apart.
- **Then each kind comes over `tart exec`**, as one tar the VM packs first,
  so its size is known: over the limit (4 GB for `swiftpm`, 6 GB for
  `compilation`) the store's is deleted, and a stream of any other length
  is dropped. It is renamed over the old one whole. The Mac never unpacks
  it. A kind the job wrote nothing to is left alone, so a job that only
  read an older copy doesn't put it back over a newer one.

What it doesn't stop: code merged to the default branch, a dependency's
included, writes the store, and reverting it leaves the store as it was.
Deleting `store-<entry>` resets it (`docs/mac-studio.md`), once no push's
run or scheduled run created before the revert is left to fill it again:
the fifth check looks at the branch when the run was created, not when its
job ends. And every later job of the entry can read what such a job left in
those two folders, so no job may put a secret there.

**Not built: the plan this section first held** (Kyle dropped it, D9, below;
kept for its reasoning, as AGENTS.md's "Reversals" asks. D13 later built
its trust test another way, for public entries). It named the
caches

```
~/Library/Caches/ci/cache/<owner>/<repo>/<profile>-xcode<version>/<kind>/slot-<n>
```

per repository, per profile and Xcode version (so a toolchain change
started a fresh cache), per slot, with `<kind>` from the entry's `caches`;
and it copied back only when the scheduler had recorded which job the
runner took, `job-<slot>.json`, and found it trusted by section 6's test
(and, for a public repository, a `push` to its default branch). Both parts
need what main does not have. The runner cannot see an Xcode version
without a restart: the slots' file deliberately holds no Xcode, so an
Xcode bump restarts no slot (`test-config` checks it), and the cache
folder is attached before the VM can report its Xcode. Nothing writes
`job-<slot>.json`, and no task builds it; requiring it would stop Cut's
cache from being saved at all. The SwiftPM cache holds mostly package
source checkouts, which do not depend on the Xcode version, and the trust
gate guards a cache a pull request could poison, which for a public entry
D13 now does (above). If an
Xcode bump breaks a cache, deleting its folder is the fix.

## 11. No switch: the cutover and the rollback

**Reversed 2026-12-17.** This section first recorded a switch,
`ci.scheduler`, off by default, that kept today's path beside scheduler
mode so the rollback to Cut alone was a setting. Kyle, on 2026-12-17: "We
don't need to build with a cutover switch". Asked how to drop it, he chose
"Remove it in PR 186 now", HOMELAB-8's pull request, with the consequences
below put to him first. What that changes:

- **The scheduler is the only path.** Every apply installs its agent, and
  every slot run waits in `idle` for an assignment; nothing reads one
  entry's values into the slots' environment (the review of HOMELAB-8 found
  that path could stop both slots when another entry sorted first). Cut's
  workflows still name `{ group: cut-mac, labels: cut-mac }` and need no
  change.
- **The first `hl apply` after HOMELAB-8 merges is the cutover.** Before it,
  Kyle granted `cut-mac-runners` Actions: read with its installation's
  repository access set to `cut` (D3) and copied Cut's App files into
  `~/.config/ci/cut-mac-runners/` (section 2). Since HOMELAB-30 the
  scheduler reads through the key holder instead, so before that apply
  `ci-der`'s key is in the key holder's folder, as docs/mac-studio.md,
  "Before the first apply", says.
- **A failed cutover falls back to GitHub.** The heartbeat's rules in
  section 7 ("Health, and Cut's fallback") take the *Mac CI* check down when
  the scheduler is not running, is stuck, cannot poll Cut's queue, or stops
  assigning Cut's jobs while a slot idles, so
  Cut's jobs run on GitHub's runners until a fix or a revert. They moved
  from HOMELAB-10 into HOMELAB-8 for this.
- **Rolling back is a revert** of HOMELAB-8's merge commit and an
  `hl apply`, which drains each slot before restarting it, as any apply
  does. The reasoning below for why nothing on disk needs restoring still
  holds: `cut-ci` is never renamed and `swiftpm-<n>` is never moved.
  `mac/ci/repositories.nix` refuses a `scheduler` setting, so a leftover
  one cannot read as a way back.

The record as it stood before, kept for its reasoning:

> `ci.scheduler = false` is the default. Off: no scheduler agent, one entry
> (Cut), and the runner runs exactly today's path: a warm VM per slot, a JIT
> runner in `cut-mac` waiting for any `cut-mac` job. On: the scheduler agent
> is installed and the runner starts in `idle`. Cut's workflows name
> `{ group: cut-mac, labels: cut-mac }` in both modes, so they need no change
> either way.
>
> Rollback to Cut-only: set `ci.scheduler = false` (and remove the other
> entries, which the assertion requires), then `hl apply`. The plists change,
> so the apply drains each slot before restarting it; no running job is
> killed. Other repositories' jobs would then queue until GitHub fails them
> after 24 hours, so set each one's runner override (the workflow template's
> equivalent of Cut's `IOS_RUNNER`, HOMELAB-12) to `github` first. The second
> App can stay installed: with no entry with `scope = "repository"` (Cut's is
> organisation scope), the key holder's allowlist
> is empty and it refuses every request (section 1). To withdraw it fully,
> uninstall it on `ky1ejs`.
>
> What the switch-off path needs is untouched by scheduler mode, so the
> rollback restores nothing by hand: the image is still `cut-ci` (section 9,
> never renamed), its `cut-ci-prev` too if a rebuild ran, and the SwiftPM
> cache is still `swiftpm-<n>` (section 10, copied, never moved). If
> `build-image --rollback ios` ran while the switch was on, `cut-ci` is the
> older image, which is what that rollback asked for. Other profiles' images
> and caches stay on disk until deleted; they do not stop Cut's path.
>
> **Builds:** HOMELAB-8 (the switch), HOMELAB-12 (the rollback in
> docs/mac-studio.md).

## 12. What only the Studio can test

For Kyle, after the tasks merge:

1. After the first `hl apply` (the cutover, section 11): a Cut PR's iOS
   jobs pass through the scheduler and the runner logs show `cut-ci`
   (HOMELAB-1's done-when 6).
2. `DELETE` of a busy runner: refused or not (`./runner` assumes refused at
   organisation scope; at repository scope the key holder's "delete unless
   busy" decides, section 1).
3. A repository-level JIT registration on a `ky1ejs` repository, through
   the key holder: which `runner_group_id` it accepts, and whether the
   runner also carries the default labels; that the key holder refuses
   `ky1ejs/homelab`, a repository off its allowlist and a request for its
   key; and that it answers each request within the runner's 90-second
   limit, and a delete within cleanup's 12 (section 1) (HOMELAB-18). With
   it: that the apply creates `_cikeys` and `/var/db/ci-key-holder` as
   `_cikeys`'s, mode 700; that worker cannot read that folder; that
   `ci-key-holder` runs through the sudo rule without a password and with
   the arguments as given, and that its Defaults keep none of worker's
   variables (`sudo -l -U worker` lists them, and a delete run with
   worker's HOME holding a `.jq` is still refused for a runner not this
   Studio's); that a TERM worker sends to sudo reaches
   the key holder and ends it; and that a KILL to sudo leaves a key holder
   that ends by itself. These can run before any repository-scope entry,
   once the apply has installed the key holder, which since HOMELAB-27 it
   does with Cut's entry alone.
4. The scheduler's polls, through the key holder's `runs` and `jobs` with
   `ci-der` (HOMELAB-30), return Cut's queued jobs, and the rate-limit
   numbers show 304s not counted. Before HOMELAB-30 this was
   `cut-mac-runners` with Actions: read approved and its installation's
   repository access set to `cut` only.
5. One queued job gives one assignment and one runner;
   cancelling the run releases the runner within two polls; two repositories'
   jobs take turns at the slots.
6. A scheduler restart mid-job: the slot's job finishes, no duplicate runner
   appears, no orphan stays in the runner list.
7. A drain (`hl drain wait 1`) on an `idle` slot returns at once, and on a
   slot with an assignment waits for the job.
8. The `macos` profile image builds from its source, and both profiles with
   their `-prev`s leave more than 50 GB free.
9. Cache folders appear per entry and slot, `swiftpm-<entry>-<slot>` and,
   where `caches` name it, `compilation-<entry>-<slot>` with `store.tar`
   alone in it; a second job's build replays results from the store. A
   public entry's are item 20.
10. Softnet's checks from docs/mac-studio.md, step 7, pass in a `macos`
    profile VM too.
11. Stopping the scheduler (`launchctl bootout` of
    `dev.kylejs.ci-scheduler`) takes the *Mac CI* check down within 15
    minutes while both slots are `idle`, and the next Cut push runs on
    GitHub's runner. Removing another entry's image or key leaves the check
    up, with a note.
12. The round trip, if a revert is ever needed: after the revert and
    `hl apply`, the runner logs show `cut-ci` and `swiftpm-<n>` in use and
    a Cut job passes.
13. Before the first public entry an organisation owns: what an
    installation token gets from `GET /orgs/{org}/members/{username}` for a
    non-member (section 6). Pillar could not answer this: for a personal
    account the key holder answers `false` after its installation lookup
    alone, with no membership call. The
    rest of this item was checked on Pillar on 2026-12-19 (section 6,
    "Checked on Pillar"): the permission endpoint answers `none` for
    `dependabot[bot]`, and an approved fork run's `actor` is the fork's
    author and its `triggering_actor` the approver.
14. Checked on Pillar on 2026-12-19, fork pull request ky1ejs/pillar#97,
    run 50538892323 (section 6, "Checked on Pillar"): a fork run waiting
    for approval lists no job and holds nothing; once approved, its job
    is `queued` on the label, the head repository test refuses it, and
    `hold-ky1ejs--pillar` stays until the run is cancelled or fails. No
    longer open; kept here so the items after it keep their numbers.

Added for the one App (Orca HOMELAB-D9, 2026-12-19), each before or with
the task named:

15. `ci-der` is as Orca HOMELAB-D10 asked, which Kyle's "Done" does not
    spell out: owned by `ky1ejs`, set to "Any account", holding section
    2's permissions and nothing else; installed on cut-watch with `cut`
    selected and its organisation permission, Self-hosted runners: write,
    approved; on ky1ejs with only the repositories to serve, never
    `homelab` or `kylejs-macOS-bootstrap`. The key holder's installation
    lookup finds each (`GET /orgs/cut-watch/installation`,
    `GET /repos/ky1ejs/pillar/installation`) and a `runs` request answers
    for `cut` (HOMELAB-27, HOMELAB-31).
16. An organisation-scope registration through the key holder: a Cut job
    runs on a runner the key holder registered in `cut-mac`, with the
    name, group, labels and work folder `./runner` sent before HOMELAB-31
    (`mac/ci/test-runner` checks the runner's side); its
    `delete` answers `deleted`, `busy` or `gone`; both answer within the
    runner's 90 seconds, and a delete within cleanup's 12 (HOMELAB-29,
    HOMELAB-31).
17. Whether a write permission serves its read endpoints, for both
    permissions the reads use. Administration: GitHub mints a token
    narrowed to Administration: read from `ci-der`, which holds write,
    and that token gets the fork-approval policy and a repository's
    runner list (section 2). Self-hosted runners at organisation scope:
    a token narrowed to Self-hosted runners: read gets the runner-group
    list and the organisation's runner list, which GitHub lists at read.
    Evidence, not proof, for the second: on main `mac/ci/runner` (the
    group lookup, `/orgs/{org}/actions/runner-groups`, and its runner
    reads) and the scheduler's `client.go` (`ListRunners`, until
    HOMELAB-30 removed it) called those GETs with a token narrowed to
    `organization_self_hosted_runners: write`, so write serves them;
    that says nothing of a token narrowed
    to read. If either narrowing to read is refused, the key holder
    narrows those reads to write instead, and this record says so
    (HOMELAB-28, HOMELAB-29).
18. The token cache's modes: `/var/db/ci-key-holder/tokens` is
    `_cikeys`'s, mode 700, and each token file `_cikeys`'s, mode 600;
    worker can neither list nor read them; a cached token serves a second
    request without a mint, and one near its expiry is replaced
    (HOMELAB-27).
19. How long one read through sudo and the key holder takes on the
    Studio, section 3's p, against the interval for Cut's busiest push;
    that sudo runs the key holder from the scheduler's launchd agent,
    with no terminal and `PATH` its only variable; and that a TERM at the
    scheduler's limit reaches the key holder through sudo (HOMELAB-30).

Added for a public entry's caches (D13):

20. Pillar's: a pull request's job boots with `--dir caches:...:ro` alone,
    a write to `/Volumes/My Shared Files/caches` in it fails, and its log
    ends `nothing saved from it`. Once Pillar's workflows skip GitHub's
    cache and its builds read `CI_COMPILATION_CACHE` (ky1ejs/pillar#227), a
    push to `main` logs `swiftpm cache saved` and `compilation cache saved`,
    and `store-pillar` appears; the next job logs both copied in. Until
    then its packages come from GitHub's cache, so SwiftPM most likely
    fetches none and its jobs log that they added nothing to either. That a
    token narrowed to Actions: read and Metadata: read may read a public
    repository's activity (section 10; `ci-key-holder default-push ky1ejs/pillar <runner
    name>` answers within 30 minutes of the job). How long a 2 GB tar takes over
    `tart exec`: it holds the slot after each push's job.
21. The same for a scheduled run on Pillar's `main` (D13's change of
    2026-12-29): a UI test job of TestFlight's schedule that succeeds logs
    `compilation cache saved`, where it logged `nothing saved from it`.

Added for slim simulators (section 9):

21. `build-image` ends its simslim step with a verified iPhone 18 Pro and
    iPhone Duo, and logs their process counts; the agent runs in a job's clone (`tart exec
    cut-ci-<slot> launchctl list dev.kylejs.simslim-watch`), which shows
    that it starts at login; the clone can create a simulator of each
    iPhone and has free space (`xcrun simctl create check "iPhone 18 Pro"`,
    the same for `"iPhone Duo"`, and `df -h /`, run the same way); the build
    can check none of these; Cut's and
    Pillar's jobs pass; and Pillar's `test-ios` phases before and after:
    the boot, the wait before the first test, and the tests.

## Open decisions for Kyle

D1, D2, D3, D4, D6, D8, D9 and D10 are answered; D5 and D7 are still open. The record
numbers its decisions in the order it raised them, and each answer cites
its Orca ID, which differs: D3 is Orca HOMELAB-D6, answered through
HOMELAB-D7, D6 is Orca HOMELAB-D8, D8 is Orca HOMELAB-D9, D9 is Orca
HOMELAB-D14, and D10 is Orca HOMELAB-D19. Each answer is Kyle's in Orca, with the options and the
recommendation kept as they were weighed: the record's for D1 to D5,
Orca's for D6, D8, D9 and D10. D3's answer also quotes Orca's option.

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

The record recommended **C**, then B; A only for repositories whose loss
would be cheap.

Decided 2026-12-17: **B** (Orca HOMELAB-D4). In Kyle's words: "I envisioned
that this Mac Studio CI service could be hooked up to anything we like, as
long as I authorize it." Repositories keep their owners; none moves into an
organisation, so C's gain (no Administration anywhere) is given up, and A's
key in worker's home is not chosen. The separate user is the key holder of
section 1, and building it is HOMELAB-18. `allowRepositoryScope` may be
true only when registration goes through it (section 8). HOMELAB-18 built
it; the flag stays false until Kyle decides the scheduler's reads, since
until then nothing removes a repository-scope runner left registered
(section 1).

Changed 2026-12-19 by Orca HOMELAB-D9 (D8, below). B stands, with two
changes. The App with Administration: write is no longer a second App
beside `cut-mac-runners` but the one App, `ci-der`, installed on
cut-watch too, so its key reaches `cut` with Administration (section 2).
And the key holder hands worker every read the scheduler makes and
registers and deletes at organisation scope too, not JIT configs and
deletions for repositories alone (section 1). Kyle has decided the reads,
HOMELAB-28 and HOMELAB-30 built them, and HOMELAB-32 lets the flag be
true; it stayed false on main until Kyle added a repository-scope entry,
Pillar's (Orca HOMELAB-D18 option B, section 8).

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

The record recommended **A** for now; `ky1ejs/pr-bar` and `ky1ejs/orca`
are public, so B (or making them private, or C of D1 plus a private group)
is what lets them in.

Decided 2026-12-17: **only the public repositories Kyle hooks up, gated by
who triggered the run** (Orca HOMELAB-D5). In Kyle's words: "Only public
repos that I hook up. If we're concerned about runs, we could gate them
based on the user being a collaborator or org member or something?" He
named no letter; the record reads his answer as B's controls (section 6)
for the repositories he hooks up, not A. So a public repository is served
only when its entry has `allowPublicRepositories = true`, per entry and set
only by Kyle, and section 6's trust test gains the actor check:
both of a run's actors have write access or are members of the owning
organisation. Still open under this answer, as written then:
Administration: read on the App that serves a public repository
(section 2), which Kyle had not yet been asked to accept for a specific
App, so no public entry was served until he did (settled for `ci-der` on
Pillar 2026-12-19, below); Members: read for an organisation's App, which
the actor check's membership half needs (section 6), still open, and not
needed for Pillar, which is on a personal account; and the Studio checks
of section 12, items 13 and 14 (checked on Pillar 2026-12-19, below, but
for item 13's organisation part). Noted 2026-12-17 (HOMELAB-23): since PR 183, B's cost also
follows from a fork run on default labels alone, or on none (section 6).
Noted 2026-12-19 (HOMELAB-26): since Orca HOMELAB-D9 one App, `ci-der`,
holds Administration: write on every installation (section 2). Kyle's
"Done" to Orca HOMELAB-D10 made that App; it does not accept serving
public entries. Whether a public entry is served was still his to accept,
and the loop would ask when a public entry was first wanted (settled for
`ci-der` on Pillar 2026-12-19, below).

Changed 2026-12-19 by Orca HOMELAB-D18 (Kyle chose B). The record had
items 13 and 14 of section 12 checked on a public test repository before
the first public entry, so that the trust test was tried before any real
repository's users could reach it, and that order stands as the stricter
one (D18's option A). What changed the answer: Pillar was the public
repository Kyle wanted served, and a throwaway repository and entry, built
and removed only for the checks, would test the same trust test with
more work. So Pillar's entry, the first public one, went in first
(HOMELAB-72), with both flags, and items 13 and 14 are checked on Pillar
itself. Its `MAC_CI_RUNNER` variable is `github`, which keeps Pillar's
own runs on GitHub's runners once its workflows route through the
template, and is deleted once the answers are recorded and match this
record. A fork's run never reads that variable: what keeps it off a slot
is section 6's trust test, the hold and Pillar's fork-approval setting,
so item 14's open question applies to Pillar from this entry on. Kyle
reports Pillar's setup as of 2026-12-19: `ci-der` is installed on it,
its fork-approval policy is `all_external_contributors`, and
`MAC_CI_RUNNER` is `github`.

Noted 2026-12-19 (HOMELAB-75): items 13 and 14 were checked on Pillar,
and the answers match this record (section 6, "Checked on Pillar"). A
fork run waiting for approval holds nothing; an approved one holds Pillar
until the run ends: cancelled, or failed by GitHub when its queued job
reaches 24 hours. Item 13's organisation part stays open, and Pillar
does not need it. So those two items no longer keep `MAC_CI_RUNNER` at
`github`; deleting it is Kyle's call, and until item 17 is answered the
trust test may still hold Pillar's public runs rather than serve them.

Settled 2026-12-19, by the same answer: Administration: read for
`ci-der` on Pillar. The record had a public entry wait until Kyle
accepted that permission for the App serving it (above, and section 6).
Since HOMELAB-D9 and HOMELAB-D10 that App is `ci-der`, which already
holds Administration: write on every installation, so serving a public
entry grants it nothing new. Kyle installed `ci-der` on `ky1ejs/pillar`
and chose D18's B, Pillar's entry with both flags, which the record
takes as his acceptance for `ci-der` on Pillar. Whether the read token
narrowed from that write gets the fork-approval policy stays section 12's
item 17; until it does, the trust test holds Pillar's runs. Members: read
for an organisation's App stays open, and Pillar, on a personal account,
does not need it.

**D3. Actions: read for `cut-mac-runners` on `cut`.**
Needed for the scheduler to see Cut's queue (section 3), together with
setting the installation's repository access to `cut` only (it is *No
repositories* now). It reads Cut's workflow runs, logs and artifacts, which
worker's `cut-watch` token already can. Recommend **yes**. With the switch
gone (section 11), the first apply after HOMELAB-8 merges needs it: without
it the scheduler sees no queue and the heartbeat takes the check down.

Decided 2026-12-17: **yes**, through Orca HOMELAB-D7, which is not the
record's D7 below. Orca HOMELAB-D6 put D3 to Kyle, and he asked how
discovery should work. HOMELAB-D7 asked that question. Kyle chose its
option A, "Outbound polling, with Actions: read on each served
repository", whose consequence reads "You add Actions: read to
cut-mac-runners and set its installation to cut only". He gave no words
of his own. Section 3's polling and this permission are therefore
decided. Since HOMELAB-8 (section 11), polling is the only way a slot
gets work.

Changed 2026-12-19 by Orca HOMELAB-D9 (D8, below). Polling and Actions:
read stand. What changes is who holds the permission and who reads.
`ci-der` holds Actions: read on every repository it serves, Cut included,
and the scheduler reads runs and jobs through the key holder's `runs` and
`jobs` (section 1), holding no token: under Orca HOMELAB-D7 it minted one
from `cut-mac-runners`' key in worker's home, which is reversed. That
consequence of HOMELAB-D7's option A, Actions: read on `cut-mac-runners`
with its installation set to `cut`, holds until the scheduler moves to
`ci-der` (HOMELAB-30); Cut's runner moved with HOMELAB-31. Retiring `cut-mac-runners` is Orca HOMELAB-D13, open, and
Kyle's at deploy time.

**D4. `deadcode` for the scheduler's module.**
The dead code rule needs a checker in CI from the module's first pull
request (section 7), and `deadcode` comes from `golang.org/x/tools`, a new
Go dependency.

- A. Yes: pinned as a `tool` in the scheduler's `go.mod`, run in
  `check-mac`'s `go` job.
- B. No: record the departure from the rule here, with the reason.

The record recommended **A**: a build tool only, never linked into the
scheduler.

Decided 2026-12-17: **A** (Orca HOMELAB-D3): `deadcode` pinned as a tool in
the scheduler's `go.mod`, run in `check-mac`'s `go` job (section 7). B's
recorded departure from the dead code rule is not needed.

**D5 (deferred). The Runner Scale Set Client.** Not asked yet: section 3
keeps polling. Choosing B in D2 reopens it, since its acquire gate is the
reason to revisit, and adopting it is a new Go dependency decided here.
D2's answer admits public repositories under B's controls, so D5 is
reopened but still open: it has not been put to Kyle, and polling stands
until it is.

**D6. Deleting a repository-scope runner, and its busy check.**
Orca HOMELAB-D8 asked: "How does the runner delete a repository-scope
runner and check it is not busy, given the key holder's two-request
interface?" Section 1's two requests did not fit together: deleting by ID
needs the runner's ID, which the JIT config request passed back as
"nothing else", and the runner's drain and idle paths delete only a runner
GitHub says is not busy, which at repository scope is a read no answer had
accepted. (The decision's background said the runner deletes only when not
busy; its exit path does not, section 1.) The options, in its words:

- A. ID returned, key holder checks busy: "The JIT request also returns
  the runner's numeric ID. The delete request means "delete unless busy":
  the key holder reads the runner's status itself and answers deleted,
  busy or gone. Worker gets no read. HOMELAB-17 corrects section 1
  ("nothing else" becomes "and the runner's ID"). PR 181 builds the
  runner's side; HOMELAB-18 builds the key holder to match."
- B. Delete by name, key holder checks busy: "The JIT request returns the
  JIT config and nothing else, as written. The delete request names the
  repository and the runner's name; the key holder looks the ID up, checks
  busy, and answers deleted, busy or gone. One more GitHub call per
  deletion. HOMELAB-17 corrects section 1 ("runner's ID" becomes
  "runner's name")."
- C. Leave repository scope to HOMELAB-18: "PR 181 drops the
  repository-scope code: the runner fails with a clear message for a
  repository entry. HOMELAB-18 designs the whole interface, reads
  included, and brings it to you. HOMELAB-5's second criterion moves to
  HOMELAB-18. The record stays as it is for now."

Recommended **A**: "A runner's ID is an integer GitHub shows in the
repository's settings, not a secret, and returning it saves a list call on
every deletion. Putting the busy check inside the delete request keeps the
interface at two requests and gives worker no read at all, which is the
narrowest boundary of the three. B is equally safe and costs one more API
call per deletion. C is the most cautious, but it leaves the runner's side
unbuilt and unreviewed until HOMELAB-18."

Decided 2026-12-17: **A** (Orca HOMELAB-D8). Section 1 records the two
requests. It settles the runner's busy check and deletion at repository
scope only. The scheduler's reads went to Kyle as Orca HOMELAB-D9 (D8,
below), which settled them on 2026-12-19: the key holder answers them
(section 1). PR 181 (HOMELAB-5) settled
how the runner's exit path treats a "busy" answer: it logs it and leaves
the runner registered. What removes that runner is the scheduler's
cleanup, through the key holder's `runners` and `delete` (sections 1 and
7; HOMELAB-28 and HOMELAB-30). Since D8 the same two
requests serve organisation scope as well (HOMELAB-29).

**D7 (the record's own, not Orca HOMELAB-D7). Untrusted jobs a runner
group shares.** Not asked yet. A job with no
labels, or default labels alone if a JIT runner has them (section 12, item
3), can go to any runner in the group (section 4). A hold releases only the
held entry's runners; the group's other entries keep registering for their
own demand, and any of their runners can be given the held job. A
repository the group allows that no entry names is polled by nothing, so
such a job there starts no hold unless the group is limited (section 5).
Nor does a job there that names an entry's own label: at organisation
scope it reaches that entry's runners as a job of the entry's repository
does, the scheduler counts it neither as demand nor in the trust test,
since it polls only the entries' repositories, and no hold or release
keeps it off them. Limiting the group to the entries' repositories
would close both cases.

**D8. Who answers the scheduler's reads at repository scope.**
Orca HOMELAB-D9 asked: "For a personal repository such as ky1ejs/pillar,
who answers the scheduler's reads from GitHub: the runner list, the job
queue, the fork-approval policy and the actor check?" Section 1's two
requests gave worker no read, and the scheduler, which runs as worker,
needs four at repository scope (section 1, "The reads"). The options, in
its words:

- A. Split: a third read-only App for worker, two more key-holder
  requests: "You create a third App on ky1ejs with only Actions: read and
  Metadata: read; worker holds its key, as it holds cut-mac-runners'. It
  answers the queue and the actor check. The key holder gains two typed
  read requests: this Studio's runners on a repository, and the
  fork-approval policy. Administration in any form stays with the key
  holder. Cost: a third App to make, install and rotate; the scheduler
  reads from two places. A new task builds it."
- B. The key holder answers every read: "About six more typed requests on
  the key holder, each returning only the fields the scheduler uses. No
  third App. Cost: worker's surface on the key holder grows from two
  requests to about eight; every poll goes through sudo and a fresh token
  unless the key holder caches one on disk; the scheduler gets a second
  GitHub implementation. A new task builds it."
- C. The key holder mints worker a read-only token: "Smallest change:
  worker gets an installation token for one repository with Actions,
  Administration and Metadata: read, for at most an hour. Cost:
  Administration: read shows settings, rulesets, deploy-key and webhook
  lists on every allowlisted repository to anything running as worker.
  The design record's section 1 already counted that against this shape."

Recommended **A**: "Administration stays with the key holder alone, worker
gains only two fixed-field read answers, and the frequent polling never
goes through sudo. With the runner list answered, the scheduler's
existing cleanup removes a leftover runner through delete-unless-busy. If
you do not want a third App, B is the fallback."

Decided 2026-12-19: **none of the options** (Orca HOMELAB-D9). In Kyle's
words: "I don't fully understand the question, but I don't want to have
to go through like 3 apps to get Mac Studio CI to work. It should work
through one app for ease of management and installation." (Orca holds his
words with a typographic apostrophe; this record is ASCII.) Asked in the
session the same day who holds that one App's key, he chose "Key holder
only". So one App for every owner, its key with the key holder alone
(section 2), and the key holder answers every read, as B proposed, at
organisation scope too (section 1); the token cache B named is section
1's. It reverses section 2's two Apps (D1's second App) and the token
worker minted under D3, as their notes above say. Kyle made the App,
`ci-der`, the same day (Orca HOMELAB-D10). Still open, and Kyle's at
deploy time because moving Cut breaks its CI until the App is set up on
the Studio: putting `ci-der`'s key on the Studio (Orca HOMELAB-D11) and
retiring `cut-mac-runners` (Orca HOMELAB-D13). This record decides
neither.

**D9. How far per-repository caches go.**
Orca HOMELAB-D14 asked whether to keep what main does, or build section
10's earlier plan (a cache folder per Xcode version, and no copy back
without a trusted `job-<slot>.json`). Main cannot do either yet, for the
reasons section 10 gives. The options, in its words:

- A. Keep main's per-repository cache; drop the rest: "HOMELAB-6 shrinks
  to a small record-and-test task: section 10 is rewritten to what main
  does (per entry, no Xcode key, public never copied back), with tests for
  the path checks and the per-repository folders. If an Xcode bump ever
  breaks a cache, `hl` deletes it. Revisit when a public repository needs
  its cache saved." (The loop's wording; no `hl` command does this,
  corrected 2026-12-19.)
- B. Build both: the scheduler reads the Xcode version, so it restarts on
  an Xcode bump but the slots do not, and puts a cache key in each
  assignment; it also writes `job-<slot>.json` with its trust verdict, and
  the runner copies back only with a trusted record. "More code in the
  trust path to test only on the Studio."
- C. Xcode key only: as B for the cache folder name, without the trust
  record; public repositories stay never-copied-back.

Recommended **A**: main already isolates repositories from each other,
which is what the goal needs; the two additions protect against problems
that do not arise for SwiftPM's caches or for the repositories the Studio
serves now.

Decided 2026-12-19: **A** (Orca HOMELAB-D14). Kyle gave no words of his
own. Section 10 states what main does; the Xcode key and `job-<slot>.json`
are marked there as not built. Revisit when a public repository needs its
cache saved: that came on 2026-12-27, and D13 replaces this answer for
public entries.

**D10. Which repositories read a Healthchecks.io check.**
Orca HOMELAB-D19 asked whether the Studio's checks should stop being
Cut's. Two checks were pinged by `mac/ci/heartbeat`: *Mac CI* (`mac-ci`),
shared for the slots and the disk but Cut's alone for the image, poll and
want rules, which Cut's `ios-runner.yaml` reads; and *Mac CI scheduler*
(`mac-ci-scheduler`), the poll and want rules for every entry (section 7).
The workflow template and Pillar read both, so a Cut-only fault such as a
missing Cut image sent Pillar to GitHub, and any entry's fault sent every
template user there. Kyle, on 2026-12-19: "I thought we were making CI
generic? Why would we keep a check just for cut?", "I don't want to have
to make a healtcheck check every time I want to register a new repo", and
"we're limited to 20 jobs on healtcheck and I don't want to start paying
for it". So a check per repository, by hand or provisioned, was out. The
options, in Orca's words:

- A. One check, `mac-ci`, for the machine and every entry: "The heartbeat
  folds the scheduler check's rules into mac-ci, applying its Cut-only
  rules (poll, want, hold, image) to every entry. mac-ci-scheduler is
  retired. Cut needs no change. The template's HEALTH_CHECKS becomes
  `mac-ci`. Any entry's trouble sends every repository to GitHub."
- B. Two shared checks, machine and every entry: "mac-ci covers only the
  machine and mac-ci-scheduler covers every entry. Cut reads both. Falls
  back like A, using one more check."
- C. Keep today's split: "No change. Pillar needs mac-ci-scheduler created
  before it can use the Studio."
- D. Only Cut reads a check; other repositories assume the Studio is up:
  "Cut's ios-runner.yaml and mac-ci are unchanged. The template drops
  rules 3 and 4 (the key and the checks): after the event rules and the
  MAC_CI_RUNNER override, it always picks the Studio. Other repositories
  no longer need the HEALTHCHECKS_READ_KEY secret, and Pillar's
  mac-runner.yml is recopied. Fork, Dependabot and untrusted-event runs
  still go to GitHub's runner. When the Studio or the scheduler is down,
  those repositories' jobs wait queued until it recovers, or until GitHub
  fails them after 24 hours. Moving them sooner means setting
  MAC_CI_RUNNER=github on each repository by hand. mac-ci-scheduler stays
  as an email alert that no workflow reads, so Kyle hears when the
  scheduler stops serving an entry. No new checks, and no per-repository
  Healthchecks.io step."

Recommended **D**: "It is Kyle's proposal and meets all three
constraints: generic, no per-repository check, and no growth in checks.
Cut keeps its automatic fallback, and the rest give it up for simplicity.
The cost is jobs that wait during an outage instead of moving to GitHub.
Keeping mac-ci-scheduler as an alert-only check means Kyle gets an email
when that happens and can set MAC_CI_RUNNER=github."

Decided 2026-12-19: **D** (Orca HOMELAB-D19). In Kyle's words, proposing
it: "How about this, Cut will be the only repo that checks healthcheck.
All other repos just assume that the Mac Studio is up." The template
(HOMELAB-76) keeps the event and bot rules and the `MAC_CI_RUNNER`
override, then picks the Studio, with no key and no curl call. `mac-ci`,
`mac/ci/heartbeat` and Cut's workflow are unchanged; `mac-ci-scheduler`
is still pinged, and section 7 records it as the alert no workflow reads.

**D11. Where the queue alert goes.**
PR 223 (2026-12-20) added a third Healthchecks.io check, *Mac CI queue*,
for jobs that wait too long for a slot. That broke D10's third
constraint, no growth in checks. Kyle, on 2026-12-23: "why are we making
yet another healthcheck? I would like to avoid this, we can't keep just
creating them for every little thing, we should ladder up into existing
ones".

Options. *Mac CI* is Cut's routing (D10): down sends Cut's iOS jobs to
GitHub's runners, which cost money, so a long queue must not take it down.
*Mac CI scheduler* is an email alert no workflow reads, pinged from the
same script, about whether the scheduler serves every entry; a queue that
grows past what the slots can run is the same question asked of the
output.

Decided 2026-12-23: the queue lines move onto *Mac CI scheduler*, with
their thresholds and clear levels unchanged, and `queue-ping-url` goes.
A failing body leads each line with `scheduler:` or `queue:` and ends with
the queue's figures. The cost: Healthchecks.io emails only when a check
changes state, so a fault in one part that starts while the other already
has the check down sends no email of its own, and neither does one part's
recovery while the other stays down. It still shows in the
check's log and `hl status`, and in *Mac CI*'s email when it touches Cut.
The general rule is [decision record
0001](../../docs/decisions/0001-extend-an-existing-health-check.md).
Reopen if that missed email costs an outage, or if a second alert on the
check makes its emails too vague to act on.

**D12. A compile store for private entries, and none for Pillar.**
Kyle, on 2026-12-27: "Let's add build and Swift PM cache for both Pillar
and Cut on HomeLab CI for Mac Studio." What each lacked, from the job logs
of 18 to 27 December:

- **Cut** kept its SwiftPM cache but compiled everything in every job.
  Its builds turn Xcode's compilation cache on, and every job on the
  Studio logged 0 hits, since the store went with the VM. GitHub's
  `actions/cache` can't keep it here: it restores `~` paths into the
  runner's folder (`docs/mac-studio.md`).
- **Pillar** already restores its packages and DerivedData from GitHub's
  cache in every test job: 60 of 60 found one, in a median 22 seconds.

Options.

- A. A compile store per private entry and slot, kept by the runner as the
  SwiftPM cache is. Pillar stays on GitHub's cache.
- B. A store for Pillar on the Studio as well, saved only after a push to
  its `main`. The runner can't see which job it took (above, "Not built"),
  so this needs the scheduler to record one, and it opens the first path
  from a public repository's job to the Mac's disk (D2, HOMELAB-D18).
- C. Keep each job's whole DerivedData. Its reuse goes by modification
  times, which a fresh checkout resets, so the app's own code compiles
  again; and a stale product can end up in a later build.

Decided 2026-12-27: **A**, by the agent that did the work; Kyle accepts it
by merging. So of the two he named, only Cut gets a cache on the Studio.
Pillar has both kinds already, from GitHub, which gives what B would
build: a pull request's job can read `main`'s cache, and `main` never
reads one a pull request wrote
([Dependency caching](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching#restrictions-for-accessing-a-cache),
read 2026-12-27 in GitHub's `github/docs` source).

How it is built, and why:

- **One tar, replaced by a rename.** The store is thousands of files that
  name each other, so a copy cut short is a broken store. The job writes
  `store.tar.new`; the runner checks it is a plain file within the limit
  and renames it. A job cut short leaves the store before it.
- **The Mac never unpacks it.** A job wrote it, so only a VM does. The
  folder is shared with the VM, so the runner also clears anything in it
  but a plain `store.tar`, as a run starts and before it saves.
- **6 GB at most** (`compile_max_mb`), 12 GB over the two slots. A larger
  store is deleted, not trimmed: Xcode trims its own with
  `COMPILATION_CACHE_LIMIT_SIZE`, which the build sets lower.
- **A build opts in,** by reading `CI_COMPILATION_CACHE`. A job is an
  entry's, not a branch's, so a pull request's job writes what a later job
  on `main` reads. That is harmless for a test and not for a release, so
  Cut's TestFlight and App Store builds don't read the variable.
- **Not for a build whose index is read.** The compiler writes no index
  for a result it replays. Cut's iOS build wrote 4,171 index units with an
  empty store and 59 with a full one, and Periphery then passed, having
  seen almost nothing. So Cut's iOS build stays uncached, and its Apple TV
  build and all its tests use the store.

What it saves, timed in a CI VM on the Studio on 2026-12-27: building the
app and its tests took 60 to 68 seconds without the store and 20 with it.
A store of 2 GB packs in 5 seconds and unpacks in 2, on the VM's own disk.

Revisit B if GitHub's cache stops serving Pillar, or if Pillar's builds
grow past the minute they take now. Kyle chose B the same day: D13. This
record stands for private entries.

**D13. Caches on the Studio for public entries, filled only by their default
branch.**
D12 left Pillar on GitHub's cache. Kyle, on 2026-12-27, once told that it
already reused its builds and packages there and that more caching could
save a minute at most: "lets just assume that we should have the caching
locally for SPM and build for Pillar and other options". So every kind of
cache is a setting of any entry, public ones included. This reverses the
rule that a public entry keeps none (Orca HOMELAB-D14, D9; HOMELAB-35),
whose reason stands: a pull request's code runs in these VMs and must not
change what a later job, `main`'s included, starts from. What was missing
was a way to know which job ran.

Options.

- A. Share a folder with every job, as for private entries. Any pull
  request could then poison `main`'s next build. Refused by D2 and
  HOMELAB-35.
- B. Ask GitHub, once the job has ended, which job the runner took, and
  save only from a successful push to the default branch.
- C. Have the scheduler record each job it sees running, `job-<slot>.json`
  (D9's B). Its poll can miss a short job, and a file the runner trusts is
  one more thing to guard, for what B asks GitHub directly.
- D. Let the job say what it is, by its environment or a file. A pull
  request writes both.

Decided 2026-12-27: **B**, by the agent that did the work, for Kyle's
choice above; he accepts how it is done by merging. Section 10 says how it
works and what it doesn't stop.

Why these parts:

- **The key holder answers, not the runner.** It holds the only GitHub
  token, and its answer is one word, so no filter on GitHub's fields is
  the runner's to get wrong.
- **No writable share at all, not one emptied for untrusted jobs.** The
  runner can't know which job it will get when the VM boots.
- **The run's ref, from the workflow it called.** A tag ruleset that stops
  anyone making a tag named as the branch would close the same gap, and was
  weighed: it is a setting on each repository that nothing here would see
  removed, where this is read for each job. It costs a public entry one
  thing, that its workflow calls another of its own by path.
- **The branch's history, not `git`'s.** Ancestry can't tell a commit the
  branch moved to from one a merged pull request carried in.
- **Only `push`, and since 2026-12-29 `schedule`** (below). A
  `workflow_dispatch` run on the default branch runs its code too, but takes
  inputs from whoever sends it.
- **Not the whole DerivedData** (D12's C): the two kinds are looked up by
  content or by commit, so a store from an older `main` is slower, never
  wrong.

It costs at most 10 GB of disk an entry, and as much again on a slot while
a job runs on a copy that the store has since replaced. It also costs the
time to pack and copy a store after each push's job, not measured on the
Studio yet. In a CI VM there on 2026-12-27, Pillar's build for testing took
39 to 47 seconds from the DerivedData GitHub's cache restores, and with a
full compile store as well 10 seconds for the same code and 15 with one
file edited. That store was 671 MB.

**Changed 2026-12-29: a scheduled run on the default branch fills them
too.** This first took pushes alone, because they were often enough to keep
the store fresh. Pillar has since moved most of its UI test runs on `main`
to a schedule (its decision 0146): from 08:00 UTC on 2026-12-28 to 15:00 on
2026-12-29, 10 of the 18 that succeeded on the Studio were scheduled, and
could save nothing. Asked whether Pillar's scheduled runs on `main` should
fill its cache too, Kyle said: "Open the PR". No pull request, tag or other
branch can start a schedule, and it takes no inputs, so it runs only what a
push to the default branch already may. A push's 10 minutes can't hold for
it, so its commit must be the branch's newest when GitHub created it
(section 10). Refused: `workflow_dispatch`, for its inputs; and a longer
time limit in place of that test, which would let a run created after the
branch had been taken back from its commit fill the store.

It costs the time to save on the slot after each such job, and, for each
job of a public entry that no push has, one more list from GitHub and the
jobs of the few recent scheduled runs on it.

Revisit if a push's or a schedule's save holds its slot long enough to
matter, or if
GitHub changes what a run's event, its `referenced_workflows` or a job's
`runner_name` records.
