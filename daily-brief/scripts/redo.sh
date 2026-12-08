#!/usr/bin/env bash
#
# redo.sh - write one day's brief again, from scratch.
#
#   ./scripts/redo.sh [-y] [DATE]   # DATE is YYYY-MM-DD; today when left out
#
# Or from anywhere: `homelab redo daily-brief [-y] [DATE]`. Run it on the NAS,
# as root, from daily-brief/, with the stack up.
#
# It does what README.md#when-something-goes-wrong used to list by hand:
#
#   1. stops brief-voice, brief-podcast and brief-publisher, so none of them
#      acts on the day while its records are moved;
#   2. deletes the day's episode from the Spotify show (`daily-brief
#      podcast-delete`, run in a one-off brief-podcast container), and stops
#      here, having changed nothing else, if that fails;
#   3. moves the day's records into .redo-<date>/ in each volume: the issue
#      and its draft, your day and its draft, the audio, the podcast record
#      and the publisher's record;
#   4. runs personal.sh (when BRIEF_PERSONAL is on) and write.sh for the day,
#      side by side, in the running brief-personal and brief-agent;
#   5. on success deletes every .redo-*/ folder; on failure moves the old
#      records back, all but the podcast record, so the podcast job uploads
#      the old audio again in place of the episode step 2 deleted;
#   6. starts the three services again, whatever happened. The voice job
#      then reads the new issue aloud, the podcast job uploads it, and the
#      publisher emails it.
#
# What it cannot do:
#   - unsend the day's first email: the new one is a second email;
#   - redo a day older than LOOKBACK_DAYS (2: today and yesterday), which the
#     voice, podcast and publisher jobs no longer look at;
#   - carry on if the SSH session ends while a writer runs. The writer goes on
#     in its container and the day finishes by itself, but the .redo-<date>/
#     folders stay until the next redo removes them;
#   - delete an episode while the Spotify login has expired: it stops at
#     step 2 and says why.
#
# Exit codes: 0 rewritten, 1 failed (and put back), 2 could not start.

set -euo pipefail

ENV_FILE="${ENV_FILE:-./.env}"
PROJECT="daily-brief"
SERVICES="brief-voice brief-podcast brief-publisher"

log() { printf '[redo] %s\n' "$*" >&2; }
die() { log "$*"; exit 2; }

# One key out of .env, parsed rather than sourced, as preflight.sh does.
env_get() {
    local key="$1" line value
    line="$(grep -E "^[[:space:]]*${key}=" "${ENV_FILE}" 2>/dev/null | tail -n1)" || true
    value="${line#*=}"
    value="${value%%[[:space:]]#*}"
    value="${value#"${value%%[![:space:]]*}"}"
    value="${value%"${value##*[![:space:]]}"}"
    if [[ "${value}" =~ ^\"(.*)\"$ || "${value}" =~ ^\'(.*)\'$ ]]; then
        value="${BASH_REMATCH[1]}"
    fi
    printf '%s' "${value}"
}

compose() { docker compose -p "${PROJECT}" "$@"; }

usage() { die "usage: redo.sh [-y] [DATE]"; }

yes=0
day=""
for arg in "$@"; do
    case "${arg}" in
        -y | --yes) yes=1 ;;
        -*) usage ;;
        *) [ -z "${day}" ] || usage; day="${arg}" ;;
    esac
done

[ -f "${ENV_FILE}" ] || die "${ENV_FILE} not found: run this from daily-brief/, or as homelab redo daily-brief"

# --- The volumes ------------------------------------------------------------

issues="$(env_get ISSUES_HOST_PATH)"
audio="$(env_get AUDIO_HOST_PATH)"
podcast="$(env_get PODCAST_HOST_PATH)"
state="$(env_get STATE_HOST_PATH)"
personal_dir="$(env_get PERSONAL_HOST_PATH)"
for vol in "${issues}" "${audio}" "${podcast}" "${state}"; do
    # Every path below is built on these, and some are deleted: an empty or
    # relative one would point at the wrong place.
    if [[ "${vol}" != /?* ]] || [ ! -d "${vol}" ]; then
        die "ISSUES_HOST_PATH, AUDIO_HOST_PATH, PODCAST_HOST_PATH and STATE_HOST_PATH must be existing absolute paths (./scripts/preflight.sh)"
    fi
