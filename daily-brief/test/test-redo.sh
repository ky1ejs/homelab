#!/usr/bin/env bash
#
# test-redo.sh: scripts/redo.sh against a fake `docker`, on scratch volumes.
# Needs bash, coreutils and python3:
#
#   cd daily-brief && test/test-redo.sh
#
# The fake logs every call to FAKE_LOG and acts out compose's part:
#   - `exec ... sh -c` answers for a writer's container: the time in
#     ${state}/now, FAKE_SCHEDULE and FAKE_RETRY (or FAKE_PSCHEDULE and
#     FAKE_PRETRY for brief-personal), and "held" while ${state}/agent.lock
#     or ${state}/personal.lock exists. FAKE_PERSONAL_DOWN fails brief-personal.
#   - `exec ... write.sh` and `exec ... personal.sh` publish a new record,
#     fail, write nothing, take a few seconds (slow) or lose the connection
#     while the writer carries on (detach): FAKE_WRITE, FAKE_PERSONAL. When
#     FAKE_NOW_AFTER is set, the write moves the clock there.
#   - `run ... podcast-delete` removes the podcast record, or fails when
#     FAKE_DELETE=fail.
#   - `ps` lists FAKE_RUNNING as the running services.
# A stand-in `date` takes only the forms busybox date takes, as on the NAS,
# and a stand-in `mv` fails any move whose arguments contain FAKE_MV_FAIL.

set -euo pipefail

here="$(cd "$(dirname "$0")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf -- "${work}"' EXIT

pass=0
die() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
ok()  { printf 'ok    %s\n' "$*"; pass=$((pass + 1)); }

mkdir -p "${work}/bin" "${work}/fake"
cat > "${work}/bin/docker" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "${FAKE_LOG}"
[ "$1 $2 $3" = "compose -p daily-brief" ] || { echo "fake docker: unexpected $*" >&2; exit 64; }
shift 3
sub="$1"; shift
case "${sub}" in
    stop | start) exit 0 ;;
    ps)
        # shellcheck disable=SC2086
        printf '%s\n' brief-agent ${FAKE_RUNNING-brief-voice brief-podcast brief-publisher}
        ;;
    run)
        [ "${FAKE_DELETE:-ok}" = ok ] || { echo "not logged in" >&2; exit 1; }
        rm -f "${FAKE_PODCAST}/days/${*: -1}.json"
        ;;
    exec)
        [ "$1" = -T ] || exit 64
        svc="$2"; cmd="$3"; day="${4:-}"
        if [ "${cmd}" = sh ]; then
            case "${svc}" in
                brief-agent) lock=agent; printf '%s\n%s\n%s\n' "$(cat "${FAKE_STATE}/now")" \
                    "${FAKE_SCHEDULE-30 5 * * *}" "${FAKE_RETRY-30 8 * * *}" ;;
                brief-personal)
                    [ -z "${FAKE_PERSONAL_DOWN:-}" ] || { echo "service not running" >&2; exit 1; }
                    lock=personal; printf '%s\n%s\n%s\n' "$(cat "${FAKE_STATE}/now")" \
                        "${FAKE_PSCHEDULE-0 5 * * *}" "${FAKE_PRETRY-30 6 * * *}" ;;
                *) exit 64 ;;
            esac
            if [ -e "${FAKE_STATE}/${lock}.lock" ]; then echo held; else echo free; fi
            exit 0
        fi
        case "${cmd}" in
            */write.sh) result="${FAKE_WRITE:-ok}"; dir="${FAKE_ISSUES}"; file=script.json; lock=agent ;;
            */personal.sh) result="${FAKE_PERSONAL:-ok}"; dir="${FAKE_PERSONAL_DIR}"; file=personal.json; lock=personal ;;
            *) echo "fake docker: unexpected exec ${svc} ${cmd}" >&2; exit 64 ;;
        esac
        [ -z "${FAKE_NOW_AFTER:-}" ] || printf '%s\n' "${FAKE_NOW_AFTER}" > "${FAKE_STATE}/now"
        case "${result}" in
            ok | slow)
                [ "${result}" = ok ] || sleep 3
                mkdir -p "${dir}/published/${day}" "${dir}/drafts"
                printf 'new\n' > "${dir}/published/${day}/${file}"
                printf 'new\n' > "${dir}/drafts/${day}.json"
                ;;
            fail)
                mkdir -p "${dir}/drafts"
                printf 'half\n' > "${dir}/drafts/${day}.json"
                exit 1
                ;;
            detach)
                : > "${FAKE_STATE}/${lock}.lock"
                exit 255
                ;;
            skip) ;;
        esac
        ;;
    *) echo "fake docker: unexpected ${sub}" >&2; exit 64 ;;
