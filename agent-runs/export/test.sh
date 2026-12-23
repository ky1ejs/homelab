#!/usr/bin/env bash
#
# Tests for agent-run-export. Uses the real tar, jq and age, and a stand-in
# curl that keeps what it was asked to upload instead of sending it.
#
#   agent-runs/export/test.sh
#
# Runs under macOS's /bin/bash 3.2 as well as bash 5.

# pass and fail always succeed, so A && pass || fail is safe here.
# shellcheck disable=SC2015

set -u

here=$(cd "$(dirname "$0")" && pwd)
script=$here/agent-run-export
tmp=$(mktemp -d "${TMPDIR:-/tmp}/agent-run-export-test.XXXXXX")
trap 'rm -rf "$tmp"' EXIT

echo "testing under bash $BASH_VERSION ($BASH)"
failures=0
fail() { printf 'FAIL: %s\n' "$1" >&2; failures=$((failures + 1)); }
pass() { printf 'ok: %s\n' "$1"; }

# --- a stand-in curl -------------------------------------------------------
#
# It reads the config curl would read from stdin, keeps the file it names
# as upload-file, and answers with STUB_CODE.

mkdir "$tmp/bin"
cat >"$tmp/bin/curl" <<'EOF'
#!/usr/bin/env bash
if [ "$1" = --version ]; then
  echo "curl ${STUB_VERSION:-8.5.0} (x86_64-pc-linux-gnu) libcurl/${STUB_VERSION:-8.5.0}"
  exit 0
fi
out=""
args="$*"
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out=$2; shift ;;
  esac
  shift
done
cfg=$(cat)
printf '%s\n' "$args" >"$STUB_DIR/argv"
printf '%s\n' "$cfg" >"$STUB_DIR/config"
file=$(printf '%s\n' "$cfg" | sed -n 's/^upload-file = "\(.*\)"$/\1/p')
[ -n "$file" ] && cp "$file" "$STUB_DIR/uploaded"
[ -n "$out" ] && printf '<Error><Code>Test</Code></Error>' >"$out"
printf '%s' "${STUB_CODE:-200}"
EOF
chmod +x "$tmp/bin/curl"

age-keygen -o "$tmp/identity" 2>/dev/null
recipient=$(age-keygen -y "$tmp/identity")

cfg=$tmp/export.env
cat >"$cfg" <<EOF
# test settings
AGENT_RUNS_ENDPOINT=https://example.r2.cloudflarestorage.com
AGENT_RUNS_BUCKET=test-bucket
AGENT_RUNS_ACCESS_KEY_ID=0123456789abcdef
AGENT_RUNS_SECRET_ACCESS_KEY=c2VjcmV0c2VjcmV0c2VjcmV0
AGENT_RUNS_RECIPIENT=$recipient
AGENT_RUNS_SOURCE=test-host
EOF
chmod 600 "$cfg"

# A session with a subagent, and a loop run folder.
proj=$tmp/projects/p
mkdir -p "$proj/sess-1/subagents"
printf '{"type":"user"}\n' >"$proj/sess-1.jsonl"
printf '{"type":"assistant"}\n' >"$proj/sess-1/subagents/agent-a1.jsonl"
printf 'skip\n' >"$proj/sess-1/subagents/notes.txt"
run=$tmp/run
mkdir -p "$run/work/run-id.lock.d"
printf 'run-1\n' >"$run/run-id"
printf 'run-0\n' >"$run/run-id.20261201"
printf '123\n' >"$run/run-id.lock"
printf '{"event":"start"}\n' >"$run/events.jsonl"
printf '{"event":"old"}\n' >"$run/events.20261201.jsonl"
printf '# Goal\n' >"$run/GOAL.md"
printf 'secret work\n' >"$run/work/scratch"
printf 'odd\n' >"$run/run-id.bad name"

# Each run clears the settings that the tests set, so the file decides.
export_env() {
  env -i PATH="$tmp/bin:$PATH" HOME="$tmp/home" TMPDIR="$tmp" STUB_DIR="$tmp/stub" \
    STUB_CODE="${STUB_CODE:-200}" STUB_VERSION="${STUB_VERSION:-8.5.0}" AGENT_RUNS_CONFIG="$cfg" "$@"
}

reset_stub() { rm -rf "$tmp/stub"; mkdir "$tmp/stub"; }

contents() { age -d -i "$tmp/identity" "$tmp/stub/uploaded" | tar -tzf - | sort | tr '\n' ' '; }
first_entry() { age -d -i "$tmp/identity" "$tmp/stub/uploaded" | tar -tzf - | head -n 1; }
meta() { age -d -i "$tmp/identity" "$tmp/stub/uploaded" | tar -xzOf - meta.json; }

