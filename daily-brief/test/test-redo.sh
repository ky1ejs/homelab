#!/usr/bin/env bash
#
# test-redo.sh: scripts/redo.sh against a fake `docker`, on scratch volumes.
# Needs bash, coreutils and GNU date:
#
#   cd daily-brief && test/test-redo.sh
#
# The fake logs every call to FAKE_LOG and acts out compose's part: `exec
# date` prints FAKE_TODAY, `exec ... write.sh` and `exec ... personal.sh`
# publish a new record, fail or write nothing (FAKE_WRITE, FAKE_PERSONAL:
# ok, fail or skip), and `run ... podcast-delete` passes or fails
# (FAKE_DELETE: ok or fail).

set -euo pipefail

here="$(cd "$(dirname "$0")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf -- "${work}"' EXIT

pass=0
die() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
ok()  { printf 'ok    %s\n' "$*"; pass=$((pass + 1)); }

mkdir -p "${work}/bin"
cat > "${work}/bin/docker" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "${FAKE_LOG}"
[ "$1 $2 $3" = "compose -p daily-brief" ] || { echo "fake docker: unexpected $*" >&2; exit 64; }
shift 3
sub="$1"; shift
case "${sub}" in
    stop | start) exit 0 ;;
    run)
        [ "${FAKE_DELETE:-ok}" = ok ] || { echo "not logged in" >&2; exit 1; }
        exit 0
        ;;
    exec)
        [ "$1" = -T ] || exit 64
        svc="$2"; cmd="$3"; day="${4:-}"
        case "${cmd}" in
            date) printf '%s\n' "${FAKE_TODAY}"; exit 0 ;;
            */write.sh) result="${FAKE_WRITE:-ok}"; dir="${FAKE_ISSUES}"; file=script.json ;;
            */personal.sh) result="${FAKE_PERSONAL:-ok}"; dir="${FAKE_PERSONAL_DIR}"; file=personal.json ;;
            *) echo "fake docker: unexpected exec ${svc} ${cmd}" >&2; exit 64 ;;
        esac
        case "${result}" in
            ok)
                mkdir -p "${dir}/published/${day}" "${dir}/drafts"
                printf 'new\n' > "${dir}/published/${day}/${file}"
                printf 'new\n' > "${dir}/drafts/${day}.json"
                ;;
            fail)
                mkdir -p "${dir}/drafts"
                printf 'half\n' > "${dir}/drafts/${day}.json"
                exit 1
                ;;
            skip) ;;
        esac
        ;;
    *) echo "fake docker: unexpected ${sub}" >&2; exit 64 ;;
esac
FAKE
chmod +x "${work}/bin/docker"

DAY=2026-12-08
export FAKE_LOG="${work}/docker.log" FAKE_TODAY="${DAY}"

# setup PERSONAL SHOW: fresh volumes holding an old ${DAY}, and a .env.
setup() {
    local v
    rm -rf -- "${work}/vol"
    for v in issues audio podcast state personal; do mkdir -p "${work}/vol/${v}"; done
    v="${work}/vol"
    mkdir -p "${v}/issues/published/${DAY}" "${v}/issues/drafts" "${v}/personal/published/${DAY}" \
        "${v}/personal/drafts" "${v}/audio/${DAY}" "${v}/audio/.attempts" "${v}/podcast/days" "${v}/state/issues"
    printf 'old\n' > "${v}/issues/published/${DAY}/script.json"
    printf 'old\n' > "${v}/issues/drafts/${DAY}.json"
    printf 'old\n' > "${v}/personal/published/${DAY}/personal.json"
    printf 'old\n' > "${v}/audio/${DAY}/episode.mp3"
    printf '1\n' > "${v}/audio/.attempts/${DAY}"
    printf 'old\n' > "${v}/podcast/days/${DAY}.json"
    printf 'old\n' > "${v}/state/issues/${DAY}.json"
    # Another day, which must not be touched.
    mkdir -p "${v}/issues/published/2026-12-07"
    printf 'keep\n' > "${v}/issues/published/2026-12-07/script.json"
    {
        printf 'ISSUES_HOST_PATH=%s\nAUDIO_HOST_PATH=%s\n' "${v}/issues" "${v}/audio"
        printf 'PODCAST_HOST_PATH="%s"\nSTATE_HOST_PATH=%s\n' "${v}/podcast" "${v}/state"
        printf 'PERSONAL_HOST_PATH=%s\nBRIEF_PERSONAL=%s\nSPOTIFY_SHOW_ID=%s\n' "${v}/personal" "$1" "$2"
    } > "${work}/.env"
    export FAKE_ISSUES="${v}/issues" FAKE_PERSONAL_DIR="${v}/personal"
    : > "${FAKE_LOG}"
}

# redo ARGS...: run redo.sh, its status in ${status} and output in ${out}.
redo() {
    status=0
    out="$(cd "${here}" && PATH="${work}/bin:${PATH}" ENV_FILE="${work}/.env" \
        ./scripts/redo.sh "$@" 2>&1 < /dev/null)" || status=$?
}

is()     { [ "$(cat "$1" 2>/dev/null)" = "$2" ] || die "$3: $1 is '$(cat "$1" 2>/dev/null)', want '$2'"$'\n'"${out}"; }
gone()   { [ ! -e "$1" ] || die "$2: $1 is still there"$'\n'"${out}"; }
called() { grep -qF -- "$1" "${FAKE_LOG}" || die "$2: no docker call with '$1' in:"$'\n'"$(cat "${FAKE_LOG}")"; }
notcalled() { if grep -qF -- "$1" "${FAKE_LOG}"; then die "$2: unexpected docker call with '$1'"; fi; }
no_aside() {
    local left
    left="$(find "${work}/vol" -name '.redo-*')"
    [ -z "${left}" ] || die "$1: left behind: ${left}"
}