done
personal_on=0
if [ "$(env_get BRIEF_PERSONAL | tr '[:upper:]' '[:lower:]')" = "on" ]; then
    personal_on=1
    if [[ "${personal_dir}" != /?* ]] || [ ! -d "${personal_dir}" ]; then
        die "BRIEF_PERSONAL is on, so PERSONAL_HOST_PATH must be an existing absolute path (./scripts/preflight.sh)"
    fi
fi
show="$(env_get SPOTIFY_SHOW_ID)"
lookback="$(env_get LOOKBACK_DAYS)"
lookback="${lookback:-2}"
[[ "${lookback}" =~ ^[1-9][0-9]?$ ]] || die "LOOKBACK_DAYS must be a whole number from 1 to 99, not '${lookback}'"

# --- The day ----------------------------------------------------------------

# Today as the stack sees it: brief-agent runs in BRIEF_TZ, and the NAS may
# not have that zone's rules.
today="$(compose exec -T brief-agent date +%F 2>/dev/null | tr -d '\r')" ||
    die "brief-agent is not running: homelab deploy daily-brief first"
[[ "${today}" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]] || die "could not read today's date from brief-agent (got '${today}')"
day="${day:-${today}}"

# "YYYY-MM-DD 00:00" rather than the bare date, which busybox date refuses.
day_s="$(date -u -d "${day} 00:00" +%s 2>/dev/null)" || day_s=""
if ! [[ "${day}" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]] || [ -z "${day_s}" ] ||
    [ "$(date -u -d "@${day_s}" +%F)" != "${day}" ]; then
    die "DATE must be a real date as YYYY-MM-DD, got '${day}'"
fi
today_s="$(date -u -d "${today} 00:00" +%s)"
back=$(( (today_s - day_s) / 86400 ))
if [ "${back}" -lt 0 ]; then
    die "${day} is after today (${today})"
fi
if [ "${back}" -ge "${lookback}" ]; then
    die "${day} is more than LOOKBACK_DAYS (${lookback}) back: the voice, podcast and publisher jobs would not pick it up"
fi

if [ "${personal_on}" -eq 1 ]; then what="your day and the news"; else what="the news"; fi
log "This writes ${what} for ${day} again. It:"
if [ -n "${show}" ]; then
    log "  - deletes ${day}'s episode from the Spotify show"
fi
log "  - stops brief-voice, brief-podcast and brief-publisher while it writes (up to an hour)"
log "  - sends a second email for ${day} once the new brief is read aloud"
if [ "${yes}" -ne 1 ]; then
    [ -t 0 ] || die "not a terminal: add -y to go ahead without asking"
    read -r -p "Go ahead? [y/N] " answer
    case "${answer}" in
        y | Y | yes | YES) ;;
        *) log "nothing changed"; exit 2 ;;
    esac
fi

# --- Stop, delete, move aside -----------------------------------------------

aside=".redo-${day}"
moved=""   # "volume|relative path" per line, in the order moved
phase="start"

restart() {
    # shellcheck disable=SC2086  # SERVICES is a word list
    if ! compose start ${SERVICES} >/dev/null; then
        log "FAILED to start ${SERVICES} again: run homelab restart daily-brief"
    fi
}

# The old records go back where they were, over anything the failed run
# left. The podcast record stays aside: its episode is gone from the show,
# and without the record the podcast job uploads the old audio again.
put_back() {
    local vol rel
    while IFS='|' read -r vol rel; do
        [ -n "${vol}" ] || continue
        [ "${vol}/${rel}" = "${podcast}/days/${day}.json" ] && continue
        rm -rf -- "${vol:?}/${rel:?}"
        mv -- "${vol}/${aside}/${rel}" "${vol}/${rel}"
    done <<< "${moved}"
}

clear_aside() {
    local vol
    for vol in "${issues}" "${audio}" "${podcast}" "${state}" ${personal_dir:+"${personal_dir}"}; do
        rm -rf -- "${vol:?}"/.redo-[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]
    done
}

