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
outside `PILLAR_HOME` and this folder, and no port is published on the NAS.

## How a merge reaches the NAS

1. A merge to pillar's `main` builds the image and attests it in
   `ky1ejs/pillar/.github/workflows/image.yml`.
2. Within 5 minutes the agent reads `:main` from ghcr.io (an anonymous
   token, one `HEAD` of the manifest) and sees a digest it has not tried.
3. It records the digest as tried, then runs, with your rules exactly:

   ```sh
   gh attestation verify oci://ghcr.io/ky1ejs/pillar-service@<digest> --repo ky1ejs/pillar --signer-workflow ky1ejs/pillar/.github/workflows/image.yml --source-ref refs/heads/main --deny-self-hosted-runners --bundle-from-oci
   ```

   A digest that fails is never pulled or run, and you get an email.
4. It pulls `ghcr.io/ky1ejs/pillar-service@<digest>`, tags it
   `pillar-service:running`, and recreates `pillar` alone
   (`docker compose -p pillar up -d --no-deps --force-recreate pillar`).
5. It waits for three `200`s in a row from `http://pillar:8080/healthz`,
   two seconds apart, within `PILLAR_DEPLOY_HEALTH_TIMEOUT` (90s).
6. Healthy: it records the digest as running and healthy. Unhealthy: it
   puts the last healthy digest back, checks that one is healthy, and
   emails you what failed.

The agent's decisions, in [`agent.go`](agent.go):

| `:main` is | It does |
|---|---|
| the digest running now | nothing |
| a digest it tried before, whatever happened | nothing. A digest is tried once; to try it again, install it by hand |
| a digest it refused before | nothing |
| new | verify, pull, start, check health |
| unreadable (ghcr down, no network) | nothing, and changes no state; the next check reads again |

| A new digest | It does | You get |
|---|---|---|
| fails verification | never pulls it | "Pillar: <digest> not deployed, attestation failed", with gh's output |
| verifies, the pull fails | restarts nothing | "... not deployed, pull failed" |
| starts, fails its health check, an earlier healthy one exists | puts that back and checks it | "... failed its health check, rolled back to <digest>" |
| the same, and the earlier one is unhealthy too | leaves it running, says so | "... and <digest> is not healthy either" |
| the same, on the first deploy | stops `pillar` | "... nothing to roll back to" |
| passes | records it | nothing |

Every email ends with the command to look at or retry. A bad digest is never
retried in a loop: the next attempt is the next merge, or you, by hand.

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

"Your devices" is `autogroup:member`, which includes the NAS: it is yours
and untagged. That is how the policy already treats it. The save runs the
tests and refuses the change if one fails.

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
2. Make the GitHub token ([The GitHub token](#the-github-token)).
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
agent's first check, as it starts, installs the current `:main`. Watch it
with:

```sh
homelab logs pillar pillar-deploy -f
```

After that, a merge to pillar's `main` deploys itself. Run `homelab deploy
pillar` again only after changing `.env` or this folder.

## What is running

```sh
docker exec pillar-deploy pillar-deploy status
```

prints the digest running, the last healthy one, the last one tried, when
`:main` was last read, what `:main` is now and what the agent would do with
it, and every refused digest with why. `homelab status` shows the running
and healthy digests and the latest refusal too.

The same facts are files in `PILLAR_HOME/deploy/` (`running`, `healthy`,
`tried`, `refused.log`, `last-check`), readable by root. To see which commit
a digest is, open the attestation:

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
| the GitHub token | `.env`, named for `pillar-deploy` only | `pillar-deploy` |
| the Docker socket | `pillar-deploy` | `pillar-deploy`, which is as strong as root on the NAS |
| port 8080 | `pillar_default` | `pillar-tailscale` and `pillar-deploy` |
| port 443 | the tailnet, `tag:pillar` | your devices and the mac studio |

`pillar` runs with the image's own user, a read-only root, every capability
dropped and `no-new-privileges`. It has no socket and no mount outside
`PILLAR_HOME`.

`pillar-deploy` is the second container in the homelab with the Docker
socket, after `dashboard`'s `homelab-dashd`, and runs as root for the same
reason. What keeps it small:

- **No input from the network but the registry.** It listens on no port. The
  registry gives it one digest, which it checks is `sha256:` and 64 hex
  characters before using it. It reads only the status code of `/healthz`.
  The rest is its own settings.
- **One image.** The repository, workflow and branch it verifies against are
  constants in [`agent.go`](agent.go), not settings.
- **One service.** Every Docker command it runs is in [`exec.go`](exec.go):
  `pull`, `image inspect` and `tag` of that image, and `compose -p pillar`
  `up` or `stop` of the `pillar` service, never another. Commands run with a
  clean environment.
- **Read-only, except its state.** Its root is read-only, this folder is
  mounted read-only, and its only writable mount is `PILLAR_HOME/deploy`.
  Every capability is dropped but `DAC_READ_SEARCH`.
- **About 1,200 lines of Go**, stdlib only, with its tests beside it.

Two things it can do that you should know about:

- It reads this stack's `.env`, service secrets included, because Compose
  needs `.env` to recreate the service. It reads no other stack's.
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
  nothing new, registry down, verification fails, pull fails, health check
  fails and rolls back, roll back fails, first deploy fails, install by
  hand), and its parts against stand-ins (the registry, gh's and docker's
  arguments and environment, the health check, the email).
  `test/test-preflight.sh` covers preflight. CI runs both.
- Nothing here has run against the NAS, ghcr.io or the Sigstore trust root.
  The first real deploy is the first end-to-end test: watch
  `homelab logs pillar pillar-deploy -f` through it.
- The Dockerfile's gh tarball checksum and the agent image are checked only
  when CI builds them.