# --- 1: a loop run, as kstack calls it -------------------------------------

reset_stub
out=$(export_env AGENT_LOOP_SESSION_ID=sess-1 AGENT_LOOP_TRANSCRIPT="$proj/sess-1.jsonl" \
  AGENT_LOOP_RUN_DIR="$run" AGENT_LOOP_RUN_ID=run-1 AGENT_LOOP_REASON=goal-met \
  AGENT_LOOP_HARNESS=claude-code AGENT_LOOP_REPO_URL=https://github.com/o/r.git \
  "$BASH" "$script" 2>&1)
rc=$?
if [ $rc -ne 0 ] || [ ! -f "$tmp/stub/uploaded" ]; then
  fail "loop run export: exit $rc: $out"
else
  want="GOAL.md meta.json run/ run/GOAL.md run/events.20261201.jsonl run/events.jsonl run/run-id run/run-id.20261201 subagents/ subagents/agent-a1.jsonl transcript.jsonl "
  got=$(contents | sed 's#^\./##')
  # Some tars list folders, some don't: compare files only.
  want_files=$(printf '%s' "$want" | tr ' ' '\n' | grep -v '/$' | grep -v '^GOAL.md$' | sort | tr '\n' ' ')
  got_files=$(printf '%s' "$got" | tr ' ' '\n' | grep -v '/$' | sort | tr '\n' ' ')
  [ "$got_files" = "$want_files" ] && pass "archive holds the transcript, subagent and run files only" \
    || fail "archive files: got '$got_files', want '$want_files'"
  [ "$(first_entry)" = meta.json ] && pass "meta.json comes first" || fail "first entry is $(first_entry)"
  m=$(meta)
  [ "$(printf '%s' "$m" | jq -r '[.format, .session_id, .run_id, .reason, .harness, .repo, .source, .transcript, .run] | join(",")')" \
    = "1,sess-1,run-1,goal-met,claude-code,https://github.com/o/r.git,test-host,true,true" ] \
    && pass "meta.json records the run" || fail "meta.json: $m"
  url=$(sed -n 's/^url = "\(.*\)"$/\1/p' "$tmp/stub/config")
  printf '%s' "$url" | grep -Eq '^https://example\.r2\.cloudflarestorage\.com/test-bucket/v1/[0-9]{4}-[0-9]{2}-[0-9]{2}/[0-9]{8}T[0-9]{6}Z-sess-1-[0-9a-f]{12}\.tar\.age$' \
    && pass "object key is new and dated" || fail "url: $url"
  grep -q '^header = "If-None-Match: \*"$' "$tmp/stub/config" && pass "upload refuses to replace an object" \
    || fail "no If-None-Match header"
  grep -q 'c2VjcmV0' "$tmp/stub/argv" && fail "the secret is on curl's command line" \
    || pass "the secret stays off curl's command line"
fi

# --- 2: a plain session, from the hook -------------------------------------

reset_stub
mkdir -p "$tmp/home"
printf '{"session_id":"sess-1","transcript_path":"%s","reason":"exit","cwd":"%s"}' "$proj/sess-1.jsonl" "$tmp" \
  | export_env "$BASH" "$script" --hook
rc=$?
for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do
  [ -f "$tmp/stub/uploaded" ] && break
  sleep 0.5
done
if [ $rc -ne 0 ] || [ ! -f "$tmp/stub/uploaded" ]; then
  fail "hook export: exit $rc, log: $(cat "$tmp/home/.local/state/agent-runs/export.log" 2>/dev/null)"
else
  sleep 0.5
  m=$(meta)
  [ "$(printf '%s' "$m" | jq -r '[.session_id, .reason, .run, (.run_id // "none")] | join(",")')" = "sess-1,session-end,false,none" ] \
    && pass "the hook sends the session without a run" || fail "hook meta.json: $m"
  grep -q 'sent v1/' "$tmp/home/.local/state/agent-runs/export.log" && pass "the hook logs the upload" \
    || fail "hook log: $(cat "$tmp/home/.local/state/agent-runs/export.log")"
fi

# --- 3: settings others can read are refused --------------------------------

reset_stub
chmod 644 "$cfg"
export_env AGENT_LOOP_TRANSCRIPT="$proj/sess-1.jsonl" "$BASH" "$script" >/dev/null 2>&1
rc=$?
chmod 600 "$cfg"
[ $rc -eq 78 ] && [ ! -f "$tmp/stub/uploaded" ] && pass "settings readable by others are refused" \
  || fail "group-readable settings: exit $rc"

# --- 4: nothing to send ------------------------------------------------------

