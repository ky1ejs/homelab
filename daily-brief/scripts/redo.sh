#!/usr/bin/env bash
#
# redo.sh - write one day's brief again, from scratch.
#
#   ./scripts/redo.sh [-y] [DATE]   # DATE is YYYY-MM-DD; today when left out
#
# Or from anywhere: `homelab redo daily-brief [-y] [DATE]`. Run it on the NAS,
# as root, from daily-brief/, with the stack up.
#
# Before it changes anything it checks that no writer is running, that no
# scheduled first run of a writer is due while it would be writing (that run
# would skip), that the day will still be inside LOOKBACK_DAYS when it is
# written, and that no earlier redo left old records it could lose. Then:
#
#   1. it stops brief-voice, brief-podcast and brief-publisher, so none of
#      them acts on the day while its records are moved;
#   2. when the podcast job has a record of the day, it deletes the day's
#      episodes from the show and that record (`daily-brief podcast-delete`,
#      in a one-off brief-podcast container), and stops here, having changed
#      nothing else, if that fails;
#   3. it moves the day's records into .redo-<date>/ in each volume: the
#      publisher's record, the issue and its draft, your day and its draft,
#      and the audio;
#   4. it starts again the services that were running, so the stack is only
#      stopped for steps 2 and 3;
#   5. it runs personal.sh (when BRIEF_PERSONAL is on) and write.sh for the
#      day, side by side, in brief-personal and brief-agent. Both publish
#      atomically, and the voice job waits for both before it reads the day
#      aloud, so the running jobs do nothing with the day until it is ready;
#   6. on success it deletes the day's .redo-<date>/ folders. When the news
#      fails it stops the three services again, puts the whole old day back
#      and starts them, so the podcast job uploads the old audio in place of
#      the deleted episode. When only your day fails, the new news stays and
#      the old "your day" goes back beside it.
#
# What it cannot do:
#   - unsend the day's first email: the new one is a second email;
#   - redo a day older than LOOKBACK_DAYS (2: today and yesterday), which the
#     voice, podcast and publisher jobs no longer look at, or the oldest day
#     in that window late in the evening, which would leave it before the
#     writing ends;
#   - delete an episode while the Spotify login has expired: it stops at
#     step 2 and says why;
#   - put the old day back if the SSH session ends while it writes. The
#     writers carry on in their containers and the day usually finishes by
#     itself; the next redo clears the .redo-<date>/ folders once the day has
#     its new records, and otherwise says where the old ones are. Run it in
#     tmux or screen to avoid that.
#
# Exit codes: 0 rewritten, 1 the news or your day kept its old version (the
# log says which), 2 could not start (nothing changed).

set -euo pipefail
# A dropped SSH session must not kill this before it starts the services
# again: writing to the dead terminal fails instead, and log ignores that.
trap '' PIPE

ENV_FILE="${ENV_FILE:-./.env}"
PROJECT="daily-brief"
SERVICES="brief-voice brief-podcast brief-publisher"
# How long a redo can write for: write.sh runs up to three sessions of
# BRIEF_TIMEOUT (45m), and personal.sh runs beside it.
WINDOW_MIN=150

log() { printf '[redo] %s\n' "$*" >&2 || true; }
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
volumes=("${state}" "${issues}" "${audio}" "${podcast}")
if [[ "${personal_dir}" == /?* ]] && [ -d "${personal_dir}" ]; then
    volumes+=("${personal_dir}")
fi
lookback="$(env_get LOOKBACK_DAYS)"
lookback="${lookback:-2}"
[[ "${lookback}" =~ ^[1-9][0-9]?$ ]] || die "LOOKBACK_DAYS must be a whole number from 1 to 99, not '${lookback}'"

# --- The writers ------------------------------------------------------------

# writer SERVICE LOCK SCHEDULE_KEY RETRY_KEY: four lines from inside the
# running container: its date and time ("YYYY-MM-DD HH:MM", in BRIEF_TZ, which
# the NAS may not have the rules for), its schedule, its retry, and whether a
# run of that writer is going ("free" or "held").
writer() {
    # shellcheck disable=SC2016  # expanded by the container's sh
    compose exec -T "$1" sh -c '
        date "+%F %H:%M"
        printenv "$2" || echo
        printenv "$3" || echo
        if flock -n "$1" true; then echo free; else echo held; fi
    ' sh "$2" "$3" "$4" 2>/dev/null | tr -d '\r'
}

