# agent-runs

A private record of agent sessions and agent loop runs, kept for charting
what they cost and how they went.

Every machine that runs an agent (the Mac Studio, a laptop, a cloud session)
sends each finished session to a private bucket, encrypted on that machine
first. This stack, on the NAS, pulls the new archives every hour, keeps them,
and rebuilds a set of tables DuckDB can query: tokens per response and model,
tool calls, session and run times, and the loop's own event log.

```
 runner (any machine)                bucket (R2)           NAS (this stack)
 ───────────────────                 ───────────           ────────────────
 session ends
   └─ agent-run-export ── age ─────▶ v1/<day>/<id>.tar.age ──▶ raw/   (still encrypted)
      tar of transcript,  encrypt        append-only,           └─ derive ─▶ tables/
      subagents, run log  to the NAS     no overwrite                       (no text)
                          public key     or delete
```

What this design protects against:

- **The bucket provider** sees only ciphertext. Transcripts hold everything an
  agent read, secrets included, so nothing leaves a runner unencrypted.
- **A leaked runner token** can add archives but not read one: every archive
  is encrypted to a public key, and only the NAS holds the identity. The
  bucket's lock rule stops it deleting or overwriting what is there. It can
  add false sessions, or a false newer copy of a real one, and fill the
  bucket; see [Which copy counts](#which-copy-counts) for how to drop one,
  and `AGENT_RUNS_MIN_FREE_GB` for the NAS's disk.
- **Losing the bucket** loses nothing older than the last pull: the NAS keeps
  every archive it has pulled and never deletes one.
- **The tables** hold counts, times, model and tool names, never a prompt, a
  tool's input or output, or any transcript text. They are what you copy to a
  laptop to chart. The raw archives stay the only copy of the text.

Nothing in git holds run data, the bucket's name or a key. This repo is
public.

## Parts

| Part | Where it runs | What it does |
|---|---|---|
| [`export/agent-run-export`](export/agent-run-export) | every runner | Bundles one session (and, for a loop run, its run files), encrypts it with `age`, uploads it once |
| `agent-runs loop` | the NAS, this stack | Every `AGENT_RUNS_INTERVAL` (1h): pull new archives, then derive |
| `agent-runs pull` / `derive` | the NAS, by hand | One step of the loop |
| `agent-runs backfill` | the NAS, by hand | Turns transcripts saved before the exporter existed into archives |

The archive format is in [`archive.go`](archive.go); the tables are in
[`views.sql`](views.sql).

## Setup

### The bucket

A Cloudflare R2 bucket, private (no public URL, no custom domain). R2 is used
for its free egress and its bucket lock rules; any S3 store that takes
`If-None-Match` on a PUT would do.

1. Create the bucket.
2. Add a **bucket lock rule** on the prefix `v1/`, retention **indefinite**.
   R2 then refuses any delete or overwrite of an object under `v1/`, whoever
   asks. Only an admin who first removes the rule can delete.
3. Create two **R2 API tokens**, each scoped to this one bucket:
   - **Object Read & Write**, for the runners.
   - **Object Read**, for the NAS.

R2 has no write-only token level: Object Read & Write is the narrowest that
can upload. So the runners' token can also read and list the bucket. That is
acceptable because everything in it is encrypted to the NAS's key, and the
lock rule stops the token deleting or rewriting anything. Each runner's key
names are unique and each upload says `If-None-Match: *`, so a runner never
needs to overwrite either.

Note the account id (in the endpoint, `https://<account id>.r2.cloudflarestorage.com`),
the bucket's name and both tokens' key id and secret. They go in `.env` on the
NAS and in each runner's settings, never in this repo.

### The key

The archives are encrypted with [age](https://age-encryption.org). On the NAS:

```sh
age-keygen -o age-identity
```

It prints the public key, `age1...`. That is `AGENT_RUNS_RECIPIENT` on every
runner and on the NAS. The file holds the identity: put it at
`IDENTITY_HOST_PATH`, owned by `APP_UID`, mode `0400`, outside
`DATA_HOST_PATH`. The program refuses it if its group or anyone else can
read it: on a QNAP the group is `everyone`.

**Keep an offline copy of the identity** (a password manager, or paper). It is
the only way to open the archives: lose it and every archive is noise.

### On the NAS

```sh
cd agent-runs
cp .env.example .env && chmod 600 .env
```

Fill in `.env`, then:

```sh
./scripts/preflight.sh --fix
```

```sh
docker compose up -d
```

`preflight.sh` checks `.env`, creates the data folder with the right owner
and mode, and checks the identity file's owner, mode and contents (without
printing them). Without `--fix` it only checks.

The container has no ports, a read-only root, no capabilities, and reads the
bucket with the Object Read token only.

### Capturing runs

Install the exporter on each machine that runs agents. It needs bash, tar,
gzip, curl 7.87 or later, jq and age:

```sh
install -m 755 export/agent-run-export ~/.local/bin/
```

Its settings go in `~/.config/agent-runs/export.env`, mode `0600`, or in the
environment (the environment wins):

```sh
AGENT_RUNS_ENDPOINT=https://<account id>.r2.cloudflarestorage.com
AGENT_RUNS_BUCKET=<bucket>
AGENT_RUNS_ACCESS_KEY_ID=<runners' token>
AGENT_RUNS_SECRET_ACCESS_KEY=<runners' token secret>
AGENT_RUNS_RECIPIENT=age1...
AGENT_RUNS_SOURCE=mac-studio
```

The file is refused unless it is yours and no one else can read it. The
secret reaches curl on stdin, never on its command line.

Then hook it in, once per machine:

- **Every Claude Code session**: a `SessionEnd` hook in
  `~/.claude/settings.json`. It returns at once and exports in the
  background, logging to `~/.local/state/agent-runs/export.log`.

  ```json
  {
    "hooks": {
      "SessionEnd": [
        { "hooks": [{ "type": "command", "command": "$HOME/.local/bin/agent-run-export --hook" }] }
      ]
    }
  }
  ```

- **kstack agent loop runs**: set `AGENT_LOOP_RUN_EXPORT` to the exporter, in
  the shell the loop starts from:

  ```sh
  export AGENT_LOOP_RUN_EXPORT="$HOME/.local/bin/agent-run-export"
  ```

  kstack's `run-export.sh` runs it at each stop of a run with the run's
  folder, so the archive also carries the run's id, event logs and goal.

A machine with both sends a loop session twice. That is fine: the NAS keeps
one copy of each session (see [Which copy counts](#which-copy-counts)).

**Cloud sessions** have no home folder that lasts, so set the six settings as
the environment's variables, add `age` and `jq` to its setup, and allow the
bucket's host (`<account id>.r2.cloudflarestorage.com`) in its network
settings. Check its curl is 7.87 or later: Ubuntu 22.04's is not. The token is
then visible to the agent in that session. That is the same trade as above:
it can read ciphertext and add archives, false ones included.

### Labels

Write `labels.csv` in the data folder to name runs or sessions for charts:

```
id,label
<loop run id>,Orca web: auth rewrite
<session uuid>,Cut App Store release
```

The id is a loop run id or a session id, and `#` starts a comment. A
session's own label wins over its run's. Quote a label that has a comma. The next derive picks the file up.

## Backfill

Transcripts from before the exporter, as a `.tgz` of Claude Code's
`~/.claude/projects` (or part of it), go in once:

```sh
docker compose run --rm -v /path/on/nas:/import:ro agent-runs \
  backfill -in /import/<file>.tgz -source mac-studio
```

Each session (a `<uuid>.jsonl` with its `<uuid>/subagents/`) becomes one
archive in `raw/backfill/`, encrypted like the rest; the command reads each one
back before moving on. Running it again, or on an overlapping copy, adds only
new sessions. Then run `agent-runs derive` (or wait for the next pass), and
**delete the `.tgz`**: it is plaintext.

A backfilled session has no loop run id, since the exporter never saw it.
Name it in `labels.csv` by session id.

## Which copy counts

A session can be exported many times: at each stop of a loop run, when it
ends, from both hooks. A transcript only grows, so for each session `derive`
reads the archive with the newest `exported_at` that holds a transcript. For a
backfilled session, `exported_at` is the time of its transcript's last line,
so a later live export of the same session wins.

`exported_at` is what the archive says, and anyone with the runners' token
can write an archive. So it counts only up to the time the bucket received
the archive (its `LastModified`, kept as the copy's file time on the NAS): a
copy that claims a future time cannot outrank the real ones sent after it.
To drop an archive that is false or broken, put its key on a line of
`ignore.txt` in the data folder (`#` starts a comment). The next derive
leaves it out, and `archives` shows it as ignored.

A resumed session starts with a copy of the session it resumed, so the same
API response can sit in two transcripts. `messages` counts each response
once, for the session that started first (or, of two that started together,
ended first), and leaves its tool calls out of the other. To do that without
holding every session in memory, `derive` reads each session twice: once to
put them in order, once to write them.

A loop run's event logs only grow too, so events are read from every archive
and kept once each.

This is why the exporter does not follow kstack's README, which suggests
overwriting the previous export under one name with a write-only token: R2 has
no write-only token, and the lock rule refuses overwrites by design.

## Querying

```sh
rsync -a nas:/share/.../agent-runs/data/tables/ ./tables/
```

```sh
cd tables && duckdb -init views.sql
```

`tables/` has no transcript text, so it is safe on a laptop. Views:

| View | One row per |
|---|---|
| `runs` | loop run: label, repo, first and last event, sessions |
| `sessions` | session: run, label, source, folder, times, message counts |
| `messages` | API response: model, every token count, tool uses |
| `tool_calls` | tool call: name, subagent type, error |
| `events` | loop event from the run's event logs |
| `archives` | archive pulled: which was used, and any that would not open |
| `session_tokens` | session and model: token totals |
| `label_tokens` | label and model: token totals |

Claude Code writes one transcript line per content block and repeats the
response's usage on each, so `messages` takes each response once.

Each row's time is the `ts` column (`at` is a keyword in DuckDB). A time that
is missing or unreadable is NULL. `events.data` is the event line as JSON
with only its numbers, booleans and short id-like strings, never a command,
a message or a path: `data->>'pr'` works, the text of what ran does not.

## Running by hand

`derive` takes a lock (`derive.lock` in the data folder), so one run by hand
during the loop's pass waits for it rather than both writing the tables.

## Disk

`pull` stops, and says so in the log, when copying the next archive would
leave less than `AGENT_RUNS_MIN_FREE_GB` (20 GiB) free in the data folder.
The rest wait for the next pass.

## Updating

```sh
docker compose pull && docker compose up -d
```

## Follow-ups

- This repo has no Dependabot config; `filippo.io/age` and `golang.org/x/tools`
  are pinned by hand and were each out more than seven days when added.

## What is not tested

- An upload to R2 itself. The signing matches AWS's published SigV4 examples,
  and the tests run against a fake S3, but no test reaches Cloudflare.
- The exporter's `--hook` mode inside a real Claude Code `SessionEnd`; the
  test feeds it the hook's documented JSON.
- A hash collision. `derive` counts responses and event lines once by a
  64-bit hash with a new seed each pass, so two different ids that collide
  would drop one row for that pass. At a million rows the chance is about
  1 in 30 million per pass.
- Whether a cloud session's background upload finishes before the session's
  machine stops. A loop run in the cloud also exports at each stop through
  kstack, in the foreground; a plain cloud session has only the `SessionEnd`
  hook, so it may be lost. Check `export.log` there, or the bucket, after the
  first one.
