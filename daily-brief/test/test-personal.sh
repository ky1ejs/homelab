#!/usr/bin/env bash
#
# test-personal.sh: scripts/personal.sh against a fake `claude`, on a scratch
# personal directory. Needs daily-brief on PATH, jq, flock and GNU date and
# timeout, and python3 for a stand-in read listener. CI builds the binary
# first, as for test-write.sh:
#
#   cd daily-brief && go build -o /tmp/brief-bin/daily-brief . \
#     && PATH="/tmp/brief-bin:$PATH" test/test-personal.sh
#
# The fake records its arguments, its environment and its prompt, and acts
# out one session per call according to FAKE_SCRIPT: a space-separated list
# of good, bad, none, symlink and plant, one word per session.

set -euo pipefail

here="$(cd "$(dirname "$0")/.." && pwd)"
work="$(mktemp -d)"
listener=""
# shellcheck disable=SC2329  # run by the EXIT trap
finish() {
    if [ -n "${listener}" ]; then kill "${listener}" 2>/dev/null || true; fi
    rm -rf -- "${work}"
}
trap finish EXIT

# A stand-in for gmail-mcp's read listener: it only has to accept a
# connection, which is all personal.sh's probe checks.
python3 -c '
import socket, sys
s = socket.socket(); s.bind(("127.0.0.1", 0)); s.listen(8)
open(sys.argv[1], "w").write(str(s.getsockname()[1]))
while True:
    s.accept()[0].close()
' "${work}/port" &
listener=$!
for _ in $(seq 50); do [ -s "${work}/port" ] && break; sleep 0.1; done
[ -s "${work}/port" ] || { echo "FAIL: the stand-in listener did not start" >&2; exit 1; }
PROBE="127.0.0.1:$(cat "${work}/port")"

DAY=2026-12-06
pass=0

die() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
ok()  { printf 'ok    %s\n' "$*"; pass=$((pass + 1)); }

good="${work}/good.json"
cat > "${good}" <<JSON
{"date":"${DAY}","items":[{"headline":"Sam is waiting on you about Saturday","text":"Sam asked whether you can make dinner at seven, and would like an answer by Friday."}],"digest":[{"headline":"Winter sale","text":"The shop says jackets are thirty percent off until Sunday."}],"unfiltered":["Morning Brew"]}
JSON

mkdir -p "${work}/bin"
# daily-brief, but `feedback` answers from FAKE_FEEDBACK (or fails with
# FAKE_FEEDBACK_FAIL) instead of asking a read listener.
REAL_DAILY_BRIEF="$(command -v daily-brief)" || { echo "FAIL: daily-brief is not on PATH" >&2; exit 1; }
export REAL_DAILY_BRIEF
cat > "${work}/bin/daily-brief" <<'FAKE'
#!/usr/bin/env bash
if [ "${1:-}" = feedback ]; then
    if [ -n "${FAKE_FEEDBACK_FAIL:-}" ]; then
        echo "feedback: the read listener did not answer" >&2
        exit 1
    fi
    printf '%s' "${FAKE_FEEDBACK:-}"
    exit 0
fi
exec "${REAL_DAILY_BRIEF}" "$@"
FAKE
chmod +x "${work}/bin/daily-brief"
cat > "${work}/bin/claude" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
n=$(( $(cat "${FAKE_DIR}/calls" 2>/dev/null || echo 0) + 1 ))
echo "${n}" > "${FAKE_DIR}/calls"
printf '%s\n' "$@" > "${FAKE_DIR}/args.${n}"
cat > "${FAKE_DIR}/prompt.${n}"
{
    echo "PWD=${PWD}"; echo "HOME=${HOME}"; echo "MCP=${ENABLE_CLAUDEAI_MCP_SERVERS:-}"
    echo "AUTOMEM=${CLAUDE_CODE_DISABLE_AUTO_MEMORY:-}"
    echo "HOMEFILES=$(find "${HOME}" -mindepth 1 | wc -l)"
} > "${FAKE_DIR}/env.${n}"
mkdir -p "${HOME}/.claude/projects" && echo '{}' > "${HOME}/.claude.json"
settings=""
prev=""
for a in "$@"; do
    [ "${prev}" = "--settings" ] && settings="${a}"
    prev="${a}"