info="$(writer brief-agent /issues/.write.lock BRIEF_SCHEDULE BRIEF_RETRY)" || info=""
mapfile -t agent <<< "${info}"
[ "${#agent[@]}" -eq 4 ] || die "brief-agent is not running: homelab deploy daily-brief first"
if [ "${personal_on}" -eq 1 ]; then
    info="$(writer brief-personal /personal/.write.lock PERSONAL_SCHEDULE PERSONAL_RETRY)" || info=""
    mapfile -t personal <<< "${info}"
    [ "${#personal[@]}" -eq 4 ] || die "brief-personal is not running, so your day cannot be written: homelab deploy daily-brief first"
fi

now="${agent[0]}"
[[ "${now}" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}\ ([0-9]{2}):([0-9]{2})$ ]] ||
    die "could not read today's date from brief-agent (got '${now}')"
now_min=$((10#${BASH_REMATCH[1]} * 60 + 10#${BASH_REMATCH[2]}))
today="${now%% *}"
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
if [ "${back}" -eq $((lookback - 1)) ] && [ $((1440 - now_min)) -lt "${WINDOW_MIN}" ]; then
    die "${day} leaves LOOKBACK_DAYS (${lookback}) at midnight, which may come before the writing ends, and then it would never be read aloud or emailed"
fi

[ "${agent[3]}" = free ] || die "the news is being written now, by a scheduled run or another redo: wait for it to finish (homelab logs daily-brief brief-agent)"
if [ "${personal_on}" -eq 1 ] && [ "${personal[3]}" != free ]; then
    die "your day is being written now, by a scheduled run or another redo: wait for it to finish (homelab logs daily-brief brief-personal)"
fi

# minutes_to SCHEDULE: minutes from now to the next run of a daily
# "M H * * *" schedule, or nothing for any other kind.
minutes_to() {
    local re='^[[:space:]]*([0-9]{1,2})[[:space:]]+([0-9]{1,2})[[:space:]]+\*[[:space:]]+\*[[:space:]]+\*[[:space:]]*$'
    [[ "$1" =~ ${re} ]] || return 0
    echo $(( (10#${BASH_REMATCH[2]} * 60 + 10#${BASH_REMATCH[1]} - now_min + 1440) % 1440 ))
}

# A writer's scheduled run skips while another run holds its lock, unless it
# is final (the retry, or the schedule when the retry is blank), which waits.
# A skipped run of today matters only when the redo is of another day.
check_schedule() {
    local name="$1" schedule="$2" retry="$3" mins
    [ -n "${retry}" ] && [ "${day}" != "${today}" ] || return 0
    mins="$(minutes_to "${schedule}")"
    if [ -z "${mins}" ]; then
        log "could not tell when ${name} ('${schedule}') next runs: if it runs while this writes, it skips, and today waits for its retry"
    elif [ "${mins}" -lt "${WINDOW_MIN}" ]; then
        die "${name} runs in ${mins} minutes, while this would still be writing, and would skip: redo ${day} once that run has finished"
    fi
}
check_schedule BRIEF_SCHEDULE "${agent[1]}" "${agent[2]}"
if [ "${personal_on}" -eq 1 ]; then
    check_schedule PERSONAL_SCHEDULE "${personal[1]}" "${personal[2]}"
fi

# --- Left by an earlier redo ------------------------------------------------

# rewritten DATE: the day has its new records, so its .redo-DATE/ folders
# hold only what that redo replaced.
rewritten() {
    [ -f "${issues}/published/$1/script.json" ] &&
        { [ "${personal_on}" -eq 0 ] || [ -f "${personal_dir}/published/$1/personal.json" ]; }
}
for vol in "${volumes[@]}"; do
    for left in "${vol}"/.redo-[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]; do
        [ -e "${left}" ] || continue
        if ! rewritten "${left##*/.redo-}"; then
            die "an earlier redo of ${left##*/.redo-} did not finish, and its old records are in ${left}: move them back by hand, or delete the folder if you do not want them, then run this again"
        fi
    done
done

# --- Ask --------------------------------------------------------------------

if [ "${personal_on}" -eq 1 ]; then what="your day and the news"; else what="the news"; fi
log "This writes ${what} for ${day} again. It:"
if [ -f "${podcast}/days/${day}.json" ]; then
    log "  - deletes ${day}'s episode from the Spotify show"
fi
log "  - stops brief-voice, brief-podcast and brief-publisher for a minute while it moves the old records aside"
log "  - takes up to about two and a half hours to write"
log "  - sends a second email for ${day} once the new brief is read aloud"
if [ "${yes}" -ne 1 ]; then
    [ -t 0 ] || die "not a terminal: add -y to go ahead without asking"
    read -r -p "Go ahead? [y/N] " answer
    case "${answer}" in
        y | Y | yes | YES) ;;
        *) log "nothing changed"; exit 2 ;;
    esac
fi

for vol in "${volumes[@]}"; do
    for left in "${vol}"/.redo-[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]; do
        [ -e "${left}" ] || continue
        log "removing ${left}, left by an earlier redo whose day was then written"
        rm -rf -- "${left:?}"
    done
done

# --- Stop, delete, move aside -----------------------------------------------

aside=".redo-${day}"
records="" # "volume|relative path|moved or absent" per line, in order
phase="start"

# Start only what was running, so a service stopped on purpose stays stopped.
running="$(compose ps --status running --services 2>/dev/null)" || running=""
was_running=""
for svc in ${SERVICES}; do
    if grep -qx -- "${svc}" <<< "${running}"; then was_running="${was_running} ${svc}"; fi
done

stop_services() {
    # shellcheck disable=SC2086  # SERVICES is a word list
    compose stop ${SERVICES} >/dev/null
}

start_services() {
    [ -n "${was_running}" ] || return 0
    # shellcheck disable=SC2086  # a word list
    if ! compose start ${was_running} >/dev/null; then
        log "FAILED to start${was_running} again: run homelab restart daily-brief"
    fi
}

# put_back [VOLUME]: put the day's old records back as they were, in VOLUME
# only when it is given: what was moved goes back, and what the failed run
# wrote where there was nothing goes. The failed run's copies are moved out
# of the way first, and only deleted with the rest of .redo-<date>/, so a
# record is never missing from both places. It carries on past a failure and
# reports it.
put_back() {
    local vol rel was src dst new failed=""
    while IFS='|' read -r vol rel was; do
        [ -n "${vol}" ] || continue
        [ -z "${1:-}" ] || [ "${vol}" = "$1" ] || continue
        src="${vol}/${aside}/${rel}" dst="${vol}/${rel}" new="${vol}/${aside}/.new/${rel}"
        if [ "${was}" = moved ] && [ ! -e "${src}" ] && [ ! -L "${src}" ]; then
            continue # already back
        fi
        if [ -e "${dst}" ] || [ -L "${dst}" ]; then
            if ! { mkdir -p -- "$(dirname -- "${new}")" && mv -- "${dst}" "${new}"; }; then
                failed="${failed} ${dst}"
                continue
            fi
        fi
        [ "${was}" = moved ] || continue
        if ! mv -- "${src}" "${dst}"; then
            failed="${failed} ${dst}"
            if [ -e "${new}" ]; then mv -- "${new}" "${dst}" || true; fi
        fi
    done <<< "${records}"
    if [ -n "${failed}" ]; then
        log "could not put back:${failed}. The old copies are in ${aside}/ in their volumes"
        return 1
    fi
}

clear_aside() {
    local vol
    for vol in "${volumes[@]}"; do
        rm -rf -- "${vol:?}/${aside}"
    done
}

finish() {
    local status=$?
    set +e
    case "${phase}" in
        stopped)
            start_services
            ;;
        moving)
            # A move failed half way: put back what was moved, so the day
            # is as it was apart from the deleted episode.
            put_back && clear_aside
            start_services
            log "FAILED while moving ${day}'s records aside; put back what was moved"
            ;;
        restoring)
            start_services
            ;;
        writing)
            log "stopped while writing: the writers carry on in their containers. The next redo removes ${aside}/ in each volume once ${day} is written, or says where the old records are"
            ;;
    esac
    exit "${status}"
}
trap finish EXIT
trap 'exit 130' INT
trap 'exit 129' HUP
trap 'exit 143' TERM