esac
FAKE

cat > "${work}/bin/date" <<'FAKE'
#!/usr/bin/env python3
"""Only what busybox date takes: -u -d 'YYYY-MM-DD HH:MM' or -u -d @N, with +%s or +%F."""
import datetime, sys
a = sys.argv[1:]
if len(a) != 4 or a[:2] != ["-u", "-d"] or a[3] not in ("+%s", "+%F"):
    sys.exit("date: unsupported here: " + " ".join(a))
try:
    if a[2].startswith("@"):
        t = datetime.datetime.fromtimestamp(int(a[2][1:]), datetime.timezone.utc)
    else:
        t = datetime.datetime.strptime(a[2], "%Y-%m-%d %H:%M").replace(tzinfo=datetime.timezone.utc)
except ValueError:
    sys.exit("date: invalid date '%s'" % a[2])
print(int(t.timestamp()) if a[3] == "+%s" else t.strftime("%Y-%m-%d"))
FAKE

real_mv="$(command -v mv)"
cat > "${work}/bin/mv" <<FAKE
#!/usr/bin/env bash
if [ -n "\${FAKE_MV_FAIL:-}" ]; then
    for a in "\$@"; do
        case "\${a}" in *"\${FAKE_MV_FAIL}"*) echo "mv: cannot move: I/O error" >&2; exit 1 ;; esac
    done
fi
exec "${real_mv}" "\$@"
FAKE
chmod +x "${work}/bin/docker" "${work}/bin/date" "${work}/bin/mv"

DAY=2026-12-08
export FAKE_LOG="${work}/docker.log" FAKE_STATE="${work}/fake"
v="${work}/vol"