v="${work}/vol"

# --- Success ---
setup on SHOWID
mkdir -p "${v}/audio/.redo-2026-12-01/x"   # left by an interrupted redo
FAKE_WRITE=ok FAKE_PERSONAL=ok FAKE_DELETE=ok redo -y "${DAY}"
[ "${status}" -eq 0 ] || die "success: exit ${status}"$'\n'"${out}"
is "${v}/issues/published/${DAY}/script.json" new "success"
is "${v}/personal/published/${DAY}/personal.json" new "success"
is "${v}/issues/published/2026-12-07/script.json" keep "success"
gone "${v}/audio/${DAY}" "success"
gone "${v}/audio/.attempts/${DAY}" "success"
gone "${v}/podcast/days/${DAY}.json" "success"
gone "${v}/state/issues/${DAY}.json" "success"
no_aside "success"
called "stop brief-voice brief-podcast brief-publisher" "success"
called "run --rm --no-deps -T brief-podcast daily-brief podcast-delete ${DAY}" "success"
called "start brief-voice brief-podcast brief-publisher" "success"
[ "$(grep -n 'podcast-delete' "${FAKE_LOG}" | cut -d: -f1)" -lt "$(grep -n 'write.sh' "${FAKE_LOG}" | cut -d: -f1)" ] ||
    die "success: the episode was not deleted before the writing"
ok "a redo deletes the episode, rewrites the day, clears every .redo folder and starts the services"

# --- Today by default ---
setup off ""
FAKE_WRITE=ok redo -y
[ "${status}" -eq 0 ] || die "today: exit ${status}"$'\n'"${out}"
is "${v}/issues/published/${DAY}/script.json" new "today"
notcalled "personal.sh" "personal off"
notcalled "podcast-delete" "no show"
ok "no DATE means today; with your day off and no show, only the news is written"

# --- The news fails ---
for how in fail skip; do
    setup on SHOWID
    FAKE_WRITE="${how}" FAKE_PERSONAL=ok redo -y "${DAY}"
    [ "${status}" -eq 1 ] || die "write ${how}: exit ${status}"$'\n'"${out}"
    is "${v}/issues/published/${DAY}/script.json" old "write ${how}"
    is "${v}/issues/drafts/${DAY}.json" old "write ${how}"
    is "${v}/personal/published/${DAY}/personal.json" old "write ${how}"
    is "${v}/audio/${DAY}/episode.mp3" old "write ${how}"
    is "${v}/state/issues/${DAY}.json" old "write ${how}"
    gone "${v}/podcast/days/${DAY}.json" "write ${how}: the podcast record stays aside"
    no_aside "write ${how}"
    called "start brief-voice brief-podcast brief-publisher" "write ${how}"
done
ok "a failed or skipped write puts the old day back, all but the podcast record"

# --- Your day fails ---
setup on SHOWID
FAKE_WRITE=ok FAKE_PERSONAL=fail redo -y "${DAY}"
[ "${status}" -eq 1 ] || die "personal fail: exit ${status}"$'\n'"${out}"
is "${v}/issues/published/${DAY}/script.json" old "personal fail"
is "${v}/personal/published/${DAY}/personal.json" old "personal fail"
no_aside "personal fail"
ok "a failed day of yours puts the old day back too"

# --- The delete fails ---
setup on SHOWID
FAKE_DELETE=fail redo -y "${DAY}"
[ "${status}" -eq 1 ] || die "delete fail: exit ${status}"$'\n'"${out}"
is "${v}/issues/published/${DAY}/script.json" old "delete fail"
is "${v}/podcast/days/${DAY}.json" old "delete fail"
notcalled "write.sh" "delete fail"
called "start brief-voice brief-podcast brief-publisher" "delete fail"
ok "a failed episode delete changes nothing and starts the services"

# --- Refusals ---
for bad in 2026-12-06 2026-12-09 2026-02-30 08-12-2026 'x y'; do
    setup on SHOWID
    redo -y "${bad}"
    [ "${status}" -eq 2 ] || die "date ${bad}: exit ${status}"$'\n'"${out}"
    notcalled "stop" "date ${bad}"
    is "${v}/issues/published/${DAY}/script.json" old "date ${bad}"
done
setup on SHOWID
FAKE_TODAY=2026-12-09 FAKE_WRITE=ok redo -y "${DAY}"
[ "${status}" -eq 0 ] || die "yesterday: exit ${status}"$'\n'"${out}"
ok "a day too old, in the future or not a date is refused before anything stops; yesterday is fine"

setup on SHOWID
redo "${DAY}"
[ "${status}" -eq 2 ] || die "no -y: exit ${status}"
notcalled "stop" "no -y"
ok "without -y and with no terminal to ask on, nothing happens"

setup on SHOWID
sed -i 's#^AUDIO_HOST_PATH=.*#AUDIO_HOST_PATH=#' "${work}/.env"
redo -y "${DAY}"
[ "${status}" -eq 2 ] || die "blank path: exit ${status}"
notcalled "stop" "blank path"
ok "a blank volume path is refused"

printf '\n%d passed\n' "${pass}"