reset_stub
export_env AGENT_LOOP_TRANSCRIPT="$tmp/missing.jsonl" "$BASH" "$script" >/dev/null 2>&1
rc=$?
[ $rc -eq 0 ] && [ ! -f "$tmp/stub/uploaded" ] && pass "nothing to send is not a failure" \
  || fail "nothing to send: exit $rc"

# --- 5: the bucket refuses --------------------------------------------------

reset_stub
out=$(STUB_CODE=412 export_env AGENT_LOOP_TRANSCRIPT="$proj/sess-1.jsonl" "$BASH" "$script" 2>&1)
rc=$?
[ $rc -eq 1 ] && printf '%s' "$out" | grep -q 'HTTP 412' && pass "a refused upload fails and says why" \
  || fail "refused upload: exit $rc: $out"

# --- 6: an odd session id is left out ---------------------------------------

reset_stub
export_env AGENT_LOOP_SESSION_ID='../x' AGENT_LOOP_TRANSCRIPT="$proj/sess-1.jsonl" "$BASH" "$script" >/dev/null 2>&1
rc=$?
if [ $rc -eq 0 ] && [ -f "$tmp/stub/uploaded" ]; then
  m=$(meta)
  [ "$(printf '%s' "$m" | jq -r '.session_id // "none"')" = none ] && grep -q -- '-nosession-' "$tmp/stub/config" \
    && pass "an unsafe session id is left out" || fail "unsafe id: $m"
else
  fail "unsafe id: exit $rc"
fi

# --- 7: a bad setting is refused --------------------------------------------

reset_stub
export_env AGENT_RUNS_ENDPOINT='http://example.com' AGENT_LOOP_TRANSCRIPT="$proj/sess-1.jsonl" "$BASH" "$script" >/dev/null 2>&1
rc=$?
[ $rc -eq 78 ] && pass "a plain-http endpoint is refused" || fail "http endpoint: exit $rc"

for v in 7.81.0 6.9.9; do
  reset_stub
  out=$(STUB_VERSION=$v export_env AGENT_LOOP_TRANSCRIPT="$proj/sess-1.jsonl" "$BASH" "$script" 2>&1)
  rc=$?
  [ $rc -eq 1 ] && [ ! -f "$tmp/stub/uploaded" ] && printf '%s' "$out" | grep -q 'too old' \
    && pass "curl $v is refused" || fail "curl $v: exit $rc: $out"
done
reset_stub
STUB_VERSION=7.87.0 export_env AGENT_LOOP_TRANSCRIPT="$proj/sess-1.jsonl" "$BASH" "$script" >/dev/null 2>&1
[ -f "$tmp/stub/uploaded" ] && pass "curl 7.87.0 is enough" || fail "curl 7.87.0 was refused"

# --- 8: usage ---------------------------------------------------------------

export_env "$BASH" "$script" --nope >/dev/null 2>&1
rc=$?
[ $rc -eq 64 ] && pass "an unknown flag is a usage error" || fail "unknown flag: exit $rc"

# --- 9: the NAS reads what the script writes --------------------------------
#
# With AGENT_RUNS_BIN set to a built agent-runs (CI sets it), derive the
# tables from a loop run's export and check they hold it.

if [ -n "${AGENT_RUNS_BIN:-}" ]; then
  reset_stub
  export_env AGENT_LOOP_SESSION_ID=sess-1 AGENT_LOOP_TRANSCRIPT="$proj/sess-1.jsonl" \
    AGENT_LOOP_RUN_DIR="$run" AGENT_LOOP_RUN_ID=run-1 "$BASH" "$script" >/dev/null 2>&1
  data=$tmp/data
  mkdir -p "$data/raw/v1/2026-12-18"
  cp "$tmp/stub/uploaded" "$data/raw/v1/2026-12-18/a.tar.age"
  chmod 600 "$tmp/identity"
  out=$(AGENT_RUNS_DATA="$data" AGENT_RUNS_IDENTITY="$tmp/identity" "$AGENT_RUNS_BIN" derive 2>&1)
  rc=$?
  if [ $rc -eq 0 ] && jq -e 'select(.session_id == "sess-1" and .run_id == "run-1" and .source == "test-host")' "$data/tables/sessions.jsonl" >/dev/null \
    && [ "$(jq -s 'map(select(.run_id == "run-1")) | .[0].events' "$data/tables/runs.jsonl")" = 2 ]; then
    pass "agent-runs derive reads the export"
  else
    fail "derive: exit $rc: $out"
  fi
fi

if [ $failures -ne 0 ]; then
  printf '%d failed\n' "$failures" >&2
  exit 1
fi
echo "all passed"