# move VOLUME RELATIVE_PATH: into VOLUME/.redo-DATE/, when it is there, and
# noted either way for put_back.
move() {
    local vol="$1" rel="$2"
    if [ -e "${vol}/${rel}" ] || [ -L "${vol}/${rel}" ]; then
        mkdir -p -- "$(dirname -- "${vol}/${aside}/${rel}")"
        mv -- "${vol}/${rel}" "${vol}/${aside}/${rel}"
        records="${records}${vol}|${rel}|moved"$'\n'
    else
        records="${records}${vol}|${rel}|absent"$'\n'
    fi
}

phase="stopped"
log "stopping ${SERVICES}"
stop_services

if [ -f "${podcast}/days/${day}.json" ]; then
    log "deleting ${day}'s episode from the show"
    if ! compose run --rm --no-deps -T brief-podcast daily-brief podcast-delete "${day}"; then
        log "FAILED: could not delete the episode (the reason is above), so nothing was changed"
        exit 2
    fi
fi

phase="moving"
# The publisher's record first, and so put back first: while it is in place
# the publisher does not email the old issue a second time.
move "${state}" "issues/${day}.json"
move "${issues}" "published/${day}"
move "${issues}" "published/.${day}.tmp"
move "${issues}" "drafts/${day}.json"
if [ "${personal_on}" -eq 1 ]; then
    move "${personal_dir}" "published/${day}"
    move "${personal_dir}" "published/.${day}.tmp"
    move "${personal_dir}" "drafts/${day}.json"
