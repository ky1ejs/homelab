# monitoring

How the NAS and the mac studio are doing, a page to look at them whenever you
like, alerts when they are not doing well, and an email for each every Monday
either way. The mac studio has [a section of its own](#the-mac-studio).

```
https://kyles-nas.tail3df177.ts.net:8443/           from anywhere on the tailnet
```

The question this stack exists to answer is the one the homelab keeps raising
as it takes on more services: **is this box still big enough, and when should
the approach change?** The dashboard answers it when you look. The alerts answer
it when something crosses a line. The weekly email answers it when you did not
think to look, which is most weeks.

| Layer | What | Fires when |
|---|---|---|
| Dashboard | [Beszel](https://beszel.dev)'s hub: CPU, memory, swap, load, disk, I/O, temperature, and per-container CPU, memory and network traffic, with history | You open it |
| Alerts | Beszel's threshold alerts, emailed | A metric stays over a threshold for a set time, or the agent stops reporting |
| Weekly report | `homelab-report`, this repo's own code | Monday 08:00, with a verdict: all clear, or what to watch and what to act on |
| Dead-man's switch | Healthchecks.io, pinged by the hub and by the report | The pings **stop**: the NAS is off, offline, or the hub is dead |
| Hardware | QTS Notification Center | SMART warnings, a degraded volume, fan failure, overheating |

The last two matter because the first three run on the box they are watching. A
NAS that has lost power sends no alerts; Healthchecks.io notices the silence.
SMART is QTS's job because QTS already does it, and the agent here runs without
the root access it would need ([why](#trust-boundary)). Beszel's S.M.A.R.T.
panel shows the md RAID arrays instead, which it reads from `/sys`: the data
volume (`md1`) and the swap arrays. QTS's two system arrays (`md9`, `md13`) are
excluded, because Beszel marks them WARNING permanently: QTS gives them 64
slots for two disks, and Beszel cannot tell an empty slot from a pulled disk.

## What the weekly report says

Subject first, naming what needs you, so the notification alone says what the
week was about:

```
[homelab] weekly: act on memory; watch monitoring gaps and 2 more
```

The body is HTML with a plain-text fallback, in this order:

1. **The verdict**, as the first line: "Nothing needs you this week", or how
   many things to act on and to keep an eye on. Mail clients show it as the
   preview.
2. **One card per finding**, ACT first. Each says *what happened* (the
   numbers), *why it matters* on this box, and *what to do*, naming the
   container or the command where the data allows.
3. **Two graphs**, memory and CPU across the week's two-hour windows,
   coloured by the same WATCH and ACT lines as the findings, with gaps drawn
   as pale full-height bars and the hours before a fresh install left blank.
   Bars line up with the hub's own two-hour records, and the day labels
   follow your calendar days. They are table cells, not images: mail clients
   run no script and often drop SVG, and this keeps the module stdlib-only.
   Disks get a usage bar in the table.
4. **The week's numbers** in a table: CPU, iowait, 15-minute load against the
   thread count, memory and swap, each disk with its 30-day growth rate and a
   days-until-full projection, the hottest sensor, and how many samples the
   week has. A row behind a finding carries its WATCH or ACT label. Once there
   is history from before the week, the CPU and memory averages get a column
   comparing against it; until then the email says there is nothing to compare.
5. **The top five containers** by memory.
6. **The dashboard link**, then a short note on how to read the numbers.

The plain-text part has no graphs and no columns: every line is `label: value`, so it reads
the same in a proportional font. The report's own words are ASCII, so the
message is usually `us-ascii` 7bit. Names come from the hub as they are: the
HTML part writes any non-ASCII character as an entity, and a text part that
holds one is sent as UTF-8 quoted-printable, with the subject RFC 2047-encoded.
[`testdata/`](testdata/) holds the rendered email for a
partial week, a rough one and a mac studio week; open the `.html` files in a browser to see a
layout change. They are golden files: `go test -run TestSamples -update`
rewrites them, and the diff is the review.

**A partial week is not an outage.** When the 30-day series has nothing from
before the week, monitoring started inside it (a fresh install, or a reset
hub). The email says when, and judges coverage from then. Missing samples after
that are a gap, and the finding says whether the NAS was off or only the
monitoring stack was: the agent reports the host's uptime, so a boot inside a
gap means the NAS restarted, and a boot before every gap means the stack
stopped. The uptime is only used while the agent is up: when the hub marks it
down it keeps the uptime from before the outage, so the email says it cannot
tell. An agent that is down with no data all week gets its own ACT finding.

The thresholds are constants in [`hosts.go`](hosts.go), not `.env` tunables. They
are the judgement the report exists to apply, and a threshold quietly raised in
an untracked file is a report that stops saying the thing it was built to say.

| Area | WATCH | ACT | What it usually means here |
|---|---|---|---|
| Memory | average 75%, or peak 90% | average 85%, or peak 95% | Lower `AGENT_MEM_LIMIT`/`RESEARCH_MEM_LIMIT`, move a service off the box, or add RAM |
| Swap | peak 25% in use | peak 50% | Same as memory. A little swap is normal; this much is not |
| CPU | average 50% | average 70% | Find the top consumer; move it, or accept slower agents |
| Load (15 min) | 0.7 per thread | 1.0 per thread | Work is queueing. With high iowait, it is the disks |
| iowait | average 10% | average 20% | Disks are the bottleneck. SSD helps more than a faster CPU |
| Disk | 80% full, or full within 180 days | 90% full, or within 60 days | Find what grew before buying disks |
| Temperature | 70 C | 80 C | Fans, dust, placement |
| Trend | memory up 10 points, or CPU up 15, on the prior weeks | | Climbing. Fine if a new service explains it |
| Coverage | under 90% of the samples present since monitoring started | | The NAS restarted, or the monitoring stack stopped; the uptime says which |
| Agent | | the hub lists the agent as down when the report runs | Nothing is being measured right now |

**Why the memory lines are low.** This host already overcommits: the stacks'
`mem_limit` values add up to more than the RAM that is free
([`docs/host.md`](../docs/host.md)). Average 85% leaves no room for both agents
to be busy at once, and when that happens the kernel's OOM killer picks the
victim, not you.

**What none of these numbers can show.** Some images will not run on this CPU at
all: the J4125 has no AVX2, and a service built for it exits with `illegal
instruction` before it uses any memory. That is a "change approach" signal no
metric produces. The fix is different hardware or a hosted service, not tuning.

### Limits of the numbers

- **They are two-hour averages.** Beszel keeps a per-window peak for host CPU
  and memory, and the report uses it. It keeps none for load, swap,
  temperature or container memory, so for those the report shows the busiest
  two hours, labelled as such. A ten-minute spike to a container's
  `mem_limit` reads at about a twelfth of its height.
- **The first weeks are thin.** Two-hour samples start two hours after the
  agent connects. The comparison against prior weeks and the disk growth rate
  both come from the 30-day series, so they firm up as history accumulates; an
  early trend finding can be against a fraction of a week, and says so.
- **A filesystem that stops reporting is an ACT finding**, not a missing line.
  The agent drops a filesystem it cannot read, so absence is the signal.
- **Growth ignores samples taken at a different size.** The hub averages a
  filesystem over every sample in a rollup window, including ones it was absent
  from, so a partly covered window reports a smaller disk with less on it.
  Those samples are skipped rather than read as growth.
- **Disk growth needs three days of history** before the report projects
  anything.
- **No alert history.** Beszel stores fired alerts per user, and the reporter's
  readonly account cannot read yours. The report computes its own findings
  from the stats instead, which is also why its thresholds and your alert
  thresholds can differ.

## The mac studio

The same hub watches the mac studio, and the same report sends it its own
email, `[homelab] mac studio weekly`, on the same Monday. Each email is built
and sent on its own: a failure on one machine costs the other nothing, and one
that still fails after three tries gets a failure email under its own subject.
Its agent runs on
the mac studio from the nix-darwin config
([`mac/beszel`](../mac/beszel/default.nix)); setup adds it to the hub when
`MON_MAC_STUDIO_HOST` is set. Turning it on is in
[`docs/mac-studio.md`](../docs/mac-studio.md#monitoring).

**The hub pulls; the mac studio starts nothing.** The hub opens an SSH
connection to `192.168.40.2:45876`, out through the NAS's own address. **The
agent answering only the hub's key, `mac/keys/beszel-hub.pub`, is the one
control that keeps others out.** The gateway lets only the NAS reach that port
([`docs/mac-studio.md`](../docs/mac-studio.md#turning-it-on)), but the NAS
also routes the tailnet to `192.168.40.2` (docs/host.md), so a tailnet device
or a NAS container with LAN access arrives as the NAS and reaches the port
too; without the key it gets nothing. The CI VMs cannot reach it: Softnet
keeps them off the LAN. It runs as `nobody`.

**One page per machine is not enough on macOS,** so the work is split:

| What | Watched by | Alerts through |
|---|---|---|
| Off, at FileVault's unlock, or off the network | the hub's *Status* alert | the hub's email |
| Disk past 90% | the hub's *Disk* alert | the hub's email |
| CPU, load, swap, disk growth over the week | the weekly email | the email itself |
| Memory pressure, swap over 8 GB, disk under 150 GB free, the mac-usage sampler, WindowServer's ports and what came with their climbs (a second desktop session, a relaunch loop) | `mac/claude/heartbeat` | Healthchecks.io, its host check |
| Remote Control servers | `mac/claude/heartbeat` | Healthchecks.io, its Remote Control check |
| CI runners | `mac/ci/heartbeat` | Healthchecks.io |
| CI queue: a job waiting over 30 minutes for a slot, or 8 or more queued (clears at 20 minutes and 5 or fewer) | `mac/ci/heartbeat` | Healthchecks.io, its *Mac CI scheduler* check |
| worker not logged in, as after a restart or a WindowServer crash | `mac/console-heartbeat`, as root | Healthchecks.io, its console check |
| GPU, thermal pressure, compressed memory, what ran when | `mac-usage report` | nothing: you run it |

Beszel cannot read macOS's memory pressure or launchd's jobs, and the
heartbeats already alert on them, so they stay there. Its memory chart is
used memory only, and averages each point unless it is set to *Max*, so a
spike that pushed pressure to warning can read as a flat line there: set it
to *Max*, and read pressure and compressed memory in `mac-usage report`. Worker's heartbeats run only
while worker is logged in, so the console check, a root daemon, is what says
worker is not; the hub's Status alert is what fires when the mac studio is
waiting at the unlock.

Its lines differ from the NAS's where the same number means something else:

| Area | WATCH | ACT | Why it differs |
|---|---|---|---|
| Memory | not judged | not judged | macOS keeps memory full of cache, so percent says nothing; pressure does, and the heartbeat alerts on it |
| Swap | 4 GB at the busiest | 8 GB | macOS grows its swap files, so a percent of their size moves with them. 8 GB is the heartbeat's line |
| CPU, load, disk | as the NAS | as the NAS | |
| iowait | not judged | not judged | macOS reports none |
| Temperature | not judged | not judged | Apple silicon runs near 100 C by design; `mac-usage report` has thermal pressure |

The disk is the APFS data volume (`FILESYSTEM=/System/Volumes/Data`), which
the email calls `root`: the system volume at `/` is sealed and never moves.
Its percent counts the data volume against the whole disk, so it reads a few
points low.

## Trust boundary

**The Docker socket is held by a proxy with no network and a four-route
allowlist.** The agent wants the socket for per-container CPU and memory. It
does not get it. `docker-proxy` mounts it and hands the agent a filtered socket
that answers exactly these, GET only:

```
/version   /info   /containers/json   /containers/<12-64 hex>/stats
```

Everything else is refused at the proxy, not merely unused by the agent:
`inspect` (which returns every container's environment, including this repo's
tokens), logs, exec, image routes, and every write. One visible consequence:
Beszel's *Container Health* alert normally pastes a log excerpt into the email.
Here the log fetch is refused, the hub logs a warning, and the email arrives
without it. That is the intended result, because `vault-mcp`'s logs name notes,
and the agents' logs carry the last screen of each Remote Control exit, which
can include the session URL.
Checked against a running stack, not inferred from the config:

| Request | Result |
|---|---|
| `GET /containers/json` | 200 |
| `GET /containers/<id>/stats` | 200 |
| `GET /containers/<id>/json` (inspect) | 403 |
| `GET /containers/<id>/logs` | 403 |
| `GET /v1.47/containers/<id>/json` | 403 |
| `GET /containers/../containers/<id>/json` | 403 |
| `GET /images/json` | 403 |
| `POST /containers/<id>/restart` | 405 |

This is the socket proxy that
[`DECISIONS.md`](../obsidian-vault/DECISIONS.md#the-dashboard-and-the-docker-socket)
rejected for the dashboard, and the reason it fits here is the reason it did not fit there: it
is *"correct for a dashboard that only reads"*. Deploying needed the dangerous
half of the API; reading container stats does not.

**The agent has no network.** `network_mode: none`: it listens on a unix socket
in a directory only the hub and the agent mount, and reads Docker through
another. Only a hub holding the private key that matches `MON_HUB_KEY` can
read from it.

This costs the host network graphs, and that is the trade. Beszel's own
example runs the agent on the host network to see the real NICs, but the host
network includes the host's loopback, and on loopback both this hub and the
dashboard trust an identity header. A host-networked agent could have used
the dashboard's `logs` and `deploy` verbs as you. CPU, memory, load, disk and
temperature are host-wide from inside a container, and per-container network
traffic still comes from the Docker API.

**The agent runs unprivileged.** Everything it collects is world-readable under
`/proc` and `/sys`. The cost is SMART data, which needs root and raw device
access. QTS already monitors SMART, so the root access buys nothing here.

**The agent cannot read the vault.** Disk usage for the data volume comes from
`statfs` on an empty directory that lives on it (`fs-probe/`), mounted
read-only. The agent is third-party code; mounting the share itself to measure
its free space would give it every note.

**Identity at the door, the dashboard's way.** `tailscale serve` adds
`Tailscale-User-Login`, and the hub signs in the Beszel user with that email.
A tailnet user with no matching Beszel user gets the ordinary login page.

Two things make the header a credential rather than a suggestion. The
listener is published on loopback only, as with
[`dashboard/`](../dashboard/README.md#who-can-press-the-buttons). And the hub
honours the header **only from the compose network's gateway**
(`TRUSTED_PROXY_IPS`), which is where connections through that loopback
publish arrive from. Without the second, the hub believed the header from
every container on its network. Checked against a running stack:

| Request with `Tailscale-User-Login: <you>` | Result |
|---|---|
| Through the loopback publish, `127.0.0.1:8091` | 200, signed in as you |
| From a container on `monitoring_default`, to `beszel:8090` | 401 |
| Through the loopback publish with an unknown email | 401 |

What remains is what the dashboard accepts too: a process on the NAS itself
that connects to `127.0.0.1:8091` can claim to be you. Your account there is an
admin, which can manage systems and alert targets, mint agent tokens, and read
graphs. It cannot reach the vault or act on any container. `homelab setup
monitoring` uses exactly this to re-run without your password
([re-runs](#re-runs-need-no-password)); it is not the `/_/` superuser.

If Docker on the NAS ever stops sourcing published-port connections from the
gateway, the header is ignored and you get the password login. It fails
closed. Check after a Container Station upgrade by loading the page.

**A separate origin from the dashboard.** Same hostname, port 8443 rather than
a path under the dashboard's 443. The port makes it a different origin, so the
browser stops Beszel's JavaScript from scripting the dashboard's pages. On a
shared origin it could have sent the dashboard's required `X-Homelab-Action`
header itself, which is the dashboard's only CSRF defence. Cookies are *not*
separated by port, so this protects nothing cookie-based; the dashboard sets
none.
[`DECISIONS.md`](../obsidian-vault/DECISIONS.md#identity-and-the-trust-it-extends)
has the rejected alternative.

**The reporter's credential is worth little.** It logs in as a Beszel user
with the `readonly` role, and refuses to run as any other role. No mail
credential is in `.env`: mail goes through [the mailer](#mail). No Beszel
admin password is kept in `.env` at all ([setup](#setup)).

<a id="mail"></a>**Mail goes through the homelab's mailer.** The weekly
report and the hub's alert emails are handed to
[`mailer`](../mailer/README.md) at `mailer:2525`, plain SMTP with
no password, over the internal `homelab-mail-monitoring` network. The mailer
holds the only Gmail credential, a grant that can only send, and sends only
from `MAILER_ACCOUNT` to addresses in its `MAILER_ALLOW_TO`. The reporter
refuses to send to anything but a private address, so a mistyped
`SMTP_HOST` cannot send the report out unencrypted. Until 2026-12-05 each
held its own Gmail app password.

**The hub reaches out to one LAN address.** For the
[mac studio](#the-mac-studio) it opens a connection to `MON_MAC_STUDIO_HOST`
on port 45876 and nothing else. The compose network is not `internal`, so the
hub could already reach the LAN; what is new is that it does, to an agent that
checks its key.

**No `env_file`.** The other stacks pass all of `.env` to every service. This one
has four services from three authors, so each is handed only the variables it
names: the reporter's Beszel password is not in the hub's environment and the
agent key is not in the reporter's.

## Setup

Four things by hand, then one command. The command is re-runnable: the first
install and a restore are the same thing.

**By hand, first:**

1. **The mailer**, up and signed in
   ([`mailer/README.md`](../mailer/README.md#setting-up)). This stack
   joins its `homelab-mail-monitoring` network and does not start until that
   network exists. Add `REPORT_TO` and any other alert recipient to the
   mailer's `MAILER_ALLOW_TO`.

2. **`.env`**, on the NAS, in the checkout:

   ```sh
   cd monitoring && cp .env.example .env && chmod 600 .env
   ```

   Set `REPORT_FROM` (the mailer's `MAILER_ACCOUNT`) and `REPORT_TO`. Check `MON_SUBNET` does not collide with an existing
   Docker network (`docker network ls`, then `inspect`). Leave `MON_HUB_KEY`
   and `REPORT_BESZEL_*` blank: setup writes them.

3. **Pull and verify the images:**

   ```sh
   homelab deploy monitoring
   ```

   After this, all three of the hub, the agent and the reporter restart in a
   loop, and that is expected. Docker creates the data directories root-owned,
   so the hub cannot open its database; the agent has no key, and the reporter
   no account. Setup fixes all three, which is why it must run as `admin`: it
   `chown`s the directories. The hub is published on loopback only, so nothing
   on the tailnet can reach it yet.

**Then:**

4. **Run setup**, as `admin`:

   ```sh
   homelab setup monitoring
   ```

   First it refuses anything it can see is wrong, before changing anything:
   a `MON_APP_URL` without an explicit port, or on 443 (the dashboard's); that
   port already serving something else; a Funnel on the node; the reporter
   image not pulled yet. On a first install (an empty `hub/` directory) it
   then asks for your Tailscale login (defaulting to `DASH_ALLOWED_LOGINS`),
   and your Beszel password twice (choose one and keep it in 1Password). If
   `REPORT_FROM` is blank, setup leaves the hub's mail settings alone and
   warns: a hub with no mail settings sends no alerts. On a hub that is already there it
   asks only for your Tailscale login, with the default filled in, and no
   password (see [re-runs](#re-runs-need-no-password)). Then it does,
   looking before each write:

   | Step | Where it lives afterwards |
   |---|---|
   | Data directories under `MON_DATA_HOST_PATH`, owned by `APP_UID:APP_GID` | the NAS |
   | Your account, via the first-run page: admin and `/_/` superuser | the hub |
   | [New-login emails](#login-emails) off for dashboard accounts | the hub, and `MON_HUB_LOGIN_ALERTS` in `.env` |
   | The `kyles-nas` system, on `/beszel_socket/beszel.sock` | the hub |
   | The hub's public key | `MON_HUB_KEY` in `.env` |
   | <a id="the-reporters-account"></a>The reporter's account: `reporter@homelab.invalid`, role `readonly`, a generated password you never see | the hub, and `REPORT_BESZEL_*` in `.env` |
   | The hub's mail settings: the mailer at `mailer:2525`, no username or password, sent from `REPORT_FROM` | the hub |
   | Alert emails go to `REPORT_TO` | the hub |
   | The NAS's alerts in [`alerts.json`](alerts.json), exactly | the hub |
   | The `mac-studio` system at `MON_MAC_STUDIO_HOST`:45876, and its alerts; skipped if blank | the hub |
   | `tailscale serve --https 8443`, **last**: only once the hub is claimed | the NAS's tailnet node |
   | `DASH_MONITORING_URL` in `dashboard/.env`, if blank | written, not applied |

   Then it brings the whole stack up and prints `homelab status monitoring`.
   Run it again whenever you like. On a configured hub it changes nothing and
   says so.

   <a id="re-runs-need-no-password"></a>**Re-runs need no password.** When
   `hub/` already holds a hub, setup signs in as you the way your browser
   does: it sends `Tailscale-User-Login` to `127.0.0.1:8091` and gets your
   account's token back. That is the access the
   [trust boundary](#trust-boundary) already gives any process on the NAS, so
   no new secret is involved. The token reaches the container on stdin, like
   a password. Your account can do every step but four, which only the `/_/`
   superuser can: claim the hub, turn off the
   [new-login emails](#login-emails), repair a reporter whose
   `REPORT_BESZEL_*` no longer signs in, and read or write the hub's mail
   settings. A token run skips the mail settings. If it meets any of the other
   three, it stops before its first write and asks for your password. To
   check the hub's mail settings, or move a hub that still sends through
   Gmail onto the mailer, ask for the password prompt yourself:

   ```sh
   homelab setup monitoring --password
   ```

   If the header ever stops signing you in (see the Container Station note
   under [trust boundary](#trust-boundary)), setup says so and asks for your
   password instead.

   <a id="login-emails"></a>**New-login emails.** The hub (PocketBase) emails
   an account "Login from a new location" when it signs in by password from
   an address and user agent it has not used before. Every container setup
   or the report runs in is a new address, so this fired on setup runs: to
   the reporter's `reporter@homelab.invalid`, which bounced back to you, and
   to you for your own account. So:

   - Setup turns these emails off for the dashboard accounts (the `users`
     collection) and records `MON_HUB_LOGIN_ALERTS=off` in `.env`. The
     reporter's could only ever bounce. PocketBase's switch is per
     collection, so your dashboard account loses them too, but it never
     signs in by password: your browser uses your Tailscale login, which
     sends none.
   - Setup never signs in as your dashboard account by password. With your
     password it signs in as the `/_/` superuser and impersonates your
     account, which records no login; without it, it uses the token above.
   - The `/_/` superuser keeps its emails. A superuser sign-in from somewhere
     new is the one worth hearing about. Setup with `--password` is one,
     from a setup container, so expect at most one email per new container
     address.

   Until `MON_HUB_LOGIN_ALERTS` is `off`, a run with no password stops and
   asks for your password, because only the superuser can read the setting.
   After that, a run with no password trusts `.env` and says so. If you
   restore `hub/` from a backup, upgrade Beszel, or turn the emails back on
   in `/_/`, run setup once with `--password` so it checks the hub itself.

   **The order is the security.** Until the hub has an account, whoever opens
   its first-run page first becomes its admin. So the hub stays on loopback,
   reachable from nothing on the tailnet, until setup has claimed it over the
   compose network; Serve is the last step. A run interrupted at a prompt
   leaves an unclaimed hub that only the NAS itself can reach.

   No secret is written to `.env` or appears on a command line. Your password, or the token,
   reaches the reporter's container on stdin, and setup talks to the hub from
   there, over the compose network. Only the token is fetched through the
   identity header, on the NAS itself. Setup runs only from an image `homelab
   deploy` already pulled and verified, since that image is handed your
   superuser password or your account's token.

   `fs-probe/` must stay empty and must be on the data volume. It is what the
   "disk data" graph measures. If it is on the same filesystem as Docker's own
   data root, the agent drops it as a duplicate of the root disk. On this NAS,
   Container Station is on `CE_CACHEDEV2` and the data is on `CE_CACHEDEV4`, so
   it is not.

5. **Check the report**, then send one:

   ```sh
   docker compose -p monitoring run --rm --no-deps weekly-report -dry-run
   docker compose -p monitoring run --rm --no-deps weekly-report -dry-run -html -only kyles-nas > /tmp/weekly-report.html
   docker compose -p monitoring run --rm --no-deps weekly-report -once
   ```

   The first prints the plain-text part of every report, the second the HTML
   part to open in a browser. With the mac studio on the hub there are two
   reports, so `-html` takes one with `-only kyles-nas` or `-only mac-studio`.
   `-only` works with `-once` too: if one email fails to send, `-once` still
   tries the other, then names the failed one for a rerun with `-only`.

   On a fresh install the dry run says there are no two-hour samples yet. That
   is correct for the first two hours.

6. **Show the link on the dashboard:** `homelab restart dashboard`. Setup
   writes the setting but does not restart another stack, because the root
   shared contract forbids that as a side effect.

**By hand, last:**

7. **The dead-man's switches** (optional, recommended). Create two checks at
   [healthchecks.io](https://healthchecks.io) (free tier):

   | Check | Period | Grace | `.env` |
   |---|---|---|---|
   | Hub heartbeat | 5 min | 10 min | `MON_HEARTBEAT_URL` |
   | Weekly report | 7 days | 1 day | `REPORT_PING_URL` |

   Then run `homelab restart monitoring`. The first check emails you when the
   NAS goes quiet. The second emails you on Tuesday if any of Monday's
   reports did not go out. These stay manual because scripting them would mean keeping a
   Healthchecks.io API key here.

8. **QTS's hardware alerts.** *Notification Center > System Notification
   Rules*: email (or the Qmanager push app) for *Storage & Snapshots* (SMART,
   volume status, capacity) and *System* (temperature, fan), at Warning and
   Error.

### The alerts

[`alerts.json`](alerts.json) is the list, one per host, and setup makes the
hub match it exactly: an alert tuned in the UI and not in the file is removed on the next
run. Change a threshold with a commit, then re-run setup once the new image
is deployed.

The thresholds are the report's ACT lines, so an alert means "act" and the
weekly email covers the slower WATCH drift. `alerts_test.go` fails if the two
disagree, and if a name is not one Beszel knows; the hub accepts any name and
an unknown one would never fire. *Container Health* is the one alert with no
report line. It catches the `healthcheck:` blocks in the other stacks failing
(`vault-mcp`, the dashboard, and both agents — `vault-claude` and
`vault-research` turn unhealthy when `claude remote-control` keeps failing,
such as after the login expires), which the dashboard otherwise shows only
when you open it.

The mac studio has two: *Status* and *Disk*. No CPU or load alert, because on
a build server a busy hour is the job, and the weekly email judges the
average. No memory alert, because percent is not what says macOS is short.

The dashboard's link to this page goes one way. Beszel is an upstream image
with no setting for custom links in 0.21.0, and patching it is not worth a
fork. The weekly email links here; bookmark the dashboard.

## Operating it

```sh
homelab status monitoring             # containers, the Serve proxy, blank keys
homelab setup monitoring              # re-apply the repo's config; also the restore
homelab logs monitoring weekly-report # when the Monday email did not arrive
homelab deploy monitoring             # pulls all four images; verifies provenance of this repo's one
```

<a id="moving-to-the-mailer"></a>**Moving a stack set up before the
mailer.** Until 2026-12-05 the reporter and the hub each held a Gmail app
password. Once [the mailer](../mailer/README.md#setting-up) is up and
signed in:

1. In `.env`, set `REPORT_FROM` to the mailer's `MAILER_ACCOUNT`, and delete
   `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME` and `SMTP_PASSWORD`. Nothing
   reads them now, but `SMTP_PASSWORD` still works until you revoke it.
2. Deploy:

   ```sh
   homelab deploy monitoring
   ```

3. Point the hub's alert emails at the mailer. It needs your password: a run
   without it skips the mail settings, and the hub keeps sending through
   Gmail with its stored app password.

   ```sh
   homelab setup monitoring --password
   ```

4. Revoke both app passwords: Google Account -> Security -> App passwords.
   Until then each still opens the whole mailbox.
5. Check that `old mail keys` is gone:

   ```sh
   homelab status monitoring
   ```

**Upgrading Beszel is a compose-file change**, because its images are pinned
by tag and digest. Move the hub and the agent together: they speak a protocol
to each other, and upstream versions them as a pair. Read the
[changelog](https://github.com/henrygd/beszel/releases) first, for three
reasons:

- the stats JSON keys `beszel.go` decodes are Beszel's internal format, so a
  rename shows up as a report full of zeros rather than as an error (0.21.1
  already deprecates the GB memory fields in favour of byte arrays);
- the socket proxy's allowlist is exactly the calls the agent makes at the
  pinned version, so a new call shows up as a missing graph, with the refusal
  in `homelab logs monitoring docker-proxy`;
- `setup.go` uses Beszel's first-run, alert and settings endpoints, and
  `alerts_test.go` holds its list of alert names;
- the mac studio's agent is pinned in
  [`mac/beszel/release.nix`](../mac/beszel/release.nix), and `check-mac`
  fails until it matches the hub's tag. Bump both in one PR, deploy the
  hub, then apply on the mac studio. It is built from source with two CPU
  patches: the new tag needs `release.nix`'s two hashes, and
  [`mac/beszel/package.nix`](../mac/beszel/package.nix) says when each
  patch goes (0.21.1 and later already carry the first).

The e2e workflow runs setup and the trust-boundary checks against whatever the
compose file pins, so a PR that bumps the digests tests the upgrade before it
merges. Dependabot opens that PR when Beszel releases, with the hub and the
agent in one; it stays red until `mac/beszel/release.nix` is moved in it too.
`bash monitoring/scripts/e2e.sh` runs the same thing on any Docker host.

```sh
docker buildx imagetools inspect henrygd/beszel:<version>
docker buildx imagetools inspect henrygd/beszel-agent:<version>
```

## What it cannot do

- **Alert on itself being off.** That is what the Healthchecks.io heartbeat is
  for, and why it is not on the NAS.
- **SMART.** The agent runs unprivileged, so the panel by that name shows the
  RAID arrays, not the disks. QTS watches the disks, and QTS's system arrays.
- **Show memory against each container's limit.** The proxy refuses `inspect`,
  which is where limits live. The container table shows usage only, so compare
  it against the `mem_limit` lines in each stack's compose file.
- **Keep its history.** The hub's database under `MON_DATA_HOST_PATH/hub`
  holds 30 days of samples, and it is not in the off-site backup. Everything
  else in it is reproducible: lose the directory and `homelab setup
  monitoring` restores the account, system, reporter, mail settings and
  alerts, and gives the agent the new hub's key. It needs one thing from
  you: your Beszel password. CI runs this restore on every change: it empties
  the hub directory, reruns setup, and checks that the key is replaced, the
  agent reconnects and the reporter's new password works. A restored hub has
  a new key, so the mac studio needs it too: replace the key line in
  `mac/keys/beszel-hub.pub` with the new `MON_HUB_KEY` (replace, not add, so
  the lost hub's key stops working), commit, and apply on the mac studio.
  Until then its Status alert fires.
- **Catch up on a missed Monday.** If the reporter is down at the scheduled
  minute (a reboot, a redeploy at 08:00), that week is skipped, not sent late.
  Nothing records the last run, so catching up on start could double-send
  after any restart. `REPORT_PING_URL` is what turns a skipped week into an
  alert.
- **Show host network traffic.** The agent is not in the host's network namespace,
  by design ([why](#trust-boundary)). Per-container traffic still shows.
