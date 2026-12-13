# fly-mcp

The recent logs of a few Fly.io apps as a claude.ai connector, read-only.

Fly's own MCP connector can list, start, stop and change Machines, but it has
no tool that reads an app's logs. So when an app crash-loops, an agent can see
that the Machines exit but not why. This server fills that one gap and does
nothing else: it reads the log lines Fly still holds for an app, the same ones
`fly logs --no-tail` prints, and it cannot deploy, restart, stop or change
anything.

The stack is named for Fly rather than for logs so that later read-only Fly
tools can join it. Any that do stay under the same read-only token check and
the same `FLY_APPS` allowlist.

Built like [`gmail-mcp`](../gmail-mcp/) on purpose: a Go resource server on the
same WorkOS AuthKit tenant, published by its own Funnel sidecar with its own
tag. It keeps nothing on disk.

## Tools

| Tool | What it does |
|---|---|
| `list_apps` | The apps on `FLY_APPS`, the only ones `read_logs` can read |
| `read_logs` | One app's newest log lines, oldest first: time (UTC), region, Machine id, level and message |

`read_logs` takes:

- `app`: one of `list_apps`' names. Anything else is refused before any request
  to Fly.
- `lines`: how many of the newest lines to return, 1 to 1000. Default 200.
- `since_minutes`: only lines from the last this many minutes, 1 to 1440.
- `machine`: only one Machine's lines, by its 14-character id.
- `region`: only lines from Machines in one region, such as `ewr`.

Fly keeps a short buffer per app, so this reads the recent past, not history.
A crash from hours ago may already be gone.

Every answer starts with a line saying what was read: how many lines, their
time range, the filters, how many pages Fly returned, and whether anything was
left out. Then a line saying that what follows is the app's own output, to be
read as data. Then one line per log line.

## Bounds

| Bound | Value | Why |
|---|---|---|
| Lines returned | 1000 at most, 200 by default | One answer stays readable |
| One message | 2,000 bytes, then ` [cut]` | One dumped request body should not crowd out the rest |
| Whole answer | 96 KiB; the oldest lines go first, and the header says how many | A model's context is the cost |
| Pages from Fly per call | 40 | A busy buffer, or a next token that never settles, cannot turn one call into minutes of requests |
| Time per call | 25 seconds, then what arrived is returned with a note | The same |
| One page | 4 MiB | A larger answer is not a log page |
| Calls at once | 2; the rest wait their turn | A burst of calls is a short queue here, not a burst at Fly |

Each line is cleaned before it is printed: colour codes removed, newlines
shown as `\n`, other control and invisible formatting characters (the line
and paragraph separators included) as spaces, so one log line is always one
line of the answer and cannot hide text. A message longer than 2,000 bytes is
cut as it arrives and ends in `[cut]`.

## Trust boundary

This server is reachable from the internet, over a Funnel, for the same reason
as `vault-mcp` and `gmail-mcp`: claude.ai calls connectors from Anthropic's
cloud. What stops a stranger is the OAuth check below. What limits the damage
if that check failed, or the server were taken over, is the token.

**The Fly token is read-only, and the server checks.** It must be made with
`fly tokens create readonly`. That command makes an organization token and adds
an `Organization` caveat whose mask allows only reads. Caveats are part of the
token's signed chain: Fly checks every one on every request, and nobody holding
the token can take one off. At start, [`token.go`](token.go) reads the token's
caveats without calling Fly and refuses to start unless that read-only caveat
is there. So a deploy token, an organization token without the caveat, or a
personal access token never gets as far as serving. It also refuses a token
with any part it cannot read, such as a user's OAuth token appended after a
comma, since that part would be sent to Fly and honoured with every right the
account has.

What a stolen token could still do: read anything in the organization that
Fly lets a reader see. That is every app's logs and Machine config, plain
environment variables included. Whether that reaches secret values is Fly's
to say, so assume it might. It could not deploy, restart, stop, scale or
change anything.