fi
move "${audio}" "${day}"
move "${audio}" ".${day}.tmp"
move "${audio}" ".${day}.mp3.tmp"
move "${audio}" ".attempts/${day}"
move "${audio}" ".attempts/${day}.tmp"

phase="writing"
start_services

# --- Write ------------------------------------------------------------------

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
news_ok=1
if [ "${write_status}" -ne 0 ] || [ ! -f "${issues}/published/${day}/script.json" ]; then
    news_ok=0
fi
personal_ok=1
if [ "${personal_on}" -eq 1 ] &&
    { [ "${personal_status}" -ne 0 ] || [ ! -f "${personal_dir}/published/${day}/personal.json" ]; }; then
    personal_ok=0
fi

if [ "${news_ok}" -eq 0 ] || [ "${personal_ok}" -eq 0 ]; then
    # The client can fail while the writer goes on (a broken connection to
    # the container), and a scheduled final run can take the lock the moment
    # this one lets go. Either way, putting the old records back now would
    # go underneath a live writer.
    info="$(writer brief-agent /issues/.write.lock BRIEF_SCHEDULE BRIEF_RETRY)" || info=""
    mapfile -t agent <<< "${info}"
    busy="${agent[3]:-held}"
    if [ "${personal_on}" -eq 1 ]; then
        info="$(writer brief-personal /personal/.write.lock PERSONAL_SCHEDULE PERSONAL_RETRY)" || info=""
        mapfile -t personal <<< "${info}"
        [ "${personal[3]:-held}" = free ] || busy=held
    fi
    if [ "${busy}" != free ]; then
        phase="failed"
        log "FAILED: a writer is still running, so the old records stay in ${aside}/ in each volume. The next redo removes them once ${day} is written, or says where they are"
        exit 1
    fi
fi

if [ "${news_ok}" -eq 0 ]; then
    phase="restoring"
    log "FAILED: the news was not written (write.sh exited ${write_status}): homelab logs daily-brief brief-agent"
    stop_services
    if put_back; then
        clear_aside
        log "put the old ${day} back. Its episode stays deleted, and the podcast job uploads the old audio again"
    fi
    exit 1
fi

if [ "${personal_ok}" -eq 0 ]; then
    phase="failed"
    log "FAILED: your day was not written (personal.sh exited ${personal_status}): homelab logs daily-brief brief-personal"
    if put_back "${personal_dir}"; then
        clear_aside
        log "kept the new news for ${day} and put the old your-day back beside it"
    fi
fi

phase="done"
if [ "${personal_ok}" -eq 1 ]; then clear_aside; fi

# The writing can take hours: say so if the day has left the window since.
info="$(writer brief-agent /issues/.write.lock BRIEF_SCHEDULE BRIEF_RETRY)" || info=""
mapfile -t agent <<< "${info}"
if [[ "${agent[0]:-}" =~ ^([0-9]{4}-[0-9]{2}-[0-9]{2})\  ]] &&
    [ $(( ($(date -u -d "${BASH_REMATCH[1]} 00:00" +%s) - day_s) / 86400 )) -ge "${lookback}" ]; then
    log "FAILED: ${day} left LOOKBACK_DAYS while it was being written, so it will not be read aloud, uploaded or emailed. The new issue is in ${issues}/published/${day}/"
    exit 1
fi
if [ "${personal_ok}" -eq 0 ]; then exit 1; fi
log "wrote ${day} again. The voice job reads it aloud within a few minutes, then the podcast job uploads it and the publisher emails it"