# setup PERSONAL [norecord]: fresh volumes holding an old ${DAY}, a .env, and
# the clock at 10:00 on ${DAY}.
setup() {
    local d
    rm -rf -- "${v}" "${FAKE_STATE:?}"/*
    for d in issues audio podcast state personal; do mkdir -p "${v}/${d}"; done
    mkdir -p "${v}/issues/published/${DAY}" "${v}/issues/drafts" "${v}/personal/published/${DAY}" \
        "${v}/personal/drafts" "${v}/audio/${DAY}" "${v}/audio/.attempts" "${v}/podcast/days" "${v}/state/issues"
    printf 'old\n' > "${v}/issues/published/${DAY}/script.json"
    printf 'old\n' > "${v}/issues/drafts/${DAY}.json"
    printf 'old\n' > "${v}/personal/published/${DAY}/personal.json"
    printf 'old\n' > "${v}/audio/${DAY}/episode.mp3"
    printf '1\n' > "${v}/audio/.attempts/${DAY}"
    [ "${2:-}" = norecord ] || printf 'old\n' > "${v}/podcast/days/${DAY}.json"
    printf 'old\n' > "${v}/state/issues/${DAY}.json"
    # Another day, which must not be touched.
    mkdir -p "${v}/issues/published/2026-12-07" "${v}/personal/published/2026-12-07"
    printf 'keep\n' > "${v}/issues/published/2026-12-07/script.json"
    printf 'keep\n' > "${v}/personal/published/2026-12-07/personal.json"
    {
        printf 'ISSUES_HOST_PATH=%s\nAUDIO_HOST_PATH=%s\n' "${v}/issues" "${v}/audio"
        printf 'PODCAST_HOST_PATH="%s"\nSTATE_HOST_PATH=%s\n' "${v}/podcast" "${v}/state"
        printf 'PERSONAL_HOST_PATH=%s\nBRIEF_PERSONAL=%s\n' "${v}/personal" "$1"
    } > "${work}/.env"
    printf '%s 10:00\n' "${DAY}" > "${FAKE_STATE}/now"
    export FAKE_ISSUES="${v}/issues" FAKE_PERSONAL_DIR="${v}/personal" FAKE_PODCAST="${v}/podcast"
    : > "${FAKE_LOG}"
}

now() { printf '%s\n' "$1" > "${FAKE_STATE}/now"; }

# redo ARGS...: run redo.sh, its status in ${status} and output in ${out}.
redo() {
    status=0
    out="$(cd "${here}" && PATH="${work}/bin:${PATH}" ENV_FILE="${work}/.env" \
        ./scripts/redo.sh "$@" 2>&1 < /dev/null)" || status=$?
}

is()     { [ "$(cat "$1" 2>/dev/null)" = "$2" ] || die "$3: $1 is '$(cat "$1" 2>/dev/null)', want '$2'"$'\n'"${out}"; }
gone()   { [ ! -e "$1" ] || die "$2: $1 is still there"$'\n'"${out}"; }
called() { grep -qF -- "$1" "${FAKE_LOG}" || die "$2: no docker call with '$1' in:"$'\n'"$(cat "${FAKE_LOG}")"; }
notcalled() { if grep -qF -- "$1" "${FAKE_LOG}"; then die "$2: unexpected docker call with '$1'"$'\n'"${out}"; fi; }
count()  { local n; n="$(grep -cF -- "$1" "${FAKE_LOG}" || true)"; [ "${n}" -eq "$2" ] || die "$3: ${n} docker calls with '$1', want $2"; }
says()   { grep -qF -- "$1" <<< "${out}" || die "$2: output lacks '$1':"$'\n'"${out}"; }
exits()  { [ "${status}" -eq "$1" ] || die "$2: exit ${status}, want $1"$'\n'"${out}"; }
line_of() { grep -nF -- "$1" "${FAKE_LOG}" | head -n1 | cut -d: -f1; }
no_aside() {
    local left
    left="$(find "${v}" -name '.redo-*')"
    [ -z "${left}" ] || die "$1: left behind: ${left}"
}
untouched() {
    is "${v}/issues/published/${DAY}/script.json" old "$1"
    is "${v}/state/issues/${DAY}.json" old "$1"
    notcalled "stop" "$1"
}

# --- Success ---
setup on
mkdir -p "${v}/audio/.redo-2026-12-07/x"   # left by an earlier redo of a day since written
FAKE_WRITE=ok FAKE_PERSONAL=ok redo -y "${DAY}"
exits 0 "success"
is "${v}/issues/published/${DAY}/script.json" new "success"
is "${v}/personal/published/${DAY}/personal.json" new "success"
is "${v}/issues/published/2026-12-07/script.json" keep "success"
gone "${v}/audio/${DAY}" "success"
gone "${v}/audio/.attempts/${DAY}" "success"
gone "${v}/podcast/days/${DAY}.json" "success"
gone "${v}/state/issues/${DAY}.json" "success"
no_aside "success"
called "run --rm --no-deps -T brief-podcast daily-brief podcast-delete ${DAY}" "success"
[ "$(line_of 'stop brief-voice')" -lt "$(line_of podcast-delete)" ] &&
    [ "$(line_of podcast-delete)" -lt "$(line_of 'start brief-voice brief-podcast brief-publisher')" ] &&
    [ "$(line_of 'start brief-voice')" -lt "$(line_of write.sh)" ] ||
    die "success: want stop, delete, start, then write:"$'\n'"$(cat "${FAKE_LOG}")"
ok "a redo deletes the episode, moves the day aside, starts the services, then writes; it clears .redo folders of written days"

# --- Today by default, and only what was running is started ---
setup off norecord
FAKE_RUNNING="brief-voice brief-publisher" FAKE_WRITE=ok redo -y
exits 0 "today"
is "${v}/issues/published/${DAY}/script.json" new "today"
is "${v}/personal/published/${DAY}/personal.json" old "today: your day is off"
notcalled "personal.sh" "personal off"
notcalled "brief-personal" "personal off"
notcalled "podcast-delete" "no podcast record"
called "start brief-voice brief-publisher" "only what was running"
notcalled "start brief-voice brief-podcast" "only what was running"
ok "no DATE means today; with your day off and no podcast record, only the news is written; a stopped service stays stopped"

# --- The news fails ---
for how in fail skip; do
    setup on
    FAKE_WRITE="${how}" FAKE_PERSONAL=ok redo -y "${DAY}"
    exits 1 "write ${how}"
    is "${v}/issues/published/${DAY}/script.json" old "write ${how}"
    is "${v}/issues/drafts/${DAY}.json" old "write ${how}"
    is "${v}/personal/published/${DAY}/personal.json" old "write ${how}"
    is "${v}/audio/${DAY}/episode.mp3" old "write ${how}"
    is "${v}/state/issues/${DAY}.json" old "write ${how}"
    gone "${v}/podcast/days/${DAY}.json" "write ${how}: the podcast record goes with the episode"
    no_aside "write ${how}"
    count "stop brief-voice" 2 "write ${how}: stopped again to put the day back"
    count "start brief-voice" 2 "write ${how}"
done
ok "a failed or skipped write puts the old day back, with the services stopped, and starts them again"

# --- Your day fails ---
setup on
FAKE_WRITE=ok FAKE_PERSONAL=fail redo -y "${DAY}"
exits 1 "personal fail"
is "${v}/issues/published/${DAY}/script.json" new "personal fail: the news stays"
is "${v}/personal/published/${DAY}/personal.json" old "personal fail"
is "${v}/personal/drafts/${DAY}.json" "" "personal fail: the draft goes back to none"
gone "${v}/state/issues/${DAY}.json" "personal fail: the new news gets emailed"
no_aside "personal fail"
says "kept the new news" "personal fail"
ok "a failed day of yours keeps the new news and puts the old your-day back"

# --- The delete fails ---
setup on
FAKE_DELETE=fail redo -y "${DAY}"
exits 2 "delete fail"
is "${v}/issues/published/${DAY}/script.json" old "delete fail"
is "${v}/podcast/days/${DAY}.json" old "delete fail"
notcalled "write.sh" "delete fail"
called "start brief-voice brief-podcast brief-publisher" "delete fail"
says "the reason is above" "delete fail"
ok "a failed episode delete changes nothing, starts the services and exits 2"

# --- A move fails half way ---
setup on
FAKE_MV_FAIL="audio/.redo-" redo -y "${DAY}"
exits 1 "move fail"
is "${v}/issues/published/${DAY}/script.json" old "move fail"
is "${v}/state/issues/${DAY}.json" old "move fail"
is "${v}/personal/published/${DAY}/personal.json" old "move fail"
is "${v}/audio/${DAY}/episode.mp3" old "move fail"
no_aside "move fail"
notcalled "write.sh" "move fail"
called "start brief-voice" "move fail"
ok "a move that fails half way puts back what was moved and starts the services"

# --- The connection drops while the writer carries on ---
setup on
FAKE_WRITE=detach FAKE_PERSONAL=ok redo -y "${DAY}"
exits 1 "detach"
says "a writer is still running" "detach"
[ -d "${v}/issues/.redo-${DAY}" ] || die "detach: the old records were not kept aside"
gone "${v}/issues/published/${DAY}" "detach: nothing put back underneath the writer"
count "stop brief-voice" 1 "detach"
: > "${FAKE_LOG}"
redo -y "${DAY}"
exits 2 "detach, again"
says "being written now" "detach, again"
notcalled "stop" "detach, again"
# The writer finishes.
rm -f "${FAKE_STATE}/agent.lock"
mkdir -p "${v}/issues/published/${DAY}"
printf 'new\n' > "${v}/issues/published/${DAY}/script.json"
FAKE_WRITE=ok redo -y "${DAY}"
exits 0 "detach, then done"
no_aside "detach, then done"
ok "a client that fails while its writer runs leaves the old day aside, and the next redo waits for the writer and then clears it"

# --- Hung up while writing ---
setup on
(
    cd "${here}"
    PATH="${work}/bin:${PATH}" ENV_FILE="${work}/.env" FAKE_WRITE=slow \
        exec ./scripts/redo.sh -y "${DAY}" > "${work}/hup.out" 2>&1 < /dev/null
) &
pid=$!
for _ in $(seq 50); do grep -q write.sh "${FAKE_LOG}" && break; sleep 0.1; done
kill -HUP "${pid}"
status=0; wait "${pid}" || status=$?
out="$(cat "${work}/hup.out")"
exits 129 "hangup"
says "the writers carry on" "hangup"
count "start brief-voice" 1 "hangup: started before the writing"
is "${v}/issues/published/${DAY}/script.json" new "hangup: the writer finished"
[ -d "${v}/issues/.redo-${DAY}" ] || die "hangup: the old records were not kept aside"
: > "${FAKE_LOG}"
FAKE_WRITE=ok redo -y "${DAY}"
exits 0 "hangup, then a redo"
no_aside "hangup, then a redo"
ok "a hangup while writing leaves the services running and the old records aside for the next redo"

# --- Refusals ---
for bad in 2026-12-06 2026-12-09 2026-02-30 08-12-2026 'x y'; do
    setup on
    redo -y "${bad}"
    exits 2 "date ${bad}"
    untouched "date ${bad}"
done
setup on
now "2026-12-09 10:00"
FAKE_WRITE=ok redo -y "${DAY}"
exits 0 "yesterday"
ok "a day too old, in the future or not a date is refused before anything stops; yesterday is fine"

setup on
now "2026-12-09 22:00"
redo -y "${DAY}"
exits 2 "late yesterday"
says "leaves LOOKBACK_DAYS" "late yesterday"
untouched "late yesterday"
setup on
now "2026-12-09 22:00"
FAKE_WRITE=ok redo -y 2026-12-09
exits 0 "late today"
setup on
now "2026-12-09 21:00"
FAKE_WRITE=ok FAKE_NOW_AFTER="2026-12-10 00:10" redo -y "${DAY}"
exits 1 "past midnight"
says "left LOOKBACK_DAYS while it was being written" "past midnight"
ok "the oldest day in LOOKBACK_DAYS is refused late in the evening, and a write that runs past midnight says so"

setup on
now "2026-12-09 04:00"
FAKE_SCHEDULE="0 12 * * *" redo -y "${DAY}"
exits 2 "schedule due"
says "PERSONAL_SCHEDULE runs in 60 minutes" "schedule due"
untouched "schedule due"
setup off
now "2026-12-09 04:00"
redo -y "${DAY}"
exits 2 "schedule due, personal off"
says "BRIEF_SCHEDULE runs in 90 minutes" "schedule due, personal off"
setup off
now "2026-12-09 04:00"
FAKE_RETRY="" FAKE_WRITE=ok redo -y "${DAY}"
exits 0 "no retry: the scheduled run is final and waits"
setup on
now "2026-12-09 04:00"
FAKE_WRITE=ok redo -y 2026-12-09
exits 0 "schedule due, redo of today"
setup off
now "2026-12-09 04:00"
FAKE_SCHEDULE="*/30 5-6 * * *" FAKE_WRITE=ok redo -y "${DAY}"
exits 0 "a schedule it cannot read"
says "could not tell when BRIEF_SCHEDULE" "a schedule it cannot read"
ok "a first scheduled run due while another day is written is refused; a final one, or a redo of today, is not"

setup on
: > "${FAKE_STATE}/personal.lock"
redo -y "${DAY}"
exits 2 "personal running"
untouched "personal running"
setup on
FAKE_PERSONAL_DOWN=1 redo -y "${DAY}"
exits 2 "brief-personal down"
says "brief-personal is not running" "brief-personal down"
untouched "brief-personal down"
ok "a writer already running, or brief-personal down, is refused before anything stops"

setup on
mkdir -p "${v}/audio/.redo-2026-12-07/x"
rm -rf "${v}/issues/published/2026-12-07"
redo -y "${DAY}"
exits 2 "unfinished earlier redo"
says "${v}/audio/.redo-2026-12-07" "unfinished earlier redo"
[ -d "${v}/audio/.redo-2026-12-07/x" ] || die "unfinished earlier redo: its records were deleted"
untouched "unfinished earlier redo"
ok "an earlier redo whose day was never written again stops the next one, and its records are kept"

setup on
redo "${DAY}"
exits 2 "no -y"
notcalled "stop" "no -y"
ok "without -y and with no terminal to ask on, nothing happens"

setup on
sed -i 's#^AUDIO_HOST_PATH=.*#AUDIO_HOST_PATH=#' "${work}/.env"
redo -y "${DAY}"
exits 2 "blank path"
notcalled "stop" "blank path"
ok "a blank volume path is refused"

printf '\n%d passed\n' "${pass}"