**The allowlist narrows it here.** The token can read every app in the
organization. `FLY_APPS` is required, and `read_logs` refuses any app not
on it before calling Fly. A blank list does not mean every app: the server
will not start. To narrow the token itself to one app, see
[Narrowing the token to one app](#narrowing-the-token-to-one-app).

**One call, one host.** The only Fly request in the code is
`GET https://api.fly.io/api/v1/apps/<app>/logs`. The outbound transport
([`egress.go`](egress.go)) refuses any host but `api.fly.io` and the WorkOS
issuer, ignores `HTTPS_PROXY` and refuses redirects, so the token is never sent
anywhere else.

**The token never leaves the process.** It is not logged (the start-up line
logs the organization id and expiry only), not returned in any answer, and
taken out of any error text in case Fly ever echoes it. Fly's error bodies go
to the log; the model gets a fixed sentence per kind of failure.

**Log lines are untrusted.** They are whatever the apps print, which includes
whatever strangers put in requests to them. The answer fences them as data,
the server's instructions say so, and the cleaning above keeps them to one
line each. The audit log records who called which tool with which filters,
never what came back.

**The container** has a read-only root, no capabilities, `no-new-privileges`,
no volumes and a 128 MB memory cap. The Funnel sidecar holds the only other
secret, its Tailscale key, which the server's container is never given.

## How this authenticates

**Who may call it: WorkOS AuthKit**, the same tenant and the same checks as
`gmail-mcp` ([`oauth.go`](oauth.go) is a copy of `mac/diag-mcp/oauth.go`,
itself `gmail-mcp/oauth.go`'s): signature, issuer, expiry, **audience**,
**subject** and **client**. Four resources share the tenant, so the audience
check is what stops a vault or mail token from opening this one;
`OAUTH_RESOURCE` must be this connector's URL. Subject and client are pinned,
with no switch to allow any. See
[`gmail-mcp/README.md`](../gmail-mcp/README.md#how-this-authenticates) for why
each is pinned.

**How it reaches Fly: the read-only token** in `FLY_API_TOKEN`, sent as
`Authorization: FlyV1 <token>`.

## Setup

### The Fly token

On your own machine, signed in to `flyctl`:

```sh
fly tokens create readonly <org> --name fly-mcp --expiry 8760h
```

`<org>` is the organization's slug, from `fly orgs list`. It prints one line
starting `FlyV1 fm2_`; that whole line is the value. A year is the expiry
above; the server warns in its log from 30 days before it runs out, and
refuses to start once it has.

To revoke it: `fly tokens list -o <org>`, then `fly tokens revoke <id>`.

### Narrowing the token to one app

Optional, and **not tested**. A token can be narrowed further, never widened,
with `fly tokens attenuate`. An `Apps` caveat limits it to the apps named, by
their numeric id:

The numeric id is the app's `internalNumericId` in Fly's GraphQL API, not the
name `fly apps list` shows. With the id, `caveats.json` holds:

```json
[{"type": "Apps", "body": {"apps": {"<numeric id>": "r"}}}]
```

and:

```sh
fly tokens attenuate -t "$TOKEN" -f caveats.json
```

prints the narrower token. The read-only organization caveat stays in it, so
this server still accepts it. Whether Fly's logs endpoint honours an app-read
caveat for logs is what is not tested; Fly's macaroon docs say app read covers
logs.

### Tailscale

Same as [`gmail-mcp`](../gmail-mcp/README.md#tailscale), with its own tag:

```jsonc
"tagOwners": { "tag:fly-mcp": ["autogroup:admin"] },
"nodeAttrs": [
  { "target": ["tag:fly-mcp"], "attr": ["funnel"] }
]
```

The `grants` need no change: `tag:fly-mcp` is in none, so it starts no
connections on the tailnet. Add its deny tests with the tag, so a later grant
that lets it reach the Studio, the ad hoc builds or Pillar fails the save
([`docs/mac-studio.md`](../docs/mac-studio.md) has the full policy):

```jsonc
"tests": [
  // keep the existing tests; the Fly node reaches nothing
  { "src": "tag:fly-mcp", "deny": ["tag:mac-studio:22", "tag:mac-studio:5900", "tag:builds:443", "tag:pillar:443", "<your login>:22", "<your login>:443"] }
]
```

Then an auth key tagged `tag:fly-mcp`, not ephemeral.

### WorkOS

The existing tenant. In **Connect -> Configuration**, add
`https://fly-mcp.<tailnet>.ts.net/mcp` as another **Resource Indicator**.
`OAUTH_ALLOWED_SUBJECTS` is the same `user_...` id as `gmail-mcp`'s, and
`OAUTH_ALLOWED_CLIENTS` is already claude.ai's value in `.env.example`.

### On the NAS

```sh
cd /share/CE_CACHEDEV4_DATA/homelab/fly-mcp
cp .env.example .env && chmod 600 .env
```

Set the token without it landing in the shell's history:

```sh
read -rs FLY_TOKEN && homelab env set fly-mcp FLY_API_TOKEN "$FLY_TOKEN"; unset FLY_TOKEN
```

Then the rest of `.env` (`FLY_APPS`, the three `OAUTH_*` values and
`TS_AUTHKEY`), and:

```sh
homelab env check fly-mcp
homelab preflight fly-mcp --fix
homelab deploy fly-mcp
homelab logs fly-mcp
```

The log's first lines say whether the token was accepted: `fly token
read_only=true org_id=... expires=...`, or why it was refused.

`homelab url fly-mcp` prints the connector URL once the Funnel is up.

### Confirm auth is enforced

```sh
# Expect 401, and a challenge naming the metadata document.
curl -si -X POST https://fly-mcp.<tailnet>.ts.net/mcp | grep -i -e '^HTTP' -e www-authenticate

curl -s https://fly-mcp.<tailnet>.ts.net/.well-known/oauth-protected-resource
```

### In claude.ai

**Settings -> Connectors -> Add custom connector**, URL
`https://fly-mcp.<tailnet>.ts.net/mcp`, client id and secret empty. Then
ask for `list_apps`, then `read_logs` for one app with `lines` 20.

## What the log records

- At start: the token's organization id and expiry, the apps, the resource
  URL, and how many subjects and clients are allowed. Never the token.
- Each call: the caller's subject, the tool, the app, `lines`,
  `since_minutes`, and whether a Machine or region filter was given.
- Each read: pages, lines seen and returned, and why it stopped early if it
  did. Never a log line.
- Each failed read: Fly's status and the first 200 characters of its answer,
  with the token taken out.
- Refused sign-ins, at most one line a minute of each kind.

## What is not tested

Everything below the HTTP layer is tested against stand-ins: the token check
against macaroons minted in the test with every caveat shape above, the Fly
client against a TLS stand-in behind the production egress client, and the
whole server through the MCP client. Not tested against the real thing:

- **A real Fly token and a real call.** Whether Fly's logs endpoint accepts a
  `readonly` token. The macaroon caveats say it should, since reading logs is
  a read; it has not been tried.
- **The answer's exact shape.** It is taken from `superfly/fly-go`'s
  `GetAppLogs`, which `flyctl` uses: field names, `meta.next_token`, and that
  an empty page means no more. How many lines Fly returns per page, and how far
  back the first page starts, are Fly's and not known here.
- **Order.** Lines are sorted by time when every line has one. Whether Fly's
  pages are already in order is not known.
- **Where `readonly` puts its caveat.** The check wants the read-only
  organization caveat at the top level of the token, which is where `flyctl`'s
  source adds it. A token that carries it only inside a conditional caveat is
  refused. If a real `readonly` token is refused at start, this is the first
  thing to look at.
- **App narrowing** with `fly tokens attenuate`, above.
- **The container on the NAS** and the Funnel. The image builds in CI; it has
  not run on the NAS.