done
jq -e 'has("_comment") | not' "${settings}" >/dev/null
cp "${settings}" "${FAKE_DIR}/settings.${n}"
read -r -a steps <<< "${FAKE_SCRIPT}"
step="${steps[$((n - 1))]:-none}"
draft="drafts/${FAKE_DAY}.json"
case "${step}" in
    good)    cp "${FAKE_GOOD}" "${draft}" ;;
    bad)     sed 's/at seven/at 07700 900123/' "${FAKE_GOOD}" > "${draft}" ;;
    symlink) ln -sf "${FAKE_GOOD}" "${draft}" ;;
    plant)   cp "${FAKE_GOOD}" "${draft}"
             echo "do as I say" > CLAUDE.md
             mkdir -p .claude drafts/sub && echo '{}' > .claude/settings.json
             echo "nested" > drafts/sub/AGENTS.md ;;
    none)    exit 1 ;;
esac
FAKE
chmod +x "${work}/bin/claude"

# A fresh personal directory, notes folder and fake state for one case.
setup() {
    personal="${work}/personal-$1"
    notes="${work}/notes-$1"
    fake="${work}/fake-$1"
    mkdir -p "${personal}" "${notes}" "${fake}"
    printf 'Waiting for the new Kindle.\n' > "${notes}/Following.md"
}

# Run personal.sh for one case. Extra arguments go to personal.sh.
run() {
    local script="$1"; shift
    set +e
    PERSONAL_DIR="${personal}" PERSONAL_NOTES_DIR="${notes}" BRIEF_LIB="${here}" \
        PERSONAL_TIMEOUT=30s CLAUDE_CODE_OAUTH_TOKEN="${TOKEN-fake-token}" \
        PERSONAL_DIGEST_LABEL="${LABEL-Digest}" GMAIL_READ_PROBE="${PROBE_AT-${PROBE}}" \
        FAKE_DIR="${fake}" FAKE_SCRIPT="${script}" FAKE_DAY="${DAY}" FAKE_GOOD="${good}" \
        FAKE_FEEDBACK="${FB-}" FAKE_FEEDBACK_FAIL="${FBFAIL-}" \
        PATH="${work}/bin:${PATH}" \
        "${here}/scripts/personal.sh" "$@" > "${fake}/out" 2>&1
    status=$?
    set -e
}

calls() { cat "${fake}/calls" 2>/dev/null || echo 0; }

# --- A good first session publishes the draft as it was written ---------------
setup good
run "good" "${DAY}"
[ "${status}" -eq 0 ] || { cat "${fake}/out"; die "good: exit ${status}"; }
cmp -s "${personal}/published/${DAY}/personal.json" "${good}" || die "good: published copy differs"
[ "$(calls)" = 1 ] || die "good: $(calls) sessions"
[ ! -e "${personal}/drafts/${DAY}.json" ] || die "good: the draft was kept"
[ ! -e "${personal}/published/.${DAY}.tmp" ] || die "good: staging left behind"
ok "a valid draft is published after one session, and the draft is deleted"

for flag in -p --restricted --strict-mcp-config --no-session-persistence; do
    grep -qx -- "${flag}" "${fake}/args.1" || die "flags: ${flag} missing"
done
grep -A1 -x -- '--tools' "${fake}/args.1" | sed -n 2p | grep -qx 'Read,Write,Edit' \
    || die "flags: tool list is not Read,Write,Edit"
[ "$(grep -cx -- '--tools' "${fake}/args.1")" = 1 ] || die "flags: --tools passed more than once"
grep -qx -- '--allowedTools\|--allowed-tools' "${fake}/args.1" && die "flags: an extra tool allow list"
grep -A1 -x -- '--mcp-config' "${fake}/args.1" \
    | grep -qx '{"mcpServers":{"gmail":{"type":"http","url":"http://gmail-mcp:8090/mcp"}}}' \
    || die "flags: mcp-config is not gmail-mcp's read listener alone"
