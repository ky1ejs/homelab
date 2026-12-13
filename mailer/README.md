# mailer

The homelab's one way out for email: a send-only SMTP relay. Every stack that
sends mail hands it to the mailer over SMTP, and the mailer sends it from your Gmail account with
Gmail's API, under the homelab's only Gmail credential: a grant that can send
mail and do nothing else.

| Sender | How it reaches the mailer |
|---|---|
| monitoring's weekly report (`weekly-report`) | `homelab-mail-monitoring` network |
| Beszel's alert emails (`beszel`) | `homelab-mail-monitoring` network |
| the daily brief (`brief-publisher`) | `homelab-mail-brief` network |
| Pillar's deploy agent (`pillar-deploy`) | `homelab-mail-monitoring` network |

Before it, monitoring held a Gmail App Password for the weekly report, Beszel
held another for alerts, and the daily brief had its own OAuth client. A new
sender meant a new credential. Now it means attaching a container to one of
the mailer's networks. The reasoning is in
[DECISIONS.md](../obsidian-vault/DECISIONS.md#one-mailer-for-every-sender).

## How it works

`mailer serve` is a small SMTP server written for this, on port 2525. A
caller connects, says who the message is for, and sends it. The mailer:

1. refuses any recipient not in `MAILER_ALLOW_TO` (or `MAILER_ACCOUNT`), at the
   `RCPT` command, before any message is sent;
2. checks the message: `From` must be `MAILER_ACCOUNT` (the display name is
   kept, unless it holds an `@`), every address in `To`, `Cc` and `Bcc` must
   be one the caller gave at `RCPT`, and headers that send replies or receipts
   elsewhere (`Sender`, `Reply-To`, `Return-Path`, `Resent-*`,
   `Mail-Reply-To`, `Mail-Followup-To`, `Disposition-Notification-To`,
   `Return-Receipt-To`) are refused;
3. rewrites `To`, `Cc` and `Bcc` from its own parse of them, and puts any
   recipient the headers leave out into `Bcc`, because Gmail's API takes
   recipients from the headers, not from the SMTP envelope;
4. counts the send against `MAILER_MAX_PER_HOUR` and `MAILER_MAX_PER_DAY`;
5. sends it with `messages.send` and answers only once Gmail does.

The reply tells the caller what happened:

| Reply | Means |
|---|---|
| `250 2.0.0 OK id=<gmail id>` | Gmail sent it. |
| `451 4.3.0 not sent: <why>` | It was certainly not sent: try again later. Not signed in, a limit reached, Gmail refused it with a 4xx. |
| `550` / `552` | Refused: a recipient not on the list, a bad header, too big. Sending it again will not help. |
| the connection closes with no reply | Gmail's answer was lost, or Gmail answered with a 5xx, so nobody knows whether it was sent. The mailer's log says so. Look in the Sent folder. |

The last row is deliberate. The daily brief must never send the same issue
twice, so the mailer passes an unknown outcome on as an unknown outcome rather
than guessing.

## Trust boundary

| What | Where | Who can use it |
|---|---|---|
| the refresh token | `STATE_HOST_PATH/google-token.json`, sealed with `MAILER_TOKEN_KEY` | the mailer only |
| `MAILER_TOKEN_KEY`, the Google client | `mailer/.env` | the mailer only |
| port 2525 | the two internal networks | containers attached to them |

- **No TLS and no AUTH.** The mailer is reached only over internal Docker
  networks, so a connection to it never leaves the NAS's kernel. Who may send
  is decided by which containers are attached to those networks, which only
  root on the NAS can change. TLS would protect nothing that crosses a wire,
  and Beszel's mail library checks the certificate against the host name, so
  a private certificate for `mailer` would need a private CA added to an
  upstream image.
  Go's mail client refuses to send a password without TLS to any host but
  localhost, so AUTH would need TLS too.
- **Nothing is published.** No port on the host, the LAN or the tailnet.
  `internal: true` networks have no route out, so their other members reach
  the mailer and nothing past it.
- **Two networks, not one,** so the daily brief's publisher can reach the
  mailer and not Beszel's hub, and the weekly report cannot reach the brief.
  Beszel's hub honours its identity header only from its own network's
  gateway (`TRUSTED_PROXY_IPS` in `monitoring/docker-compose.yml`), so being
  on the mailer's network does not let the mailer sign in to it.
- **What a compromised caller can do:** send mail as you to the addresses in
  `MAILER_ALLOW_TO`, up to the limits. The list is one list for every caller,
  so a caller can reach every other caller's recipients too. It cannot email
  anyone else, cannot send from another address or put one in From's display
  name, cannot route replies or read receipts elsewhere, and cannot read the
  mailbox: the grant is `gmail.send` only.
- **The limits** (20 an hour, 200 a day by default) are far above what the
  homelab sends and well under Gmail's own daily limit. Running into Gmail's
  limit would stop all sending from the account, the mail you send by hand
  included, for up to a day. They are counted in memory, so a restart resets
  them.
- **The logs name domains and counts, not addresses,** because they get
  pasted into chats.

## The Google client

The mailer needs one Desktop OAuth client, in a Google Cloud project of its
own. Not gmail-mcp's project:

- Google's incremental authorization works per project, so a token from
  gmail-mcp's project could come back with gmail-mcp's read and compose
  scopes too. `login` refuses a token with any scope beyond `gmail.send`, so
  that would be a login that never works, not a wider grant.
- Revoking one client's token can revoke every client's in the same project
  ([forum report](https://discuss.google.dev/t/multiple-oauth-clients-in-the-same-google-cloud-project-revoking-each-others-token/293608),
  not in Google's docs), and `login` revokes on any refusal. Sharing would let
  a bad login here cut gmail-mcp off.

This is the last OAuth client a homelab sender needs: new senders use the
mailer.

**Revoking it** (Google Account -> Security -> Third-party access, or deleting
the client) stops every homelab email at once. Each caller then gets
`451 not sent: Google no longer accepts the stored token` and the mailer's log
says to run `login` again.

## Setting up

### Google Cloud

1. Create a **new** project for the mailer and enable the **Gmail API**.
2. **OAuth consent screen**: **Internal** if the mailbox is on Google
   Workspace. Internal apps skip verification and their refresh tokens do not
   expire on a schedule. A personal account can only be External, and in
   Testing status Google expires refresh tokens after 7 days.
3. **Credentials -> Create OAuth client -> Desktop app.** Copy the id and
   secret into `.env`.

### On the NAS

```sh
cd /share/CE_CACHEDEV4_DATA/homelab/mailer
```

```sh
cp .env.example .env && chmod 600 .env
```

Fill in `.env`. `MAILER_TOKEN_KEY` comes from:

```sh
openssl rand -base64 32
```

```sh
./scripts/preflight.sh --fix
```

```sh
docker compose pull
```

```sh
docker compose up -d
```

The mailer starts without a token and answers every caller with
`451 not sent: not signed in`, so it can be up while you sign in.

### Signing in

```sh
docker compose run --rm mailer login
```

It prints a Google address. Open it on the Mac and consent as
`MAILER_ACCOUNT`. Google then sends the browser to
`http://127.0.0.1:8766/callback`, which does not load: nothing listens
there. Copy that page's full address and paste it into the terminal. It
refuses, and revokes the grant, if you consent as another account or untick
the send scope. The running mailer picks the new token up on its next send.

Or from the repo root: `bin/homelab deploy mailer` and
`bin/homelab status mailer`.

## Adding a sender

1. Attach its container to `homelab-mail-monitoring` or `homelab-mail-brief`
   (declared `external: true` in its compose file), or add a new internal
   network to this compose file for it.
2. Point it at `mailer:2525`, plain SMTP, no username or password.
3. Set its From to `MAILER_ACCOUNT`, and add its recipients to
   `MAILER_ALLOW_TO`.

## When something goes wrong

- **`docker compose logs mailer`** has a line per message: which
  container sent it, to how many recipients, and Gmail's id, or why not.
- **`not on this mailer's recipient list`**: add the address to
  `MAILER_ALLOW_TO` and `docker compose up -d`.
- **`From must be ...`**: the caller's From is not `MAILER_ACCOUNT`. Fix the
  caller's setting (`REPORT_FROM`, `BRIEF_FROM`, `PILLAR_DEPLOY_MAIL_FROM`,
  or Beszel's sender address, which `homelab setup monitoring` sets from
  `REPORT_FROM`).
- **`Google no longer accepts the stored token`**: the grant was revoked or
  expired. Run `login` again.
- **`OUTCOME UNKNOWN`**: Gmail's answer was lost. Look in the Sent folder.
- **`network homelab-mail-... not found`** when starting another stack: this
  stack is not up yet. Start it first.

## What is not tested

- **No real Gmail call has been made.** The Google side is tested against a
  stand-in server. The login and token store are the daily brief's, moved
  here unchanged in what they do.
- **The SMTP side is tested with Go's own mail client**, which is what the
  weekly report, the daily brief and Beszel's library use underneath. It has
  not been tried against any other client.
- **Beszel's alert email through the mailer** is checked in CI only as far as
  the hub's settings (`monitoring/scripts/e2e.sh`). The first real alert, or
  the hub's "send test email" button, is the end-to-end test.
