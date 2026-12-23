# Decisions

Why the system is shaped the way it is, what was rejected, and the traps found
building it. Read this before re-opening a settled question.

- **What it is** — [`ARCHITECTURE.md`](ARCHITECTURE.md)
- **Operating it** — [`README.md`](README.md)

Assessment 2026-08-05. Built and verified 2026-08-08. This file supersedes
`INITIAL_PLAN.md`, which is in git history if the original planning form is ever
wanted.

---

## The constraint that drove everything

| Constraint | Consequence |
|---|---|
| iOS cannot run Claude Code — no arbitrary long-lived processes | The phone is a **control surface**, never a host |
| No spare Mac; a laptop that sleeps is not always-on | Rules out the MacBook as a permanent host |
| Claude Desktop and the Claude app route remote MCP traffic through Anthropic's cloud | Any MCP server they consume must be **publicly reachable**. Claude Code connects directly and does not. |

That third row decided the architecture. Remote Control dials *out*, so it needs
no public endpoint; the MCP route would have needed one.

**Amended 2026-08-09.** A fourth constraint appeared that the assessment did not
anticipate: **voice mode cannot drive Remote Control**, and voice is the reason
to want the vault reachable while driving or walking. Voice mode *can* call
custom connectors — verified against a public authless server before any of this
was built — so the MCP route was adopted as an addition rather than a
replacement, and its public endpoint was accepted as a scoped exception rather
than a reversal. [`../vault-mcp/README.md`](../vault-mcp/README.md#trust-boundary)
is where that exception is argued.

---

## Options assessed

| Option | Verdict | Why |
|---|---|---|
| **Claude Code Remote Control, agent on NAS** | **CHOSEN** | A real Claude Code session rooted in the vault, reachable from the phone. No inbound ports, no tunnel. Uses hardware already owned. |
| Obsidian plugin as thin client + self-hosted relay | **Deferred — first alternative** | See below. Works on iOS, needs no public endpoint, exists off the shelf. Costs Claude Code semantics. |
| Remote MCP server + Claude app | **Adopted alongside, 2026-08-09** | Needs a publicly reachable HTTPS endpoint. Loses grep, file tools, `CLAUDE.md`, skills — but only *as a replacement*. Built as a **second surface** for voice mode, which cannot drive Remote Control; `vault-claude` keeps all of the above. See [`../vault-mcp/`](../vault-mcp/). |
| SSH from an iOS terminal | Viable | Simpler, no research-preview dependency. Worse ergonomics. |
| Claude Code on the web | Rejected | Requires GitHub for clone/push; unit of work is a branch + PR, wrong for notes. |
| Claude Dispatch / Cowork | Rejected | Pairs the mobile app with the **desktop** app, which must stay awake. The "no spare Mac" constraint again. |
| Local stdio Obsidian MCP servers | Rejected | Only work when the client is on the same machine. Useless for the phone. |
| Git-as-sync, replacing Obsidian Sync | Rejected | Commit discipline, poor iOS ergonomics, prose merge conflicts. Git is an undo log here, not transport. |
| Keep the MacBook awake | Rejected as permanent | Fine for a trial. Fails the moment the laptop leaves the desk. |
| Cheap VPS instead of the NAS | Closed | NAS has 16 GB / ~11.7 GB free. The real cost of a VPS is a full replica of personal notes on someone else's hardware. |

**Also set aside:** Ignis (solves *human* remote access, not agent access);
self-hosted LiveSync + CouchDB (cannot interoperate with official Sync);
SilverBullet / Basic Memory / Khoj (different substrates entirely).

### The Obsidian plugin route — the documented alternative

**Embedding Claude Code in an iOS plugin is impossible.** On desktop Obsidian is
Electron and plugins get Node APIs; **on iOS it is a WebView app** — no Node
runtime, no process spawning. Both existing plugins confirm it: `claude-code-ide`
is desktop-only and read-only; `Claudian` is desktop-only and needs a provider
CLI locally.

**The thin-client split does work**, and removes the constraint that killed MCP:
a plugin's HTTP requests originate *on the device*, so with Tailscale on the
phone it reaches the NAS directly — no public endpoint. `Vault Companion for
Claude` already implements this, with either a direct API key (per-token
billing) or a self-hosted Agent SDK relay (existing subscription).

**Cost of switching:** Claude Code semantics — Bash, skills, subagents, and the
`SessionStart`/`Stop` hooks the whole snapshot design rests on. Commit bracketing
would move into the relay.

**What survives:** snapshots, backups, compose scaffolding, CI and the secrets
boundary are all independent of what talks to the vault. Swap `vault-claude` for
`vault-relay` and move the commit calls.

**Cheapest evaluation:** install the plugin with the API-key backend. Five
minutes, no infrastructure — and it answers the ergonomics question directly.

---

## Runtime: Node, not bun or Go

The image is `node:22-bookworm-slim`. **Not a language preference** —
`@anthropic-ai/claude-code` and `obsidian-headless` are both npm packages tested
against Node, and neither has a build for another toolchain. The runtime is a
property of the dependencies.

**bun — evaluated, rejected.** It would be a substitute runtime for packages that
do not support it, in an image containing no JavaScript application for bun's
strengths to act on. Four concrete costs against zero benefit:

1. **AVX2.** The NAS is a Celeron J4125 (Goldmont Plus). Verified on the box:
   `grep -o avx2 /proc/cpuinfo` returns nothing. The standard bun x64 build dies
   with `Illegal instruction`; it needs the `-baseline` build. Node has no such
   requirement.
2. **Silent CI mis-detection.** `bun.sh/install` picks its build by probing the
   CPU it runs on. A GitHub runner *has* AVX2, so the image builds green and
   crashes on first run on the NAS. Build-time detection asks the wrong machine.
3. **`$HOME` shadowing.** `bun install -g` targets `~/.bun/bin` — exactly the
   failure the curl installer was rejected for.
4. **No `node` for shebangs.** npm CLIs ship `#!/usr/bin/env node` and bun does
   not rewrite it.

Trap 4 turned out to be real, not hypothetical: **`ob`'s shebang is
`#!/usr/bin/env node`**. A bun-based image without Node would have failed at
first `ob` invocation, after a green build.

**Go — considered for the glue scripts, rejected.** Both bugs found in early
testing were silent bash failures, a class Go eliminates. But the scripts are
50–150 lines whose job is running `git` and checking exit codes; in Go you shell
out via `exec.Command` anyway, inheriting the error handling without escaping the
subprocess model. The proportionate fix was **`shellcheck` in CI** plus
`set -euo pipefail` as a standing convention.

Go *would* be right for building something new — an atomic-write MCP server, or
custom vault tooling. Static binary, trivial cross-compile, no runtime in the
image.

**That last paragraph came true twice.** `vault-mcp` is that server, and since
2026-08-30 its binary also ships *inside this image*, as the agent's move tool
(see [Giving the agent a move](#giving-the-agent-a-move)). The decision above is
unchanged — the image is still Node because `claude` and `ob` are npm packages,
and the glue scripts are still bash — but "the agent image contains no Go" is no
longer true, and the build now has a Go stage. The binary is static, so the
runtime image gained a file and no toolchain.

---

## Image and packaging

- **npm install, not the curl installer.** The curl installer writes to
  `$HOME/.local/bin`, and `$HOME` is a volume at runtime, so the mount would
  shadow the install. npm's global prefix is `/usr/local`, which survives.
- **Pin everything.** Base image by digest, exact versions for
  `@anthropic-ai/claude-code`, `obsidian-headless` and supercronic (the last by
  sha256 via `ADD --checksum`, so a tampered download fails the build). This
  image runs an agent with unattended write access to every note you own; a
  floating install means an unreviewed binary reaches your vault on the next
  rebuild.
- **Pin the tooling too, not just the runtime.** CI once installed Ubuntu's
  packaged `shellcheck` while local testing used a container image. The versions
  disagreed about which code to emit for trap-invoked functions, so a push failed
  on scripts that passed locally. Both now run the identical pinned container.
- **Assert in the build, not at first run.** `claude --version`, `command -v ob`,
  `supercronic -test`, `vault-mcp -version`. A failing `RUN` is much cheaper to
  debug than a container that starts and silently does nothing — and an MCP
  server that fails to launch is quieter still: a line in a log nobody reads,
  and an agent that just has no move tool.

---

## Identity: 1002, not 1000

`id kylejs` → `uid=1002 gid=100(everyone)`, and the image is built with those.

**The conventional-looking 1000 was a latent hole.** `getent passwd 1000` returns
nothing on this NAS, so 1000 is the *next* uid QNAP hands out — a new account
would silently inherit ownership of `home-sync` and `home-agent`, and `0700`
protects against everyone except the owner. It would have worked perfectly until
the day someone created an account.

`gid 100` is `everyone`, which every QNAP account belongs to, so group bits grant
nothing. The owner uid is the entire access-control story.

---

## Backups: bundles, and why only one

**Bundles, not a file-sync of the live repo.** A live repo is files under
mutation; a sync client will eventually capture a torn state and produce a clone
that fails `fsck`, silently, discovered only when you need it. A bundle is one
file, written atomically, verified before publishing, restored with a plain
`git clone`.

**One bundle, replaced in place — corrected 2026-08-08 after building the wrong
thing.** A grandfather-father-son scheme was implemented first, with
hourly/daily/weekly/monthly tiers and 47 retained copies. That is the right shape
for backups that each capture **one** point in time. A bundle captures **every**
point in time, so one current file already does the job, and 47 copies at 112 MB
were ~5.3 GB of storage and 2.7 GB/day of upload buying essentially nothing.

Worth being precise about the cause: this is *not* a git dedup failure. Git dedups
within a repository, and `git bundle --all` emits a self-contained pack — so 47
bundles are 47 unrelated files as far as Drive is concerned.

**Retention still exists, for a different reason than it appears.** Not to read
old notes — any single bundle does that — but because a corrupted, ransomwared or
history-rewritten repo is faithfully bundled straight over the top of the only
good copy. It is sized by *how long until you would notice*: first bundle of each
hour (keep 18), of each day (keep 7), of each month (keep 3).

**An hourly tier, added 2026-08-12.** `daily/` keeps the *first* bundle of the
day, so the newest copy predating a corruption is one from just after midnight —
recovery discards everything written since. `hourly/` bounds that loss without
changing what any single bundle can already do.

Kept at **18**: a waking day. The window is chosen so that damage introduced and
noticed on the same day is recoverable to the hour, which is the realistic case —
you spot something wrong in the evening about a note edited that morning. Beyond
a day the tier stops earning its keep, because one bundle already contains every
point in time and `daily/` covers the slower cases.

The cost is accepted, not overlooked. Attachments are in git, so a copy is
~112 MB and 18 of them is ~2 GB, taking the whole set to 29 files and ~3.2 GB —
against the 47 files and ~5.3 GB this section removed on 2026-08-08. The earlier
decision stands where it was aimed: at *deep* retention across four tiers as a
substitute for history. This is a single shallow tier bounding work-loss, sized
to a day rather than open-ended, and `weekly/` is still gone.

Because runs with an unmoved `HEAD` write nothing, `hourly/` holds the last 18
hours that *changed*. On a quiet vault that reaches back much further than 18
hours of clock time, which is the behaviour you want from a noticing window —
and it means the tier costs nothing while the vault is idle.

`BACKUP_KEEP_HOURLY` is the dial; `0` disables the tier without writing to it.

**Skip when `HEAD` has not moved.** `snapshot.sh` only commits when the vault is
dirty, so most hourly runs would otherwise write a byte-identical 112 MB file and
re-upload it.

**Attachments are in git**, chosen deliberately: 112 MB of the 119 MB vault.
Markdown-only bundles would be ~7 MB. Note this is hard to reverse — git keeps
every version of every blob permanently and the repo cannot be shrunk without
rewriting history and re-issuing every bundle.

**The HBS job must be `Mirror`, and that is a trade — corrected 2026-08-12.**
The job had been `Copy`, which never deletes at the destination. Every retention
number in this section therefore described the NAS only: `prune_dir` removed
bundles locally while Drive kept all of them, growing without bound. It stayed
invisible because the NAS side looked exactly right. Caught by a `weekly/` folder
still on Drive four days after the tier was removed and the local directory
deleted, alongside a stray `.vault-….bundle.tmp.lock` from the bug `b6463e1`
fixed — neither of which anything would ever have cleaned up.

The gap that allowed it was documentary: the setup step said where to point HBS
and when to schedule it, and nothing about how to configure it, so there was no
stated expectation for Drive's contents to be measured against.

`Mirror` bounds Drive at the NAS footprint, and the cost is that it propagates
destruction rather than only deletion. An emptied `BACKUP_DIR` on a still-running
NAS — failed volume remount, broken share path, mistaken `rm` — is mirrored
faithfully, taking every stamped copy with it. That is precisely the scenario the
tiers exist for, so the protection they offer now stops at anything that can
empty the source directory. Drive's 30-day trash is what remains. Accepted
because unbounded silent growth is the worse failure, but it is a real reduction
in what the off-site copy guarantees.

---

## Costs

> As understood at assessment. Approximate, USD.

| Item | Cost | Notes |
|---|---|---|
| **Claude subscription** | $20/mo (Pro) → $100/mo (Max 5×) | **Dominant cost**, and paid regardless of where the agent runs |
| **Obsidian Sync** | ~$4–5/mo | Hard requirement: `obsidian-headless` does not work without it |
| QNAP electricity (marginal) | ~$0–1/mo | Already always-on |
| Tailscale / GitHub + GHCR / Google Drive / age | $0 | Free tiers ample |
| **Marginal cost of this project** | **≈ $0–5/mo** | |

**Almost none of the cost is infrastructure.** Paying for Sync is the right call:
self-hosted LiveSync saves ~$50/year and costs you a CouchDB to operate and back
up — a bad trade for a system whose value proposition is reliability.

**Cost risk to watch:** before scheduling any recurring headless `claude -p` job,
run one and check the usage dashboard. There were reports mid-2026 of print-mode
runs billing against separate Agent SDK credit rather than a subscription.

---

## Networking

UniFi is a bystander. Its entire relevant surface — port forwarding, WAN rules,
hairpin NAT, dynamic DNS — is machinery for accepting inbound connections *from
the internet*, and nothing here needs one: `vault-mcp` is reachable from outside
over a Tailscale Funnel, which dials out rather than being forwarded to.
`gmail-mcp` (2026-10-29) is published the same way, as its own node.
Tailscale is otherwise only for *your own* admin access.

**Amended 2026-08-29:** "never accepts an inbound connection" was already only
true of the WAN, and is now not true of the LAN either. The
[`dashboard`](../dashboard/) stack listens on a host port so a phone browser can
reach it, on the LAN and — via the host's own tailnet node — on the tailnet. The
conclusion above survives, because none of that involves the gateway; the
sentence needed narrowing, not reversing.

**Keep the QNAP as its own tailnet node.** UniFi OS can advertise the LAN as a
subnet route; do not put the QNAP behind it. Tailscale ACLs can target a real
node, but behind a subnet router the QNAP is just an IP in a CIDR.

This argument used to lean on Tailscale SSH as well — *"it only works to a real
node, and that is the deploy path"*. Tailscale SSH was [considered and
rejected](#tailscale-ssh-considered-and-rejected), so that clause is gone and
**the conclusion now rests on ACL targeting alone.** That is a thinner argument
than it was, and worth saying so rather than leaving the extra reasons implied.
It is still the right call — a node you can name in a policy beats an address in
a CIDR — but do not reach for VLAN isolation to shore it up: item 3 below is that
Tailscale bypasses VLAN semantics whether or not a subnet router is involved.

**Done 2026-08-12.** This section had described the
above as settled for months while Tailscale was never installed on the host at
all — the only node in the system was the `vault-mcp` Funnel sidecar, which is
container-scoped and gives the host nothing. That gap was caught earlier the
same day and recorded here as *"never actually done"*; the QNAP was then
genuinely added to the tailnet a few hours later, which is what this replaces.
The lesson outlives both notes: **this file describes intent, so verify against
the host before trusting a networking claim in it.**

The QNAP is now a real tailnet node (`kyles-nas`), running the current Tailscale
client. **The deploy path is SSH over the tailnet, authenticated by key through
the 1Password agent** — not Tailscale SSH, which is rejected below.

### Tagging: rejected, and the expiry hazard it was hiding

The node stays **untagged and user-owned**, so ACLs cannot target it by tag. Do
not write anything that assumes ACL-governed access to it.

Tagging was assessed on its merits rather than waved away, and it does buy real
things. Tailscale's own docs: *"the tagged device's key expiry is disabled by
default"*, and *"applying a tag to a device removes any user-based
authentication"* — a node owned by the tailnet rather than by a person, which is
exactly the isolation argument `vault-mcp`'s compose file makes for the Funnel
sidecar. It also gives a stable ACL handle that survives a rebuild.

None of it lands here:

| Benefit | Why not |
|---|---|
| Key expiry disabled | The per-node **Disable key expiry** toggle does this alone, with no re-auth |
| ACL targeting | Tailscale SSH was the thing that wanted it, and it is rejected above |
| Stable handle across rebuilds | Only matters under a deny-by-default ACL, which this tailnet does not have |
| `autoApprovers` | Accepts users as well as tags, and only matters if this node advertises routes |

Against that, tagging costs a **re-authentication of the one node you cannot
re-authenticate remotely**, and removing the user association takes user-scoped
features with it — Taildrop among them, so test before committing if you use it.

**The real finding was underneath the question.** Untagged nodes keep key expiry,
and `kyles-nas` was set to expire **2027-02-08, 179 days out**. On expiry the
node drops off the tailnet and recovering it means running `tailscale up` on the
box — which needs the access that just expired. Expiry is harmless on the Mac and
the phone, where re-auth is a browser tab. It is a scheduled lockout on the one
node you would need access to fix. `vault-mcp` never had this problem, and not
by design: it is tagged, so expiry was off as a side effect.

So the resolution is **disable key expiry on `kyles-nas`, do not tag it** — the
cheap fix for the hazard that mattered, and none of the risk of the one that did
not. Done and confirmed 2026-08-12: `KeyExpiry` on that node reads `never`.

**That is console state, which this file cannot enforce** — a later change there
would silently make this paragraph false, which is the exact failure this
section keeps finding. Check it rather than trusting the text:

```sh
tailscale status --json | \
  python3 -c "import json,sys; d=json.load(sys.stdin); \
  print({v['HostName']: v.get('KeyExpiry','never') for v in d['Peer'].values()})"
```

**Revisit tagging if** the NAS becomes an exit node or subnet router, or a
deny-by-default ACL gets written. Both are real triggers, and both are jobs done
standing at the NAS anyway — which is precisely when the re-auth stops being a
risk. Declare `tagOwners` before re-authenticating, or the tag locks you out of
the node you are holding.

### Tailscale SSH: considered and rejected

Rejected 2026-08-12, having been assumed for months. The question that settled
it: what does it actually buy *here*?

- **It does not reduce attack surface, it adds to it.** QNAP's `sshd` has to keep
  running regardless, because the LAN is the fallback path when Tailscale is
  down. Enabling Tailscale SSH means two SSH servers on one host, not one.
- **Revocation is the real benefit, and it is worth little at this scale.**
  Cutting access from the admin console instead of editing `authorized_keys`
  matters when there are many users or many keys. There is one of each, held in
  1Password.
- **It breaks the client config that makes `ssh nas` work everywhere.** That
  alias pins the tailnet path and the LAN path to a single `known_hosts` entry
  via `HostKeyAlias`, on the grounds that they are one machine with one host key.
  Tailscale SSH ends that: `tailscaled` answers port 22 on the tailnet interface
  with its *own* host key while OpenSSH answers on the LAN, so one alias would
  present two keys and warn on every path switch.
- **It drags in tagging.** The governed-access story only pays off with
  tag-based ACLs, and tagging is the one item here with genuine lockout risk.

What it does *not* cost is the alias itself — `ssh nas` would keep working, since
the connection is intercepted by `tailscaled` rather than redirected to a
different name. That was the initial objection and it was wrong; the real cost is
the host key split above.

**Revisit if** a second person or a second admin device ever needs access, or if
session recording becomes a requirement. Both are the conditions under which
console-side revocation stops being ceremony.

Three things that could bite:

1. **Threat Management in Detect-and-Block** occasionally interferes with
   sustained UDP flows. If `tailscale status` shows `relay` rather than `direct`,
   disable it as a test — **but rule out the address family first**, because for
   this network that is not a hypothetical. Measured 2026-08-12: the NAS has
   IPv4 and **no** IPv6; a client on an IPv6-only carrier network (Three 5G,
   NAT64) had IPv6 and **no** IPv4. Zero overlap, so a direct connection was not
   blocked, it was impossible, and every path showed `relay "lhr"` at ~123 ms.

   Generalised: **while home has no IPv6, any IPv6-only client will relay, always,
   and no UniFi setting can change it.** Only suspect Threat Management when you
   see relay from a client that shares an address family with the NAS.
2. **Direct vs relayed** — Tailscale wants UDP 41641 outbound; relay over 443
   works but adds latency.
3. **VLAN semantics get bypassed** — if the QNAP sits on an isolated VLAN,
   Tailscale routes around that entirely.

### IPv6 at home: considered and rejected

The obvious response to item 1 is "so give home IPv6". Rejected 2026-08-12.

**Current state, measured.** IPv6 is switched off on the NAS itself in QTS:
`disable_ipv6` is `1`, `eth0` holds a link-local `fe80::` address and nothing
else, and there is no IPv6 default route. Whether UniFi or the ISP offer IPv6 is
therefore **unknown** — the NAS would not process a router advertisement even if
one arrived. Enabling IPv6 in *Network & Virtual Switch* and re-checking for a
global address is the cheap way to find out, and is the first step if this is
ever revisited.

Three reasons not to:

1. **It is not a NAS setting.** IPv6 arrives by router advertisement, so once
   UniFi advertises a prefix *every* device on the LAN gets a globally routable
   address. There is no enabling it for one host.
2. **It changes the exposure model of the whole network.** The claim at the top
   of this section — UniFi is a bystander, nothing accepts inbound — currently
   rests on NAT: hosts here are not addressable from the internet at all. Under
   IPv6 they are addressable and default-deny firewall rules are the only thing
   in the way. That default is correct out of the box, and it is still a
   different posture for the machine holding every note you own.
3. **Almost nothing here would benefit.** Remote Control dials *out* through
   Anthropic's cloud and the voice connector arrives over Funnel; neither uses
   the Tailscale peer link. The only traffic that would go direct instead of
   relayed is your own admin SSH. The observed cost of relaying was ~100 ms of
   latency, once, at a place stayed at rarely.

Relaying is the system behaving correctly: it degraded to a slower path across a
network where Teleport could not connect at all, which is the argument for
Tailscale made below.

**Revisit if** the home ISP moves to IPv6-only — at which point this stops being
optional — or if a network used *regularly* turns out to be IPv6-only. Treat it
as a network project with the UniFi firewall reviewed deliberately, not as a fix
for a relay.

**Do not swap Tailscale for UniFi Teleport** — no ephemeral auth keys, no
per-device ACLs, no SSH. Run it alongside if you like.

There is now a harder reason than preference. **Observed 2026-08-12** on an
IPv6-only carrier network (Three 5G, NAT64, no IPv4 path whatsoever): Teleport
could not connect, while web browsing was completely unaffected and Tailscale
reached `kyles-nas` without trouble.

The explanation — inferred from Teleport being WireGuard to the gateway's WAN
address, not verified at packet level — is that the endpoint is a **raw IPv4
literal**. A literal address never passes through DNS64, so nothing synthesises
an IPv6 form and NAT64 has nothing to translate; browsing works precisely
because it resolves *hostnames*, which do get synthesised into `64:ff9b::/96`.
No gateway configuration can fix that from the client side. Whatever the exact
mechanism, the operational rule holds: **anything that must work from an
arbitrary network cannot depend on an IPv4 literal.**

The same asymmetry explains a support-call symptom worth recognising: WiFiman and
iStat Menus both reported "no internet" on that network while everything actually
worked, because their reachability checks ping IPv4 literals. The check was
measuring the one thing the network genuinely lacked.

---

## Traps found while building

**Five bugs, all silent.** Do not reintroduce:

1. `[ cond ] && cmd` under `set -e` aborts the script when the condition is
   false — killing the run before pruning.
2. `set -o pipefail` plus `ls` over an empty glob returns 2 and takes the script
   down; rotation appeared to work while never running.
3. `git init --bare <path>` refuses to run while `GIT_WORK_TREE` is exported. The
   init must happen in a subshell with both unset.
4. `backup.sh` exited **0 on a corrupted repo**, reporting success while
   producing nothing — a scheduled job would have looked healthy forever. The fix
   must inspect the filesystem for refs, not ask git: a damaged `HEAD` makes git
   treat the directory as not-a-repository, so `git show-ref` fails identically
   to the legitimate fresh-repo case. **git cannot diagnose its own corruption.**
5. Unpinned `shellcheck` in CI vs a pinned container locally — see *Image and
   packaging*.

**Three findings only a live run could surface:**

1. **`claude setup-token` cannot establish Remote Control sessions.** It was
   documented as an equal alternative to the interactive login and would have
   silently cost the architecture. Use `claude` → `/login`; in a container the
   browser callback fails and you paste a code back, which is a documented path.
2. **`ob` reports the container hostname to Obsidian Sync as the device name**,
   and Docker defaults it to the container ID — so every recreate registered a
   new phantom device. Hostnames now pinned in compose.
3. **Remote Control pairing survives a container recreate and a NAS reboot.** The
   design assumed re-pairing after every deploy; it is not needed. This also
   weakens the original case for manual deployment, which was that a deploy would
   silently drop the phone's session. What remains is only that a deploy can
   interrupt a run in progress. The flip side: the durability that makes deploys
   painless would also make a leaked pairing URL persistent.

**Verification notes worth keeping:**

- `/permissions` is an interactive CLI panel and is **not reachable from a Remote
  Control session**. Do not start a second `claude` in the container to inspect
  it — that is two instances against one credentials volume. Verify
  **behaviourally** instead: it tests what the agent can actually do rather than
  what the config claims.
- Permission-rule syntax: the docs demonstrate only `./relative` and `~/home`
  forms, and do not say whether an unrecognised rule is rejected or **silently
  ignored**. Both forms are listed for the home directory as belt and braces. The
  `./**/AGENTS.md` form was confirmed working by behavioural test.
- QNAP volume names are not predictable — `CACHEDEV1_DATA` is the common default
  and was *not* correct here. Find yours with `ls -d /share/*/`.
- HBS can only select **shared folders**, not arbitrary directories — but a
  shared folder can be pointed at an *existing* path, so exposing `backups/`
  needed no data movement.

---

## Deferred: skills authored in Obsidian

Goal: write a Claude Code skill on the phone in Obsidian and have the NAS agent
pick it up, with no deploy step.

**Obsidian Sync cannot carry `.claude/`, and no toggle changes that** — it
handles `.obsidian` only. Verified: `.claude/settings.json` sat on the NAS for
hours without appearing on the Mac. So skills cannot simply live where Claude
Code looks for them. Proposed shape:

```
<vault>/Extras/Claude Skills/<name>/SKILL.md      ordinary notes — sync normally
<vault>/.claude/skills -> ../Extras/Claude Skills  symlink, created once per host
```

`SKILL.md` is markdown with YAML frontmatter, exactly what Sync and Obsidian
handle natively. The symlink sits in the unsynced `.claude/`, so `preflight.sh`
would create and verify it — once per host, never touched as skills change.

**The trade-off is why this is a decision, not a task.** Skills are instructions
the agent follows, and `./.claude/**` is write-denied precisely so an injected
note cannot rewrite the agent's own instructions. An ordinary vault folder
reopens that: a hostile clipping could have the agent author a skill, inherited
by every later session. Mitigation is to deny the agent writes there:

```json
"Edit(./Extras/Claude Skills/**)"
```

One rule, not two, and `Edit` rather than `Write` — see
[the snapshots deny](#the-snapshots-deny-that-was-not-one) for why a
`Write(path)` rule here would have been decoration. A `Read` deny would also
block writes, but it is the wrong tool: the agent must be able to *read* a
skill to follow it.

Skills then flow *in* from a human over Sync while the agent may read and use but
never author them. **That asymmetry is the whole reason the approach is safe.**

**Settle first:** does the existing `Read(./.claude/**)` deny interfere with
skill *loading*? Loading is believed to happen in the harness rather than the
permission layer, but this is untested — and if wrong, the deny silently disables
every skill written. One throwaway skill emitting something identifiable,
requested from the phone, answers it.

**Smaller caveats:** Sync carries markdown plus `image, audio, pdf, video`, so a
skill bundling `.sh`/`.py`/`.json` will not fully arrive — acceptable since
`Bash` is denied and NAS skills are instructional. Skill files also appear in
Obsidian search and the graph as ordinary notes.

---

## The snapshots deny that was not one

Added 2026-08-30, correcting the syntax note recorded on 2026-08-08. This is a
reversal of a *belief*, not of a choice: the intent was always to deny these
paths, and for three weeks the rules that expressed it did nothing.

The 2026-08-08 note in `vault-claude-settings.json` said the docs demonstrated
only the `./relative` and `~/home` forms, that a rule like `Read(/home/app/**)`
was undocumented, and that it might be rejected or silently ignored. It hedged by
listing both forms for the home directory, reasoning that "a redundant rule costs
nothing, a silently-dropped one costs the token."

[The permissions
reference](https://code.claude.com/docs/en/permissions) now documents four forms,
and the hedge turns out to have been load-bearing:

| Form | Resolves to |
|---|---|
| `//path` | `/path` — absolute, from the filesystem root |
| `~/path` | from the home directory |
| `/path` | **relative to the settings source** — for this file, `<vault>/path` |
| `path`, `./path` | relative to the current directory |

The single leading slash is not an absolute path. `Read(/snapshots/**)` never
denied `/snapshots`; it denied `/vault/snapshots`, which does not exist. The same
was true of `/home/app/**` — and *that* one was saved by the redundant `~/**`
rule the note added for the wrong reason. The snapshot rules had no such twin, so
they protected nothing while every check still passed. Precisely the failure mode
[Invariants](ARCHITECTURE.md#invariants) exists to catalogue, in the file that
catalogues it.

**Why it mattered even with no egress.** `/snapshots` is a git repo of the whole
vault, so its `.git` holds every past version of every note — including notes
since deleted, and, when `MCP_EXCLUDE` grows, folders deliberately hidden from
the other surface. Reading it was never a breach on its own: `vault-claude` has
no way to send anything out, which is the entire design. What it was is a
*staged* one. Any future decision to give a vault-reading surface web access
would have silently inherited a readable archive of everything the vault has ever
contained, and nothing in the rules would have flagged it.

**What changed.** Every rule meaning a real absolute path is now spelled `//`.
The home directory keeps both `//home/app/**` and `~/**`, now on purpose: they
are two different claims — the mount, and wherever `$HOME` actually points — and
either could drift without the other.

**`Write(path)` rules went with them.** The same reference states that file
permissions are checked against `Edit(path)` and `Read(path)` rules *only*; a
path rule written for `Write` is accepted, never consulted, and warned about at
startup. Ten of them were in the deny list. Nothing is lost by removing them,
because a `Read` deny already blocks Edit and Write on the same path, including
creating a new file there. `AGENTS.md` and `CLAUDE.md` are the exception, and the
reason is the one that has always applied: they must stay readable, so they carry
no `Read` deny for a write block to come from, and their explicit `Edit` denies
are doing the work. `Edit` also covers `NotebookEdit`, which a `Read` deny does
not.

**The lesson worth keeping.** The hedge was right to exist and wrong in its
reasoning, and it protected the wrong path by luck. A permission rule that is
silently inert is indistinguishable from one that works, from inside the box.
Confirm the rules loaded with `/permissions` in a live session; do not infer it
from the absence of a complaint.

---

## Two surfaces, two different mitigations

Added 2026-08-11, after noticing that the deny list and the MCP server look like
they contradict each other and finding that they do not — but that the gap next
to them is real.

Denying `WebFetch`/`WebSearch` in `vault-claude` closes an **outbound** channel.
`vault-mcp` opens **inbound** reachability, and serves no tool that fetches
anything. Different directions, different threats, no contradiction.

The real problem is one layer down: **a deny list is a property of the client,
not of the vault**, and the entire point of `vault-mcp` is to hand the vault to a
client this repo does not administer. In a claude.ai conversation the vault
connector sits alongside web search, web fetch and every other connector on the
account — so the injection-to-exfiltration path the deny list was written to
break is reassembled there, out of reach.

Nothing on this side can revoke claude.ai's tools. What it can do is decide what
that conversation is allowed to see, which is `MCP_EXCLUDE`: the folders where
material the user did not write arrives are invisible to the voice surface. Each
surface then breaks a different leg of the same three-part risk — `vault-claude`
has the untrusted content but no egress, `vault-mcp` has the egress but not the
content. Argued in full at
[`../vault-mcp/README.md`](../vault-mcp/README.md#what-voice-cannot-see).

Deliberately **not** mirrored into `vault-claude-settings.json`. The agent needs
to read the Inbox — triaging it is most of what a notes agent is for — and it is
the surface that cannot leak. Every *other* denial in `vault.go` must stay in
lockstep with that file; this one must not, and the invariant tables say so on
both sides.

> **Superseded in part, 2026-08-31.** There are now three surfaces, not two.
> Everything above still holds — `vault-claude` still denies the web tools, and
> `MCP_EXCLUDE` still narrows what voice can see. What this entry got wrong was
> treating "no web tools anywhere near the vault" as the end of the argument
> rather than one surface's share of it. A third agent, `vault-research`, has
> the web tools and no vault, breaking the *first* leg where these two break the
> second and third. See [A third surface for
> research](#a-third-surface-for-research).

---

## A third surface for research

Added 2026-08-31. This **reverses** the absolute stated on 2026-08-11 under
[Two surfaces, two different mitigations](#two-surfaces-two-different-mitigations),
which said the web tools were denied and left it there. They still are, on
`vault-claude`. What changed is that a third agent now has them.

### What forced it

The vault agent cannot research. That was the intended trade, and it held until
the task was "collect fly patterns and save pictures of the flies", where it
fails twice over.

The first failure is the expected one: no web search, so no finding anything.
The second was not expected and is the more interesting of the two. **Even with
`WebFetch` allowed, the picture could not have been saved.** WebFetch fetches a
page, converts it to Markdown and runs a prompt against it with a small model,
so what returns is text; Claude never receives the response body. `Write` emits
text, so it cannot author the bytes even when handed them, and `Bash` is denied
everywhere here so there is no `curl`. No setting in
`vault-claude-settings.json` would have produced a file.

So the request that looked like "relax the deny list" was two separate things: a
missing capability that no permission grants, and a policy question. They are
answered separately below and by different mechanisms.

### The rule that scales, and the one that did not

The first design here put `WebFetch` behind a domain allowlist shared with the
download tool: research confined to sites you had approved, everything else
prompting on the phone. It is a real control and it is what the containment
literature recommends. It was rejected for a plain reason — **a list per topic
does not survive contact with actual research.** Flies this week, something
unrelated next week, and either the list grows until it means nothing or the
agent stops halfway through every task.

What scales is not restricting where the agent can reach. It is restricting
**what is in the room when it reaches there.**

| | reads | can reach |
|---|---|---|
| `vault-claude` | the whole vault | nothing |
| `vault-mcp` (voice) | the vault minus `MCP_EXCLUDE` | claude.ai's tools, not ours to set |
| `vault-research` | a scratch volume | the open web |

Each surface is missing a different leg of the same three-part risk, which is
the pattern the 2026-08-11 entry established. This one is missing the first leg
rather than the third: the research agent has untrusted content and a way out,
and nothing of yours to send.

The enforcement is the **working directory**, not a deny list. `research.sh`
starts Claude Code with cwd set to `/scratch`, and the vault is not mounted into
that container at all. There is no rule to get wrong, and no rule to
accidentally delete — which matters, given that this repo has already shipped
one deny list that denied nothing for three weeks
([the snapshots deny](#the-snapshots-deny-that-was-not-one)).

`FETCH_ALLOW_HOSTS` still exists and defaults to empty. The knob is there for a
deployment that wants both controls; it is not how this one is run.

### What this costs, stated plainly

**Research cannot consult your notes.** This is the real price and it is not
small: "research in accordance with my data" becomes two steps, with a human
deciding what crosses. Copying a note into the scratch volume is allowed and is
exactly the point — that copy is a deliberate act, per task, rather than a
standing grant over everything.

**A second always-on Claude Code process.** `RESEARCH_MEM_LIMIT` is separate
from `AGENT_MEM_LIMIT` because the two have to fit in RAM together; two 6 GB
caps did not fit the ~11.7 GB free before the memory upgrade. Worth being clear
that this is RAM, not disk: adding drives does not help.

**A second credential volume and a second login.** Not tidiness. Two Claude Code
instances against one home directory corrupt `~/.claude.json`, which is already
in [Invariants](ARCHITECTURE.md#invariants), so sharing `home-agent` would break
both agents rather than one.

**A third writer near the vault.** It writes only to the scratch volume, so it
does not add to the `ob sync` race in
[Known unresolved risk](ARCHITECTURE.md#known-unresolved-risk). `vault-claude`
copying findings across is a normal vault write, stamped and snapshotted like
any other.

**The residual risk is real and is accepted.** A fetched page can carry
instructions, and the research agent will read them. It can be talked into
fetching things, writing nonsense, or wasting an afternoon. What it cannot do is
send your notes anywhere, because it does not have them. Damage is confined to a
volume that is deleted on a schedule. This is containment, not prevention, and
it is the same call already made for `vault-mcp`, whose README says of
`MCP_EXCLUDE`: *"This narrows the surface; it does not eliminate it."*

### Why the scratch volume is not inside the vault

The first sketch put it at `<vault>/Research/_scratch/`, so Obsidian Sync would
carry results to the phone and `vault-claude` would read them with no extra
mount. Both are genuine benefits and both were given up.

Retention is why. Folders are deleted after `SCRATCH_RETENTION_DAYS`, and
`scratch-sweep.sh` is **the only thing in this repository that unlinks
anything** — `vault-mcp`'s delete is a rename into `.trash` (since 2026-11-02,
[Deleting moves to trash](#deleting-moves-to-trash); until then it had none),
`move_file` refuses to overwrite,
and the snapshot repo exists so nothing is lost. Putting that script's target
inside the synced vault means a bad glob deletes notes and Sync propagates the
deletion to every device before anyone notices. A separate volume costs one
mount. `preflight.sh` fails if the two are ever nested, in either direction.

### Rejected: Claude Cowork with the vault connector

Considered because Cowork has a real workspace and would sidestep the file
problem. Rejected twice over.

MCP has no interoperable client-to-server file upload in the published spec.
Binary exists server-to-client (resources carry base64 `blob`), but the
direction needed here is the one that is not standardised —
[SEP-2356](https://github.com/modelcontextprotocol/modelcontextprotocol/pull/2356)
proposes file inputs as `data:` URIs and is still a proposal. A bespoke
`create_attachment(base64)` tool would depend on the client passing bytes it
has no obligation to pass.

The deeper objection is that it would not help. Cowork puts the vault connector
beside web search in one conversation, which is the `vault-mcp` exposure rather
than an escape from it — and Cowork's workspace runs on Anthropic's side, while
the NAS publishes no inbound ports on purpose.

---

## Fetching attachments

Added 2026-08-31, with [the research surface](#a-third-surface-for-research)
that needed it. `fetch_attachment` is a second tool on `vault-mcp`'s stdio
surface, served **only** when `MCP_FETCH=1`, which only
`vault-research-mcp.json` sets.

### Why a tool rather than a permission

Covered above and worth repeating in the place someone will look: no combination
of permission rules puts an image on disk. WebFetch returns text by design,
`Write` cannot produce binary, `Write` emits text so it cannot author the bytes, `Bash` is denied. This
was a capability gap that looked like a policy problem, and enabling the web
tools would have paid the security cost without fixing it.

### Why it is safer than the tool it sits beside

**The bytes never reach a model.** It returns a filename, a size and a content
type. A page carrying an injection can only deliver it to something that reads
the page, and this reads it into a file. That is the quarantined-LLM idea from
[the design-patterns paper](https://arxiv.org/abs/2506.08837), obtained by
plumbing rather than by asking a filter to be right every time.

It is also why the research agent is told, in its `CLAUDE.md`, to describe an
image from its page and caption rather than from the file. It cannot do
otherwise, and saying so avoids it trying.

### What it refuses, and why each rule is in Go

Every check below is in `../vault-mcp/fetch.go` rather than in a settings file,
because a settings file cannot express any of them:

- **Plain HTTP.** An attachment fetched over a rewritable channel is a file of
  unknown provenance with a trustworthy name.
- **Private, loopback, link-local, multicast and CGNAT addresses**, checked at
  **connect time** rather than by parsing the hostname. The research container
  sits on the network with the QNAP admin interface, the other stacks and the
  dashboard's Docker socket proxy — and the NAS is on a tailnet, which is why
  100.64.0.0/10 is refused too. Hostname parsing would not be enough: DNS can
  answer `127.0.0.1`, and can answer differently on the second lookup than the
  first. Checking the peer closes both, on every redirect hop.
- **Bytes that disagree with the extension.** The server's `Content-Type` is a
  claim by the party being guarded against; the first 512 bytes are evidence.
- **SVG**, alone among the image types `move_file` will relocate. An SVG is a
  document that can carry script, and this is the one tool bringing files in
  from outside. The fetchable set is deliberately smaller than
  `attachmentExts`: that list says what may be moved *within* the vault, where
  the file is already yours.
- **Overwriting**, including onto a dangling symlink, re-checked immediately
  before the rename. Same rule as `move_file` and the same reason: overwrite is
  the delete path wearing a different name.
- **Every path `move_file` refuses.** It reuses `writablePath` rather than
  restating it, so no dotted folder, no `AGENTS.md`, no escape through a
  symlink, and no way for the two to drift.

`MCP_FETCH=1` on the HTTP surface is **fatal at startup**, not ignored. That
surface serves claude.ai, which has web access of its own; an operator setting
it there was trying to give an internet-facing endpoint an outbound fetch, and
the useful response is a refusal rather than a tool that silently does not
appear.

### What it does not defend against

A file you asked for, from a host you allowed, is downloaded. This is not a
malware scanner. Its promise is narrower: the download cannot reach inside the
network, cannot land outside the tree it was pointed at, cannot masquerade as a
type it is not, and cannot say anything to the model that fetched it.

**Every clause above is about `fetch_attachment` and about nothing else on that
surface.** `routableIP` and the connect-time dial guard exist because the
research container sits on the NAS's network and its tailnet — but that is a
property of the *container*, not of one function, and `WebSearch` and `WebFetch`
are allowed on it without a domain restriction. So the guarded path is the one
where the bytes are quarantined, and the unguarded path is the one where they
are not.

Whether `WebFetch` can actually reach a private address from here is **not
established**. Its documented behaviour is that it fetches a page, converts it
and runs a prompt against it with a small model; the documentation does not say
where the request originates, and there is no way to test it from this
repository. The private-address denial that *is* documented belongs to a
different tool. So this is recorded as an open question rather than either a
hole or a guarantee:

- If `WebFetch` runs on Anthropic's infrastructure, it cannot see this LAN and
  the question is moot.
- If it runs locally, the research agent can read internal endpoints and relay
  what it finds, and `routableIP` is guarding a door beside an open window.

Two things that would settle or close it, neither done here: try fetching a LAN
address from a live research session and see what comes back; or narrow the
surface with `WebFetch(domain:...)` rules, which is the control the entry above
rejected for *research* reasons and which would apply just as well for this one.

What is not acceptable is leaving `routableIP`'s rationale reading as a property
of the surface, which is what it did until this paragraph was written.

---

## Importing an attachment

Added 2026-08-31, after review of the branch that added
[the research surface](#a-third-surface-for-research) found that its headline
capability did not complete.

### The gap

`fetch_attachment` put a fly photograph on the NAS. Nothing could then put it in
the vault. Traced end to end:

| Route | Why not |
|---|---|
| `move_file` | rooted at `VAULT_DIR`; `resolveRef` returns `ErrOutside` for `/scratch/flies/a.jpg` and for `../scratch/flies/a.jpg` |
| `Write` | emits text, so it cannot author the bytes |
| `Bash` | denied on every surface here |
| the mount | `/scratch` is `:ro` on `vault-claude` |

Markdown crossed, because a note can be read and re-written. The one file type
the fetch tool exists to produce was the one type that could not cross, and
`scratch-sweep.sh` deleted it after a week. Three documents said otherwise.

That is worth recording as a design failure rather than a bug: each piece was
built correctly against its own rules, and the gap only existed *between* them.
The containment rules that make `move_file` safe are exactly what made the
handoff impossible.

### What was built

`import_attachment`, on `vault-claude`'s stdio surface, enabled by `IMPORT_DIR`
— which only `vault-claude-mcp.json` sets. It copies one attachment out of the
scratch volume and into the vault.

**This is the only place any surface creates a non-markdown file in the vault**,
and it revises, for the second time in one change, the rule that
[moving stays the only thing](#a-third-surface-for-research) done to one. Stated
plainly rather than buried: the rule is now *relocating and importing*, importing
only from a configured root outside the vault, and *reading* an attachment is
still refused everywhere.

> **Superseded in part, 2026-10-31.** No longer the only place a non-markdown
> file is created in the vault: `vault-mcp`'s `create_note` creates bases
> (`.base`), and `vault-claude`'s `Write` had been doing so unstamped. It is
> still the only place an *attachment* is created there, and everything below
> still holds for attachments. See [Bases are documents](#bases-are-documents).

What keeps it narrow:

- The source is a **separate `Vault`** rooted at `IMPORT_DIR`, so every
  containment and symlink check applies at that end too, in that root.
- Both ends go through `writablePath`: no dotted folder, no `AGENTS.md`, no
  `CLAUDE.md`, either direction.
- Attachments only. Markdown is refused, because the agent has `Read` and
  `Write` for notes and routing one through here would skip the `PostToolUse`
  stamp that gives an agent's writes their attribution.
- The extension cannot change, exactly as in `move_file`.
- It **copies**. The source mount is read-only and on another filesystem, so
  `rename(2)` would fail anyway — but the reason to want a copy is that
  `scratch-sweep.sh` stays the only thing that removes anything from scratch.
- Never overwrites, re-checked immediately before the rename, temp-then-rename
  so `ob sync` never sees a half-copied image.

**It adds no egress.** `vault-claude` still cannot reach the network. The bytes
are already on the NAS; this moves them between two mounts.

### The check that came from writing the test

A test asserting the two halves never share a surface **failed** when first
written: nothing in the code prevented it. Only the compose file and two
`.mcp.json` files kept `fetch_attachment` and `import_attachment` apart, which
is the kind of separation that survives until somebody consolidates a config.

`loadConfig` now refuses `MCP_FETCH=1` together with `IMPORT_DIR`. Together they
are "reach the open web, then write into the notes" in one session — the exact
combination the three-surface split exists to prevent — so it is a refusal to
start, not a warning.

### Rejected

**The human copies it over SMB.** Legitimate, zero code, and how it would have
worked by default. Rejected because the sweeper puts a deadline on remembering,
and nothing in the runbook said to.

**Mount `/scratch` read-write and let `move_file` address two roots.** Rejected
twice over: `rename(2)` fails across filesystems so it would become
copy-then-delete, which the [shared contract](../docs/shared-contract.md) forbids by name;
and a read-write mount ends "the sweeper is the only thing that deletes".

---

## Agent stamps in frontmatter

Added 2026-08-29. Notes written on an agent's behalf now carry
`agent-created`, `agent-modified` and `agent` in their YAML frontmatter, written
by `vault-mcp/stamp.go` and by `scripts/hook-stamp.sh` on a `PostToolUse` hook.

### Why, when the snapshot repo already records every agent write

Because the repo lives **outside** the vault — deliberately, and that is not
changing. Every consequence of that choice applies here: it is invisible from
Obsidian on the phone, which is where these notes are read, and a note that
leaves the vault through Sync arrives with none of its history. `git log
--author="Claude Code"` is still the better audit log and stays the thing to
reach for; it just cannot answer "did something write this?" while you are
standing in the note.

The two records answer different questions and are allowed to duplicate each
other. The repo says *what changed*. The stamp says *who last wrote this note*,
from inside the note.

### Why the names are not Claude-specific

The first draft used `claude-modified`/`claude-surface`. Rejected before it
shipped: Claude is not the only agent this vault will see, and the `fishing/`
stack is already a third writer. Baking one vendor into the key would mean a
second agent either inventing its own schema — leaving a vault where a query
answers for half the writes and silently misses the rest — or writing under a
name that misattributes its own work.

So the **key is generic and the identity is the value**: `claude-voice` for
`vault-mcp`, `claude-agent` for `vault-claude`. The registry of names is the
shared contract in [`docs/shared-contract.md`](../docs/shared-contract.md), which
is also where a future writer looks before inventing anything.

The cost is a collision risk `claude-*` would not have had: `agent` is a common
word, and a note that already uses it as a property loses that value on the
first agent write. Checked on 2026-08-29 — nothing in this vault used one.

### Line surgery, not a YAML library

Both implementations edit the three stamp lines and preserve every other byte,
rather than unmarshalling the block and re-emitting it.

Obsidian's own property editor round-trips this YAML. A marshal pass would
reorder keys, requote strings and drop comments in **every note an agent
touches** — a silent reformat of the corpus, arriving one note at a time and
indistinguishable from the agent having rewritten the note. Preserving bytes is
worth more here than schema correctness: this is a stamp, not a parser.

The trap it buys is that a leading horizontal rule is byte-identical to an
opening delimiter, so `---\nsome prose\n---` would take properties injected into
its text. Both implementations require the block to hold a **property**, which
is also the condition under which Obsidian parses it as properties. That errs
toward not recognising frontmatter, because the failure directions are not
symmetric: a redundant block above a rule leaves the note's content intact, and
properties inserted into prose do not.

Amended 2026-08-30. That test originally accepted a leading `#` line as
frontmatter too, for YAML comments — but a markdown ATX heading is the same
bytes, so a note opening with a rule above its title was read as frontmatter,
the stamp landed in its prose, and a rule further down the note became the
closing delimiter. Comments are now *skipped* on the way to a property rather
than standing in for one, which keeps the case they were exempted for (a block
opening with `# schema v2` above real properties) and drops the one they were
never meant to cover. A block of nothing but comments now reads as a rule, on
the same asymmetry: it has no properties to lose. An **empty** block still
counts, because `---\n---` is what Obsidian leaves behind when the last
property is deleted.

### The invariant: a stamp adds lines, it never edits the note

Added 2026-08-30, with the amendment above.

Everything else here decides *where* the three lines go. Both implementations
now also check *what changed* before writing, without reusing any of that
reasoning: every line the note arrived with must still be there, byte for byte
and in order, with the two lines the stamp rewrites in place — `agent` and
`agent-modified` — the only exceptions. `agent-created` is not exempt, because
it is never rewritten. When the check fails the note is written unstamped, and
the next agent write tries again.

This is belt-and-braces over reasoning that has now been wrong twice, and it
exists because of *how* the failure presents. A stamp landing in the body is
not a crash and not a diff anyone reads — it is one corrupted note in a vault
of hundreds, found weeks later or never, and by then the snapshot repo has
buried it under the writes that followed. A guard costs one unstamped note per
false alarm, which is the same price every other refusal in these two
implementations already pays.

It is deliberately not the same code as the placement logic. A check that
shared it would agree with it, including when it is wrong.

### Per-write, not batched at the end of a session

The rejected alternative was stamping in the existing `Stop` hook: walk
everything dirty in `vault.git` and stamp it before the commit. It reuses hook
plumbing that already exists and never touches a file mid-session.

It was rejected because at `Stop` there is no way to tell an agent's edit from a
Mac or phone edit that Sync landed while the session was running, and both are
dirty in the same working tree. It would stamp a note you wrote as agent work.
**A wrong attribution is worse than a missing one** — the whole point of the
stamp is that its presence means something.

The cost of the per-write choice is real: the hook changes the file after Claude
Code wrote it, so the agent's next `Edit` of that note can be refused as
modified-since-read. Mitigated by returning `additionalContext` telling it to
re-read. **If that proves noisy in practice, the escalation is the `Stop`
variant**, accepting the misattribution — or a `PreToolUse` hook recording
intent and `Stop` stamping only what it saw. Revisit this with evidence from a
live session, not in the abstract.

### What it deliberately does not do

`agent-created` is written once and never rewritten, so it means "an agent made
this note" rather than "an agent touched it recently" — which `agent-modified`
already says. And nothing clears any of the three when you edit the note by hand
afterwards. `agent-modified` therefore means *an agent last wrote this note*,
never *this content is the agent's*. Reading it as the latter is the failure
mode to guard against, because it is the reading that makes the stamp feel
useful.

---

## Giving the agent a move

Added 2026-08-30.

`vault-claude` could not move a note. Not "it was awkward" — there was no
expressible way to do it, and this was the single most common thing the agent
was asked to do and could not: triage that ends in *"file this under
Projects/"*. Claude Code has no move tool. `Bash` is denied, so `mv` is out. The
only remaining shape is `Read` the note, `Write` it at the new path, and leave
the original behind, because nothing in this vault may delete a file. The
failure was worse than a refusal: the agent would report a note filed and leave
two copies, which `ob sync` then propagated to every device.

### The obvious fix, and why not

**Allow `Bash(mv:*)` and nothing else.** Rejected, and it is worth being precise
about why, because "just allow one command" reads as proportionate.

Claude Code's own documentation is explicit that Bash command matching is not a
security boundary — argument parsing is best-effort against a shell whose
grammar allows substitution, chaining and expansion in places a prefix match
does not look. That is a fine caveat in a repo you wrote; it is the wrong
foundation here, where the agent reads clipped articles and forwarded mail and
[ARCHITECTURE.md#trust-boundary](ARCHITECTURE.md#trust-boundary) rests entirely
on `Bash` being *absent*, not narrowed. Worse, `deny` beats `allow` in Claude
Code, so allowing one `Bash` form means **removing the blanket `Bash` deny** and
replacing an allow-list posture with a blacklist. The blanket deny is one line
whose failure mode is a missing feature; the blacklist's failure mode is a
breach, discovered later.

**A small mover written in Node, shipped in the agent image.** Rejected. It
would be the *fourth* implementation of the vault's deny list, after
`vault-claude-settings.json`, `vault.go` and `hook-stamp.sh` — and the shared
contract already names drift between those as the failure
that turns a convenience feature into a persistent compromise. A mover is not
five lines either: it needs the traversal guards, the symlink check, the
`.md`-only rule, the concurrent-writer re-check and the atomic rename, all of
which exist and are tested in `vault.go`.

**Point the agent at the deployed `vault-mcp` over the compose network.**
Rejected. Different stack, and it would mean either authenticating the agent
against the OAuth flow or opening an unauthenticated listener on a network the
whole point of this design is not to have. It would also apply `MCP_EXCLUDE` to
the agent, hiding the Inbox from the surface whose job is triaging it.

### What was built

`vault-mcp` gained a `move_file` tool and a `-stdio` flag, and the agent image
builds that Go source into `/usr/local/bin/vault-mcp`. Claude Code runs it as a
local MCP server declared in `<vault>/.mcp.json`, which
`install-settings.sh` materialises from `vault-claude-mcp.json` alongside the
tool policy, on every agent start, for the same reasons as
[that decision](#shipping-the-tool-policy-with-the-image).

One binary, two surfaces. The deny list has exactly one enforcement in code, so
a rule added to it cannot be honoured for voice and missed for the agent. The
full comparison of what `-stdio` changes is in
[`../vault-mcp/README.md`](../vault-mcp/README.md#two-surfaces-one-binary); the
decisions inside it worth recording here:

- **One tool, not seven.** The agent already has `Read`, `Write`, `Edit`, `Glob`
  and `Grep`. Serving it `edit_note` too would be a second way to write a note —
  one that fires no `PostToolUse` hook, so those writes would land *unstamped*
  while looking to the model like any other edit. Adding a tool to that surface
  is a decision about the stamp contract, not a convenience, and
  `stdio_test.go` pins the list at exactly `move_file`.
- **The deny list applies to the source, not just the destination.** Denying
  only where a note lands would leave "move `CLAUDE.md` to `Archive/old`" as a
  way to revoke the vault's standing instructions without ever writing to the
  file.
- **`rename(2)`, not copy-then-delete.** A copy doubles the note on disk for as
  long as the delete takes to land, and `ob sync` is reading the directory
  continuously — it would propagate the duplicate and then the deletion, which
  is the shape of a sync conflict rather than a move.
- **`<vault>/.mcp.json` is write-denied to the agent**, at any depth. An entry
  there is an arbitrary command every future session executes: the `AGENTS.md`
  compromise with the shell the agent does not otherwise have.
- **Snapshots stay with the hooks.** The stdio server runs with
  `MCP_SNAPSHOT=0`; the session's `Stop` hook commits the move like every other
  agent write. The connector needs its own commits because it fires no hooks —
  the agent does not.

### Attachments, added the same day

The first cut moved notes only, because `vault-mcp` had been markdown-only since
it was written and the rule looked like part of the trust boundary. It is not:
it is a rule about what the server may **create**, inherited from a connector
whose whole job is writing notes. Moving an image trips none of the reasoning
behind it — a move creates nothing, it relocates bytes a human already put in
the vault — and half the filing a vault actually needs is attachments, which
Claude Code cannot author *at all* (Write emits text, so there is no way to
produce the bytes even when it can see the file).
Notes-only made the tool useless for the harder half of the job.

So `move_file` may move attachments, and it is the only operation here that may
touch a file which is not a note. Four rules keep the exception narrow, and each
one is a decision:

> **Superseded in part, 2026-10-31.** `move_file` is still the only operation
> that touches an attachment, but no longer the only one that touches a file
> which is not a note: read, search, list, create, edit and move all take a base
> (`.base`). The four rules below are unchanged for attachments. See
> [Bases are documents](#bases-are-documents).

**An allow list, not "anything not denied".** `attachmentExts` is media, PDFs,
EPUB and `.canvas`. A `.sh`, a `.js`, a `.json` in a vault is not an attachment,
and relocating executable- or configuration-shaped files is capability with no
use case behind it. The rejected alternative — allow every extension, rely on
the path denies — would have been defensible (the agent has no shell to run
anything with) but it makes the tool's blast radius a function of what is *not*
on a list, which is the posture this repo rejects everywhere else.

**The extension may not change.** A move relocates, never converts. Beyond
stopping `scan.png` → `scan.md`, this is what prevents the note path and the
attachment path from being chosen independently at each end of a move — which is
exactly where a "stamped YAML into a PNG" bug would live.

**No stamp, and the gap is recorded rather than closed.** An attachment cannot
carry frontmatter, so an attachment move breaks the shared contract's promise
that every agent write is attributed in the file itself. The snapshot commit and
the audit line are what remain, and with `EXCLUDE_ATTACHMENTS=1` only the audit
line. A **sidecar `.md` per attachment** was considered and rejected: it doubles
the file count in the vault to describe files Obsidian already lists, and Sync
would carry the sidecar and the image as two unrelated objects that can arrive
apart — a stamp that says a file moved, next to a file that did not. The honest
version is a documented exception in the [shared contract](../docs/shared-contract.md).

> **Superseded, 2026-11-01.** `move_file` now rewrites links to the file it
> moves. See [Links follow a move](#links-follow-a-move). The paragraph below is
> the reasoning it replaced, kept because the cost it names is real.

**No link rewriting.** Obsidian updates `![[scan.png]]` across the vault when
you move an attachment in the app; this does not. With the default *shortest
path when possible* link format an embed still resolves after a move — it
matches on filename — so the exposure is renames, and vaults configured for
relative or absolute paths. Rewriting backlinks means editing notes the caller
never asked to change, which is a larger decision than this tool and belongs in
its own one.

### What this costs

The agent image now has a Go build stage and builds from the **repository root**
rather than `obsidian-vault/`, so a change under `vault-mcp/*.go` rebuilds both
images. That coupling is deliberate and is the point: the alternative was two
implementations that could disagree. It is also the thing most likely to
surprise someone later, which is why the Dockerfile, the workflow and
`.dockerignore` all say so at the top.

This does not widen [the trust boundary](ARCHITECTURE.md#trust-boundary). The
new capability is one tool that renames one markdown file, with no socket, no
network call and no credential mounted. Prompt injection's third leg — egress —
is exactly as absent as it was.
(Since 2026-11-01 that one tool also rewrites links in the notes that point at
the file it moves, so a single call can write many notes. Still no socket, no
network and no credential; see [Links follow a move](#links-follow-a-move).)

---

## Shipping the tool policy with the image

Added 2026-08-29, when adding the stamping hook made the cost obvious.

`vault-claude-settings.json` was hand-copied to `<vault>/.claude/settings.json`
as a setup step. The hook *scripts* it points at have always shipped in the
image, so a change touching both — which the stamping hook was — deployed as two
halves with a manual step between them. Forget the copy and the repo describes a
policy the running agent does not have, with nothing failing.

That is worse than an ordinary stale-config problem, because this file is where
`Bash`, `WebFetch` and `WebSearch` are denied. A deny rule added upstream did
nothing at all until somebody remembered a `cp`.

So the file now ships in the image beside those scripts, and
`scripts/install-settings.sh` writes it into the vault before the agent starts.
The repo is the source of truth; the copy in the vault is a materialisation of
it. `VAULT_SETTINGS_MANAGED=0` pins a hand-edited file instead, and then drift is
reported rather than corrected — including a security fix you will not receive.

**Two files since 2026-08-30**, installed by the same script under the same
flag: the tool policy, and `vault-claude-mcp.json` → `<vault>/.mcp.json`, which
registers the agent's move tool. One flag rather than two because they are one
setting split across two files — the policy's allow rule for
`mcp__vault-tools__move_file` and the server name in `.mcp.json` have to agree,
and pinning one while the other updates produces an agent told it may use a
server that does not exist. Their *failures* are not symmetric, though, and
`agent.sh` treats them differently: a missing policy is a refusal to start,
because that agent is unsafe; a missing `.mcp.json` is a loud warning, because
that agent is merely unable to file notes.

### Why a copy, and not a link or a mount

Both were considered and are worse here for the same underlying reason: the
vault is not just a directory the agent reads, it is the work tree `vault-sync`
commits and Obsidian browses.

**A symlink** would be committed as a symlink and restored as a dangling one.
Worse, it cannot work at all: the repo checkout is not mounted into these
containers, deliberately — an agent that can reach the checkout can edit the
policy that constrains it.

**A bind mount** of the repo file over `/vault/.claude/settings.json` reads well
in compose and splits the truth in two: the agent would obey the mounted file
while the snapshot repo, an SMB browse, and a restore all saw whatever was on
disk underneath. Mounting it into every service instead makes the commit agree
and leaves the host copy stale. Docker also creates missing mount points as
root, which on a vault owned by `1002:100` is the
[known trap](#traps-found-while-building) about ownership, arriving in the one
directory that holds the agent's permissions.

A copy keeps exactly one file on disk. Everything downstream —
`ARCHITECTURE.md#snapshots`' promise that the policy restores with the notes,
`preflight.sh`'s comparison against the checkout, the backup bundles — keeps
working unchanged.

### What this moved, not removed

`preflight.sh` used to **fail** when the file was missing, which was the
enforcement: run it before starting, as the README says, and you could not
start an unconstrained agent by accident. That check is now a warning, because
an absent file before the first `docker compose up -d` is expected.

So the enforcement had to move into the container, and `agent.sh` now **exits
rather than starting an agent with no tool policy**. That is a change of
behaviour worth stating plainly: it used to warn and start. Warning made sense
while a human was expected to copy the file by hand and might be mid-setup;
once installing it is automatic, reaching that line means the install genuinely
failed, and the response to a failed security control is not to proceed without
it. `restart: unless-stopped` turns it into a container that visibly
crash-loops instead of an agent quietly holding `Bash` and the web tools over a
corpus of clippings. `VAULT_SETTINGS_MANAGED=0` is unaffected: that path skips
*installing*, and the pinned file is present, so the check passes.

The enforcement is therefore stronger than what it replaced — it happens on
every start rather than on every remembered preflight — but it is worth being
explicit that a check was downgraded in one place before being restored in
another. What `preflight.sh` still uniquely answers is whether the copy on the
**host** matches this checkout, which the container cannot tell you: that copy
is the one committed, bundled and restored.

---

## The dashboard and the Docker socket

**2026-08-29. This reverses a position taken three times in this repo, and the
reversal is narrower than it looks.**

`vault-cron` refuses `/var/run/docker.sock`. So does
[`docker-compose.yml`](docker-compose.yml), so does
[`ARCHITECTURE.md`](ARCHITECTURE.md#services), and all three say the same thing:
anything holding that socket has effective root on the NAS, and a cron job that
runs `backup.sh` over its own volumes gains nothing from it. **That reasoning is
untouched and those containers still refuse it.** What changed is that a new
stack wants something none of them wanted.

### What changed the answer

The ask was a page that shows what is running, what is out of date, and lets you
update and restart it from a phone. The first two thirds need only reads. The
last third does not exist without something on this host being able to pull an
image and recreate a container, and on Container Station that means the daemon
socket. There is no version of "press a button and it deploys" that avoids it.

So the decision was not *"should a container hold the socket"* in the abstract.
It was: hold it in one small container with a closed verb list, or do not build
the feature.

### Options assessed

**A read-only socket proxy.** The usual answer, and correct for a dashboard that
only reads. It does not survive the requirement: deploying needs image pulls and
container creates, so a proxy permissive enough to allow it is a proxy that
allows the dangerous half. A proxy allowlist would also be expressed in Engine
API verbs and paths — strictly weaker than one expressed as `homelab deploy
vault-mcp`, and a second place to keep correct. Rejected.

**A privileged helper driven by a file or a queue** — the web container writes a
request somewhere, a socket-holding container picks it up. Same trust boundary
as an HTTP call between two containers on a private network, plus a spool
directory to reason about and no request/response. Rejected as more moving parts
for the same guarantee.

**Off-the-shelf (Homepage, What's Up Docker, Portainer).** Portainer is the
socket exposure with a much larger surface and its own auth to keep patched.
Homepage plus WUD is two config-heavy services that still want the socket, know
nothing about this repo's health signals — snapshot freshness, voice writes,
`.env` mode — and would sit alongside `bin/homelab` rather than driving it.
Rejected: more surface, less fit.

**Do not build it.** Genuinely on the table. What tipped it is that the socket
was going to be reachable from the LAN either way the moment a deploy button
existed, and the *shape* of that reachability was the only real variable.

### What was actually built

Two containers off one image. The half that renders HTML and is published on the
LAN holds no socket and no checkout.

> **Superseded 2026-09-01 on the publishing detail only.** That half is now
> published on **loopback**, reached through `tailscale serve`, and there is no
> LAN path to it at all. The split it describes is unchanged and is still the
> design. See
> [Updating services: identity at the door, digests in git](#updating-services-identity-at-the-door-digests-in-git).
 The half that holds the socket publishes no
port, mounts the checkout read-only, and accepts only a verb from a closed list
plus names validated against what is on disk and running. It shells out to
`bin/homelab`, so the dashboard is a front-end for the sanctioned entry point
rather than a second way to deploy — which also means `deploy.sh`'s delegation,
provenance verification and the re-pair warning keep working instead of being
reimplemented and drifting.

**This is defence in depth, not containment,** and it is worth being blunt about
that. A full compromise of the web container still reaches verbs that deploy
things. What the split buys is that the reachable surface is `deploy vault-mcp`
rather than any Docker API call: no `docker run -v /:/host`, and no `exec` into
`vault-claude` to walk off with the Claude OAuth token that
[the trust boundary](ARCHITECTURE.md#trust-boundary) exists to protect.

The full design is in [`../dashboard/README.md`](../dashboard/README.md#trust-boundary).

### The cost, stated plainly

The NAS now runs a container with effective root on the host, reachable
indirectly from anything on the LAN. Before this stack, the worst a LAN attacker
could do to these containers was nothing at all — no stack published a port.
That is a real reduction in the security of this host, accepted knowingly in
exchange for a feature, and it is the reason the mutating half needs a token,
the reason the checkout is mounted read-only, and the reason this section exists
rather than a line in a commit message.

> **Superseded 2026-09-01, and the cost is smaller than this paragraph states.**
> The reachable population is no longer "anything on the LAN" but "anything on
> the tailnet": the port is published on loopback behind `tailscale serve`. And
> there is no token — the mutating half is gated by the tailnet identity Serve
> attaches, checked against an allow list. The read-only checkout is unchanged
> and is still a reason. This paragraph is the repo's statement of the accepted
> cost of holding the socket, so it is corrected here rather than left to read as
> current. See
> [Updating services: identity at the door, digests in git](#updating-services-identity-at-the-door-digests-in-git).

### Publishing a port: the second reversal

The host page said no stack publishes ports and nothing needs configuration on
the UniFi gateway. The second half is still true — this port was on the LAN and
the tailnet (it is now loopback-only; see the note below), and the gateway
remains a bystander either way. The first half is now false,
and the README says so.

`8088` on the host, rather than a Tailscale sidecar like `vault-mcp`'s. The NAS
has been its own tailnet node since 2026-08-12, so a published port already
answers on `kyles-nas.tail3df177.ts.net` as well as on the LAN address. A second
node would have bought TLS and tailnet identity at the cost of another auth key,
another state directory that must not be lost, and another node to re-authenticate
— for a page that is deliberately not on the internet. The shared token is the
mitigation instead.

> **Superseded 2026-09-01.** There is no shared token, and this port is no longer
> on the LAN — it is published on loopback and reached through `tailscale serve`.
> The sidecar reasoning above is untouched and still correct about sidecars; what
> changed is that Serve on the host node buys the TLS and the identity at none of
> those three costs, which is an option this paragraph did not assess rather than
> one it got wrong. See
> [A correction to the record, not a reversal](#a-correction-to-the-record-not-a-reversal).

**Deliberately not a Funnel.** `vault-mcp` is on one because Claude's voice mode
calls connectors from Anthropic's cloud and there is no outbound-only path
available. Nothing about a status page forces that, and a page enumerating every
container and image version on this host is not the second thing to publish.

## Updating services: identity at the door, digests in git

**2026-09-01. Assessment and phasing. Phases 0 and 1 built; 2 and 3 decided but
not yet built, and this section says which is which.**

Two complaints, one plan. Neither is about the buttons themselves:

1. **Auth is a pasted token.** `DASH_TOKEN` is a shared secret that never
   expires, cannot be revoked per device, and travels over plain HTTP.
2. **Updating a service is still an SSH chore**, and one with a silent failure
   in it. The dashboard can `deploy` but not `update`, because the checkout is
   mounted read-only. So pressing deploy pulls a **new image against whatever
   compose file is already on disk**, and nothing on the page says the checkout
   is behind. That is not a missing feature; it is a wrong answer delivered
   confidently.

### Why there is a checkout at all

Asked directly while planning this, and worth writing down because the answer
constrains everything below: *why clone the repo onto the NAS instead of just
running the images?*

Because `docker compose` needs host-side files that no image can supply.
Compose running inside a container is a **client** of the host daemon: it
resolves relative bind mounts against the project directory as the client sees
them and hands the daemon those absolute host paths. `vault-mcp` mounts
`./funnel.json`; `obsidian-vault` mounts `vault-claude-settings.json`. Those
files, the compose files themselves, the gitignored `.env`s and `bin/homelab`
with its per-stack `scripts/*.sh` all have to exist as real paths on this host.
This is the same property `dashboard/.env.example` explains at length about
`REPO_HOST_PATH`, seen from the other side.

So the checkout stays. What that reframes is the security question. The risk was
never that the checkout is *writable* — it is that **the checkout decides what
runs**. The control that follows is not "never write it" but "only ever
fast-forward it to a signed commit on `origin/main`", which is a far narrower
thing than the read-only mount was protecting against in the abstract.

### Auth: options assessed

**Tailscale Serve identity on the host node. Chosen.** Bind the published port
to loopback, put `tailscale serve` in front. Serve terminates TLS with a real
Let's Encrypt certificate for `kyles-nas.tail3df177.ts.net` and injects
`Tailscale-User-Login` on tailnet requests; the dashboard checks that against an
allow list. No secret to type, no cookie to sign, no authorization server, and —
decisively — **no internet dependency to sign in**. That last point is not a
detail: this is the tool you open when something is broken, and an auth path that
needs a third party to be reachable fails exactly when it is needed.

**WorkOS AuthKit, as `vault-mcp` uses. Rejected for now, not forever.** It is
the consistent answer and it brings real MFA and revocation. But over plain HTTP
it is *worse* than the token — an authorization code and a session cookie in
cleartext on the LAN, and `auth.go` already cannot set `Secure` for that reason.
So OIDC needs TLS in front of it to be safe; and once TLS is provided by Serve,
Serve has already supplied the identity, leaving ~200 lines of security-critical
code doing what a header did. If access is ever needed for someone not on the
tailnet, the login allow-list check is the seam it slots into.

**Auth0. Rejected, and for a different reason than last time.**
[`vault-mcp/README.md`](../vault-mcp/README.md#why-not-an-authorization-server-of-our-own)
rejected Auth0 because it gates DCR controls behind Enterprise — an MCP-client
concern that does **not** apply to a browser app, so that objection is void
here. What stands is that the tenant for this house is WorkOS, and adding Auth0
would mean two identity providers for one person, plus the same internet
dependency as above.

**Local HTTPS with a private CA. Rejected.** A certificate for `kyles-nas` on
the LAN means either a CA installed on every device or public DNS with DNS-01
ACME. Serve gets a genuine public certificate for free, and the tailnet already
has HTTPS certificates enabled because the `vault-mcp` Funnel requires them. The
prerequisite is already paid for.

**Keep the token, add TLS only. Rejected** as the smallest change that leaves
the actual complaint unaddressed.

### A correction to the record, not a reversal

[Publishing a port: the second reversal](#publishing-a-port-the-second-reversal)
rejected tailnet identity on the grounds that a second node costs "another auth
key, another state directory that must not be lost, and another node to
re-authenticate". That assessment is about a **Tailscale sidecar**, like
`vault-mcp`'s, and it is still correct about sidecars.

`tailscale serve` on the host node costs none of those three. The host node has
existed since 2026-08-12, before that paragraph was written, so this is not the
earlier decision turning out to be wrong — it is an option that was not on the
list. Recorded here rather than by editing that section, because the sidecar
reasoning is still the right answer to the question it was asked.

### The header is only a credential if nothing else can set it

**This change inverts the security posture and that has to be said plainly.**
Today an attacker needs a 32-byte secret. After it, anyone who can reach the
listener directly can send `Tailscale-User-Login: kyle@example.com` and is root
on this NAS. The proxy is the whole control, so three things stop being
preferences and become assertions:

1. **The loopback bind.** `127.0.0.1:${DASH_PORT}:8080`, not `${DASH_PORT}:8080`.
2. **The agent asks the daemon whether that is actually true**, on every
   mutating and sensitive action, and refuses them all if any of this stack's
   host bindings is not loopback. A compose file is exactly the kind of thing
   this dashboard makes easy to change, so the premise is checked against
   reality rather than assumed from the file that states it. Getting the publish
   wrong therefore *breaks* the dashboard rather than opening it.
3. **Refusing any request carrying `Tailscale-Funnel-Request`.** Funnel traffic
   gets no identity headers *and* arrives by the same loopback path Serve uses,
   so nothing else would catch it. Nothing funnels this port today; the check is
   what keeps that true.

**The obvious version of (2) does not work, and that is worth recording so it is
not "simplified" back in.** The first design checked `r.RemoteAddr` in the web
role against a trusted CIDR. Inside a container behind Docker's port publishing
that address means nothing reliable: with the userland proxy every client
appears as the bridge gateway, and with iptables DNAT an external client's real
address is preserved. The CIDR you would have to trust to accommodate the
gateway is RFC1918 — which is also where the LAN is. Asking the daemon how the
port is bound is the version of the question that has an answer, and the process
that can ask it is the agent, not the web role.

Two ways of failing, deliberately not the same:

- **Positively published beyond loopback** — refuse, with no override. There is
  no setting for it, because the cheapest way to honour a rule is to make the
  wrong thing unexpressible.
- **Could not be determined** (daemon unreachable, own containers not found) —
  refuse, unless `DASH_ALLOW_UNVERIFIED_EXPOSURE` says otherwise out loud. That
  knob exists so "I cannot tell" is distinguishable from "you are exposed", and
  it deliberately cannot unlock the case above. Asserted in `agent_test.go`.

`dashboard/scripts/preflight.sh` checks the same things ahead of time, plus — run
over SSH — the one the agent cannot see: whether `tailscale serve` is running at
all. From the dashboard's own preflight button it runs inside a container with
neither the tailscale binary nor `getcfg`, so it skips exactly that part and says
so; the button is the weaker of the two runs.

A fourth follows from removing the cookie: `SameSite=Strict` no longer protects
anything, because the browser attaches proxy identity to cross-site requests as
readily as to same-site ones. **The `X-Homelab-Action` header is now the only
CSRF defence rather than the second of two**, which is a change in what that
check is load-bearing for, even though the code is unchanged.

Blank `DASH_ALLOWED_LOGINS` **refuses to start**, with
`DASH_ALLOW_ANY_TAILNET_USER=1` as the way to say "every account on this tailnet"
out loud. That is the `OAUTH_ALLOWED_SUBJECTS` / `OAUTH_ALLOW_ANY_SUBJECT` shape
from `vault-mcp`, for the reason recorded there: the empty value must never be
the permissive one.

### Removing DASH_TOKEN rather than keeping it for break-glass

Tempting to keep as a fallback, and refused. `vault-mcp` learned this the
expensive way: its one real hole was in the auth path nobody exercised, and every
unit test passed over it. A second scheme means keeping that class of code
correct forever with nobody testing it in anger.

The fallback is SSH, which
[`dashboard/README.md`](../dashboard/README.md#it-will-not-deploy-itself) already
names as the only way this stack gets deployed anyway. If `tailscaled` is down
the dashboard is unreachable, but so is tailnet SSH — and QNAP's `sshd` keeps
running for the LAN either way, which is
[why Tailscale SSH was rejected](#tailscale-ssh-considered-and-rejected). The
break-glass path is intact and it is the one that was always there.

Read-only mode survives as an explicit `DASH_READ_ONLY=1` rather than as "the
token is blank", which is the same argument in a third place: a mode worth
supporting is worth stating.

### Deploys pinned by a digest committed to git

**Decided, not yet built.** `.env` is gitignored, so the intended digest cannot
live there and today nothing records which digest a stack was on. That is why
there is no rollback.

A tracked `<stack>/image.lock`, written by CI after the attestation step, in
`KEY=value` form so `bin/homelab`'s existing `env_get` reads it with no new
parser. `homelab deploy` resolves `--to <digest>` → `image.lock` → `.env`'s
`IMAGE`, passing the result in the environment rather than rewriting `.env`.
Rollback becomes `homelab deploy <stack> --to <digest>` over digests read out of
`git log -- <stack>/image.lock`, and the update badge gains a third state:
*running != lock* is "deploy pending", *lock != origin* is "checkout behind".

Each workflow's path filter must exclude its own lock file or the commit
retriggers the build. Path filters handle that cleanly; a `[skip ci]` marker in
a commit message does not deserve to be load-bearing.

**This also closes the provenance asymmetry.** The dashboard skips
`gh attestation verify` because the image ships no `gh` — currently the one place
where pressing the button is weaker than typing the command. If `image.lock` is
written only by CI and the commit is signed, verifying that signature proves the
digest came from the workflow without `gh` in the image. It is a **different**
guarantee, trusting GitHub's signing rather than sigstore, and `gh attestation
verify` stays the stronger check on the SSH path. Do not let the docs blur those.

### Letting the dashboard update the checkout

**Decided, built 2026-11-01 (see below), and it reverses**
[`dashboard/README.md`](../dashboard/README.md#what-it-cannot-do): *"a web request
that can rewrite it is a web request that can change what every button does."*

That sentence stays true. What changes is the **capability**, not the truth of
the sentence. A third container off the same image, `-role=updater`, mounting the
checkout read-write and holding **no Docker socket**, with exactly two verbs:
`preview` (`git fetch` plus `HEAD..origin/main`) and `apply`
(`git merge --ff-only origin/main`). Enforced in Go rather than in git config:
the remote URL must match exactly, the branch must match, fast-forward only, a
dirty working tree refuses, and the target commit's signature is verified against
an allowed-signers file in the repo.

Two details decide whether it is safe rather than merely constrained:

- **The reviewed sha is echoed back.** `apply` carries the commit the human was
  shown and is refused if `origin/main` moved since. That is the TOCTOU guard,
  and it is what makes the press mean "I reviewed this" instead of "I pressed a
  button labelled update".
- **The agent owns the lock.** Route web -> agent -> updater so an update cannot
  race a deploy through the mutex `agent.go` already has.

The updater is the container that ingests repo content, so it is locked down
hardest: non-root, read-only root filesystem apart from the checkout, dropped
capabilities, egress to GitHub only, and `core.hooksPath=/dev/null` with
`GIT_CONFIG_NOSYSTEM=1` — `.gitattributes` filters and `diff.external` are
repo-controlled routes to execution.

**The cost, stated plainly.** A compromise of the web container can now advance
the checkout to whatever is already on `origin/main`. It cannot inject code; it
can only make this host take upstream sooner than a human would have. That is
genuinely narrower than arbitrary write — and provenance-attested images already
mean a GitHub compromise reaches this host, so the marginal exposure is smaller
than the sentence it reverses implies. Smaller is not zero, which is why the
signature check and the reviewed sha are both in the design rather than one of
them.

### Built, with four corrections

**2026-11-01.** `-role=updater` exists as `homelab-dashu`, with the two verbs,
the reviewed sha and the lock routed through the agent, as decided above.
Building it against the real repo changed four things:

- **An OpenPGP keyring, not an SSH allowed-signers file.** Every pull request
  merged to `main` is a commit GitHub makes and signs with its web-flow
  **GPG** key; direct pushes are GPG-signed too. An allowed-signers file would
  have verified none of `main`. The keyring is `dashboard/updater-signers.asc`,
  checked against `git verify-commit --raw` output by primary fingerprint.
- **The keyring is read from `HEAD`, not from the commit being verified.**
  "An allowed-signers file in the repo" left open which revision, and the
  answer decides whether a commit can vouch for itself by adding its own key.
  `updater_test.go` asserts it cannot.
- **A good signature means less than the design implied.** The web-flow key
  signs anything made on github.com by anyone with write access: the merge
  button, a web edit, an API commit. So the check rules out a commit pushed
  with a stolen git credential and no signing key, and not a stolen GitHub
  session. The paragraph above already prices a GitHub compromise in through
  provenance; this is the same trust, not new trust, but it is not "a human
  approved this" either. The reviewed sha is what carries that.
- **Egress is not limited to GitHub.** Compose has no per-destination rule, and
  this repo runs no egress proxy. The bound is that the updater's only network
  call is a fetch from one configured URL, over https. Stated in the compose
  file where the restriction would have gone.

Two additions the design did not name. The updater has **its own token**,
which the web container does not hold (blanked in compose, refused at startup)
and the agent refuses to share, plus **its own network** the web container is
not on: otherwise "requests route through the agent" was a convention, not a
control. And it runs as **the checkout's owner**, read from `.git`, rather than
as `APP_UID` by assumption, because git as anyone else either refuses or leaves
files the owner cannot update.

### Phasing, and why this order

0. **Visibility.** Show how far behind the checkout is. No new privilege, and it
   fixes the wrong-answer-delivered-confidently case on its own.
1. **Serve identity.** Must land before 3, because 3 hands the web surface more
   power and the door should be right first.
2. **Digest lock.** Independent of 1. Not built.
3. **Updater container.** Built 2026-11-01, after 1 as planned.


---

## The connectors nobody configured

**2026-09-05.** The research surface shipped, the stack came up, and the first
question asked of the new agent was what tools it had. It answered:
`vault-tools` with `fetch_attachment` and `move_file`, and then Gmail, Google
Drive, Notion, Deep WIKI and **kylejs Obsidian Vault**.

The last of those is this repo's own `vault-mcp` connector. The agent built to
have the open web and nothing else had the notes, over HTTPS, with write access.

### Why every existing control missed it

Claude Code signed into a claude.ai subscription fetches **that account's**
connectors at startup and serves them as MCP tools. Not the project's, not the
container's: the account's. And every control in this repo was aimed somewhere
else.

- **The mounts.** `vault-research`'s compose entry avoids the `*common` anchor
  specifically so the vault cannot arrive by inheritance, and `research.sh`
  refuses to start if `/vault`, `/snapshots` or `/backups` appears. A connector
  needs no mount. It is an outbound HTTPS call from a process that had one
  already.
- **The deny list.** `vault-claude` denies `Bash`, `WebFetch` and `WebSearch`,
  and that list is where the "no way out" guarantee lives. `deny` matches tool
  names this file knows about. Connectors arrive *after* `settings.json` is
  read, named by the account, and no `allow` or `deny` rule applies to them.
- **`preflight.sh`.** It checks anchoring, inert `Write(path)` rules and a
  misplaced `additionalDirectories`. It could not check a key nobody knew to
  set.

So the table in [ARCHITECTURE.md](ARCHITECTURE.md#three-surfaces-three-different-mitigations)
had two false cells. `vault-claude`'s egress was not **none**, because
`mcp__Gmail__send_message` sends mail, and that was true from the day the agent
first logged in. `vault-research`'s private data was not **none** either. One
surface with all three legs, and the other with a guarantee it had never held.

### What was rejected

**Revoking the connectors on the claude.ai account.** It fixes both agents and
nothing else, and it takes Gmail and Drive away from every ordinary Claude
session the account is used for. The problem is not that the connectors exist,
it is that these two containers inherit them.

**`deniedMcpServers` per connector.** Blocking `"claude.ai Gmail"` by name works
and is what you would reach for to keep one connector while dropping another.
Neither agent should have *any* of them, and a list by name is a list that is
missing whichever connector gets added next month.

**A permission `deny` on `mcp__Gmail__*`.** The pattern that looks right and is
the trap this repo has already fallen into twice. Rules are matched against
tools the session has; a wildcard covering a server that has not been named
denies nothing, silently, and reads like protection in the file. Same failure as
`Read(/snapshots/**)`.

### What was done

`disableClaudeAiConnectors: true` in both policy files, and
`ENABLE_CLAUDEAI_MCP_SERVERS=false` in `docker-compose.yml`.

The key is **top level**, beside `env`, not inside `permissions`. Inside
`permissions` it is an unrecognised key that is ignored without a word, which is
exactly what `additionalDirectories` did in this same file's first draft.
`preflight.sh` now fails distinctly for that case rather than reporting the key
missing, because the two have different fixes.

Both mechanisms, not one. The policy files are installed by
`install-settings.sh` at every container start and can be pinned off with
`VAULT_SETTINGS_MANAGED=0`; the environment variable holds when the file does
not. In compose it sits on the `*common` anchor rather than in `vault-claude`'s
own `environment:` block, because a service-level `environment:` **replaces**
the anchor's map rather than extending it, and would have taken `VAULT_DIR` with
it.

### The limit, stated because it is easy to miss

The setting covers connectors Claude Code **fetches for itself**, which is what
a terminal session in a container does. A cloud host or the desktop app can
deliver connectors in-process instead, and neither the key nor the variable
touches those ([docs](https://code.claude.com/docs/en/mcp)). `preflight.sh`
asserts the configuration, which is not the same as asserting the outcome. The
check that settles it is `/mcp` in a live session, with `vault-tools` as the
only server listed.

### The general lesson

This repo's whole design is "each surface is missing one leg", and it enforces
that with mounts, deny lists and a startup tripwire — three mechanisms that all
describe **this machine**. A connector is granted somewhere else entirely, to an
account, and arrives without touching any of them. Anything that reaches a
session through the login rather than through the filesystem is invisible to
every control here.

The find took one question to a live agent: *what tools do you have?* Nothing in
the repo answers it, because everything in the repo describes what it configured
rather than what arrived. Ask a new surface that question before trusting any
paragraph written about it.

## `.obsidian/` is config that runs

**2026-10-04.** `vault-claude` was denied writes to `.claude/**`, `.mcp.json`,
`AGENTS.md` and `CLAUDE.md`, and nothing under `.obsidian/`. `vault-mcp` already
refused every dotted path, and `hook-stamp.sh` skips them, so the agent was the
one writer in the vault without the rule.

The gap is the same class as `.claude/**`: a persistent compromise reached
through a config directory. It lands somewhere worse.

1. An injected note in `Clippings` or `4. Inbox` has the agent write
   `.obsidian/plugins/<id>/main.js` and `manifest.json`, and add the id to
   `.obsidian/community-plugins.json`.
2. `ob` uploads both, because Sync carries `.obsidian` (see
   [Deferred: skills authored in Obsidian](#deferred-skills-authored-in-obsidian)).
   The Mac and the iPhone download them.
3. At the next launch the plugin runs. Desktop plugins have full Node and
   Electron access, so the result is arbitrary code on the Mac. It would also
   read anything Obsidian decrypts in memory, which rules out a sealed-notes
   plugin on any vault an agent can write config into.

Step 2 depends on the per-device "Vault configuration sync" toggles for plugins,
which have not been checked. The deny does not wait on that answer.

**What was done.** One rule: `Edit(./.obsidian/**)`. `Edit` rather than `Write`,
for the reason in [the snapshots deny](#the-snapshots-deny-that-was-not-one).
There is no `Read` deny. Nothing under `.obsidian/` is secret, and `app.json`
tells the agent how the vault is configured. The root only, because Obsidian
reads no other `.obsidian`.

**Not done here, and why.**

- *The Sync toggles.* Turning off plugin sync on every device and in
  `ob sync-config` would stop a planted plugin spreading even past a writer that
  slips the rule. It is device configuration, not repo state, so it is an open
  question below until someone checks each device.
- *Claude Code on the Mac.* Same gap, with Bash on top. Its settings live
  outside this repo.
- *The Obsidian CLI.* Obsidian 1.12+ can expose a CLI whose `eval` runs JS in
  the open app. It stays off on the Mac; nothing here can enforce that.

---

## Monitoring: Beszel behind a socket proxy

**2026-10-29. Prompted by the homelab taking on more services, and the
question that comes with that: when is this box no longer big enough?** The
[open question](#open-questions) below had called monitoring the largest gap
since the first build. The [`dashboard`](../dashboard/) narrowed it on
2026-08-29 but was *pull*: it answered when you looked. Capacity is the
question you do not think to look at until something has already been
OOM-killed.

What was wanted, in order of how much it mattered:

1. **History.** A trend, not a snapshot. "Memory is at 70%" says nothing;
   "memory has climbed from 55% to 70% over three weeks" says to act.
2. **Push.** Alerts when a threshold is crossed, and a weekly digest whether or
   not one was, so a slow drift gets read.
3. **Something that fires when the box is off.** Anything on the NAS goes
   silent when the NAS does.
4. **Cheap.** This host already overcommits: the `mem_limit` values in the
   compose files add up to more than its free RAM. Monitoring must not be what
   makes that worse.

### Options assessed

**Beszel, plus Healthchecks.io, plus QTS's own Notification Center. Chosen.**
Beszel is a Go hub and agent: 13 MB and 5 MB resident on an idle test run,
with the socket proxy at 3 MB. It keeps 30 days
of history at decreasing resolution, emails threshold alerts, and has two
features that fit this repo's existing designs closely: trusted-header login
(the dashboard's identity model, unchanged) and an outbound heartbeat (a
dead-man's switch without opening anything inbound). Healthchecks.io is the
off-box half, and the only part that works when the NAS is off. QTS already
watches SMART, volumes and temperatures, so it keeps that job.

**Extend `dashboard/`.** It already holds the socket, so the socket count would
not change. Rejected, because the cost lands in the wrong place.
`dashboard/`'s stdlib-only rule and its closed verb list exist because it holds
the socket *with write access*. A time-series store, charts and an alert engine
would grow the process that can deploy, to add a feature that only reads. It
would also still need the off-box check.

**Netdata.** Hundreds of alerts with no configuration, which on a personal NAS
is mostly noise to tune out. Per-second collection costs measurable CPU on a
4-core Celeron, and it idles at 150-300 MB. That is the monitor competing with
what it monitors. Rejected on cost.

**Prometheus, Grafana, node-exporter, cAdvisor.** The standard answer, and four
containers to keep current for one host. cAdvisor alone is known to be
CPU-hungry on low-end hardware, and a TSDB needs its retention sized. Rejected
as more system than the question needs.

**Uptime Kuma** and similar. Up or down, not how full. It answers a different
question. Healthchecks.io covers the up-or-down question here, from outside.

### The socket, a fourth time

Beszel's agent wants the Docker socket for per-container CPU and memory, and
upstream's compose example mounts it `:ro`. **That `:ro` restricts nothing**: it
stops the container replacing the socket file, not writing to the API behind
it. Mounting it that way would have made a third-party agent root-equivalent on
the host.

The answer is the one [the dashboard decision](#the-dashboard-and-the-docker-socket)
rejected for itself, for the reason it gave. *"A read-only socket proxy. The
usual answer, and correct for a dashboard that only reads."* This is a
dashboard that only reads. `wollomatic/socket-proxy` mounts the socket, has
**no network at all** (`network_mode: none`), drops every capability, runs on a
read-only root, and serves the agent a filtered unix socket. It allows GET on
four anchored paths: `/version`, `/info`, `/containers/json` and
`/containers/<hex id>/stats`. Those are exactly the calls the agent makes at
the pinned version, minus the ones it makes only for Podman or for image
checks.

What that refuses matters more than what it allows. **`inspect` returns every
container's environment**, and this repo's environments hold `MCP_TOKEN`, the
WorkOS client secret and a Tailscale auth key. The proxy refuses inspect, logs,
exec, image routes and every write. That was checked against a running stack,
including `/v1.47/` prefixes and `..` segments, and the results are in
[`monitoring/README.md`](../monitoring/README.md#trust-boundary). The hub's own
container-logs and container-inspect routes are also switched off
(`CONTAINER_DETAILS=false`), so the UI does not offer what the proxy would
refuse.

`tecnativa/docker-socket-proxy` was the obvious alternative. It was rejected
because it listens on TCP, so the agent would need a network to reach it.
`wollomatic/socket-proxy` can serve a unix socket in a named volume only the
agent mounts, which is what lets both of them run with no network at all, and
its allowlist is a regex per HTTP method rather than per API section.

The vault-cron refusal still stands, for the reason it always gave: a cron job
gains nothing from the socket.

### Identity, and the trust it extends

The page uses the dashboard's model: a loopback bind, `tailscale serve` on a
second HTTPS port (8443), and the `Tailscale-User-Login` header matched against
a Beszel user's email. **The first version of this stack got two things wrong
here, and a cold review of the PR found both** before it merged. They are
recorded because each one reads as safe until you check it.

**The agent was on the host network.** Beszel's own example does that, to graph
the real NICs. But the host network includes the host's loopback, and two
listeners on loopback trust an identity header: this hub, and the dashboard at
`127.0.0.1:8088`. The dashboard's only CSRF defence is a required custom
header, which stops browsers and nothing else. So a compromised agent image
could have called the dashboard's `logs` verb, which shows note contents, and
its `restart` and `deploy` verbs, as you. That is exactly what the socket
proxy exists to refuse. The agent now has **no network at all**
(`network_mode: none`). It needs none: the hub reads it over a unix socket and
it reads Docker over another. The cost is the host network graphs. Everything
else Beszel shows is host-wide from inside a container.

**The hub believed the header from any peer.** With `TRUSTED_PROXY_IPS` unset,
Beszel honours it from everything that can connect. The loopback publish
covered the host, but not the compose network, where the reporter sat. A
container there got your account's token with a header and no password, which
made the reporter's carefully readonly credential beside the point. The hub
now honours the header only from the network's gateway, which is where
connections through the loopback publish arrive from, and the subnet is pinned
so that address is stable. Both directions were checked on a running stack:
the header through `127.0.0.1:8091` signs you in, and the same header from a
container on the network gets 401.

*This reverses a rejection made in the first version*, which said pinning
`TRUSTED_PROXY_IPS` "bought nothing against the one third-party process that
can reach the listener". That was true only because that process was on the
host network, where it reached the hub through the published port like Serve
does. With the agent off the network, the third-party process cannot reach
the hub's TCP listener at all, and the reporter is the only peer left to
exclude. The cost is a hard-coded subnet on a host where Container Station
otherwise chooses subnets; `MON_SUBNET` exists for a collision. If Docker on
the NAS ever stops sourcing published-port connections from the gateway, the
header is ignored and the hub shows its password login, which fails closed.

What is left is the dashboard's own caveat: a process on the NAS that connects
to `127.0.0.1:8091` can claim to be you. On this hub, "you" is an admin, which
can manage systems and alert targets (including webhook URLs), mint agent
registration tokens, and read graphs. It cannot reach the vault or act on a
container.

**No admin password in the environment.** Beszel can create the first account
from `USER_EMAIL` and `USER_PASSWORD`. That leaves the superuser password in
the hub container's config, where `docker inspect` shows it to anything holding
the socket. It also creates the account with role `user`, not `admin`. The
first-run page does neither, so setup claims the hub there, immediately after
the first deploy, before anyone else on the tailnet can.

*Rejected: a path under the dashboard, `https://kyles-nas.tail3df177.ts.net/monitoring/`.*
Beszel supports a base path, so this would have worked, and one URL is tidier
than two. But a path shares the dashboard's origin, and the browser's
same-origin policy is the only thing between a page's script and another page
on that origin. A script bug in Beszel's front end, which is third-party code
this repo does not review, could then send the dashboard's required
`X-Homelab-Action` header itself and press its deploy buttons as you. Port 8443
is a different origin, so the browser keeps them apart. Cookies are not
separated by port, so none of this would protect a cookie; the dashboard sets
none. The cost is a second URL to remember.

*Rejected: the systems list as a file in git.* Beszel syncs systems from a
`config.yml` in its data directory, which would have made the one system
declarative. But with no users yet that sync fails and the hub restarts in a
loop, so the first-run page above never comes up. The system is added over the
API by `homelab setup monitoring` instead, after the account exists; see
below.

### The weekly report: why this repo's own code

Beszel has alerts and no digest. The report needed this repo's judgement
applied anyway: "memory average 80%" is a different finding on a host that
already overcommits. So it is a small Go program, under the same conventions as
the other Go stacks.

- **API, not the database file.** Reading Beszel's SQLite directly would need
  a non-stdlib driver, couple the report to the schema, and mean reading a live
  WAL-mode database from a second container. The API needs only a login.
- **A `readonly` account, enforced by the reporter.** It refuses any other
  role, so the reporter's password is worth one dashboard view. The costlier
  secret in the same `.env` is the SMTP app password. (Until 2026-12-05: the
  reporter and the hub now send through the mailer and hold no mail
  credential. See [One mailer for every sender](#one-mailer-for-every-sender).)
- **Thresholds are constants**, for the reason in `report.go`: a threshold
  raised quietly in an untracked file is a report that stops saying the thing
  it exists to say.
- **No alert history.** Beszel's `alerts_history` is readable only by its
  owner. The report computes its own findings from the stats rather than
  reporting which of your alerts fired.
- **A shell script with `curl` and `jq` was rejected.** The work is averaging,
  peak-finding and a days-until-full projection over a month of samples. That
  is the case [runtime-node-not-bun-or-go](#runtime-node-not-bun-or-go) says a
  compiler earns its keep on.

### Setup as code

**Added 2026-10-29, the same day.** The first version's setup was eleven
numbered steps, seven of them clicks in Beszel's UI: claim the hub, add the
system, copy the key, create the reporter, mail settings, notification
address, and eight alert thresholds typed from a table. That worked once.
The question was what happens on the second time, which is a restore, done
from a README that may by then be a Beszel upgrade behind.

`homelab setup monitoring` does all seven, plus the data directories and the
Serve proxy, and is re-runnable: a configured hub is left untouched (unless
you run it with `--password` and type an SMTP password, which re-applies it;
since 2026-12-05 `--password` points the hub at the mailer instead, and no
SMTP password is asked for),
and an empty one is rebuilt. The pieces, and why each is shaped as it is:

- **The hub half is Go, in the reporter's image** (`homelab-report -setup`,
  `monitoring/setup.go`). It runs on the compose network, where the identity
  header is refused, and signs in with your password or a token. It can also
  be tested like the rest of the module. Bash does what only the host can:
  the directories, `tailscale serve`, writing `.env`, and fetching the token.
- **Re-runs sign in by the identity header** (added 2026-11-17). At first
  every run asked for your Beszel password, because no admin password is
  kept. But a process on the NAS can already be you by sending
  `Tailscale-User-Login` to the loopback publish (the trust boundary accepts
  that), so asking for the password bought nothing on a configured hub. Bash
  now fetches your account's token that way and hands it to the Go half on
  stdin. That token is your account, not the `/_/` superuser, so the three
  superuser steps still need the password: the claim (an empty hub directory
  asks up front), repairing the reporter (setup stops before its first write
  and bash asks), and the mail settings (only with `--password`). If Docker
  ever stops sourcing loopback connections from the gateway, the header fails
  and setup asks for the password, as before.
- **No new-login emails for dashboard accounts** (added 2026-11-17). PocketBase
  emails an account "Login from a new location" on a password sign-in from an
  unseen address and user agent, and each setup or report container is one.
  The reporter's address is on `.invalid`, so its emails bounced to Kyle; his
  own account got them on setup runs too. Considered: keeping the reporter on
  one address (compose cannot pin a `run` container's IP), or giving it a
  real mailbox (someone then reads noise). Chosen: setup turns `authAlert`
  off for the `users` collection, which is per collection, so his dashboard
  account loses it too; that costs little, because his browser signs in by
  the identity header (an auth-refresh, which never alerts) and setup now
  impersonates his account from the superuser instead of signing in to it by
  password. The `/_/` superuser keeps its emails: a superuser sign-in from
  somewhere new is the alert worth having. `MON_HUB_LOGIN_ALERTS=off` in
  `.env` records it, since a run with no password cannot read the setting.
- **Secrets on stdin, never in `.env`.** Your Beszel password and the hub's
  SMTP app password are typed, piped from a shell builtin, and discarded; the
  hub keeps its own copy of the SMTP password in its database, which is the
  point of typing it. A flag or an environment variable would show in a
  process list or in `docker inspect`. Since 2026-12-05 there is no SMTP
  password to type: the hub sends through the mailer, and setup writes its
  username and password as empty so an old App Password is cleared. The reporter's password is generated and goes straight to
  `.env`; nobody needs to know it.
- **Alerts are a file, applied exactly.** `monitoring/alerts.json` is embedded
  in the binary. Setup removes any alert not in it, so a threshold changed in
  the UI does not survive the next run. That is deliberate: the place to
  change a threshold is a commit. `alerts_test.go` checks the file against
  the report's ACT constants, and its names against Beszel's alert list,
  because the hub accepts any name and a typo would never fire.
- **Written, not applied, for the dashboard.** Setup fills in
  `DASH_MONITORING_URL` but does not restart the dashboard. The shared
  contract forbids restarting another stack as a side effect.
- **The trust-boundary tables are now CI.** `monitoring/scripts/e2e.sh` runs
  the pinned images, runs setup twice (asserting the second run changes
  nothing), and turns the README's hand-checked tables into assertions: the
  identity header from loopback, from a network peer and for an unknown email,
  and every row of the socket proxy's allowlist. It was confirmed to fail
  (five rows) with the allowlist widened to `.*`.

**The order is the security, and the first version got it wrong.** A cold
review of the PR found that setup ran `tailscale serve` before it asked for
the password, so the hub sat unclaimed on the tailnet while the operator
typed, and stayed there if the run was interrupted. Setup now refuses what it
can before changing anything, takes the secrets, claims the hub over the
compose network while it is still loopback-only, and serves it last. The same
review found the `MON_APP_URL` default of 443 would have repointed the
dashboard, a reporter address colliding with a real account would have been
silently demoted, and the hub's `user_settings` hook was overwriting the
alert addresses on create. Each is now a refusal or a fix with a unit test,
and e2e checks the refusals, the ordering and a full restore.

What it does not do, and why:

- **Healthchecks.io.** It has an API, but scripting it would mean keeping a
  Healthchecks API key in `.env` for a once-per-install step.
- **QTS Notification Center.** A GUI, with no API this repo should depend on.
- **Creating the Gmail app passwords.** Google offers no way to. (Moot since
  2026-12-05: there are none. Revoke the two that existed.)

The cost is more coupling to Beszel's internals. Setup uses its first-run,
alert and settings endpoints, on top of the stats format the report already
reads. The e2e run against the pinned images is what keeps that safe: a
Beszel upgrade that changes any of them fails in CI rather than mid-restore.

### The cost, stated plainly

- **Three more third-party images**, pinned by tag and digest. Upgrades are
  manual, and the stats JSON the report decodes is Beszel's internal format.
  A rename upstream shows up as zeros, not as an error. 0.21.1 already
  deprecates the GB memory fields the report reads. They are still populated
  there, but the upgrade that drops them needs `beszel.go` changed with it.
- **About 480 MB more `mem_limit`** on an overcommitted host, against about
  20 MB measured on an idle test run (the NAS, with a month of history and more
  containers, will use more). The limits are set so a leak in the monitor
  cannot be what tips the host over.
- **History outside the off-site backup.** The hub's data directory holds 30
  days of samples, which are lost with it. Its configuration is not: see
  [Setup as code](#setup-as-code) above.
- **No host network graphs.** The price of the agent having no network.
- **No SMART from Beszel.** The agent runs unprivileged, and SMART needs root
  and raw devices. QTS covers it.
- **The loopback trust above**, extended to one more listener. No longer to one
  more third-party process: the agent has no network to reach it from.

---

## A Gmail connector for send-as

**2026-10-29.** [`gmail-mcp`](../gmail-mcp/) is a second internet-facing MCP
server, built for one gap: claude.ai's hosted Gmail connector always sends from
the account's default address, and the mailbox has a verified "Send mail as"
alias that mail needs to go out from. Gmail's API sends from any verified alias
when the `From` header names it, so the server sets that header and refuses
any address that is not a verified alias. Gmail does not reject an unknown
`From`; it rewrites it to the default and sends, so the refusal is the feature.

### Rejected: forking an existing Gmail MCP server

The obvious starting point was a popular Python Google Workspace server. It does
far more than this needs (Calendar, Drive, Docs, Sheets, Chat, its own OAuth
callback server), and it includes telemetry code, which is what prompted
this. A connector holding a token that can send as you is the last place to
audit someone else's much larger codebase for what it sends home. This one is
about 2,300 lines of Go plus 1,600 of tests, and its
only outbound path is an allow list of four hosts (`egress.go`), so "no
telemetry" is enforced by the transport rather than promised by a setting.

### Rejected: TypeScript with its own authorization server

The first draft, written the same day, was TypeScript: a self-contained OAuth
2.1 authorization server (DCR, PKCE, its own `/authorize` and `/token`) plus a
Google consent callback on the public hostname. It worked against mocks, and it
was the wrong shape for this repo. It re-opened two settled questions at once:
[the runtime](#runtime-node-not-bun-or-go) (Go, because a compiler earns its
keep on an internet-facing server), and
[`vault-mcp`'s choice not to run an authorization server](../vault-mcp/README.md#why-not-an-authorization-server-of-our-own),
which put everything dangerous in WorkOS. Rebuilt in Go on `vault-mcp`'s
pattern instead.

### The same WorkOS tenant, so audience is the control

Both connectors are resources on one AuthKit tenant. One identity, one sign-up
switch to keep off, one subject id. The cost is that a token for either is a
valid tenant token, and only the audience check separates them: without it a
vault token opens the mailbox. `TestVerify` asserts that case by name.

`OAUTH_ALLOW_ANY_SUBJECT` was **not** carried over. One person's mailbox has no
legitimate second user, so the switch could only ever be a mistake.

**The client is pinned as well**, which `vault-mcp` does not do. Audience and
subject say who and for which resource, not through which app: any MCP client
that registers on the tenant can ask for consent and receive a token with your
subject and this audience. `OAUTH_ALLOWED_CLIENTS` pins the token's
`client_id` claim to claude.ai's client, fail closed. Added after the PR's
adversarial review, the same day.

The first real connect showed that claude.ai's `client_id` is its client
metadata URL, `https://claude.ai/oauth/mcp-oauth-client-metadata`, not a
`client_...` id, and that every claude.ai connector shares it. So the pin
keeps out other apps on the tenant and nothing more: whose claude.ai account
the connector is in is left to the subject check. The value is now the
default in `.env.example` rather than something learned from the first
refusal.

### Google consent off the public hostname

Gmail access needs a Google refresh token, which needs a consent redirect. The
TypeScript draft received it on the Funnel hostname, so a public endpoint
existed only to be used once. Instead `gmail-mcp -login` runs in a one-off
container and the redirect is a loopback address. Google "Desktop app" clients
accept any loopback redirect, so no public URI is registered anywhere.

As first written, port 8765 was published to the NAS's loopback, the browser
reached it through `ssh -L`, and pasting the redirect address into the terminal
was the fallback. **Reversed 2026-10-31**: the NAS's sshd refuses `-L`, and
`lircd` holds 8765 there, so neither half of the forward works on this host. Paste-back is now the documented route and needs no
published port at all. The default moved to 8766 so the forward still works,
unmodified, on a host that allows it. `-login` refuses (and revokes the grant) if consent came
from another account, a Gmail scope was unticked, or Google granted a scope it
never asked for; every refusal after the code exchange revokes.

The token is sealed with AES-256-GCM under a key in `.env`, so the data
directory alone opens nothing. That is a speed bump against a stray copy of the
directory, not protection from someone with the NAS: `.env` sits beside it.

### What this costs, stated plainly

- **A second internet-facing stack**, its own Funnel node and tag, and a Google
  Cloud project to keep alive.
- **The three legs, in claude.ai.** Untrusted mail, the vault connector and
  `send_message` can share a conversation. The hosted Gmail connector already
  made that true; send-as is the only new capability. The control is client
  side: `send_message` on "Ask". The two Claude Code agents are unaffected, since
  [they disable every account connector](#the-connectors-nobody-configured);
  confirm with `/mcp` after adding this one.
- **Untested against the real services** at the time of writing. No image was
  built and no real Google or WorkOS call was made; the first `-login` and the
  first connector sign-in are the first end-to-end runs.

---

## Remote Control disconnects

Recorded 2026-10-30, after the phone lost `vault-claude` more than once. The
cause of those particular disconnects was never seen, and that is the first
finding: **nothing kept it.** tmux closes a pane when its process exits, the
pane was the only place `claude remote-control` said why it stopped, and the
container restarted into a healthy agent with an empty history. A recurring
fault that leaves no trace cannot be fixed, only guessed at.

### What the pinned version did

Read from the 2.1.226 binary itself, since the docs describe the current
release. Server mode has two kinds of failure, and the supervisor handled only
one:

- **The server gives up and exits.** About ten minutes unreachable, or ten
  minutes of persistent errors, then the process ends. tmux ends with it,
  `agent.sh` exits, and `restart: unless-stopped` brings up a fresh server the
  phone reconnects to by itself. This path already worked.
- **A session crashes and the server lives on.** In the default `same-dir`
  mode the server logs `Session failed`, returns to idle, and does not serve
  that session again. The phone shows a disconnect. Nothing has exited, so
  nothing restarts. Claude Code 2.1.238 changed this: the server serves a
  crashed session again on its next message.

The second is the likelier fit for a disconnect that recurs while the NAS and
its network are fine, but it is an inference from the code, not an observation.

### What was built

- **The pin moved to 2.1.308**, the `stable` dist-tag that day, which has the
  crash recovery. It still exits after about ten minutes unreachable, except
  while it serves a project thread session, when the 2.1.308 binary keeps
  retrying instead. Whether this deployment ever serves one is unverified.
  Its startup prompts — enable Remote Control, trust the directory, pick a
  spawn mode — are each answered once and saved in `home-agent`, the same as
  before, so a recreate should not stop on one. If it does, the container
  will show as up and healthy and sit at a question; the
  exit report below will not fire, because nothing has exited. Attach once
  after the first deploy of a new version.
- **`supervise-rc.sh` keeps the reason.** It sets tmux's `remain-on-exit`
  before the pane exists, waits for claude's pane — by pane id, not whichever
  pane is active — to die, and prints its last screen to the container log.
  `docker logs vault-claude` after a disconnect now says what the server
  printed last. Both agents exec into it, so the fix cannot land in one and
  not the other. It first exited after that report and left the restart to
  Docker; see the reversal below.

### Rejected

- **Scraping the pane for a "disconnected" status and restarting on it.** The
  status text is undocumented UI that changes between releases, so the check
  would rot silently. A false match restarts an agent mid-run, and a missed
  match is the status quo. Wanted only if the logs show a failure where the
  server stays up and stays broken — which the exit report will now reveal.
- **Restarting the agent on a timer.** It would clear a wedged session within
  an interval, and interrupt a working one on the same schedule. The pairing
  survives a restart, but the run in progress does not.
- **An in-container retry loop instead of a container restart.** It would
  duplicate `restart: unless-stopped` and lose what a restart guarantees: a
  fresh process tree and a re-run of every guard in `agent.sh`. **Reversed
  2026-10-30, the same day** — see below.

### Reversed 2026-10-30: restart inside the container, so it can be unhealthy

The first version left one failure with no alert, and it is the one that needs
a person. An expired login makes `claude remote-control` exit within a second
of starting. Docker restarted the container in a loop, and a container that
is never up for longer than a second is never judged by a healthcheck — so
[monitoring](#monitoring-beszel-behind-a-socket-proxy)'s *Container Health*
alert, which emails after ten minutes unhealthy, could not fire whatever the
agents' healthcheck said.

What changed the answer was asking what an alert would need, not what a
restart guarantees. `supervise-rc.sh` now restarts claude in its pane with
`tmux respawn-pane`, after 10 s, doubling per run shorter than five minutes,
up to 5 min. The container stays up. It writes a verdict on every poll, and
the compose healthcheck (`rc-health.sh`) reads it: unhealthy once claude has
exited twice in half an hour, or if the supervisor stops writing.

The rule is a count of exits, not the current run's uptime, and the first
draft had it the other way. "Exited and not stayed up five minutes since"
handled a dead login, which exits in a second. Review then pointed out that
the two slow failures — server unreachable, persistent errors — each take
about ten minutes per run, so every run passed five minutes, read as
recovered, and a lasting outage flapped between verdicts without ever holding
unhealthy for the alert's ten minutes. Counting exits treats both shapes the
same: one exit (a blip, a `Ctrl-c`) stays healthy; a dead login is unhealthy
from its second exit, seconds in; an outage that outlasts the ten-minute
give-up is unhealthy from its second, about twenty minutes in. Docker's three
checks a minute apart and the alert's ten minutes then add about a quarter of
an hour before the email.

**The verdict file is in the agent's home, and the healthcheck treats it as
hostile.** The first draft kept it in `/tmp` on the reasoning that forging it
would only hide an outage. Review proved that wrong. The healthcheck runs as
the agent's uid every minute, outside Claude Code's permission rules, and fed
the file's first field to bash arithmetic — which evaluates `$(...)` inside an
array subscript. A line like `PPID[$(cmd)] healthy x` ran `cmd`. Neither tool
policy denies Write under `/tmp`, so either agent could have used its Write
tool to turn the healthcheck into the shell its `Bash` deny withholds. The
file now lives at `/home/app/.rc-health`, where both policies deny Edit and
so Write, and `rc-health.sh` rejects any line that is not exactly
`<digits> healthy|unhealthy <printable text>` before using any of it. Either
alone would close it; both are there because the first is a permission rule
and the second does not depend on one.

What the rejection protected, and what it costs now:

- **A re-run of the guards in `agent.sh` and `research.sh`.** They check the
  tool policy and the move tool's registration, and research's refusal to run
  with the vault mounted. Those are fixed at container start — a mount cannot
  change without a new container — so re-running them per respawn would check
  the same things again. They still run on every container restart, which a vanished pane, a
  failed respawn, a deploy and a reboot all still cause.
- **A fresh process tree.** Lost for a respawn, which starts a new `claude` in
  an old tmux server. The tmux server holds no Claude state, so this is the
  smaller loss.
- **One restart policy.** There are now two — the supervisor for claude, and
  `restart: unless-stopped` for the supervisor. They nest rather than overlap.

Still unseen by the healthcheck: a claude that runs but does not serve, and
one waiting at a startup question. It watches exits, not the connection. The scraping rejection above still
applies, and so does its condition for revisiting it.

---

## The root README no longer says what is deployed

Recorded 2026-10-30. The stacks table in the root README had a **Status**
column — *Running*, *New, not yet deployed*, *In progress* — and it was a
promise this repo cannot keep. Deploy state lives on the host and changes
without a commit, so the column was correct only for as long as nobody deployed
anything and then quietly wrong, in the one file a reader checks first. A table
that is sometimes right about what is running is worse than one that never
claims to be: it invites the reader to trust it.

The column is gone. Each row now says what a stack *is*, which is a property of
the repo and changes in the same commit as the code. Where the status cell
carried a durable architectural fact rather than a state, it moved into the
description: `vault-mcp`'s OAuth 2.1, and *tailnet only* for `dashboard` and
`monitoring`. `fishing/` keeps the one state fact that is structural — it has no
directory here — because its missing link already said so.

Three things already answer "what is running", each closer to the truth than a
hand-maintained table: `docker ps`, the [`dashboard`](../dashboard/) that reads
the Docker socket, and each stack's own README for how far it has been taken.
The root README now points at them instead of competing with them. The opening
paragraph's claim changed with it: one place that says what each stack **is**,
not what is **deployed**.

### Rejected

- **Keeping the column and updating it on deploy.** The discipline it needs is
  exactly the discipline that fails — a deploy is a host action with no commit
  attached, so the update depends on remembering after the interesting part is
  over.
- **Generating the column from `docker ps` into the README.** A committed
  snapshot of live state is stale the moment it lands, and it puts host state
  in git history for no reader's benefit. The dashboard already renders this
  live, which is where a live answer belongs.

---

## `docs/` for the operational detail, a landing page for the README

Recorded 2026-10-30, the same day as the Status column, because it is the same
problem one level up. The root README had grown to 260 lines and four audiences:
someone who just found the repo, someone SSH'd into the NAS at 1am, someone
writing a stack that touches the vault, and someone wondering why CI is
arranged the way it is. It served the last three well and the first one not at
all. Whoever lands on a repo first reads the top of its README, and the top of
this one was a QNAP volume-path trap.

Four files came out of it, under `docs/`:

| File | Was |
|---|---|
| `docs/host.md` | *The host* and *Reaching the host* |
| `docs/shared-contract.md` | *Shared contract* |
| `docs/operating.md` | *Operating it* and the initial-clone recipe |
| `docs/ci.md` | *CI* |

The text moved **unchanged** apart from link depth and heading level. That was
the point: it is checked-against-the-host prose, and a reorganisation is the
worst moment to also start editing it. What stayed in the README is what
someone needs in the first thirty seconds — what this is, the stacks table, how
to SSH in, three commands, and a map of where everything else lives.

### The cost, which is real

The shared contract is cited by name from about twenty places —
`vault-mcp/vault.go`, `vault-mcp/stamp.go`, `vault-mcp/main.go`,
`obsidian-vault/scripts/hook-stamp.sh`, `bin/homelab`, two `.env.example`
files, and a `_comment` array — and most of them said *"the root README"* in
prose rather than linking. Every one was updated in the same commit, along with
the `README.md#the-host` and `README.md#shared-contract` anchors in
`monitoring/` and `vault-mcp/`. **A phrase repeated in twenty comments is a
path, and moving the file it names is a twenty-file change.** Worth knowing
before moving any of these again.

Two phrases were left alone deliberately, because `dashboard/README.md` quotes
them verbatim: *"`docker ps` is the ground truth"* and *"they share nothing
with the stacks above ... so the shared contract does not reach them"*. Both
stayed in the README, where the stacks table they refer to still sits
immediately above.

### Rejected

- **Leaving the shared contract in the README.** It is the section with the
  most inbound references, so moving it carried the most cost — but it is also
  the section a new stack is reviewed against, which makes it a document, not a
  landing-page section. Splitting the page and leaving its longest table behind
  would have produced a README that was still mostly reference material.
- **A GitHub wiki, or GitHub Pages.** Both put the prose somewhere a `git
  grep` cannot reach and a pull request cannot review, which breaks the one
  rule this repo actually enforces: a change carries its documentation in the
  same commit. [`AGENTS.md`](../AGENTS.md) only works because the docs are
  files in the tree.
- **One `docs/README.md` holding everything.** Shorter diff, same problem —
  four audiences in one file, and no useful path to cite from a code comment.

---

## Bases are documents

*2026-10-31.* `vault-mcp` reads, searches, lists, creates, edits and moves
Obsidian bases (`.base`) like notes. Every write is validated, none is stamped,
and none may be appended to. The model is told to read the vault's own syntax
reference — `BASES_DOC`, by default `1. Atlas/Systems & Workflow/Obsidian/Bases
Tips & Syntax` — before writing one.

### Why

The vault runs on bases now: the fishing reference alone has six embedded views
and four standalone ones. Through voice and chat they did not exist. A search
for "fly reference" found the note and never the view, `read_note` turned
`Fly Reference.base` into `Fly Reference.base.md` and reported it missing, and
asking for a new view of tasks had no tool to answer it.

### This revises the markdown-only rule, and why it survives

The [shared contract](../docs/shared-contract.md) said moving was the only thing
any surface did to a non-markdown file, and that a *read* would end the rule.
The rule's concern was this server becoming a general file server: bytes it
cannot reason about, code, configuration. A base is none of those. It is text a
person authors, the same way they author a note, and **the same YAML already
went through every tool here** inside a note's ```` ```base ```` block — read,
searched, created and edited, with no checks at all. The `.base` extension was
the only new thing. So the rule is revised rather than abandoned: attachments
stay move-only, `.base` is added as the one other text type, and the next
extension needs its own argument (that is an invariant in `vault-mcp/README.md`).

The contract was also already wrong in one place, found while making this
change: `vault-claude` has `Write` with no extension restriction, and the
vault's reference note tells it how to create bases on the NAS. It has been
writing them, unstamped, because `hook-stamp.sh` stamps `*.md` only. The
contract now says so.

### What was built

| | |
|---|---|
| Resolution | `.base` is the only extension besides `.md` that `resolve()` keeps as written. A bare title still means the note |
| Validation | `ValidateBase` in `vault-mcp/bases.go`. Refuses what stops a base loading: content over 256 KB; YAML that does not parse, repeats a key, or holds a second document; an empty file or a non-mapping root; a missing or empty `views` list; a view that is not a mapping or has no `type`; a filter that is not an expression or a single `and`/`or`/`not` group; and a defined key with the wrong shape (`formulas`, `properties` and `summaries` must be mappings, `order` and `sort` lists, `sort` entries and `groupBy` must name a `property`). A key with no value counts as absent, and aliases and `<<` merge keys are followed. Warns, on a write that succeeds, about what loads but renders wrongly: a `formula.x` with no definition, an unknown summary name, a sort direction other than ASC or DESC, an unknown top-level key. `edit_note` validates the whole edited file, not the replacement |
| Stamp | None. `stampFor` passes a base through untouched |
| Append | Refused, and `CAPTURE_NOTE` may not name a base |
| Exclusions | A bare-title exclusion covers the base of that name as well as the note |
| The pointer | `BASES_DOC` is checked at startup through `read_note`'s own path. Missing or excluded logs a warning and drops the pointer |

### Rejected

- **Stamping as top-level keys.** `agent-modified:` as a root key of the base.
  Obsidian re-serializes a base whenever a view is changed in the UI, and the
  reference note records that comments and formatting do not survive that; an
  unknown key is not documented to survive either. A stamp that disappears on
  the next click is worse than none, because it reads as covering what it does
  not.
- **A sidecar `.md` per base.** Rejected for attachments for the same reasons:
  it doubles the files to describe one Obsidian already shows, and Sync carries
  the pair as unrelated objects.
- **`create_base` and `edit_base` tools.** Identical semantics to `create_note`
  and `edit_note` — anchored edits, no overwrite, no delete — under a second
  name. Voice pays for every tool it has to choose between, and the extension
  already says which kind of file it is.
- **The syntax in the tool descriptions.** Every session would carry a page of
  YAML schema whether it touched a base or not, and it would be a second copy
  of a note the user maintains in the vault, drifting from it. The pointer
  costs one sentence and a read when it is needed.
- **Parsing the expressions.** Bases have their own expression language. A
  partial reimplementation would refuse valid bases, which is the one thing the
  validator must never do to a file Obsidian wrote. Only the structure the
  reference documents is checked.
- **Validating ```` ```base ```` blocks inside notes.** Same YAML, same failure.
  Not done because an `append_note` that refused a capture over a code block
  elsewhere in the note is the wrong trade on the main voice path. A candidate
  for `create_note` and `edit_note` only, if broken inline bases turn up.

### The cost, stated plainly

- **Bases are unstamped**, on every surface. A query over `agent-modified`
  misses every base an agent wrote. The snapshot commit and the audit line are
  the record.
- **A base can pass validation and still show an error banner.** A Duration
  given `.round()`, a regex with an unquoted `#` that still parses as YAML, a
  function that does not exist: none of these is visible without the
  expression language. The reference note is the defence there, which is why
  the pointer exists.
- **The validator is a reading of the reference note, not Obsidian's parser.**
  If the app adds a top-level key it is warned about, not refused. If the app
  starts accepting something the validator refuses, edits to that base fail
  until `bases.go` catches up.

## Links follow a move

Added 2026-11-01. This reverses the "no link rewriting" line in
[Giving the agent a move](#giving-the-agent-a-move).

A move through `move_file` is a `rename(2)` on the NAS. Obsidian never sees it as
a move — on every device it arrives through Sync as one file gone and another
new — so the app's own "update internal links" never runs. Until this change
every link to the old path stayed pointing at nothing. With the default
*shortest path when possible* format a plain `[[Title]]` survived a folder move,
because it matches on name, and that was the argument for leaving it. It does
not survive a **rename**, and nothing written as a path survives either: a path
wiki link (which Obsidian writes whenever a name is ambiguous), a markdown link,
or a relative link inside the moved note itself.

What changed the answer is triage at volume. A scheduled routine filing notes
out of `4. Inbox/` makes moves nobody watches one at a time, and a broken link
is invisible until someone clicks it, weeks later, on the phone. "Be careful
with renames" is advice a person can follow and a routine cannot.

### What was built

`Vault.MoveWithLinks` (`vault-mcp/links.go`). Before the rename it indexes every
file name in the vault and reads every note it may see. Each link is resolved
twice: against the vault as it is, and as it will be after the move. A link that
means the same file both times is left byte-for-byte alone; only one that would
break, or would start meaning a different file, is rewritten — its path only,
keeping the alias, `#heading`, `#^block`, the `!` of an embed and a markdown
link's title. Wiki links, embeds, markdown links (encoded or in `<…>`),
frontmatter links, and the moved note's own relative links are all covered; code
spans and fenced blocks are not touched.

- **Only the stamp goes on before the rename**, so the existing order, stamp the
  source and then rename, is unchanged. The destination is checked again after
  planning, because planning reads the whole vault and `ob sync` can land a file
  there meanwhile.
- **Every rewrite is written after the rename**, the moved note's own included,
  through `verifyUnchanged` and the stamp like any `edit_note`. The moved note's
  rewrite is computed for its new folder and name; written before a rename that
  then failed, it would be wrong in the note that stayed put, and a retry could
  not repair it. A collision with Obsidian redoes that one note's plan once; a
  second collision leaves it and says so.
- **One snapshot commit** carries the move and every rewritten note on the HTTP
  surface, so one `git revert` undoes the whole thing. Two caveats. Over stdio
  `MCP_SNAPSHOT=0`, so `vault-claude`'s moves, the triage routine's included,
  land in the session's Stop-hook commit, mixed with everything else that
  session did. And `--only` commits each note's whole file: a human edit to a
  relinked note that no snapshot had caught yet is committed under this
  server's name, and the revert undoes it as well. The commit's pathspecs are
  literal, and paths the snapshot repo ignores (attachments, under
  `EXCLUDE_ATTACHMENTS=1`) are left out rather than failing it.
- **The result names what changed** and anything left stale. A note that could
  not be written does not fail the move: the file has moved by then, and an
  error would invite a retry that cannot succeed.

### The boundaries it keeps

- **`AGENTS.md` and `CLAUDE.md` are never written.** A link in one that the move
  breaks is reported by name for a person to fix.
- **Notes in `MCP_EXCLUDE` folders are not read.** The exclusion promises this
  server never opens them, and a move is not a reason to break that. The result
  says those folders were not checked. Their *names* are in the index, because
  leaving them out could make a name look unique when it is not, and a rewrite
  would then point at the wrong note. A rewrite never writes one of those paths
  into a note: a link that could only be kept by naming the excluded file is
  reported instead. The `-stdio` surface has no exclusions, so `vault-claude`'s
  moves check the whole vault.
- **Resolution approximates Obsidian's**: path from the root, then relative to
  the linking note, then by name preferring the note's own folder and then the
  shortest path. That last tie-break is the part least likely to match the app
  exactly, so a rewrite never depends on it: a new link is a bare name only when
  the name is unique in the vault, and otherwise the full vault path. A link
  whose file the tie-break chose is reported rather than rewritten. Whether
  Obsidian also prefers an exact root path over a same-folder match is
  unverified.

### Alternatives

**A guard instead of a rewrite**: refuse a move that would break a link unless
the caller forces it, and list the notes. Smaller, and it kept the old rule that
a move touches nothing it was not asked to. Rejected because it turns every
rename into a second decision for whoever asked, and for a routine there is
nobody to ask — the guard would make the safe path the one that files nothing.

**Leave it to the caller**: folder moves only, never renames, check backlinks
first. Rejected for the same reason the guard was, with less protection.

### What it does not do

- **Canvases and bases are not rewritten.** A `.canvas` names files in JSON and
  a `.base` filters on paths in YAML; both still point at the old path.
- **A link added by Sync while the move runs is missed.** The plan is made from
  the vault at the start of the move.
- **Heading and block links are not checked against the note's content.** A
  move does not change headings, so this only matters for links that were
  already broken.

---

## Deleting moves to trash

*2026-11-02.* `vault-mcp` gains `delete_file` on the HTTP surface. It moves a
note, a base or an attachment into `.trash` at the vault root, and refuses a
file other notes or canvases link to unless the caller passes
`allow_broken_links` with the list of linkers the refusal named. This
**reverses "there is no delete tool"**, which had stood since the server was
first built and is quoted across this repo as the reason several other rules
exist.

### What changed the answer

The weekly grooming routine. It reads the vault, lists duplicates, dead notes
and orphans, and the user approves items by number. Everything it proposes can
be carried out through the connector except the item it finds most often: "this
note is a duplicate, delete it". The routine could only offer to move such
notes to an archive folder for a person to delete by hand in Obsidian, which
turns a one-word approval into a chore and leaves the archive folder as a
second, unreviewed inbox.

The old rule's reasoning was about recoverability and about the endpoint being
on the public internet: a stolen token, or a model talked into it, should not be
able to destroy notes. A move into `.trash` keeps that property. A token holder
could already empty a note's meaning with `edit_note`, or bury it with
`move_file`; a delete that keeps the bytes on the NAS and in git adds no
capability of that kind.

### What was built

`Vault.Trash` in `vault-mcp/trash.go`, served as `delete_file`.

- **`rename(2)` into `.trash/<original path>`**, Obsidian's own trash folder,
  so the path says where the file came from. A second delete of the same path
  is numbered rather than replacing the first, and the destination is re-checked
  immediately before the rename.
- **The link check refuses rather than rewrites.** A move can keep a link
  pointing at its file; a delete cannot. The refusal names every linking note
  so the user decides with the list in front of them. [Links follow a
  move](#links-follow-a-move) rejected a guard like this for moves, because it
  makes every rename a second decision and a routine has nobody to ask. That
  objection does not carry over: the grooming routine puts each deletion in
  front of a person, so the list of linkers joins a decision that is already
  being made. The override is `allow_broken_links` plus `linked_from`, the list
  the refusal named; a linker missing from it refuses again, so a caller cannot
  skip the refusal and a link added since is not covered. A check that cannot
  finish refuses too, and takes `allow_broken_links` alone.
- **Ambiguous links count for every candidate.** `[[Pike]]` with several
  `Pike.md` and none beside the linking note is settled by the tie-break that
  [Links follow a move](#links-follow-a-move) calls least certain to match
  Obsidian. Same-named duplicates are the grooming routine's main input, so a
  delete of either counts that link. A canvas counts when a file card shows the
  file, by its exact path.
- **A delete wants the file's own path.** A bare title means the file at the
  vault root; one that other visible files share is refused, because "delete
  the Pike note" over voice rarely means the root one. A path through a
  symlinked folder is refused too: the link index and the snapshot repo know
  the file by its real path, so the check would see no links and the commit
  would record nothing.
- **Paths are `move_file`'s**: `writablePath` with the attachment allow list,
  so the deny list and exclusions apply unchanged, `.trash` itself included.
- **Folders under `.trash` are created one at a time and checked with
  `Lstat`.** A symlink planted at `.trash` would otherwise carry the note out of
  the vault.
- **One snapshot commit of the vacated path.** `snapshot.sh` excludes `.trash/`,
  so the commit is a plain deletion whose parent holds the content. A file no
  snapshot ever took, such as a note Sync delivered after the last hourly run,
  has no history to record: `Snapshotter.Commit` leaves a vanished, untracked
  path out instead of failing on it, and that file's copies are Sync's and the
  NAS one.

### Rejected

- **Hard delete.** Shorter, and Obsidian Sync's *Deleted files* is the restore
  path either way. Rejected because Sync keeps attachments for only two weeks,
  and because the move costs nothing: it is what Obsidian itself does under
  "Move to Obsidian trash", and it leaves a copy on the NAS that does not
  depend on a service this repo does not run.
- **A dated `.trash` and a sweeper to age it out.** Considered so the NAS copy
  would not grow forever. Rejected once Sync's history was counted: it already
  restores to the original path and ages versions out by plan, so a sweeper
  would be a second deleter inside the synced vault — the thing
  [the scratch volume was moved out of the vault](#why-the-scratch-volume-is-not-inside-the-vault)
  to avoid — to tidy a backstop of small text files.
- **Rebasing PR 30.** It added `trash_file` for bases and canvases only, plus
  `delete_empty_folder`, on the `-stdio` surface, and kept notes undeletable on
  purpose. The ask here is the opposite on both counts: notes, from the
  connector. Its `.trash` approach is kept; its folder delete is not, because
  the no-directory-deletes rule still holds.
- **Rewriting links on delete**, by removing them or pointing them at a
  placeholder. Either edits notes the user did not ask to touch, in a way no
  later move can undo. Refusing and naming the notes leaves the choice with the
  user.
- **The `-stdio` surfaces.** `vault-claude`'s tool policy lists the MCP tools it
  may call, and nothing in that session asked for removal; adding it there is
  a separate decision about that policy. `vault-research` keeps the scratch
  sweeper as its only remover. The cost is that removal lands on the surface
  whose client has web access. It is accepted on the argument above: a move
  into `.trash` adds nothing a token holder could not already do with
  `edit_note` or `move_file`.

### What it does not do

- **Restore.** Obsidian Sync's *Deleted files* does that, on any device, to the
  original path, for whatever Sync carried: every note, and other files as far
  as its file-type settings and size cap allow. Nothing here reads, restores
  from or empties `.trash`; the NAS copy and `git show <commit>^:<path>` are
  backstops.
- **Empty the trash.** Nothing on the NAS empties `.trash`; it grows until
  someone clears it by hand. `vault-claude` is denied reading it
  (`Read(./.trash/**)`), so trashed duplicates stay out of that agent's
  searches.
- **Check bases** for references to the file. A base filters by property and
  folder rather than naming files.
- **Delete folders.**

---

## Reads look a note up by name

2026-11-15. `read_note` said "by title or path", but `resolve()` only ever read
a reference as a path from the vault root, so a title meant the root note of
that name. A voice session found `1. Atlas/Fishing/Fishing Shopping List.md`
with `search_notes` and could not open it: it dropped the `1. `, which the
result line `- 1. Atlas/...` made look like list numbering, and then tried the
bare title, which named a root note that does not exist.

### What was built

Search and list replies quote every path. A reference that holds no file is
looked up by name in `vault-mcp/locate.go`: any note or base whose path ends
with it, case ignored. A folder or file name given without its number prefix
(`1. `) matches one that has it; one given with a number must have the same
number. One match is read and its path named in the reply; several are
refused, each named; none is not found, as before. The literal path always wins, so nothing that resolved
before changes meaning. [vault-mcp/README.md](../vault-mcp/README.md#finding-a-note-by-name)
has the rules.

### The boundaries it keeps

- **Only tools that need the file to exist**: `read_note`, `search_notes` with
  `note`, `edit_note`, and the `BASES_DOC` check. `append_note` and
  `create_note` create at the literal path; a lookup would turn "start a note
  called X" into an edit of another X.
- **An append that would create a namesake is refused.** Review found the
  sequence the lookup invites: read X by name, append to X, and a new root X
  now shadows the real one for every read after. The refusal names the real
  note's path. `create_note` only warns, since a same-named note in another
  folder is ordinary and creating is what it asks for.
- **A number the caller gave is kept.** Stripping it on both sides made
  `edit_note "2. Areas/Plan"` write `1. Atlas/Plan` when that was the only
  Plan. The lookup forgives a dropped number, never a different one.
- **Not move or delete.** "A delete wants the file's own path" above still
  holds, for the same reason: a name that matches a second file is a delete of
  the wrong one. A move is the same risk with a destination attached.
- **The walk is the search's walk.** Dotted folders, `MCP_EXCLUDE` and
  symlinks out are skipped, and a hidden file does not count towards an
  ambiguity, so the lookup is no oracle over what voice cannot see. A symlink
  into a dotted folder is skipped like the folder; review found one into
  `.claude/` readable by a bare title, and by its own path before this change,
  so `resolve()` now refuses any reference that lands in `.claude/`. An
  unreadable folder or the search cap ends the lookup as not found rather than
  opening the first match of a partial walk, and the server logs why.

### Rejected

- **Only quote the paths.** Fixes this caller and leaves the description
  promising title lookup that does not exist; the next caller to say "the Pike
  note" hits the same wall.
- **Resolve every reference by name, writes included.** Unifies the rule, and
  makes `append_note "Packing list"` land in whichever folder already has one.
- **Suggest the path in the not-found error and stop there.** Costs voice a
  turn for an answer the server already has when the match is unique.

## Ad hoc builds: a sidecar, tailnet only

**2026-11-23.** The mac studio's sessions build apps the owner wants on his
iPhone the same day, often apps with no App Store Connect record. `app-store
adhoc` ([`mac/app-store`](../mac/app-store/)) signs one for ad hoc
distribution, and [`mac/builds`](../mac/builds/) serves the `.ipa`, its
manifest and an install page at `https://builds.<tailnet>.ts.net`, to the
tailnet only. The runbook is `docs/mac-studio.md`, "Ad hoc builds".

### Why a sidecar, not the Studio's own node

Safari installs an ad hoc build only from a manifest served over HTTPS with
a valid certificate, and `tailscale serve` gives one for a tailnet name. The
Studio's own `tailscaled` could serve it, but that daemon runs as root and
holds the node with Tailscale SSH and Screen Sharing behind it. Letting
`worker` configure it means making worker its operator, and then any session
could change what the Studio's node serves, Funnel included. A sidecar in
worker's Colima VM is a node of its own, `tag:builds`, with no grant: taking
it over gives a session nothing it lacks already. It is the pattern the
NAS's vault-mcp and gmail-mcp use, so it adds no new kind of thing to run.

### Why tailnet only, not Funnel

The plan first put the sidecar on Funnel, so a link would work with
Tailscale off. The owner chose tailnet only (2026-11-23): the phone is on the
tailnet, and a build is for the owner alone. With Funnel, anyone who learned
a link could download the `.ipa`, which installs only on registered devices
but unpacks anywhere, with whatever is compiled in. Tailnet only also keeps
the Studio's first internet-facing service from existing at all.

### Rejected

- **TestFlight for every build.** It needs a record per app, made by hand on
  the website because the API cannot, and each upload waits for processing.
  `app-store testflight` stays for apps that last.
- **Installing over the network with `devicectl`.** The Studio's VLAN can
  start nothing towards the phone, and opening that is a network decision.
- **A hosted service, or Fly.io.** A third party would hold every build, and
  the link would be on the internet.
- **An interactive `tailscale up` in the sidecar instead of an auth key.**
  containerboot gives an unauthenticated node about a minute to be approved,
  so a login link printed to a log is easy to miss. A single-use key, pasted
  once into `builds login`, is spent by that login. It does pass through the
  keyed container's config and `tailscale up`'s command line on the way, so
  a copy read in those seconds is worth nothing, and a reusable key would
  not be.

### What it costs

- Any session as worker can read the sidecar's state, stop it or change
  its config, because worker owns Colima's Docker. The tailnet policy, not
  the container, is what keeps `tag:builds` from reaching anything.
- The link is the only secret: any of the owner's devices, the NAS and its
  agents included, can fetch a build with one.
- A session can write any page under the builds folder, and the owner opens
  pages there in a browser that reaches the whole tailnet, on an origin
  same-site with every node (`ts.net` is a public suffix). nginx's
  Content-Security-Policy, which allows no script, is what keeps such a page
  from acting on the tailnet as the owner.
- The links name the node, so its name is fixed. An old `builds` machine
  left in the admin console makes the next login `builds-1`, which no link
  reaches; `builds login` stops to say so.

## A daily brief by email and podcast

**2026-11-28.** [`daily-brief`](../daily-brief/) writes a news brief each
morning on the NAS, reads it aloud, uploads it to the owner's own Spotify show
and emails it with a link to the episode. Claude Code writes it, headless,
with web search and web fetch. [Kokoro](https://huggingface.co/hexgrad/Kokoro-82M)
reads it, locally. Spotify's [`save-to-spotify`](https://github.com/spotify/save-to-spotify)
CLI uploads it, and the Gmail API sends it. The runbook is the stack's README.

**Changed 2026-12-05:** the publisher hands the email to the homelab's
mailer and holds no Google client, token or key. The sections below keep the
original reasoning, and [One mailer for every sender](#one-mailer-for-every-sender)
says what moved and why. The at-most-once rule did not change: the mailer
reports an unknown outcome as one.

### Four containers, because the writer reads the open web

Prompt injection needs private data, untrusted content and a way out together.
A writer that searches the news has the last two by design, so the stack is
split to keep it away from the first:

- **`brief-agent`** writes. It has the network and a model-only token, and
  mounts the issues directory and `interests.md`, nothing else. `write.sh`
  refuses to start if `/state`, `/podcast`, `/audio` or a vault volume is
  mounted, the same hard stop as `research.sh`.
- **`brief-voice`** reads aloud. It runs third-party ML code over text the web
  shaped, so it has `network_mode: none` and nothing worth taking. The model
  ships in the image.
- **`brief-podcast`** uploads. It holds the Spotify login and runs Spotify's
  CLI, a binary pinned by checksum but not read line by line.
- **`brief-publisher`** holds the Gmail grant and runs no model and no outside
  binary. It validates each issue itself, reads the podcast job's record
  against a strict schema, puts only checked values into headers, and escapes
  everything in the HTML. A writer talked into producing something odd
  produces an issue the publisher refuses, and the day's email becomes a
  notice saying why.

The first version had three: the publisher also ran the Spotify CLI, with a
filtered environment so the CLI would not inherit `BRIEF_TOKEN_KEY`. Review
pointed out that a filter only controls what a child is handed. A child can
read its parent's environment from `/proc/<ppid>/environ`, since both run as
the same user. The only real separation is a different container, so the
upload moved out, and the Gmail key and the Spotify login no longer share a
process tree.

One image serves all four, so they cannot drift apart in what an issue is.

### The writer's session

`claude -p` runs with `--restricted`, the tools Read, Glob, Grep, Write, Edit,
WebSearch and WebFetch, `--permission-mode dontAsk`, no MCP servers and no
session persistence. As 2.1.308 describes it, `--restricted` ignores user,
project and local settings but keeps `--settings`, drops the code tools,
confines the file tools to the working directories and refuses
`bypassPermissions`. `agent-settings.json` narrows writes to `drafts/` and
denies reading `/proc`, where the token is.

Each session gets a fresh, empty `HOME` under `/tmp`, removed when it ends,
and auto-memory is off twice over: `autoMemoryEnabled` in the policy and
`CLAUDE_CODE_DISABLE_AUTO_MEMORY` in the environment. `write.sh` also deletes
any `CLAUDE.md`, `AGENTS.md`, `.claude/` or `.mcp.json` under the issues
directory before and after each session. Nothing a page talks one session
into writing becomes the next session's instructions. The first version made
one `HOME` per run, which a fix-up session then shared with the session that
read the pages.

### A retry before a notice

The writer runs at 05:30 and again at 08:30. Only the 08:30 run publishes
`failed.txt`. An earlier failure publishes nothing and leaves the day open,
because the publisher emails the first thing it finds: a notice published at
05:40 would be that day's email, and the retry would have nothing left to
fix. The final run waits on the writer's lock rather than skipping, so a
05:30 run still going at 08:30 is followed by the final run, which then
finds the day published or writes it itself.

### At most once, not at least once

The email and the upload are the two steps that reach the outside, and a
second of either is worse than a missing one. Each is recorded as started
before it starts, and does not start if that record cannot be written. After
a failure, each does what it can find out.

The publisher cannot ask Gmail what a send-only grant sent. A failure that
shows the request never reached Google (no connection, a refused token, an
error status) clears the record and retries. Anything else, such as a
timeout mid-request or a disk too full to record the reply, leaves the
outcome unknown, and the publisher never resends it. It logs the unknown send
every tick and skips that day's ping to `HC_PING_URL`, so the dead-man check
raises it. The README says how to check the Sent folder and send it by hand.

The podcast job can list the show. Before any second attempt it looks for an
episode with the day's exact title and adopts it if Spotify made one. It
uploads again only if the list shows none, uploads nothing on a tick whose
list fails, and stops after three attempts a day.

The first version recorded each step after it, which repeats the step after
any crash or full disk between the call and the save.

`--bare` would have been simpler and is not usable: it ignores OAuth, so it
cannot run on a subscription. `--append-system-prompt-file` is not a flag in
2.1.308, so the instructions are passed inline.

How `--restricted`, `dontAsk` and the policy behave together has not been run
with a real token. `test/test-write.sh` checks the flags are passed; the first
manual run on the NAS is the test of what they do.

### Old records go after their issue

**2026-12-06.** Until this date the stack deleted only the large files: each
MP3 after `AUDIO_RETENTION_DAYS` (30) and each Spotify episode after
`RETENTION_DAYS` (21). Every day's small records stayed for ever: the issue,
the timings and attempt count, the podcast job's progress and the email's
record. A few KB a day, so this is tidiness, not space. `RECORD_RETENTION_DAYS`
(365) now deletes them.

Those small records are also what keeps each step to once a day: the email
record stops a second email, the podcast record a second upload, the audio
folder a second render. Deleting one is only safe if no job can then meet that
day again. Every job acts on a day only while `issues/published/<date>/`
exists, and only `write.sh` deletes that. So the issue goes first, and each
job deletes its own record of a day only once that day is past the cutoff and
its issue is gone. No job can find an issue without its record, whatever order
the four containers run in or however late the writer is. Each job's tests run
a day forward through both retentions, with the writer on time and late, and
check that nothing is sent, uploaded or rendered twice.

- **Each container deletes its own.** Compose gives each write access to its
  own volume only, and a cleanup container mounting all four would be the one
  container that could touch the Spotify login, the email record and the
  web-reading agent's output together.
- **A record that still points at something stays.** A podcast record whose
  episode is still on the show is the only note of that episode's id, which
  retention, or a person after retention gave up, needs to delete it. An audio
  folder that still holds its MP3 is `AUDIO_RETENTION_DAYS`'s to decide.
- **A clock that goes back stops the writer.** It could otherwise reach a
  day whose records are gone and write it again, and the other jobs would do
  that day a second time. While the clock is right no issue is dated after
  today, so the writer refuses a scheduled run when one is. A clock that went
  forward for a day and came back costs that day's brief, which is cheaper
  than a second email and upload a year on.
- **A failed delete is logged and skipped.** Under `set -e` it would have
  stopped the writer every day until fixed by hand.
- **The floor is 30 days**, four times the longest `LOOKBACK_DAYS`, so a typo
  cannot reach a day a job is still working on. 0 keeps everything. A bad
  value stops the two Go jobs, as their other settings do, and makes the voice
  job and the writer delete nothing and say so, rather than stop the day's
  brief over a cleanup setting.
- **Rejected: age by file time.** The jobs already key every record by its
  date, and a file's time changes when someone moves a day aside to redo it.

### `claude setup-token`, not an interactive login

`setup-token` prints a long-lived token that can make model requests on the
subscription and nothing else. It lives in `.env` and reaches the session as
an environment variable. An interactive login would leave refreshable
credentials in a writable `~/.claude` that the agent's own file tools could
reach. A leaked token costs usage, not data.

### Its own Google Cloud project

**Moved to the mailer 2026-12-05,** with the same reasoning: the mailer's
project is its own, and the brief has none. Not gmail-mcp's. A [forum report](https://discuss.google.dev/t/multiple-oauth-clients-in-the-same-google-cloud-project-revoking-each-others-token/293608)
says revoking one OAuth client's token can revoke the grant for every client
in the same project. Google's docs do not say so either way, and
`gmail-login` revokes on every refusal, so sharing a project would let a
failed login here cut off gmail-mcp. The grant is `gmail.send` only, sealed on
disk under `BRIEF_TOKEN_KEY` as gmail-mcp's is.

### No third-party Go modules

The publisher held the Gmail grant until 2026-12-05, and decides what is
emailed still, and reads what a web-reading agent wrote,
so it should be auditable by reading it. It is standard library only, and CI
fails if `go.mod` gains a `require`. The Spotify CLI is the one outside binary
in the image: pinned by version and checksum in the Dockerfile, and run only
by `brief-podcast`, which has no Gmail variable to leak.

### Rejected

- **Writing it in the cloud, on a schedule.** The script would then have to
  reach the NAS to be voiced: an inbound path, a Funnel, for one file a day.
  Writing on the NAS keeps every connection outbound.
- **Voicing on the Mac Studio.** Faster, but the Studio is on its own VLAN, and
  speed is not a requirement: the email waits up to four hours for the
  podcast. One host is less to keep running.
- **A hosted voice (Gemini, ElevenLabs).** Each is another account, another key
  and another company that sees the script every day. Kokoro runs on the NAS
  with no network and costs nothing.
- **A private RSS feed.** A podcast app fetches a feed and its MP3s from the
  internet, so they would need public hosting. `save-to-spotify` uploads
  instead, and Spotify hosts the episode.
- **The MP3 as an attachment.** About 5 MB a day in the mailbox, with no
  chapters and no links. The episode on Spotify has a chapter per section and
  an in-player link per story.
- **SMTP with an app password.** An app password opens the whole mailbox over
  IMAP and SMTP. `gmail.send` can only send.

### What it costs

- **Subscription usage** every morning, up to three sessions on a bad day.
- **Another Google Cloud project to keep alive**, and on a personal account an
  External app in Testing, whose refresh tokens Google expires after 7 days.
  Since 2026-12-05 that project is the mailer's, shared by every sender.
- **Spotify's free tier keeps 30 episodes per show**, so episodes older than
  `RETENTION_DAYS` (21) are deleted.
- **A year of issues, then none.** `RECORD_RETENTION_DAYS` (365) deletes each
  day's issue with its other records, so the brief is no archive past that.
  Set it to 0 to keep them.
- **The Spotify login sits in plain text** in the CLI's own `token.json`, in a
  0700 directory only `brief-podcast` mounts.
- **A send with an unknown outcome skips that day's email** rather than risk
  two. The log and the missing ping say so, and sending it is one move by hand.
- **An upload whose reply was lost can still repeat** if Spotify lists the new
  episode late or under another title. Adopting it depends on both, and
  neither is in Spotify's documentation.
- **The writer can reach the LAN.** `brief-agent` sits on the default bridge,
  and whether `WebFetch` fetches from the container or from Anthropic's side is
  the open question under [Fetching attachments](#fetching-attachments). It
  holds no private data to relay, but an internal page it reads could be.
- **Untested against the real services** at the time of writing. No
  container has run on the NAS, no real Gmail or Spotify call has been made,
  and render time on the Celeron is unknown.

## One mailer for every sender

**2026-12-05.** [`mailer`](../mailer/) is a send-only SMTP server on
the NAS, and every homelab email goes through it: the daily brief, the weekly
report and Beszel's alerts. It holds the homelab's only Gmail credential, a
`gmail.send` grant from a Google Cloud project of its own, and sends with
Gmail's API. The runbook is its README.

Before it there were three credentials for three senders: a Gmail App Password
in monitoring's `.env` for the weekly report, a second typed into Beszel's hub
for alerts, and an OAuth client the daily brief needed the owner to create. The
owner asked why the brief needed OAuth when the others used App Passwords, and
then whether one service could send for all of them, so that a new sender
stops meaning a new Google client.

### SMTP in, Gmail's API out

- **SMTP in,** because every sender already speaks it. Beszel's alert mail is
  PocketBase's SMTP client and nothing else; the weekly report used Go's
  `net/smtp`. An HTTP endpoint would have needed Beszel changed.
- **Gmail's API out, not Gmail's SMTP.** Gmail's SMTP takes an App Password,
  which opens the whole mailbox over IMAP and SMTP, or an OAuth token with the
  full `mail.google.com` scope. `gmail.send` can send and do nothing else, so a
  stolen token cannot read a single email. This is the reason the brief chose
  OAuth on 2026-11-28, and the owner kept it on 2026-12-05 when asked.
- **A small server written for this,** standard library only, like the other
  Go stacks. It refuses recipients not on `MAILER_ALLOW_TO` at `RCPT`, refuses
  a `From` other than `MAILER_ACCOUNT` and any `Sender`, `Reply-To`,
  `Return-Path` or `Resent-*`, rewrites `To`/`Cc`/`Bcc` from its own parse
  (Gmail's API takes recipients from the headers, not the envelope), and caps
  sends per hour and per day.

### Reached over internal networks, with no TLS and no AUTH

- **Two `internal: true` Docker networks,** `homelab-mail-monitoring` (Beszel
  and the reporter) and `homelab-mail-brief` (the publisher), so a caller
  reaches the mailer and not the other group: the publisher has no business
  reaching Beszel's hub. Nothing is published on the host, the LAN or the
  tailnet. Who may send is which containers are attached, which only root on
  the NAS can change.
- **No TLS,** because nothing crosses a wire: the traffic stays in the NAS's
  kernel. Beszel's client would also check a certificate against the name
  `mailer`, which no public CA signs, so TLS would mean adding a private
  CA to an upstream image and keeping it there through every upgrade.
- **No AUTH,** because Go's client, and so the reporter's and the brief's,
  refuses to send a password without TLS to anything but localhost. A
  password per caller would also add a secret per caller, which is what this
  removes.
- **Beszel's identity header stays trusted only from its own network's
  gateway,** so the mailer sharing a network with the hub cannot sign in to it.
  `monitoring/scripts/e2e.sh` checks that a request from the mail network gets
  401.

### No queue, and the unknown outcome

The mailer answers the end of `DATA` only after Gmail answers, and keeps
nothing on disk. `451` means certainly not sent, so the caller retries; a lost
Gmail answer closes the connection with no reply at all. The daily brief must
never send an issue twice, and it treats no reply as an unknown outcome and
never resends, as it did when it called Gmail itself. A queue would have to
guess, and a guess that retries is a duplicate email.

### The last OAuth client

The mailer needs exactly one Desktop OAuth client, and it is the last one a
homelab sender needs. Its project is not gmail-mcp's, for the brief's two
reasons: Google's incremental authorization works per project, so a grant to
one client can carry into another's token, and revoking one client's token
can revoke every client's in the project. Revoking the mailer's grant stops every homelab email at once;
callers get `451 not sent` until `login` runs again, and nothing else breaks.

### Rejected

- **App Passwords everywhere.** No Google Cloud project at all, and what
  monitoring already did. Rejected for the mailbox-wide access above.
- **An off-the-shelf relay (Postfix, msmtp, a "Gmail relay" image).** Each
  queues and retries, which breaks the brief's at-most-once rule, and each
  sends through Gmail's SMTP, so it needs an App Password or the full-mailbox
  OAuth scope. Postfix is also a large configuration to audit for one job.
- **The mailer on the mac studio.** Every sender is on the NAS, and the mac
  studio is on its own VLAN. Mail would cross the network, which brings TLS
  and AUTH back.
- **One network for every caller.** Simpler, but it puts the brief's
  publisher next to Beszel's hub.
- **The brief keeping its own client.** One client per sender is what this
  removes.

### What it costs

- **One stack every email depends on.** If the mailer is down, Beszel's alerts
  do not go out either. The off-box Healthchecks.io heartbeat does not use
  it, so the NAS going quiet is still reported.
- **Deploy order.** The mailer creates the networks, so `up -d` in
  `monitoring/` or `daily-brief/` fails with "network ... not found" until it
  is up.
- **A compromised caller can email the allowed recipients as the owner,** up
  to the limits, and the list is one list for every caller: the daily brief's
  publisher can reach monitoring's alert recipients. A list per network was
  more code than three senders to the owner's own addresses warranted. It
  cannot reach anyone else, set another `From`, or read mail. The limits are
  counted in memory, so a restart resets them.
- **A Gmail 5xx counts as an unknown outcome,** not a refusal: the send may
  have gone through behind the error, so the daily brief skips that day's
  email rather than risk two, and the weekly report errors and is not resent
  until next week. Google's 4xx refusals still come back as `451` and are
  retried.
- **A personal Google account's 7-day token expiry,** in an External app in
  Testing, now stops all homelab mail at once rather than one stack's.
- **Untested against real services** at the time of writing. Gmail is a
  stand-in in the tests, and Beszel's mail through the mailer is checked only
  as far as the hub's settings. The first real alert, or the hub's test email
  button, is that test.

## Your day, the digest and the sweep

**2026-12-06.** The daily brief opens with "your day", written from the
owner's own mail, and a digest of the newsletters and offers their Gmail
filters moved out of the inbox. gmail-mcp can trash that digest mail after 30
days. The runbooks are [daily-brief](../daily-brief/README.md#your-day) and
[gmail-mcp](../gmail-mcp/README.md#the-digest-sweep).

The owner listened to the first episode and expected more of their own
information in it, then said the point of the brief was to consume less mail
and news: clear out the newsletters and marketing, keep an overview of what
they follow, and maybe draw on Obsidian.

### A second writer, not more for the first

- **brief-agent reads the web, so it never sees private data.** A prompt
  injection needs private data, untrusted content and a way out together;
  brief-agent has the last two. The personal section is a second Claude Code
  run, brief-personal, with read-only Gmail and no web tools, and its output
  lives in its own volume that brief-agent cannot read.
- **Read-only Gmail through gmail-mcp's local listener,** on an internal
  Docker network, with two tools: search and read. Same token, no new OAuth
  client: the owner said on 2026-12-05 they did not want to keep making them.
- **Output checked harder than the news:** no addresses, links, domains,
  long numbers or codes, because mail is written by strangers and the section
  is emailed and read aloud.
- **Calendar left out,** because it needs a new Google scope.

### Clearing the inbox

- **Filters the owner writes decide what is cleared,** into one label. The
  model never labels, archives or deletes: a planted email cannot hide real
  mail, because nothing a model reads can move mail.
- **One Obsidian folder, read-only,** carries what the owner follows. A
  folder, because Obsidian saves by replacing the file and a single-file bind
  mount keeps the old one. The rest of the vault is not mounted.

### Reversed: gmail-mcp's token can now trash mail

gmail-mcp was built so that its token could not trash, label or delete
(see its main.go header and README). With `SWEEP_LABEL` set, `-login` now asks
for `gmail.modify` as well, on the same client, and plain code on a 24-hour
timer moves mail that carries that label, is older than 30 days, and is not
starred, in the inbox, sent or a draft, to Gmail's Trash. It re-reads each
message before trashing it and takes at most 500 a run. No MCP tool on either
listener reaches it. What changed the answer: the owner chose "Build the
sweep" over filters alone, so that digested mail does not pile up.

What it costs: gmail-mcp is reachable from the internet, and a stolen token
from it can now trash and relabel mail, where before it could read, draft and
send. It still cannot delete outright, or change filters and forwarding. With
`SWEEP_LABEL` blank the scope is not asked for, and a token that holds it is
refused at the next `-login`.

### Rejected

- **The model archives or deletes.** One planted email could then make real
  mail disappear.
- **Filters only, nothing deleted.** Safe, and the fallback: leave
  `SWEEP_LABEL` blank.
- **A separate client for the sweep.** Another OAuth client, which the owner
  ruled out.
- **The whole vault mounted.** The digest needs one note's worth of
  interests.

### Reversed: gmail-mcp fills the digest label and archives

**2026-12-08.** "Filters the owner writes decide what is cleared" no longer
holds when `LABELLER=on`. Plain code in gmail-mcp, on a 10-minute timer,
labels inbox mail that Gmail filed under Promotions and that has a
`List-Unsubscribe` header, and archives it once a trial week has passed. It
keeps starred and Important mail, conversations with a message the owner
sent, drafted or starred, senders the owner has ever emailed, and senders on
a keep list. Runbook: [gmail-mcp](../gmail-mcp/README.md#the-digest-labeller).

What changed the answer: the owner found a filter per sender too much work
("That sounds like a lot of work"), so Digest stayed nearly empty, and said
the inbox is a daily distraction. They chose "Build it" over filters alone.

The rule that a model never moves mail still holds. The labeller reads two
headers as data and decides by rules; no MCP tool or model reaches it, so a
planted email can at most get itself labelled, which a filter could do too.
It uses the sweep's `gmail.modify` scope, so no new scope or client.

What it costs:
- **gmail-mcp now mounts one vault folder,** read-only, holding only the keep
  list. It was built with the vault deliberately absent. Preflight refuses
  the whole vault, an overlap with its data, or any other file in the
  folder, and the labeller checks the folder again every run.
- **A rule can be wrong,** and mail the owner wanted ends up archived. The
  trial week only labels, so the owner can check its choices first, and the
  keep list and stars override it.

Rejected:
- **Filters only.** Safe, and still the fallback (`LABELLER` blank), but the
  owner would not write them.
- **The model labels.** One planted email could then move real mail.

### Reversed: Gmail's Important marker no longer keeps mail

**2026-12-10.** The labeller kept starred *and Important* mail. Gmail
guesses Important, and in the owner's inbox it had marked about 140
Promotions threads from three weeks Important, food delivery deals among
them, so they stayed in the inbox and out of Digest. The owner chose to
drop the rule ("make the PR"). Starred mail, conversations the owner wrote
in, senders the owner has emailed, the owner's own address and the keep
list still keep mail.

What it costs:
- **That mail now reaches the sweep.** A shop or service whose mail the
  owner reads only because Gmail flagged it is now labelled, archived after
  the trial, and trashed by the sweep after `SWEEP_AFTER_DAYS` unless
  starred. The keep list is the way to hold it back, and the trial week
  shows what moves.
- **Mail from before the change stays put.** The labeller looks back only
  an hour past its last run, so Important Promotions mail it skipped
  earlier is never listed again. Labelling it Digest by hand before the
  trial ends lets the trial's one catch-up archive it; after that, it has
  to be archived by hand too.

Rejected:
- **Keep Important, and add the shops to a block list.** A second list to
  maintain, for a marker the owner does not set.

## Pillar's service: the NAS pulls, and verifies first

**2026-12-13.** [`pillar`](../pillar/) runs the service behind Pillar, the
owner's iOS Gmail client, on the NAS. The service is built in its own public
repo, `ky1ejs/pillar`, which decided in its FOUNDING.md (follow-up B) that a
merge to its `main` deploys itself, by the NAS pulling: GitHub never reaches
in. That repo publishes an image with a build attestation; this stack decides
whether to run it. The owner asked for the NAS side here, in one pull
request, with the verify command spelled out. The runbook is its README.

### A deploy agent on the NAS

- **It pulls, every 5 minutes, and verifies before pulling.** It reads the
  digest behind `:main`, runs `gh attestation verify` with the repository,
  workflow, branch and hosted-runner rules as constants in its code, and only
  then pulls that digest. A public repo's workflow can only publish an image;
  no NAS or tailnet credential sits in GitHub.
- **A digest is started once.** Tried is recorded after the pull, before the
  restart, so a bad image or a crash cannot bring it round again on the next
  check. The next attempt is the next merge, or the owner by hand with
  `pillar-deploy install`, which runs the same checks. A loop that retried
  would restart the service every 5 minutes and email each time.
- **But the verify and the pull get 3 tries.** A failed verify or pull is as
  often GitHub, Sigstore or ghcr being unreachable as a bad image, and it
  touches nothing on the NAS, so it is retried at the next two checks before
  the digest is refused and the owner emailed. Each try is counted before it
  starts, so a crash cannot make that a loop.
- **It waits for `:main` to settle.** pillar's `image.yml` pushes `:main` one
  step before it pushes the attestation. A digest is not verified until
  `:main` has stayed on it for two checks and at least 2 minutes, so the
  agent does not verify an image whose attestation is still on its way.
- **A stop is not a failure.** `homelab deploy`, a reboot or `docker stop`
  can interrupt a deploy. The agent then refuses nothing, rolls nothing back
  and emails nothing; it records the digest it was starting, and its next
  start starts and checks that digest again, sending any email the
  interrupted roll back owed.
- **A failed build with nothing to go back to is removed, not just
  stopped,** container and local tag, so `homelab restart` or `homelab
  deploy` cannot start it again without a health check.
- **The database is copied before a new build starts.** pillar's service
  migrates its database at start and refuses a file a newer build migrated,
  so rolling back past a migration fails. The agent stops the service and
  copies the database aside first, only while the service is healthy, so a
  later merge cannot replace the good copy with a broken database; putting it back is a manual step in the
  stack's README, because only the owner can judge what the failed build
  wrote.
- **Rolled back on a failed health check, and it says so.** Three `200`s in a
  row from `/healthz`, or the last healthy digest goes back and is checked in
  turn. Every outcome but success emails the owner through `mailer`, with
  the command to look or retry.
- **A local tag, never `:main`.** The service runs `pillar-service:running`
  with `pull_policy: never`, and only the agent moves that tag, after
  verifying. A `docker compose pull` or `homelab deploy` cannot fetch an
  unverified `:main` into the running service.
- **In this repo, not the pillar repo,** because it holds the Docker socket,
  and the owner reviews what holds the socket here. Its image is built and
  attested by this repo's `build-pillar.yml`, like every stack's.

### Deploys recorded on GitHub

**2026-12-13.** The owner asked for the deployed commit to show on GitHub,
"so we could track that easily from GH". With
`PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN` set, the agent records each outcome
as a deployment of `ky1ejs/pillar` in an environment named `nas`.

- **Deployments, not commit statuses.** A commit status is one write and
  reads nothing back, but it only says something about one commit; to see
  what runs you would have to find the newest green one. A deployment
  environment shows the live commit on the repo's front page, and GitHub
  marks the older deployments inactive when a new one succeeds, so a roll
  back shows as the old commit live again. The cost is one value read from
  GitHub's answer, the new deployment's id, which must be a positive whole
  number. The token's one permission, Deployments, is no wider than Commit
  statuses would have been.
- **The commit comes from the attestation,** the signing certificate's
  `sourceRepositoryDigest`, read from `gh attestation verify --format json`
  after it passes. Not from the image's `org.opencontainers.image.revision`
  label: that is the image's word about itself, and reading it would mean
  fetching the image's config before it is verified.
- **Nothing for a failed verification,** though the request named it. It
  is left out because without a passing attestation there is no
  commit the agent can trust, and nothing on the NAS changed. The email
  covers it. A pull that fails after the verify is left out for the second
  reason.
- **A token of its own, and off without it.** gh keeps its no-permission
  token, and the agent refuses to start if the two are the same, so gh never
  holds one that can write to the repo it verifies. The calls are best
  effort: a failure is logged and never changes a deploy.
- **Public by nature.** Deployments on a public repo are public, so the
  agent sends the commit, the image digest and fixed sentences, never a
  host name, address or log line.

### The second socket holder

`dashboard`'s `homelab-dashd` was the only container with the socket, and
[The dashboard and the Docker socket](#the-dashboard-and-the-docker-socket)
says why the socket is unavoidable for anything that deploys. The agent is
the second, as root, for the same reason. What keeps it small: it listens on
no port; it reads one digest from the registry and checks its shape, and
only the status code of `/healthz`; every Docker command it can run is in
one file and names the `pillar` project or the service's image; its root and
its view of the checkout are read-only.

### Rejected

- **A GitHub workflow that joins the tailnet and deploys.** Rejected in
  pillar's own FOUNDING.md: it puts a tailnet key in a public repo's secrets.
- **The dashboard's deploy button.** It deploys this repo's stacks from the
  checkout; the service's image comes from another repo, and a button
  pressed by hand is not "a merge deploys itself".
- **Watchtower or a similar updater.** It pulls by tag and does not verify
  attestations, and it watches every container on the host.
- **The Sigstore libraries in Go instead of gh.** The same rules, but
  thousands of lines of third-party code in a process that holds the
  socket, where gh is one pinned, checksummed binary.

### What it costs

- **A GitHub token on the NAS.** gh will not verify without one, even with
  `--bundle-from-oci`. It is a fine-grained token with no permissions: it
  reads what anyone can read.
- **Network input beyond the registry.** gh fetches Sigstore's and GitHub's
  signed trust roots (TUF) to verify. They are signed, and the agent reads
  only gh's exit status, but the owner's brief asked for nothing from the
  network but the registry, and this is more.
- **The agent reads the stack's `.env`,** the service's secrets included,
  because Compose needs it to recreate the service. It reads no other
  stack's.
- **The agent reads the service's data,** read-only, to copy the database.
  With `.env` that is everything the service holds; the socket already
  gives it that and more.
- **A new build takes about 5 minutes longer to arrive,** waiting for `:main`
  to settle.
- **No network-level egress limit.** The service enforces its own allow
  list. This repo's only network control is an `internal` network, which
  would cut the service off from Google, so the list is not repeated here.
- **The VIP list does not follow Keep.md.** The sandbox may not mount the
  vault, so `vip.md` starts empty or as a one-off copy, and is kept in step
  by hand.
- **It joins `homelab-mail-monitoring`,** the weekly report's and Beszel's
  mail network, rather than a network of its own. A new network would be a
  change to `mailer`, which the owner put out of scope. It can reach the
  mailer and the containers on that network, which hold no socket and
  publish nothing to it but the mailer's port and Beszel's hub.
- **A network failure on three checks running refuses that digest** until
  the next merge or an install by hand. The email says which.
- **A database copy, not a database roll back.** If a build migrates the
  database and fails, the earlier build may not start until the owner puts
  the copy back by hand, and what the service wrote in between is lost from
  the live file.
- **A second token, and writes to GitHub,** when deploys are recorded
  there: Deployments on `ky1ejs/pillar` only. A leaked one can make that
  repo's deployment history say false things, and nothing more.
- **Untested against the NAS** at the time of writing. The agent's decisions
  are tested against fakes; the first deploy is the end-to-end test.

## Fly.io logs as a connector, read-only

**2026-12-13.** [`fly-mcp`](../fly-mcp/) is a fourth internet-facing
MCP server, for one gap: Fly's own MCP connector can stop, restart and change
Machines but has no tool that reads logs, so an agent watching an app
crash-loop could see the exits and not the reason. This one reads the lines
`fly logs --no-tail` prints and nothing else.

### The token's own caveat is the read-only guarantee

`fly tokens create readonly` adds an `Organization` caveat with a read-only
mask to the token's signed chain, and Fly enforces every caveat on every
request. So the server reads the caveats at start, with Fly's own macaroon
library and no call to Fly, and refuses to start without that one. That makes
"read-only" a property of the credential, checked, rather than of this
server's code. The code is read-only too (one GET, one host), but a bug there
or a takeover of the process could not turn the token into a deploy token.

It also refuses any part of the token it cannot read. The macaroon library
skips a user's `fo1_` OAuth token when parsing, and that part would be sent
to Fly and honoured with every right the account has.

### An allowlist for apps, required

The read-only token reads the whole organization. `FLY_APPS` names the
apps this server will ask about, and blank refuses to start rather than
meaning all. A token narrowed with `fly tokens attenuate` to one app is
accepted too, and is the stronger control; it is documented but untested.

### Named for Fly, not for logs

Renamed from `fly-logs-mcp` before its first deploy, because it may do more
on Fly later. Any tool added must keep the two guarantees above: the
read-only token check, and `FLY_APPS` as the list of apps every tool may
touch. Tool names still say what each one does (`read_logs`).

### Rejected

- **Running `flyctl` in the container.** A whole CLI that can deploy, holding
  the token, to run one GET. The logs endpoint is small and `superfly/fly-go`
  documents its shape.
- **Live tailing.** `flyctl` also streams logs over NATS, which needs a
  long-lived connection. An agent asks after the fact; the buffered endpoint
  answers that.
- **A deploy token or an org token "used carefully".** The point is that a
  stolen token cannot stop an app.

### What it costs

- **A fourth public hostname,** on the same WorkOS tenant, with its own
  audience, subject and client pins.
- **A token that reads the whole organization,** narrowed here by the
  allowlist, not by Fly, unless it is attenuated. A leak reads every app's
  logs and Machine config, environment variables included.
- **A new dependency,** `github.com/superfly/macaroon`, Fly's own library,
  pinned at v0.3.4 (the version `flyctl` uses), for parsing a security token
  that would be riskier to parse by hand.
- **Untested against Fly** at the time of writing: the token check is tested
  against macaroons minted in the tests, the client against a stand-in.

## Agent run records, encrypted at the runner

**2026-12-18.** [`agent-runs`](../agent-runs/) keeps every agent session and
agent loop run, so their cost and shape can be charted over time. The owner's
terms: private, not in git, not tied to one machine, the runs before it
existed backfilled, and every later run captured without thought.

### A bucket in the middle, encrypted before it leaves the runner

Runners are the Mac Studio, a laptop and cloud sessions. The last have no
way onto the tailnet, so the NAS cannot be the place they send to without
being put on the internet. A private Cloudflare R2 bucket is the meeting
point instead, and the NAS pulls from it. Each archive is encrypted with
`age` to the NAS's public key before upload, because a transcript holds
everything the agent read, secrets included: the bucket's provider, and
anyone with a runner's token, sees only ciphertext.

### Append-only by the bucket, not by the token

R2 has no write-only token. Object Read & Write is the narrowest that can
upload, and it can also list, read and delete. So the bucket carries a lock
rule on `v1/` with indefinite retention, which refuses every delete and
overwrite, and each export is a new object under a unique name with
`If-None-Match: *`. A leaked runner token can add noise, false sessions
included; it cannot read, rewrite or remove history. The NAS trusts an
archive's own export time only up to when the bucket received it, and a false
archive is dropped by naming it in `ignore.txt`. kstack's run export suggests overwriting one object
per run with a write-only token; this stack does the opposite, for this
reason, and the NAS picks the newest copy of each session instead.

### The tables hold no text

`derive` rebuilds `tables/` from nothing on every pass: counts, times, model
and tool names, never a prompt, a tool's input or output. The tables can go
to a laptop for charting; the encrypted archives on the NAS stay the only
copy of the text.

### Rejected

- **Git**, private or not: the owner ruled it out, and history would keep a
  leaked secret forever.
- **Storing on the Mac Studio**, where most runs happen: it ties the record
  to one machine, which the owner ruled out.
- **The bucket's own encryption at rest** as the only encryption: the
  provider holds those keys, and so does any token that can read.
- **`minio-go`** for the S3 calls: dozens of indirect modules to make two
  signed GET requests. SigV4 is written out in `s3.go` and tested against
  AWS's published examples.

### What it costs

- **An outside service** holding the archives, and a Cloudflare account to
  keep.
- **A key that cannot be lost.** Without the `age` identity no archive opens
  again; the README says to keep an offline copy.
- **A runner token visible to cloud-session agents,** as an environment
  variable. Bounded by the two sections above: it can add, false archives
  included, but not read or rewrite.
- **Untested against R2** at the time of writing. The exporter and the reader
  are tested against each other and a stand-in S3; the first upload is the
  end-to-end test.

## Open questions

- **Monitoring.** Narrower again since 2026-10-29. HBS's "job fails"
  notification covers the Drive leg, the [`dashboard`](../dashboard/) makes a
  stopped `vault-sync`, a stale snapshot and an out-of-date image visible at a
  glance, and [`monitoring`](../monitoring/) now *pushes*: host capacity
  alerts, unhealthy containers, a weekly report, and an off-box heartbeat that
  fires when the NAS is off ([why](#monitoring-beszel-behind-a-socket-proxy)).
  What still waits on someone looking: `vault-sync` stopping (it has no
  healthcheck, and Beszel lists only running containers, so it drops off
  rather than alerting) and `vault-cron` stalling. The obvious next step is
  for `vault-cron` to ping a Healthchecks.io check of its own after each
  successful run. The Claude login expiring was on this list until
  2026-10-30: the agent containers now turn unhealthy while claude keeps
  failing, *Container Health* emails, and the reason is in `docker logs`
  ([why](#remote-control-disconnects)). Its three-day warning still appears
  only inside a tmux nobody watches.
- **Remote Control pairing model.** How long a pairing stays valid, whether it is
  single-use, and what someone else obtaining the URL would get. Worth
  understanding before pairing over an untrusted network.
- **Remote Control is young.** Operational dependence on a new feature carries
  deprecation risk; the plugin and SSH routes stay documented for that reason.
- **Tailscale ACLs.** If unconfigured, every tailnet device reaches the NAS.
- **Anthropic's bridge sees the session** — inherent to Remote Control, and the
  same trust already extended by using Claude at all, but it means vault contents
  transit Anthropic's infrastructure.
- **Whether `MCP_EXCLUDE` stays aligned with reality.** It names folders. Rename
  one in Obsidian and the entry matches nothing; the server warns at startup, but
  only where someone reads the log, and the monitoring gap above is why that is
  thin. Paste a forwarded email into a project note and the exclusion never
  applied in the first place.
- **Four trust relationships.** Your notes exist on the NAS, Anthropic's
  infrastructure, Obsidian's sync servers, and Google Drive. Inherent to the goal,
  but it should be a decision rather than a side effect — particularly where
  notes concern other people who did not opt in.
- **Does Sync carry plugin code?** Check Settings → Sync → Vault configuration
  sync on the Mac and iPhone, and `ob sync-config` on the NAS, for the plugin
  toggles. Off on every device closes the propagation leg of
  [`.obsidian/` is config that runs](#obsidian-is-config-that-runs)
  independently of the deny.
- **Git history is permanent.** A password pasted into a note once appears in
  every subsequent bundle forever, even after the note is deleted. The only
  remedy is rewriting history and re-issuing every bundle.

---

## References

- Claude Code Remote Control — https://code.claude.com/docs/en/remote-control
- Claude Code hooks — https://code.claude.com/docs/en/hooks
- Claude Code settings — https://code.claude.com/docs/en/settings
- Authentication / `setup-token` limits — https://code.claude.com/docs/en/iam
- Obsidian CLI & Headless — https://obsidianmd-obsidian-help.mintlify.app/extending/obsidian-cli
- `obsidianmd/obsidian-headless` — https://github.com/obsidianmd/obsidian-headless
- supercronic — https://github.com/aptible/supercronic
- Independent build of this architecture — https://www.varokas.com/remote-control-obsidian-vault-claude-code/
- `Vault Companion for Claude` — https://community.obsidian.md/plugins/vault-companion-for-claude
- `.claude.json` concurrent-write corruption — [#28847](https://github.com/anthropics/claude-code/issues/28847), [#29217](https://github.com/anthropics/claude-code/issues/29217), [#29153](https://github.com/anthropics/claude-code/issues/29153)
- Self-hosted LiveSync — https://github.com/vrtmrz/obsidian-livesync
- `jimprosser/obsidian-web-mcp` — https://github.com/jimprosser/obsidian-web-mcp
- Vault conventions for Claude Code — https://github.com/AgriciDaniel/claude-obsidian