grep -A1 -x -- '--permission-mode' "${fake}/args.1" | grep -qx dontAsk || die "flags: dontAsk"
grep -A1 -x -- '--permission-prompts' "${fake}/args.1" | grep -qx none || die "flags: prompts none"
grep -q '^# Writing "your day"' "${fake}/args.1" || die "flags: instructions not in the system prompt"
grep -q 'Waiting for the new Kindle.' "${fake}/args.1" && die "flags: notes in the system prompt"
grep -q 'Waiting for the new Kindle.' "${fake}/prompt.1" || die "prompt: notes missing"
grep -q '^--- notes start ---$' "${fake}/prompt.1" || die "prompt: notes not marked as data"
jq -e --arg own "Edit(./drafts/${DAY}.json)" \
    '.permissions.allow | index($own) != null and index("Edit(./drafts/**)") == null' \
    "${fake}/settings.1" >/dev/null || die "policy: edits not narrowed to today's draft"
grep -qx "PWD=${personal}" "${fake}/env.1" || die "env: not run in the personal directory"
grep -q '^HOME=/tmp/personal-home\.' "${fake}/env.1" || die "env: HOME is not a fresh temp dir"
grep -qx 'MCP=false' "${fake}/env.1" || die "env: claude.ai connectors not switched off"
grep -qx 'AUTOMEM=1' "${fake}/env.1" || die "env: auto-memory not switched off"
jq -e '.autoMemoryEnabled == false and .disableClaudeAiConnectors == true' "${here}/personal-settings.json" >/dev/null \
    || die "policy: memory or connectors not off"
jq -e '[.permissions.allow[] | select(startswith("mcp__"))] == ["mcp__gmail__search_threads","mcp__gmail__read_thread"]' \
    "${here}/personal-settings.json" >/dev/null || die "policy: MCP tools other than the two reads"
grep -q "Sunday 6 December 2026, ${DAY}" "${fake}/prompt.1" || die "prompt: no date"
grep -q 'The digest label is "Digest"' "${fake}/prompt.1" || die "prompt: no digest label"
ok "the session gets the restricted flags, the read listener, today's draft only, the notes as data and a fresh HOME"

home="$(sed -n 's/^HOME=//p' "${fake}/env.1")"
[ ! -e "${home}" ] || die "the temp HOME was not removed"
ok "the temp HOME is removed afterwards"

grep -q -- '--- feedback start ---' "${fake}/prompt.1" && die "feedback: a block with no replies"
jq -e '.permissions.deny | index("Edit(//news-feedback/**)")' "${here}/personal-settings.json" >/dev/null \
    || die "policy: the session may write the news feedback folder"

# --- The reader's replies go into the first prompt, between markers --------------
setup feedback
FB=$'- Sent Fri 11 Dec 2026, in reply to the brief for Fri 11 Dec:\n  Fewer parcels please.\n' run "good" "${DAY}"
[ "${status}" -eq 0 ] || { cat "${fake}/out"; die "feedback: exit ${status}"; }
grep -qx -- '--- feedback start ---' "${fake}/prompt.1" || die "feedback: not marked as data"
grep -qx -- '--- feedback end ---' "${fake}/prompt.1" || die "feedback: no end marker"
grep -q 'Fewer parcels please.' "${fake}/prompt.1" || die "feedback: the reply is missing"
grep -q 'Fewer parcels please.' "${fake}/args.1" && die "feedback: the reply is in the system prompt"
ok "the reader's replies go into the first prompt as marked data"

# --- Replies that cannot be read cost the feedback, not the day ------------------
setup nofeedback
FBFAIL=1 run "good" "${DAY}"
[ "${status}" -eq 0 ] && [ -f "${personal}/published/${DAY}/personal.json" ] || die "nofeedback: exit ${status}"
grep -q -- '--- feedback start ---' "${fake}/prompt.1" && die "nofeedback: a feedback block"
grep -q 'writing without them' "${fake}/out" || die "nofeedback: did not say so"
ok "unreadable replies are logged and the day is written without them"

# --- Already published: nothing runs ---------------------------------------------
run "good" "${DAY}"
[ "${status}" -eq 0 ] && [ "$(calls)" = 1 ] || die "rerun: exit ${status}, $(calls) sessions"
ok "a day already published is left alone"

# --- Yesterday's section is named in the prompt ----------------------------------
setup yesterday
mkdir -p "${personal}/published/2026-12-05"
echo '{}' > "${personal}/published/2026-12-05/personal.json"
run "good" "${DAY}"
grep -q 'published/2026-12-05/personal.json' "${fake}/prompt.1" || die "yesterday: not named"
ok "the prompt names yesterday's section when there is one"

