# pillar

The NAS side of Pillar, my iOS Gmail client. Pillar's service (sign-in,
pushes, bug reports, the VIP list) is built in the public repo
[ky1ejs/pillar](https://github.com/ky1ejs/pillar) and published as
`ghcr.io/ky1ejs/pillar-service` on every merge to `main`, with a build
attestation. This stack runs it on the NAS, reachable only over the tailnet,
and keeps it on the newest build that verifies and answers its health
check.

Nothing about the NAS lives in the pillar repo: its hostname, address,
account and secrets are here and in `.env`.

| Container | What it does |
|---|---|
| `pillar` | The service, as it ships: distroless, user `nonroot` (65532), listening on `:8080`, with `/data` as its one data volume. Runs the local tag `pillar-service:running`, which only the agent sets. |
| `pillar-tailscale` | Serves `https://pillar.<tailnet>.ts.net` on the tailnet as `tag:pillar`, forwarding to `pillar:8080`. No Funnel. |
| `pillar-deploy` | The deploy agent. Every 5 minutes it reads the digest behind `:main`, verifies a new one's attestation, pulls it by digest, restarts `pillar`, waits for `GET /healthz`, and rolls back and emails you when it fails. Holds the Docker socket. |

The stack has its own Compose project (`pillar`) and its own network
(`pillar_default`). Only `pillar-deploy` joins one other network,
`homelab-mail-monitoring`, to reach `mailer`. No container mounts anything
outside `PILLAR_HOME` and this folder, except `pillar-deploy`'s Docker
socket and read-only `/etc/localtime`, and no port is published on the NAS.

## How a merge reaches the NAS

1. A merge to pillar's `main` builds the image and attests it in
   `ky1ejs/pillar/.github/workflows/image.yml`.
2. Within 5 minutes the agent reads `:main` from ghcr.io (an anonymous
   token, one `HEAD` of the manifest) and sees a digest it has not tried.
   It notes it and waits: pillar's workflow pushes `:main` one step before
   it pushes the attestation, so a digest is not touched until `:main` has
   stayed on it for two checks and at least 2 minutes.
3. It runs, with your rules exactly:

   ```sh
   gh attestation verify oci://ghcr.io/ky1ejs/pillar-service@<digest> --repo ky1ejs/pillar --signer-workflow ky1ejs/pillar/.github/workflows/image.yml --source-ref refs/heads/main --deny-self-hosted-runners --bundle-from-oci --format json
   ```

   `--format json` changes only what gh prints, so the agent can read which
   commit the attestation names. A digest that fails is never pulled or run. A failure can be GitHub or
   Sigstore being unreachable as much as a bad image, so the verify and the
   pull get 3 tries, one per check; after the third you get an email and
   the digest is refused.
4. It pulls `ghcr.io/ky1ejs/pillar-service@<digest>` and records the digest
   as tried. From here it is started once, whatever happens.
5. When the service is running healthy and this is a new build, it stops
   `pillar` and copies its database (`pillar.db` and SQLite's `-wal` and `-shm` beside
   it) to `PILLAR_HOME/deploy/db-before`, replacing the last copy. It takes
   no copy while the service is stopped or unhealthy after a failure, so
   the copy from before a build that broke the database survives the next
   merge. A build
   that migrates the database and then fails leaves a file the earlier build
   refuses to open (pillar's docs/service.md, Database); this copy is how
   you put it back ([Rolling back by hand](#rolling-back-by-hand)).
6. It tags the digest `pillar-service:running` and recreates `pillar` alone
   (`docker compose -p pillar up -d --no-deps --force-recreate pillar`).
7. It waits for three `200`s in a row from `http://pillar:8080/healthz`,
   two seconds apart, within `PILLAR_DEPLOY_HEALTH_TIMEOUT` (90s).
8. Healthy: it records the digest as running and healthy. Unhealthy: it
   puts the last healthy digest back, checks that one is healthy, and
   emails you what failed.
9. If you have turned it on, it records the outcome on GitHub, as a
   deployment of the commit the attestation named
   ([Deploys on GitHub](#deploys-on-github)).

The agent's decisions, in [`agent.go`](agent.go):

| `:main` is | It does |
|---|---|
| the digest running now | nothing |
| a digest it pulled and started before, whatever happened | nothing. A digest is started once; to try it again, install it by hand |
| a digest it refused before | nothing |
| new, seen for the first time | notes it, and waits a check |
| new, and the same at the next check 2 minutes or more later | verify, pull, copy the database, start, check health |
| unreadable (ghcr down, no network) | nothing, and changes no state; the next check reads again |

| A new digest | It does | You get |
|---|---|---|
| fails verification, or its pull fails, on the first or second try | tries again at the next check | nothing |
| fails verification 3 times | never pulls it, refuses it | "Pillar: <digest> not deployed, attestation failed", with gh's output |
| verifies, the pull fails 3 times | restarts nothing, refuses it | "... not deployed, pull failed" |
| starts, fails its health check, an earlier healthy one exists | puts that back and checks it | "... failed its health check, rolled back to <digest>" |
| the same, and the earlier one is no longer on the NAS and its pull fails | stops and removes `pillar` and its local tag | "... and the roll back to <digest> failed too" |
| the same, and the earlier one is unhealthy too | leaves it running, marks it unhealthy | "... and <digest> is not healthy either", naming the database copy |
| the same, on the first deploy | stops and removes `pillar` and its local tag | "... nothing to roll back to" |
| passes | records it | nothing |

Every email ends with the command to look at or retry. A bad digest is never
retried in a loop: the verify and the pull get 3 tries, one per check, and a
digest that has been started is never started again by the agent. The next
attempt is the next merge, or you, by hand. `pillar-deploy install` by hand
gets one try, and says at once if it fails.

### When the agent is stopped partway

`homelab deploy pillar`, `homelab restart`, `docker stop pillar-deploy` or a
reboot can stop the agent in the middle of a deploy. It does not count that
as a failure: it refuses nothing, rolls nothing back and sends no email. A
stop during the verify or the pull gives back the try it used. A stop once
the service is being restarted leaves the digest in
`PILLAR_HOME/deploy/inflight`, and the agent's next start (its first check,
within seconds) finishes the job: it starts that digest again and checks
its health, with the usual roll back if it fails, and the email that roll
back sends. `homelab status` shows `starting` while that file is there,
which is also the case for the minute or two of any deploy.

## The secrets

Every value goes in `.env` in this folder, mode `0600`, which is gitignored.
`.env.example` has the placeholders and says where each comes from. Set one
with:

```sh
homelab env set pillar PILLAR_GOOGLE_ACCOUNT you@yourdomain
```

| Variable | What to put | Who reads it |
|---|---|---|
| `PILLAR_GOOGLE_CLIENT_ID`, `PILLAR_GOOGLE_CLIENT_SECRET` | The existing Google OAuth client of type Web application | `pillar` |
| `PILLAR_TOKEN_KEY` | The output of `openssl rand -base64 32` | `pillar` |
| `PILLAR_GOOGLE_ACCOUNT` | Your Gmail address: the only account allowed to sign in | `pillar` |
| `PILLAR_APNS_KEY_FILE`, `_KEY_ID`, `_TEAM_ID` | Blank for now. See [Pushes](#pushes) | `pillar` |
| `PILLAR_ORCA_API_KEY` | Blank for now: reports are kept in `/data/reports` and none is sent | `pillar` |
| `TS_AUTHKEY` | A Tailscale auth key for `tag:pillar`. See [The tailnet address](#the-tailnet-address) | `pillar-tailscale` |
| `PILLAR_DEPLOY_GH_TOKEN` | A GitHub token with no permissions. See [The GitHub token](#the-github-token) | `pillar-deploy` |
| `PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN` | Optional. A second GitHub token, Deployments only, on `ky1ejs/pillar` only. See [Deploys on GitHub](#deploys-on-github) | `pillar-deploy` |
| `PILLAR_DEPLOY_MAIL_FROM`, `_TO` | The mailer's `MAILER_ACCOUNT`, and an address on its `MAILER_ALLOW_TO` | `pillar-deploy` |

The three sign-in values are a set: the service starts with none of them
(sign-in off) and refuses to start with only some. Preflight checks that,
and that the token key decodes to 32 bytes.

Compose names each variable for each container, so the agent's token never
reaches the service and the service's Google client never reaches the agent.

`PILLAR_TOKEN_KEY` stays in `.env`, not on the data volume, so a copy of
`/data` opens nothing. Changing it signs the service out: sign in again in
the app.

### Pushes

When the APNs key exists, put the `.p8` Apple issues at
`PILLAR_HOME/apns/AuthKey_<KEYID>.p8`. That folder is mounted read-only at
`/apns`, and is not inside the data volume:

```sh
chown 65532:65532 /share/CE_CACHEDEV4_DATA/pillar/apns/AuthKey_<KEYID>.p8
```

```sh
chmod 0400 /share/CE_CACHEDEV4_DATA/pillar/apns/AuthKey_<KEYID>.p8
```

Then set all three, and deploy:

```sh
homelab env set pillar PILLAR_APNS_KEY_FILE /apns/AuthKey_<KEYID>.p8
```

```sh
homelab env set pillar PILLAR_APNS_KEY_ID <KEYID>
```

```sh
homelab env set pillar PILLAR_APNS_TEAM_ID <TEAMID>
```

Before deploying, check the copy arrived whole. A `.p8` is about 250 bytes,
and `0` means the copy failed (on 2026-12-13, `ssh nas "cat > ..." <
AuthKey_<KEYID>.p8` left an empty file, and the cause was not found):

```sh
wc -c /share/CE_CACHEDEV4_DATA/pillar/apns/AuthKey_<KEYID>.p8
```

`homelab preflight pillar` fails on an empty key, and then has the service
check the key itself ([Checking the settings](#checking-the-settings)).

### Checking the settings

Preflight's last check runs `pillar-service check-config` from the image the
service is running (`pillar-service:running`), with the environment and the
`/apns` mount compose gives the service. The command runs the service's own
checks on its settings at start, including reading and parsing the APNs key,
and exits without opening a connection or the data volume (ky1ejs/pillar,
`docs/service.md`, "Checking the config"). So a setting the service would
refuse fails preflight, and `homelab deploy pillar` stops before applying it,
rather than the service restarting in a loop. The shape checks earlier in
preflight stay, for their messages and for images older than the command.

It runs in a container with no network, a read-only root, no capabilities
and a throwaway `/data`, as the image's own user. Secrets reach it through
docker's environment, not its arguments. Preflight skips it, with a warning,
when there is no `pillar-service:running` yet (before the agent's first
deploy) or when that image predates the command, which images built from
ky1ejs/pillar mark with the label `dev.kylejs.pillar.check-config=1`. An
older binary would ignore the argument and start the service, so preflight
never runs it on an image without the label.

### The GitHub token

`gh attestation verify` will not run without a GitHub token, even with
`--bundle-from-oci`, which reads the attestation from ghcr.io rather than
from GitHub's API. Make a fine-grained token in GitHub, Settings, Developer
settings, Fine-grained tokens:

- **Resource owner:** your account.
- **Repository access:** Public repositories (read-only).
- **Permissions:** none.
- **Expiration:** a year. When it expires, verification fails and you get the
  "attestation failed" email for the next merge; nothing that is running
  changes.

It can read only what anyone can read. It sits in `.env` and reaches only
`pillar-deploy`.

### Deploys on GitHub

Optional, and off until you set `PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN`.
With it set, the agent records each deploy as a GitHub deployment of
`ky1ejs/pillar`, in an environment called `nas`, on the commit that built
the image. The repo's Deployments page, and the `nas` environment's page,
then show which commit runs on the NAS and how each deploy went:

| What happened | On GitHub |
|---|---|
| a new digest is healthy | its commit: success. GitHub marks the deployment before it inactive |
| it failed its health check, and the last healthy digest is back | its commit: failure. Then the one put back: success |
| the one put back is not healthy either | both: failure. The deployment that was live: inactive |
| nothing to put back, or putting it back failed | its commit: failure. The deployment that was live: inactive |
| it failed verification, or its pull failed | nothing |

Nothing is recorded for a failed verification or pull because nothing on
the NAS changed, and because the attestation is the only thing that ties
an image to a commit: an image whose attestation fails names no commit
the agent can trust. You still get the email.

The commit comes from the attestation the agent has just verified, the
`sourceRepositoryDigest` of its signing certificate in gh's `--format json`
answer, which Sigstore's certificate authority wrote from the workflow run.
Not from the image's labels, which the image could say anything in. The
agent keeps which digest was built from which commit in
`PILLAR_HOME/deploy/commits`. A digest verified before this version has no
line there, so nothing is recorded for it, as the image put back in a roll
back or otherwise; the next merge is.

It is best effort. A call that fails is logged (`homelab logs pillar
pillar-deploy`), not retried, and the deploy and its email go as they would
have. GitHub is called after the email, and one outcome's calls get 30
seconds between them, so a GitHub that does not answer delays the next
check by that and holds back no alert.

The repo is public, so everything recorded is public: the commit, the image
digest (public on ghcr.io already), the environment name and a fixed
sentence such as "Healthy on the NAS (automatic deploy of sha256:...)". No
host name, address or log line.

Make the token in GitHub, Settings, Developer settings, Fine-grained tokens:

- **Resource owner:** your account.
- **Repository access:** Only select repositories: `ky1ejs/pillar`.
- **Permissions:** Repository permissions, Deployments: Read and write.
  Nothing else. (GitHub adds Metadata: Read-only to every token.)
- **Expiration:** a year. When it expires, the log shows `HTTP 401` for each
  call, and deploys go on unrecorded.

It must not be the token above. The agent refuses to start if the two are
the same, so the token gh holds stays one that can write nothing. It can
create deployments and their statuses on `ky1ejs/pillar` and nothing else:
not push, not change a workflow, not read anything private. pillar has no
workflow that runs on a deployment, so recording one starts nothing there.

Then set it and deploy, so the agent picks it up:

```sh
homelab env set pillar PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN <token>
```

```sh
homelab deploy pillar
```

`pillar-deploy status` shows `github on` and the live deployment's id, and
the agent's log says what it recorded after each deploy. To turn it off,
set the variable blank and deploy again.

## The VIP list

The service reads `PILLAR_VIP_FILE`, fixed here to `/data/vip.md`, which is
`PILLAR_HOME/data/vip.md` on the NAS. Its format is `Keep.md`'s: one Markdown
list item per sender, an address or `@domain`, anything else ignored. It is
reread when it changes, and a missing file is an empty list.

`./scripts/preflight.sh --fix` makes an empty one if there is none. It is not
seeded from this repo, because there is nothing here to seed it from: the
digest labeller reads `Keep.md` from the vault (`KEEP_HOST_PATH` in
`gmail-mcp/.env`), and `gmail-mcp/keep/` holds no list. To start from it,
copy it once on the NAS, with the path from `gmail-mcp/.env`:

```sh
cp <KEEP_HOST_PATH>/Keep.md /share/CE_CACHEDEV4_DATA/pillar/data/vip.md
```

```sh
chown 65532:65532 /share/CE_CACHEDEV4_DATA/pillar/data/vip.md
```

**The two lists do not stay in step.** Nothing copies one to the other: the
sandbox may not mount the vault, and the vault agent may not write here.
Edit `vip.md` when you edit `Keep.md`, or copy it again.

## The tailnet address

`pillar-tailscale` joins the tailnet as `pillar` with `tag:pillar` and
serves HTTPS on 443, so the app's address is:

```
https://pillar.tail3df177.ts.net
```

[`serve.json`](serve.json) has no `AllowFunnel`, and `tag:pillar` is not in
the policy's Funnel `nodeAttrs`, so it is not on the internet. No port is
published on the NAS, so it is not on the LAN either.

Make the key after the policy change below: Tailscale admin console,
Settings, Keys, Generate auth key, tagged `tag:pillar`, pre-approved, not
ephemeral, not reusable.

### The tailnet policy

The policy lives in the Tailscale admin console, not in this repo. The whole
policy is in [`docs/mac-studio.md`](../docs/mac-studio.md#before-day-one);
these are the lines `tag:pillar` adds. Add each to the block of the same name
that is already there, and do not add `tag:pillar` to the Funnel `nodeAttrs`:

```jsonc
"tagOwners": {
  "tag:pillar": ["autogroup:admin"]
},
"grants": [
  // Your devices reach Pillar's service on HTTPS. The first grant already
  // allows this; this one keeps it if that grant is narrowed.
  { "src": ["autogroup:member"], "dst": ["tag:pillar"], "ip": ["tcp:443"] },
  // The mac studio reaches it too, and nothing else on the tailnet.
  { "src": ["tag:mac-studio"], "dst": ["tag:pillar"], "ip": ["tcp:443"] }
],
"tests": [
  { "src": "<your login>", "accept": ["tag:pillar:443"] },
  { "src": "tag:mac-studio", "accept": ["tag:pillar:443"], "deny": ["<your login>:22"] },
  // The other tagged nodes cannot reach it.
  { "src": "tag:vault-mcp", "deny": ["tag:pillar:443"] },
  { "src": "tag:gmail-mcp", "deny": ["tag:pillar:443"] },
  { "src": "tag:builds", "deny": ["tag:pillar:443"] },
  { "src": "tag:mac-studio-diag", "deny": ["tag:pillar:443"] },
  // And it reaches nothing.
  { "src": "tag:pillar", "deny": ["<your login>:22", "<your login>:443", "tag:mac-studio:22", "tag:mac-studio:5900"] }
]
```

"Your devices" is `autogroup:member`: every member of the tailnet and every
untagged device they own. Today you are the only member, so that is your
devices, and the NAS, which is yours and untagged. Anyone you later invite
to the tailnet, and their devices, would reach it too, through these lines
and through the existing `autogroup:member` to `*` grant. If you invite
someone, narrow both to your own login. The save runs the tests and refuses
the change if one fails.

## The mailer

`pillar-deploy` sends through `mailer` on the existing
`homelab-mail-monitoring` network, the one the weekly report and Beszel's
alerts use. No change to the mailer is needed: its From is the mailer's
`MAILER_ACCOUNT` and its To an address the mailer already allows. Deploy
`mailer` first; `homelab status` says whether the network is there.

## Deploying

The first time, in this order (steps 3 to 5 on the NAS, as `admin`):

1. Change the tailnet policy, and make the auth key
   ([The tailnet address](#the-tailnet-address)).
2. Make the GitHub token ([The GitHub token](#the-github-token)), and if
   you want deploys shown on GitHub, the second one
   ([Deploys on GitHub](#deploys-on-github)).
3. Pull the checkout, then make `.env` and the folders:

   ```sh
   homelab update
   ```

   ```sh
   homelab cd pillar
   ```

   ```sh
   cp .env.example .env && chmod 600 .env
   ```

   ```sh
   ./scripts/preflight.sh --fix
   ```

4. Fill in `.env` ([The secrets](#the-secrets)), with `homelab env set
   pillar ...` or an editor. Then check it:

   ```sh
   homelab preflight pillar
   ```

5. Deploy:

   ```sh
   homelab deploy pillar
   ```

`homelab deploy pillar` runs [`scripts/deploy.sh`](scripts/deploy.sh). It
pulls and verifies the agent's own image (`ghcr.io/ky1ejs/homelab/pillar`,
built by `.github/workflows/build-pillar.yml`) as every stack's is, starts
the sidecar and the agent, and applies `.env` to the service if one is
running. It does not choose the service's image: on a first deploy the
agent's first check, as it starts, notes the current `:main`, and its next
check, 5 minutes later, installs it. Watch it with:

```sh
homelab logs pillar pillar-deploy -f
```

After that, a merge to pillar's `main` deploys itself. Run `homelab deploy
pillar` again only after changing `.env` or this folder.

## What is running

```sh
docker exec pillar-deploy pillar-deploy status
```

prints the digest running, the last healthy one, whether the running one
failed its last health check, the last one tried, a new digest waiting and
the tries it has used, a start the agent was stopped in the middle of, when
`:main` was last read, what `:main` is now and what the agent would do with
it, every refused digest with why, whether deploys are recorded on GitHub,
and the commit the running digest was built from. `homelab status` shows the running
digest in green only when it is the healthy one and has not since failed a
health check, and the latest refusal.

The same facts are files in `PILLAR_HOME/deploy/` (`running`, `healthy`,
`unhealthy`, `tried`, `pending`, `inflight`, `rollback-from`, `refused.log`,
`last-check`, `commits`, `github-deployment`),
readable by root; [`state.go`](state.go) says what each holds. `commits`
says which commit each digest verified since this version was built from.
For an older digest, open the attestation:

```sh
gh attestation verify oci://ghcr.io/ky1ejs/pillar-service@<digest> --repo ky1ejs/pillar --bundle-from-oci --format json
```

## Rolling back by hand

Install any digest built from pillar's `main`, with the same verification,
health check and roll back as an automatic deploy:

```sh
docker exec pillar-deploy pillar-deploy install sha256:<digest>
```

To go back to the last healthy one, take its digest from `status`. What you
install by hand stays until `:main` moves to a digest the agent has not
tried. The same command retries a digest the agent refused, for example
after a network failure during verification.

An image from another branch, a fork or a self-hosted runner fails
verification here as it would automatically.

### When the database is the problem

If a build failed and the one put back is not healthy either, the email
says so and names the database as a suspect: the failed build may have
migrated it to a version the earlier build refuses. The agent copied the
database before that build started, to `PILLAR_HOME/deploy/db-before`
(`FROM` in that folder says when, and which digest was installed then). As
the NAS admin, from `PILLAR_HOME`, stop the service:

```sh
docker stop pillar
```

Move the database it has now aside, rather than delete it:

```sh
mkdir -p deploy/db-after && mv data/pillar.db* deploy/db-after/
```

Put the copy back:

```sh
cp deploy/db-before/pillar.db* data/
```

Give it back to the service's user:

```sh
chown 65532:65532 data/pillar.db*
```

Then install the digest that was healthy, which starts the service again:

```sh
docker exec pillar-deploy pillar-deploy install sha256:<digest>
```

Anything the service wrote between the copy and the failure (feed changes,
snoozes, reports since) is in `deploy/db-after`, not in what you put back.
The agent replaces `db-before` the next time it starts a digest other than
the last healthy one, so do this before the next merge reaches the NAS, or
stop the agent first.

To stop deploys altogether, stop the agent. The service keeps running:

```sh
docker stop pillar-deploy
```

## Trust boundary

| What | Where | Who can use it |
|---|---|---|
| the Google client, `PILLAR_TOKEN_KEY`, the allowed account | `.env`, named for `pillar` only | `pillar` |
| the sealed Google token, the database, reports, `vip.md` | `PILLAR_HOME/data`, 65532 0700 | `pillar` |
| the APNs key | `PILLAR_HOME/apns`, read-only, outside `/data` | `pillar` |
| the service's secrets and the APNs key, for a check | passed by preflight to a throwaway `check-config` container from the service's own image, with no network ([Checking the settings](#checking-the-settings)) | that container, until it exits |
| the GitHub token, and the optional deployments token | `.env`, named for `pillar-deploy` only | `pillar-deploy`; gh gets only the first |
| the Docker socket | `pillar-deploy` | `pillar-deploy`, which is as strong as root on the NAS |
| port 8080 | `pillar_default` | `pillar-tailscale` and `pillar-deploy` |
| port 443 | the tailnet, `tag:pillar` | the tailnet's members' untagged devices (today: yours and the NAS) and the mac studio |

`pillar` runs with the image's own user, a read-only root, every capability
dropped and `no-new-privileges`. It has no socket and no mount outside
`PILLAR_HOME`.

`pillar-deploy` is the second container in the homelab with the Docker
socket, after `dashboard`'s `homelab-dashd`, and runs as root for the same
reason. What keeps it small:

- **Little input from the network.** It listens on no port. The
  registry gives it one digest, which it checks is `sha256:` and 64 hex
  characters before using it. It reads only the status code of `/healthz`.
  From gh's answer it reads one commit, which must be 40 hex characters.
  With deploys recorded on GitHub, it reads from GitHub's answer only the
  new deployment's id, a positive whole number, and a refusal's message for
  its log; it follows no redirect. The rest is its own settings.
- **One image.** The repository, workflow and branch it verifies against are
  constants in [`agent.go`](agent.go), not settings.
- **One service.** Every Docker command it runs is in [`exec.go`](exec.go):
  `pull`, `image inspect` and `tag` of that image, `image rm` of its local
  tag, and `compose -p pillar` `up`, `stop` or `rm` of the `pillar` service,
  never another. Commands run with a
  clean environment.
- **Read-only, except its state.** Its root is read-only, this folder and
  `PILLAR_HOME/data` are mounted read-only, and its only writable mount is
  `PILLAR_HOME/deploy`.
  Every capability is dropped but `DAC_READ_SEARCH`.
- **About 2,000 lines of Go**, stdlib only, with its tests beside it.

Two things it can do that you should know about:

- It reads this stack's `.env`, service secrets included, because Compose
  needs `.env` to recreate the service. It reads no other stack's.
- It reads the service's data folder, mail data and the sealed Google token
  included, to copy the database before a new build starts. It copies only
  `pillar.db` and its `-wal` and `-shm` files, into `PILLAR_HOME/deploy`,
  0600 and root's. The token stays sealed: the key to it is in `.env`, which
  the agent can also read, so the agent is trusted with both, as anything
  holding the Docker socket already is.
- With `PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN` set, it writes to GitHub:
  deployments and their statuses on `ky1ejs/pillar`, which anyone can read.
  It sends the commit, the digest and a fixed sentence, and nothing of the
  NAS's.
- Verifying fetches Sigstore's signed trust root from
  `tuf-repo-cdn.sigstore.dev` and GitHub's from `tuf-repo.github.com`, so
  gh has network input beyond ghcr.io. That data is signed and checked by
  gh; the agent reads nothing from it but gh's exit status.

The service's image is public, so pulling it needs no credential.

## Outbound traffic

The service enforces its own egress allow list (pillar's `docs/service.md`).
This repo has no way to restrict a stack's outbound traffic at the network
level: its only network control is Docker's `internal` networks, which
would cut the service off from Google entirely. So nothing here repeats the
list.

## What is not tested

- `go test ./...` covers the agent's decisions against fakes (new digest,
  waiting for `:main` to settle, nothing new, registry down, verification
  fails and is retried, pull fails, health check fails and rolls back, roll
  back fails, first deploy fails, a stop partway through and the resume
  after it, the database copy, install by hand, and what each records on
  GitHub), and its parts against stand-ins (the registry, gh's and docker's
  arguments and environment, the health check, the email).
  `test/test-preflight.sh` covers preflight. CI runs both.
- The owner-65532 cases of preflight's APNs key check need root to set up,
  so the test covers only keys readable by everyone or by no one.
- `test/test-preflight.sh` runs the service's check against a stand-in for
  docker: it checks the arguments, that secrets go by environment only, and
  that the names passed match compose's for the service. `docker run --pull
  never`, the label lookup and the command itself have not run on the NAS's
  docker, and nor has `timeout 60` (QTS may have BusyBox's, whose oldest
  versions want `-t 60`; preflight uses it only where `timeout` exists). The
  first `homelab preflight pillar` after the image with the command is
  deployed is their test.
- The GitHub deployments calls are tested against a stand-in server, and
  gh's `--format json` answer against a copy of its shape: neither has run
  against GitHub. The first deploy with the token set is their test; the
  agent's log says what it recorded, or why not.
- Nothing here has run against the NAS, ghcr.io or the Sigstore trust root.
  The first real deploy is the first end-to-end test: watch
  `homelab logs pillar pillar-deploy -f` through it.
- The Dockerfile's gh tarball checksum and the agent image are checked only
  when CI builds them.
