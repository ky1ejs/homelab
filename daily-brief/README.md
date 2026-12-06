# daily-brief

A news brief written each morning by Claude Code on the NAS, read aloud by a
local voice model, uploaded to your own Spotify show and emailed to you with a
link to the episode.

What it covers is up to you: `interests.md`, beside `docker-compose.yml`,
names the sections and what you follow. It is gitignored, because this
repository is public. `interests.example.md` is a starting point.

## How it works

Four containers from one image, each running one job on a schedule with
supercronic:

1. **brief-agent** runs `scripts/write.sh` at 05:30, and again at 08:30 if
   that failed. It starts `claude -p` with web search and web fetch, which
   reads the news and writes `drafts/<date>.json`. The script checks it with
   `daily-brief validate`, gives the agent up to two fresh sessions to fix
   what was refused, and moves the passing copy into
   `published/<date>/script.json`.
2. **brief-voice** looks every five minutes for a published issue with no
   audio, reads it aloud with [Kokoro](https://huggingface.co/hexgrad/Kokoro-82M)
   and writes `episode.mp3` and `timings.json`: where each section and story
   starts and ends.
3. **brief-podcast** looks every five minutes too. It uploads the episode to
   your show with Spotify's [`save-to-spotify`](https://github.com/spotify/save-to-spotify)
   CLI, waits until Spotify has processed it, and sets a chapter per section
   and an in-player link per story to its source. It writes each day's
   progress to `podcast/days/<date>.json`.
4. **brief-publisher** sends the email through the homelab's
   [mailer](../mailer/README.md): the brief as text and HTML, with a
   "Listen on Spotify" link once `podcast/days/` has one.

The email waits for the podcast up to `PODCAST_WAIT` (4 hours) after the
issue is written, then goes without it and says why. An episode that comes
later is still uploaded.

Each of the two steps that reach the outside happens at most once a day. The
email and the upload are each recorded as started before they start, and
nothing starts if that record cannot be written. A step that fails before
it could have reached the mailer or Spotify is retried. One whose outcome is
unknown, such as no answer after the message or a disk too full to record
the reply, is not simply repeated. The podcast job lists the show and adopts
the episode with the day's title if Spotify made it. The publisher never
resends: it logs the unknown send every five minutes and skips that day's
ping to `HC_PING_URL`.

A day that cannot be written still gets an email: a short notice with the
reason, such as the token having expired. Only the 08:30 run sends it, so a
05:30 failure gets its retry first. Set `HC_PING_URL` to a
[healthchecks.io](https://healthchecks.io) check with a one-day period to hear
when no email went out at all.

Episodes older than `RETENTION_DAYS` (21) are deleted from the show, because
Spotify's free tier keeps 30 per show.

## What is kept, and for how long

| What | Where | Deleted by | After |
|---|---|---|---|
| The episode on Spotify | your show | `brief-podcast` | `RETENTION_DAYS` (21) |
| `episode.mp3` | `audio/<date>/` | `brief-voice` | `AUDIO_RETENTION_DAYS` (30) |
| Drafts | `issues/drafts/` | `brief-agent` | 14 days |
| The issue, or its `failed.txt` | `issues/published/<date>/` | `brief-agent` | `RECORD_RETENTION_DAYS` (365) |
| Timings, `failed.txt`, attempt count | `audio/` | `brief-voice` | the same, once the issue is gone |
| The podcast job's progress | `podcast/days/<date>.json` | `brief-podcast` | the same, once the issue is gone |
| The email's record | `state/issues/<date>.json` | `brief-publisher` | the same, once the issue is gone |

The small records are a few KB a day. They are also what stops each step
happening twice, so they go in a fixed order: the writer deletes the issue,
and each other job deletes its own record of that day only after. Every job
acts on a day only while its issue exists, so no job can meet a day it has
done without its record of it. `RECORD_RETENTION_DAYS` is 0 or from 30 to
3650: 0 keeps everything, and the floor keeps it clear of every job's
`LOOKBACK_DAYS`.

Two records stay past it: a podcast record whose episode is still on the show
(with `RETENTION_DAYS` at 0, or a delete that gave up), and an audio folder
that still holds its MP3 (with `AUDIO_RETENTION_DAYS` at 0 or longer). The
audio folder goes once its MP3 does. The podcast record goes only once the
podcast job itself deletes the episode: if you delete it by hand in Spotify,
delete `podcast/days/<date>.json` too, or it stays.

The writer also refuses to write a day when `issues/published/` already holds
a later one, because that means the clock went back, perhaps to a day whose
records are gone. To write that day anyway, give it the date, as in `docker compose exec brief-agent /usr/local/lib/daily-brief/write.sh 2027-01-31`.

A bad `RECORD_RETENTION_DAYS` stops the podcast job and the publisher, as
their other settings do, and the voice job and the writer log it and delete
nothing. `./scripts/preflight.sh` checks it.

## Trust boundary

The agent reads pages written by strangers, which makes it the one part to
design around. Prompt injection needs three things together: private data,
untrusted content and a way out. The agent has the last two by design, so it
is kept away from the first.

| Container | Reads | Writes | Network | Holds |
|---|---|---|---|---|
| `brief-agent` | issues, `interests.md` | `issues/drafts/` only | yes | a model-only token |
| `brief-voice` | issues | audio | **none** | nothing |
| `brief-podcast` | issues, audio | podcast | yes | the Spotify login |
| `brief-publisher` | issues, `podcast/days/`, state | state | the mailer, Healthchecks.io | nothing |

- **The agent** runs with `--restricted` and the tools Read, Glob, Grep, Write,
  Edit, WebSearch and WebFetch only: no Bash, no MCP servers, no subagents, and
  file tools confined to the issues directory. `agent-settings.json` narrows
  writes to `drafts/` and denies reading `/proc`, which holds its token.
  `write.sh` refuses to start if `/state`, `/podcast` or `/audio` is mounted,
  gives each session a fresh empty `HOME` and removes it afterwards, turns off
  Claude Code's auto-memory, and deletes any `CLAUDE.md`, `AGENTS.md` or
  `.claude/` before and after every session, so a page cannot leave
  instructions for the next one.
- **Its token** is from `claude setup-token`: it can make model requests on
  your subscription and nothing else. A leak would cost usage, not data.
- **The voice job** runs third-party ML code over text the web shaped, so it
  has no network at all and nothing to take. The model ships in the image.
- **The podcast job** runs Spotify's CLI, a third-party binary checked by
  sha256 but not read line by line. It has a container of its own because a
  filtered environment cannot keep a secret from a child process, which can
  read its parent's from `/proc`: no other container's variable reaches it. It reads the
  voice job's output through `os.Root`, so a link cannot reach outside the
  audio volume, and copies the MP3 before the CLI sees it.
- **The Spotify login** is the CLI's own `token.json`, in plain text under
  `podcast/home/.config/`, in a 0700 directory only the podcast job mounts.
- **The publisher** never trusts what it reads. It validates every issue
  itself, reads the podcast job's record with a strict schema and a checked
  episode id, puts only checked values into mail headers, and escapes
  everything in the HTML. It holds no mail credential: it hands the email to
  the mailer over the internal `homelab-mail-brief` network, whose only
  other member is the mailer. The mailer sends only from `MAILER_ACCOUNT` and
  only to the addresses on its `MAILER_ALLOW_TO`, so a publisher made to
  misbehave could email those addresses, and nobody else. That list is shared
  by every sender on the mailer, so it holds monitoring's recipients too.

## Sending it

The mailer (`mailer/`) holds the homelab's only Gmail credential and
sends for every stack, so this one has no Google Cloud project, OAuth client
or sign-in of its own. It needs:

- the mailer up first, because it creates the `homelab-mail-brief` network;
- `BRIEF_FROM` set to the mailer's `MAILER_ACCOUNT`;
- `BRIEF_TO` on the mailer's `MAILER_ALLOW_TO`, unless it is `MAILER_ACCOUNT`.

Until 2026-12-05 the publisher had its own OAuth client, a sealed token in
`state/google-token.json` and a `gmail-login` command
([DECISIONS.md](../obsidian-vault/DECISIONS.md#one-mailer-for-every-sender)).
If you set that up, delete `GMAIL_ACCOUNT`, `GMAIL_CLIENT_ID`,
`GMAIL_CLIENT_SECRET` and `BRIEF_TOKEN_KEY` from `.env`, delete
`state/google-token.json`, and delete the OAuth client in its Google Cloud
project. `./scripts/preflight.sh` warns about each one it finds.

## Setting up

### The mailer

Set up [mailer](../mailer/README.md#setting-up) first, signed in, with
`BRIEF_TO` on its `MAILER_ALLOW_TO` if it is not `MAILER_ACCOUNT`.

### On the NAS

```sh
cd /share/CE_CACHEDEV4_DATA/homelab/daily-brief
```

```sh
cp .env.example .env && chmod 600 .env
```

Fill in `.env`. Then write down what you follow:

```sh
cp interests.example.md interests.md
```

```sh
./scripts/preflight.sh --fix
```

```sh
docker compose pull
```

### The Claude Code token

On any machine where Claude Code is logged in to your subscription:

```sh
claude setup-token
```

Put what it prints in `.env` as `CLAUDE_CODE_OAUTH_TOKEN`.

### Spotify

```sh
docker compose run --rm brief-podcast save-to-spotify auth login --no-browser
```

The same paste-back: open the address it prints, approve, and paste the
`http://127.0.0.1:8085/callback?...` address back. Then make the show:

```sh
docker compose run --rm brief-podcast save-to-spotify --json shows create --title "Daily brief" --summary "My morning news brief"
```

If it asks for a cover image, put a square JPEG in the podcast directory and
add `--image /podcast/cover.jpg`.
Put the show's id in `.env` as `SPOTIFY_SHOW_ID`: the bare id or the
`spotify:show:` URI. To list it again:

```sh
docker compose run --rm brief-podcast save-to-spotify --json shows
```

Leave `SPOTIFY_SHOW_ID` blank to send the email with no podcast.

### First run

```sh
./scripts/preflight.sh
```

```sh
docker compose up -d
```

```sh
docker compose exec brief-agent /usr/local/lib/daily-brief/write.sh
```

That writes today's issue now instead of at 05:30. If it fails it publishes
nothing, as the 05:30 run does; add `--final` to have it send the notice
instead. The other jobs pick the issue up within five minutes of each step
finishing:

```sh
docker compose logs -f
```

Or from the repo root: `bin/homelab deploy daily-brief` and
`bin/homelab status daily-brief`.

## When something goes wrong

- **The logs** say what each job did, day by day:
  `docker compose logs brief-agent` (and `brief-voice`, `brief-podcast`,
  `brief-publisher`).
- **A notice email** carries the reason, from the writer's
  `issues/published/<date>/failed.txt` or from the publisher, which checks
  each issue again itself. A voice job that gives up writes
  `audio/<date>/failed.txt`, and that day's email goes without a podcast and
  says why.
- **To redo a day**, move aside what it left: `issues/published/<date>/` to
  write it again, `audio/<date>/` to read it aloud again,
  `podcast/days/<date>.json` to upload it again, and `state/issues/<date>.json`
  to email it again. The last two upload a second episode and send a second
  email: delete the first episode on Spotify before redoing the upload.
- **`handed to the mailer at ... and it never confirmed it`** in the
  publisher's log, every five minutes, means a send's outcome is unknown.
  The mailer's log says whether Gmail answered. Look in the Sent folder. If it
  is not there, move `state/issues/<date>.json` aside to send it.
- **`mailer refused it`** in the publisher's log is retried every five
  minutes. The reply says why: a `From` that is not `MAILER_ACCOUNT`, a
  `BRIEF_TO` not on `MAILER_ALLOW_TO`, or the mailer not signed in
  ([mailer](../mailer/README.md#when-something-goes-wrong)).
- **`mailer ...: connection refused`** or `no such host`: the mailer is
  down, or the publisher is not on `homelab-mail-brief`.

## What is not tested

- **No container has run on the NAS.** The Go tests, the voice tests and the
  writer's tests pass, and a real Kokoro render was checked against the
  podcast job's timeline code. The image builds in CI, where it also runs the
  voice tests and reads one sentence aloud with the real model.
- **`claude -p` has not run with a real token.** The flags exist in the
  pinned 2.1.308, and `test/test-write.sh` checks they are passed, but how
  `--restricted`, `dontAsk` and the policy behave together is unverified.
  The first manual run is that test.
- **No real email or Spotify call has been made.** Both are tested against
  stand-ins: a fake mailer, and a fake CLI that records what it is
  asked. The mailer's own Gmail side is tested against a fake Google server.
  Adopting an upload whose reply was lost assumes Spotify lists a new
  episode at once, under the title it was uploaded with. If it does not, that
  day can get a second episode.
- **The cleanup trusts the clock.** A NAS clock set months ahead would
  delete recent days' records, as it would delete recent episodes. Deleting
  a record still waits for its issue, so this loses history rather than
  sending anything twice. When the clock comes back, the writer refuses to
  write until today passes the newest issue it wrote, so a clock wrong by a
  day costs that day's brief.
- **How long a render takes on the NAS's Celeron is unknown.** It does not
  need to be fast: the email waits up to four hours for it.