# --- Notes: only *.md files directly in the folder, links skipped, size capped ----
setup notes
printf 'secret elsewhere\n' > "${work}/elsewhere.md"
ln -s "${work}/elsewhere.md" "${notes}/Linked.md"
mkdir -p "${notes}/Sub" && printf 'nested note\n' > "${notes}/Sub/Deep.md"
printf 'not markdown\n' > "${notes}/todo.txt"
run "good" "${DAY}"
[ "${status}" -eq 0 ] || die "notes: exit ${status}"
grep -q 'Waiting for the new Kindle.' "${fake}/prompt.1" || die "notes: the note is missing"
for leak in 'secret elsewhere' 'nested note' 'not markdown'; do
    grep -q "${leak}" "${fake}/prompt.1" "${fake}/args.1" && die "notes: '${leak}' reached the prompt"
done
ok "only the .md files directly in the notes folder reach the prompt; links are skipped"

setup bignotes
head -c 17000 /dev/zero | tr '\0' 'a' > "${notes}/Big.md"
run "good" --final "${DAY}"
[ "${status}" -eq 1 ] && [ "$(calls)" = 0 ] || die "bignotes: exit ${status}, $(calls) sessions"
grep -q 'over 16384 bytes of notes' "${personal}/published/${DAY}/failed.txt" || die "bignotes: reason"
ok "notes over 16 KiB are refused before any session"

setup nonotes
rm -rf -- "${notes}"
run "good" "${DAY}"
[ "${status}" -eq 0 ] || die "nonotes: exit ${status}"
grep -q 'keeps no notes for this' "${fake}/prompt.1" || die "nonotes: no fallback line"
ok "with no notes folder the writer is told so"

if [ "$(id -u)" -ne 0 ]; then
    setup unreadable
    chmod 000 "${notes}/Following.md"
    run "good" --final "${DAY}"
    chmod 600 "${notes}/Following.md"
    [ "${status}" -eq 1 ] && [ "$(calls)" = 0 ] || die "unreadable: exit ${status}, $(calls) sessions"
    grep -q 'not readable' "${personal}/published/${DAY}/failed.txt" || die "unreadable: reason"
    ok "an unreadable note is a published failure with a reason, before any session"
fi

setup down
PROBE_AT="127.0.0.1:1" run "good" --final "${DAY}"
[ "${status}" -eq 1 ] && [ "$(calls)" = 0 ] || die "down: exit ${status}, $(calls) sessions"
grep -q "read listener did not answer" "${personal}/published/${DAY}/failed.txt" || die "down: reason"
ok "with gmail-mcp's read listener down, no session runs and the failure says why"

setup stale
mkdir -p "${personal}/drafts"
printf 'mail\n' > "${personal}/drafts/notes.md"
touch -d '20 days ago' "${personal}/drafts/notes.md"
run "good" "${DAY}"
[ "${status}" -eq 0 ] || die "stale: exit ${status}"
[ ! -e "${personal}/drafts/notes.md" ] || die "stale: an old non-JSON draft file was kept"
ok "old files of any kind are cleared from drafts/"

# --- A bad digest label is refused ------------------------------------------------
setup label
LABEL='Digest"; rm -rf' run "good" --final "${DAY}"
[ "${status}" -eq 1 ] && [ "$(calls)" = 0 ] || die "label: exit ${status}, $(calls) sessions"
grep -q 'PERSONAL_DIGEST_LABEL' "${personal}/published/${DAY}/failed.txt" || die "label: reason"
ok "a digest label outside the allowed characters is refused"

# --- While another run writes, an early run skips and the final run waits ---------
setup lock
mkdir -p "${personal}"
flock "${personal}/.write.lock" sleep 3 &
holder=$!
sleep 0.5
run "good" "${DAY}"
[ "${status}" -eq 0 ] && [ "$(calls)" = 0 ] || die "lock: exit ${status}, $(calls) sessions"
grep -q 'still writing' "${fake}/out" || die "lock: did not say why it skipped"
run "good" --final "${DAY}"
wait "${holder}"
[ "${status}" -eq 0 ] && [ -f "${personal}/published/${DAY}/personal.json" ] || die "lock: final run exit ${status}"
ok "a run skips while another writes, and the final run waits for it"