finish() {
    local status=$?
    case "${phase}" in
        moving)
            # A move failed half way: put back what was moved, so the day
            # is as it was apart from the deleted episode.
            log "FAILED while moving ${day}'s records aside; putting them back"
            put_back || log "could not put everything back: the old records are in ${aside}/ in each volume"
            ;;
        writing)
            log "interrupted while writing: the writers carry on in their containers and the day finishes by itself."
            log "The old records stay in ${aside}/ in each volume until the next redo."
            ;;
    esac
    if [ "${phase}" != "start" ]; then restart; fi
    exit "${status}"
}
trap finish EXIT
trap 'exit 130' INT
trap 'exit 129' HUP
trap 'exit 143' TERM

# move VOLUME RELATIVE_PATH: into VOLUME/.redo-DATE/, when it is there.
move() {
    local vol="$1" rel="$2"
    if [ -e "${vol}/${rel}" ] || [ -L "${vol}/${rel}" ]; then
        mkdir -p -- "$(dirname -- "${vol}/${aside}/${rel}")"
        mv -- "${vol}/${rel}" "${vol}/${aside}/${rel}"
        moved="${moved}${vol}|${rel}"$'\n'
    fi
}

# Left by an earlier redo that was interrupted: those days were rewritten.
clear_aside

phase="stopped"
log "stopping ${SERVICES}"
# shellcheck disable=SC2086
compose stop ${SERVICES} >/dev/null

if [ -n "${show}" ]; then
    log "deleting ${day}'s episode from the show"
    if ! compose run --rm --no-deps -T brief-podcast daily-brief podcast-delete "${day}"; then
        log "FAILED: could not delete the episode, so nothing was changed. homelab logs daily-brief brief-podcast may say why"
        exit 1
    fi
fi

phase="moving"
move "${issues}" "published/${day}"
move "${issues}" "published/.${day}.tmp"
move "${issues}" "drafts/${day}.json"
if [ -n "${personal_dir}" ] && [ -d "${personal_dir}" ]; then
    move "${personal_dir}" "published/${day}"
    move "${personal_dir}" "published/.${day}.tmp"
    move "${personal_dir}" "drafts/${day}.json"
fi
move "${audio}" "${day}"
move "${audio}" ".${day}.tmp"
move "${audio}" ".${day}.mp3.tmp"
move "${audio}" ".attempts/${day}"
move "${audio}" ".attempts/${day}.tmp"
move "${podcast}" "days/${day}.json"
move "${state}" "issues/${day}.json"

# --- Write ------------------------------------------------------------------

phase="writing"
personal_status=0
personal_pid=""
lib=/usr/local/lib/daily-brief
if [ "${personal_on}" -eq 1 ]; then
    log "writing your day for ${day}"
    compose exec -T brief-personal "${lib}/personal.sh" "${day}" &
    personal_pid=$!
fi
log "writing the news for ${day} (this takes a while)"
write_status=0
compose exec -T brief-agent "${lib}/write.sh" "${day}" || write_status=$?
if [ -n "${personal_pid}" ]; then
    wait "${personal_pid}" || personal_status=$?
fi

# A run that found another one writing exits 0 having written nothing, so
# the result is checked on disk, not by exit status alone.
problems=""
if [ "${write_status}" -ne 0 ] || [ ! -f "${issues}/published/${day}/script.json" ]; then
    problems="the news was not written (write.sh exited ${write_status})"
fi
if [ "${personal_on}" -eq 1 ] &&
    { [ "${personal_status}" -ne 0 ] || [ ! -f "${personal_dir}/published/${day}/personal.json" ]; }; then
    problems="${problems:+${problems}; }your day was not written (personal.sh exited ${personal_status})"
fi

if [ -n "${problems}" ]; then
    phase="failed"
    log "FAILED: ${problems}. Another run may have been writing: homelab logs daily-brief brief-agent"
    put_back
    clear_aside
    log "put the old ${day} back. Its episode stays deleted, and the podcast job uploads the old audio again"
    exit 1
fi

phase="done"
clear_aside
log "wrote ${day} again. The voice job reads it aloud within a few minutes, then the podcast job uploads it and the publisher emails it"
