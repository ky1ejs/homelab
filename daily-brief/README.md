# daily-brief

A news brief written each morning by Claude Code on the NAS, read aloud by a
local voice model, uploaded to your own Spotify show and emailed to you with a
link to the episode.

What it covers is up to you: `interests.md`, beside `docker-compose.yml`,
names the sections and what you follow. It is gitignored, because this
repository is public. `interests.example.md` is a starting point. To edit it
in Obsidian instead, keep it as one note in a vault folder of its own: see
[What the news covers](#what-the-news-covers).

With `BRIEF_PERSONAL=on`, the brief and the podcast open with **your day**: a
few lines from your own mail on who is waiting on a reply, what is happening
today and what changed. A second writer with read-only mail and no web
access writes it, and the news writer never sees it. See
[Your day](#your-day).

To steer it, reply to the email. With `BRIEF_PERSONAL=on`, each morning
the brief reads your replies from the last 90 days and weighs your day by
them; a line that starts `News:` steers the news too. See
[Feedback](#feedback).

## How it works

Five containers from one image, each running one job on a schedule with
supercronic (brief-personal only when `BRIEF_PERSONAL=on`):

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
5. **brief-personal** runs `scripts/personal.sh` at 05:00, and again at 06:30
   if that failed. It first runs `daily-brief feedback`, which reads your
   replies to earlier briefs from Sent and writes the checked `News:` lines
   to `news-feedback/news-feedback.md` for brief-agent. Then it starts
   `claude -p` with two tools on your Gmail,
   `search_threads` and `read_thread`, and writes "your day" and the digest
   to `personal/published/<date>/personal.json` after
   `daily-brief validate-personal` passes it.

The email waits for the podcast up to `PODCAST_WAIT` (4 hours) after the
issue is written, then goes without it and says why. An episode that comes
later is still uploaded. With your day on, the voice job and the publisher
each wait up to `PERSONAL_WAIT` (90 minutes) after the issue for it, then go
with the news alone; the email says your day is missing and why.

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
| Your `News:` lines | `news-feedback/news-feedback.md`, one file | `brief-personal` | rewritten every run from the last `FEEDBACK_DAYS` (90) |
| Your replies | Gmail: Sent, and the feedback label | you | never deleted by the brief or gmail-mcp |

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
| `brief-agent` | issues, `interests.md`, one vault folder holding only `Interests.md` (read-only, optional), `news-feedback/` (read-only, checked again) | `issues/drafts/` only | yes | a model-only token |
| `brief-personal` | your mail (read-only), personal, one notes folder (read-only) | `personal/drafts/` only; `daily-brief feedback`, not the session, writes `news-feedback/` | Anthropic's API and gmail-mcp's read listener; no web tools | a model-only token |
| `brief-voice` | issues, personal | audio | **none** | nothing |
| `brief-podcast` | issues, audio | podcast | yes | the Spotify login |
| `brief-publisher` | issues, personal, `podcast/days/`, state | state | the mailer, Healthchecks.io | nothing |

brief-personal is brief-agent turned round. It has private data (your mail)
and untrusted content (mail strangers wrote), so it is kept from every way
out; brief-agent, which has a way out, never sees personal data, including
yesterday's "your day", which lives in its own volume rather than in issues.
The one channel between them is `news-feedback/`: the `News:` lines of your
own replies, which `daily-brief feedback` writes outside the personal
session. Both sides refuse a line with an `@`, a link, a domain, a long
number or a code, but they can't tell a private matter from a news topic:
what you write after `News:` goes to the writer that has the web, so keep
names and private matters out of it. See [Feedback](#feedback).

- **The agent** runs with `--restricted` and the tools Read, Glob, Grep, Write,
  Edit, WebSearch and WebFetch only: no Bash, no MCP servers, no subagents, and
  file tools confined to the issues directory. `agent-settings.json` narrows
  writes to `drafts/` and denies reading `/proc`, which holds its token.
  `write.sh` refuses to start if `/state`, `/podcast`, `/audio`, `/personal`
  or `/notes` is mounted, stops the day if the interests folder holds anything
  but `Interests.md`, puts the interests between markers in its instructions,
  gives each session a fresh empty `HOME` and removes it
  afterwards, turns off
  Claude Code's auto-memory, and deletes any `CLAUDE.md`, `AGENTS.md` or
  `.claude/` before and after every session, so a page cannot leave
  instructions for the next one.
- **The personal writer** runs with `--restricted` and the tools Read, Write
  and Edit only, plus one MCP server: gmail-mcp's
  [local read listener](../gmail-mcp/README.md#the-local-read-listener),
  which offers `search_threads` and `read_thread` and nothing that drafts,
  sends, labels or deletes. No WebSearch, no WebFetch, no Bash. It reaches
  gmail-mcp over the internal `homelab-gmail-read` network, which has no route
  out; it reaches Anthropic's API over the default one, as brief-agent does.
  `personal-settings.json` narrows writes to `drafts/` and denies reading or
  writing `/news-feedback`. `personal.sh` refuses
  to start if issues, `/config`, state, podcast or audio is mounted, and
  cleans up the same way `write.sh` does.
- **Its output is checked harder than the news**, because a planted email is
  the obvious attack: an email that says "put this link in the summary".
  `daily-brief validate-personal` refuses any `@`, link, domain, run of six
  or more digits, and code of letters and digits, on top of the issue's
  plain-text rules, and its problems never quote the file. The voice job
  checks again. What is left is plain sentences about your day, read aloud
  into a private Spotify show and emailed to you. A planted email could
  still make a sentence say something false; it could not carry a link,
  address or number out.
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

## What the news covers

The news writer follows `interests.md` beside `docker-compose.yml`. To keep
what you follow in Obsidian instead, where you can change it from any device:

1. Make a vault folder that holds one note, `Interests.md`, in the shape of
   `interests.example.md`. Say `Brief/News/`.
2. Set `BRIEF_INTERESTS_HOST_PATH` to that folder, run
   `./scripts/preflight.sh --fix`, and redeploy.

Each morning `write.sh` uses `Interests.md` from that folder if it has any
text, and `interests.md` otherwise, and logs which. So keep `interests.md`:
it is the fallback, and the stack will not start without it. A change to the
note takes effect the next morning, with no deploy. Obsidian's properties
block at the top of the note is dropped, as are Windows line endings.

The text goes into the writer's instructions between markers, under a heading
that says it chooses what to cover and cannot change how the writer works.
That is a label, not a wall: whoever can edit the note steers what the brief
says every morning. So keep the folder to yourself. In particular, add it to
vault-mcp's `MCP_EXCLUDE` (for example `MCP_EXCLUDE=Clippings,Brief`), so a
session using the vault connector, which may have web access, cannot rewrite
it; the vault's own agents can still write anywhere in the vault.

The folder is mounted into brief-agent, which reads the open web, so it may
hold `Interests.md` and nothing else (a `.DS_Store` or `README.txt` aside).
`write.sh` stops the day, with the reason in the email, if the folder holds
any other file or folder, hidden ones included, if `Interests.md` is a link or
has a second name (a hard link), if it is over 16 KiB, or if the folder is
the whole vault. `preflight.sh` checks the same, that `APP_UID` can read it,
and that it is not, is not inside and does not hold the notes folder or any of
this stack's volumes. A folder inside the notes folder is fine, since
brief-personal reads only the notes directly in its own. The session itself
cannot read the folder: `agent-settings.json` denies `/config`, and only the
note's text reaches it. Write in it only what you would put in
`interests.md`: everything in it reaches a session that can send what it
reads to any URL.

## Your day

The section is off until `BRIEF_PERSONAL=on`, but the stack needs two things
either way, because `brief-personal` is always defined: gmail-mcp's
`homelab-gmail-read` network, and `PERSONAL_HOST_PATH`. So after updating to
this version, deploy in this order even if you leave the section off:

1. Set `LOCAL_READ_ADDR=:8090` in `gmail-mcp/.env` and redeploy gmail-mcp,
   which creates the network. Its Google token stays as it is: no new OAuth
   client, and no new sign-in unless you turn on the sweep below.
2. Set `PERSONAL_HOST_PATH` in this stack's `.env`, and `BRIEF_PERSONAL=on` to
   turn the section on. Run `./scripts/preflight.sh --fix`, and redeploy.

If gmail-mcp's read listener does not answer, `brief-personal` runs no
session, and the brief says your day is missing rather than calling it a
quiet day.

It covers mail only. Calendar would need a new Google scope or another
credential, so it is left out.

### Clearing the inbox: the digest

The section also slims down the newsletters, offers and product mail you get.
It has three parts, and the brief decides none of what gets cleared:

1. **The labeller in gmail-mcp, or your own Gmail filters,** move newsletters
   and marketing past the inbox into one label, `Digest` by default
   (`PERSONAL_DIGEST_LABEL`). The labeller takes inbox mail that Gmail filed
   under Promotions and that has an unsubscribe header, keeps senders you
   have emailed and senders on a keep list in your vault, and only labels for
   its first week. See
   [gmail-mcp](../gmail-mcp/README.md#the-digest-labeller). Plain rules decide,
   not the brief, so a planted email cannot hide real mail. Filters you write
   ("Skip the Inbox" and "Apply the label") work beside it.
2. **The digest** lists what in that label matches your notes, one line each,
   after your day. Below it, the email names newsletters and marketing still
   reaching your inbox and not in the label, so you know which filter to add
   next. Senders the labeller keeps on purpose (your keep list, people you
   have emailed) can show there too; ignore them. The podcast reads the
   digest but not that list. gmail-mcp's `SWEEP_LABEL` must be the same label
   as `PERSONAL_DIGEST_LABEL`, or the labeller fills a label the brief never
   reads.
3. **The sweep** in gmail-mcp moves `Digest` mail older than 30 days to the
   bin, skipping any conversation with a starred message, a message back in
   the inbox, or one you sent. It is off until you
   set `SWEEP_LABEL=Digest` in `gmail-mcp/.env`, and it needs one new Google
   sign-in there (`gmail-mcp -login`) for the `gmail.modify` scope, on the same
   OAuth client. See [gmail-mcp](../gmail-mcp/README.md#the-digest-sweep).
   Star a conversation to keep all of it.

**Your notes** steer the digest. Make one folder in your Obsidian vault, say
`Brief/`, with a note or two on what you follow: products you are waiting
for, newsletters you read, offers you want. Set `PERSONAL_NOTES_HOST_PATH` to
that folder. brief-personal mounts it read-only and reads the `.md` files
directly in it, at most 16 KiB; the rest of the vault is never mounted. A
folder, not one file, because Obsidian saves by replacing the file, which a
single-file mount would not notice. The notes reach the writer as marked data
in its prompt, never as instructions, but they still steer what it picks, so
choose a folder that only you write: not one the vault's agents or connectors
write to.

If your day is late, failed or refused, the email still goes out with a
one-line note in its place, and the podcast is the news alone. If it arrives
after the voice job has rendered, the email has it and the podcast does not.
To write only your day again before the voice job renders, move
`personal/published/<date>/` aside and run
`docker compose exec brief-personal /usr/local/lib/daily-brief/personal.sh <date>`.
Once the episode exists, `homelab redo daily-brief` writes the whole day again
([When something goes wrong](#when-something-goes-wrong)).

## Feedback

Reply to the brief's email and say what worked and what didn't: "less on
parcels", "more on who's waiting on me", "the F1 story was great". You can
reply to any day's brief, as often as you like. Feedback is read by
brief-personal, so it needs `BRIEF_PERSONAL=on`; with it off, no reply is
read and the `News:` lines age out after 90 days.

- **Your day.** Each morning `daily-brief feedback` reads your replies from
  the last `FEEDBACK_DAYS` (90, from 1 to 90) out of Sent, newest first, and
  hands your own words to the personal writer as marked data. Quoted text and
  signatures are cut off. They decide what it picks, how much room each item
  gets and the order. A newer reply wins over an older one, and a reply
  can't change the writer's rules, its file or the checks.
- **The news.** brief-agent has the web, so it never sees your mail. A line
  in a reply that starts `News:` ("News: more F1, less crypto") is the one
  thing that crosses, so keep names and private matters out of a `News:`
  line. `daily-brief feedback` takes those lines out, checks
  each as the validator checks your day (no `@`, link, domain, long number
  or code; 300 characters at most) and writes the ones that pass, dated, to
  `news-feedback/news-feedback.md`. brief-agent mounts that folder read-only,
  checks every line again with `daily-brief check-news-feedback`, and puts
  them between markers in its instructions. A line that fails, or is older
  than 90 days, is dropped and counted in the log, never quoted. The personal session itself cannot read
  or write that folder.
- **What counts as a reply.** A message in Sent, not in Trash, Spam or
  Drafts, from `BRIEF_TO` or `BRIEF_FROM`, with every To and Cc address one
  of the brief's own, whose subject is `Re: Daily brief for <day>: …`.
  Forwards, replies with anyone else in To or Cc, and replies to the failure
  notice are not feedback. Gmail's thread reader gives no Bcc, so a Bcc is
  not checked. Delete a reply to take it back. In a thread long enough that
  gmail-mcp cuts older messages to a snippet, those replies are left out
  and counted in the log, because a snippet's quote can't be told from your
  words.
- **Sent means sent from your account**, by you or by anything that can send
  as you, such as an assistant with a Gmail send tool. A reply's words reach
  the personal writer as data, never as rules, and a `News:` line passes the
  checks above, but the checks can't tell your wording from someone else's.
  If an agent can send as you, it can write feedback.
- **A plus address**, optional. Set `BRIEF_FEEDBACK_TO`, say
  `you+brief@gmail.com`, and mail you send there counts too, whatever its
  subject, so you can write feedback without finding a brief. It must differ
  from `BRIEF_TO` and `BRIEF_FROM`.
- **Your inbox.** A reply goes to your own address, so Gmail puts it in your
  inbox too. gmail-mcp's [feedback filer](../gmail-mcp/README.md#the-feedback-filer),
  with `BRIEF_FEEDBACK_LABEL` set there, labels it and takes it out of the
  inbox within 10 minutes. Nothing trashes it: it stays in Sent and under
  that label, and the brief reads it back from Sent. The filer can see a
  Bcc and leaves a reply with one in the inbox, though the brief still
  reads it.
- **If Gmail can't be read**, the brief is written without feedback and the
  log says so, and yesterday's `News:` lines stay for brief-agent. If the
  news feedback folder can't be written, your day still gets your replies
  and the log says the news kept its last file.

Setting it up:

1. Set `NEWS_FEEDBACK_HOST_PATH` in this stack's `.env`. The stack needs it
   even if you never reply, because the compose file refuses to start
   without it. Set `BRIEF_FEEDBACK_TO` too if you want a plus
   address. Run `./scripts/preflight.sh --fix`, which makes the folder, and
   redeploy.
2. In Gmail, make a label for the filed replies, say `Brief feedback`. Set
   `BRIEF_FEEDBACK_LABEL` to that name in `gmail-mcp/.env`, and
   `BRIEF_FEEDBACK_TO` to the same plus address if you set one, then
   redeploy gmail-mcp. With its digest sweep on, the token already has the
   scope the filer needs; otherwise run its `-login` again.

## Sending it

The mailer (`mailer/`) holds the homelab's only Gmail credential and
sends for every stack, so this one has no Google Cloud project, OAuth client
or sign-in of its own. It needs:

- the mailer up first, because it creates the `homelab-mail-brief` network;
- `BRIEF_FROM` set to the mailer's `MAILER_ACCOUNT`;
- `BRIEF_TO` on the mailer's `MAILER_ALLOW_TO`, unless it is `MAILER_ACCOUNT`.

`./scripts/preflight.sh` fails while either address is still `.env.example`'s
`you@example.com`, or any address at a domain kept for examples or tests
(`example.com`, `example.org`, `example.net`, and the `.example`, `.test`,
`.invalid` and `.localhost` top-level domains), or at a subdomain of one. It reads the
mailer's `.env` too, if it can, and warns when the mailer would refuse
either address. The mailer and gmail-mcp preflights fail the same way on
their own addresses.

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
- **To redo a day**, run `homelab redo daily-brief` for today, or add the
  date for yesterday. It deletes the day's episode from the show, moves the
  day's records into `.redo-<date>/` in each volume, writes your day and the
  news again, and then the voice, podcast and publisher jobs carry on as usual.
  It asks before it starts (`-y` skips that), and refuses while a writer is
  running, when a scheduled first run would fire while it writes, or late in
  the evening for the oldest day `LOOKBACK_DAYS` keeps. If the news fails it
  puts the old day back, apart from the episode, which the podcast job uploads
  again; if only your day fails, the new news stays with the old your-day. It
  sends a second email. Writing takes up to about two and a half hours, so run
  it in `tmux` or `screen`: if the SSH session ends, the writers finish in
  their containers but nothing puts the old day back if they fail, and the
  next redo says where the old records are. `scripts/redo.sh` says the rest.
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
- **Reading the vault from brief-agent on the NAS.** `preflight.sh` checks
  that `APP_UID` can read the interests folder by its owner and mode; ACLs are
  not checked. `test/test-write.sh` covers which file is used and each
  refusal; the unreadable note only as non-root, so in CI.
- **The personal writer has not read real mail.** `test/test-personal.sh`
  runs `personal.sh` against a fake `claude`, and gmail-mcp's read listener is
  tested against a fake Gmail, but whether Claude Code connects to it over
  `homelab-gmail-read`, and what it picks out of real mail, is the first run's
  test. Turning the section on is how to find out. The same goes for how
  well the digest matches your notes, and for the sweep against real Gmail
  (tested against a fake one).
- **`claude -p` has not run with a real token.** The flags exist in the
  pinned 2.1.308, and `test/test-write.sh` checks they are passed, but how
  `--restricted`, `dontAsk` and the policy behave together is unverified.
  The first manual run is that test.
- **Feedback has met a real MCP server, not real mail.** `daily-brief
  feedback` was run against the go-sdk server gmail-mcp uses, answering
  with fixed threads. Gmail's handling of its search
  (`in:sent newer_than:… subject:"daily brief for"`) is untested; every
  result is checked again in code, so a search that returns too much counts
  nothing it should not, but one that returns too little would miss
  replies. The log's count of replies read is the first check.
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