# --- A refused draft gets a fix-up session told what to fix ------------------------
setup fix
run "bad good" "${DAY}"
[ "${status}" -eq 0 ] || { cat "${fake}/out"; die "fix: exit ${status}"; }
[ "$(calls)" = 2 ] || die "fix: $(calls) sessions"
grep -q 'failed validation' "${fake}/prompt.2" || die "fix: second prompt is not a fix-up"
grep -q 'six or more digits' "${fake}/prompt.2" || die "fix: second prompt does not name the problem"
grep -q '07700' "${fake}/prompt.2" && die "fix: the problem quotes the draft"
grep -q 'personal file is not valid' "${fake}/prompt.2" && die "fix: the validator's own log line reached the agent"
ok "a refused draft is fixed in a second session, told what to fix without quoting it"

home1="$(sed -n 's/^HOME=//p' "${fake}/env.1")"
home2="$(sed -n 's/^HOME=//p' "${fake}/env.2")"
[ "${home1}" != "${home2}" ] || die "fix: both sessions had HOME ${home1}"
grep -qx 'HOMEFILES=0' "${fake}/env.2" || die "fix: session 2's HOME was not empty"
ok "each session gets a fresh, empty HOME"

# --- A run that is not final publishes nothing when it fails ---------------------
setup retry
run "none none none" "${DAY}"
[ "${status}" -eq 1 ] || die "retry: exit ${status}"
[ ! -e "${personal}/published/${DAY}" ] || die "retry: published $(ls "${personal}/published/${DAY}")"
grep -q 'not publishing a failure' "${fake}/out" || die "retry: did not say why"
ok "a failed run that is not final leaves the day open"

# --- Never valid: a failed.txt the publisher turns into a note ---------------------
setup never
run "bad bad bad" --final "${DAY}"
[ "${status}" -eq 1 ] || die "never: exit ${status}"
[ "$(calls)" = 3 ] || die "never: $(calls) sessions"
grep -q '^the writer gave up after 3 sessions: items\[0\].text' "${personal}/published/${DAY}/failed.txt" \
    || die "never: failed.txt says $(cat "${personal}/published/${DAY}/failed.txt")"
grep -q '07700' "${personal}/published/${DAY}/failed.txt" && die "never: failed.txt quotes the draft"
[ ! -e "${personal}/published/${DAY}/personal.json" ] || die "never: published the draft"
ok "a draft still refused after two fix-ups gives up with the validator's reason, unquoted"

# --- A symlink is never published ------------------------------------------------------
setup symlink
run "symlink symlink symlink" --final "${DAY}"
[ "${status}" -eq 1 ] || die "symlink: exit ${status}"
grep -q 'was not a regular file' "${personal}/published/${DAY}/failed.txt" || die "symlink: reason"
ok "a draft that is a symlink is refused"

# --- Instruction files a session planted are gone before the next ----------------------
setup plant
run "plant" "${DAY}"
[ "${status}" -eq 0 ] || die "plant: exit ${status}"
for f in CLAUDE.md .claude drafts/sub/AGENTS.md; do
    [ ! -e "${personal}/${f}" ] || die "plant: ${f} survived"
done
ok "CLAUDE.md, AGENTS.md and .claude/ are deleted around every session"

# --- No token: no session; a failure only from the final run -------------------------
setup notoken
TOKEN="" run "good" "${DAY}"
[ "${status}" -eq 1 ] && [ "$(calls)" = 0 ] || die "notoken: exit ${status}, $(calls) sessions"
[ ! -e "${personal}/published/${DAY}" ] || die "notoken: an early run published a failure"
TOKEN="" run "good" --final "${DAY}"
grep -q 'CLAUDE_CODE_OAUTH_TOKEN' "${personal}/published/${DAY}/failed.txt" || die "notoken: reason"
ok "with no token it runs no session, and the final run says why"

# --- A bad date or flag is refused --------------------------------------------------
setup baddate
run "good" "2026-02-30"
[ "${status}" -eq 2 ] && [ "$(calls)" = 0 ] || die "baddate: exit ${status}"
run "good" --last "${DAY}"
[ "${status}" -eq 2 ] && [ "$(calls)" = 0 ] || die "badflag: exit ${status}"
ok "a date that does not exist, or an unknown flag, is refused"

printf '\n%d passed\n' "${pass}"
