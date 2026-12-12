#!/usr/bin/env bash
#
# preflight.sh - assert the NAS is ready for daily-brief.
#
#   ./scripts/preflight.sh          # check only, change nothing
#   ./scripts/preflight.sh --fix    # also create, chown and chmod what is wrong
#
# Or from anywhere: `homelab preflight daily-brief [--fix]`. `homelab deploy
# daily-brief` runs the check first and stops if it fails.
#
# Run it on the NAS, as root, from daily-brief/, before the first sign-in:
# the containers run as APP_UID:APP_GID, and a directory that belongs to root
# fails the first write into it, hours after `up -d`.
#
# Same shape as gmail-mcp/scripts/preflight.sh, and like it, it reads .env
# rather than hardcoding paths, so it and docker-compose.yml cannot disagree.
#
# Exit codes: 0 all good, 1 problems remain, 2 could not run the checks.

set -euo pipefail

ENV_FILE="${ENV_FILE:-./.env}"
INTERESTS_FILE="${INTERESTS_FILE:-./interests.md}"
MAILER_ENV_FILE="${MAILER_ENV_FILE:-../mailer/.env}"
FIX=0
[ "${1:-}" = "--fix" ] && FIX=1 || true   # `|| true` is load-bearing under set -e

fail=0
fixable=0   # failures --fix can repair, so the summary only offers it for those
warn=0

ok()    { printf '  \033[32mok\033[0m    %s\n' "$*"; }
bad()   { printf '  \033[31mFAIL\033[0m  %s\n' "$*"; fail=$((fail + 1)); }
bad_fix() { bad "$*"; fixable=$((fixable + 1)); }
note()  { printf '  \033[33mwarn\033[0m  %s\n' "$*"; warn=$((warn + 1)); }
did()   { printf '  \033[36mfixed\033[0m %s\n' "$*"; }
head_() { printf '\n\033[1m%s\033[0m\n' "$*"; }

# True when $1's domain is kept for examples and tests (RFC 2606, RFC 6761),
# so no mail to it is ever delivered: .env.example's you@example.com left in.
# Same test as mailer's and gmail-mcp's preflight.sh.
placeholder_address() {
    local domain
    domain="$(printf '%s' "${1##*@}" | tr '[:upper:]' '[:lower:]')"
    domain="${domain%.}"
    case ".${domain}" in
        *.example | *.example.com | *.example.net | *.example.org | *.test | *.invalid | *.localhost) return 0 ;;
    esac
    return 1
}

# trim VALUE: without leading and trailing blanks, which the Go services trim
# from an address too.
trim() {
    local v="$1"
    v="${v#"${v%%[![:space:]]*}"}"
    printf '%s' "${v%"${v##*[![:space:]]}"}"
}

# True when $1 is one bare address that Go's net/mail reads back unchanged,
# which is what the services require: a dot-atom on each side of the @, no
# name, no angle brackets, no list. Stricter than net/mail only on quoted
# local parts and bracketed domains, which no Gmail address needs.
bare_address() {
    local atext='[[:alnum:]!#$%&'"'"'*+/=?^_`{|}~-]'
    local atom="${atext}+(\.${atext}+)*"
    [[ "$1" =~ ^${atom}@${atom}$ ]]
}

# One key out of .env (or the file in $2), parsed rather than sourced, as
# gmail-mcp's does.
env_get() {
    local key="$1" file="${2:-${ENV_FILE}}" line value
    line="$(grep -E "^[[:space:]]*${key}=" "${file}" 2>/dev/null | tail -n1)" || true
    if [ -z "${line}" ]; then
        printf ''
        return 0
    fi
    value="${line#*=}"
    value="${value%%[[:space:]]#*}"
    value="${value#"${value%%[![:space:]]*}"}"
    value="${value%"${value##*[![:space:]]}"}"
    # Compose drops one pair of quotes around a value, so this does too.
    if [[ "${value}" =~ ^\"(.*)\"$ || "${value}" =~ ^\'(.*)\'$ ]]; then
        value="${BASH_REMATCH[1]}"
    fi
    printf '%s' "${value}"
}

# ---------------------------------------------------------------------------

head_ "Config"

if [ ! -f "${ENV_FILE}" ]; then
    bad "${ENV_FILE} not found - copy .env.example to .env first"
    printf '\nCannot continue without .env.\n'
    exit 2
fi
ok ".env present"

env_mode="$(stat -c '%a' "${ENV_FILE}" 2>/dev/null || printf '???')"
if [ "${env_mode}" = "600" ]; then
    ok ".env is 0600"
elif [ "${FIX}" = "1" ]; then
    chmod 600 "${ENV_FILE}"
    did ".env 0${env_mode} -> 0600"
else
    bad_fix ".env is 0${env_mode}, want 0600  (--fix)"
fi

# Each blank one stops a container or the first send. Named, not counted, so
# the line says what to fill in.
for key in IMAGE CLAUDE_CODE_OAUTH_TOKEN BRIEF_FROM BRIEF_TO; do
    if [ -n "$(env_get "${key}")" ]; then
        ok "${key} set"
    else
        bad "${key} is blank in .env  (README.md#setting-up)"
    fi
done

# main.go refuses anything but one bare address, and the mailer refuses a
# placeholder at RCPT, so either would fail every send from the first tick.
for key in BRIEF_FROM BRIEF_TO; do
    value="$(trim "$(env_get "${key}")")"
    if [ -z "${value}" ]; then
        continue
    elif ! bare_address "${value}"; then
        bad "${key} must be one bare email address, like you@gmail.com  (README.md#sending-it)"
    elif placeholder_address "${value}"; then
        bad "${key} is still the placeholder ${value}: set it to your own address  (homelab env set daily-brief ${key} ...)"
    fi
done

# Optional: an address for feedback that is not a reply (README.md#feedback).
# `daily-brief feedback` refuses one that is BRIEF_TO or BRIEF_FROM, because
# every brief would then count as feedback, and reads none at all that day.
feedback_to="$(trim "$(env_get BRIEF_FEEDBACK_TO)")"
if [ -n "${feedback_to}" ]; then
    lower() { tr '[:upper:]' '[:lower:]' <<<"$1"; }
    if ! bare_address "${feedback_to}"; then
        bad "BRIEF_FEEDBACK_TO must be one bare email address, like you+brief@gmail.com  (README.md#feedback)"
    elif [ "$(lower "${feedback_to}")" = "$(lower "$(trim "$(env_get BRIEF_TO)")")" ] \
        || [ "$(lower "${feedback_to}")" = "$(lower "$(trim "$(env_get BRIEF_FROM)")")" ]; then
        bad "BRIEF_FEEDBACK_TO must differ from BRIEF_TO and BRIEF_FROM, such as a plus address  (README.md#feedback)"
    else
        ok "BRIEF_FEEDBACK_TO set: mail you send there is feedback"
    fi
fi
feedback_days="$(trim "$(env_get FEEDBACK_DAYS)")"
if [ -n "${feedback_days}" ] && ! { [[ "${feedback_days}" =~ ^[0-9]{1,3}$ ]] && [ "${feedback_days}" -ge 1 ] && [ "${feedback_days}" -le 90 ]; }; then
    bad "FEEDBACK_DAYS must be a whole number of days from 1 to 90"
fi

# The mailer sends only as its MAILER_ACCOUNT, and only to that address and
# MAILER_ALLOW_TO. Its .env is another stack's, which may change before the
# mailer is redeployed, so a mismatch here is a warning rather than a stop.
brief_from="$(trim "$(env_get BRIEF_FROM)" | tr '[:upper:]' '[:lower:]')"
brief_to="$(trim "$(env_get BRIEF_TO)" | tr '[:upper:]' '[:lower:]')"
if [ ! -r "${MAILER_ENV_FILE}" ]; then
    note "could not read ${MAILER_ENV_FILE} - BRIEF_FROM and BRIEF_TO not checked against the mailer"
else
    mailer_account="$(trim "$(env_get MAILER_ACCOUNT "${MAILER_ENV_FILE}")" | tr '[:upper:]' '[:lower:]')"
    mailer_allow=" $(env_get MAILER_ALLOW_TO "${MAILER_ENV_FILE}" | tr ',' ' ' | tr '[:upper:]' '[:lower:]') "
    if [ -z "${mailer_account}" ]; then
        note "MAILER_ACCOUNT is blank in ${MAILER_ENV_FILE} - BRIEF_FROM and BRIEF_TO not checked against the mailer"
    else
        if [ -n "${brief_from}" ]; then
            if [ "${brief_from}" = "${mailer_account}" ]; then
                ok "BRIEF_FROM is the mailer's MAILER_ACCOUNT"
            else
                note "BRIEF_FROM is not the mailer's MAILER_ACCOUNT (${mailer_account}), so the mailer refuses the brief"
            fi
        fi
        if [ -n "${brief_to}" ]; then
            if [ "${brief_to}" = "${mailer_account}" ] || [[ "${mailer_allow}" == *" ${brief_to} "* ]]; then
                ok "BRIEF_TO is on the mailer's recipient list"
            else
                note "BRIEF_TO is not MAILER_ACCOUNT or on MAILER_ALLOW_TO in ${MAILER_ENV_FILE}, so the mailer refuses it"
            fi
        fi
    fi
fi

# Left over from before the mailer (until 2026-12-05 the publisher had its
# own Gmail client). Harmless to the brief, which no longer reads them, but
# the client is still a live way into the mailbox until it is deleted.
for key in GMAIL_ACCOUNT GMAIL_CLIENT_ID GMAIL_CLIENT_SECRET BRIEF_TOKEN_KEY; do
    if [ -n "$(env_get "${key}")" ]; then
        note "${key} is set but no longer used - remove it (README.md#sending-it)"
    fi
done

# The publisher's only way to send. mailer/ creates this network, so its
# absence means that stack is not up yet, and `up -d` here would fail.
if ! command -v docker >/dev/null 2>&1; then
    note "docker not found - could not check for the mailer's network"
elif docker network inspect homelab-mail-brief >/dev/null 2>&1; then
    ok "mailer network homelab-mail-brief exists"
else
    bad "network homelab-mail-brief not found - deploy mailer first  (../mailer/README.md#setting-up)"
fi

# brief-personal reads mail through gmail-mcp's read listener, on a network
# gmail-mcp creates. compose needs it whether the section is on or not.
personal="$(env_get BRIEF_PERSONAL)"
case "$(printf '%s' "${personal:-off}" | tr '[:upper:]' '[:lower:]')" in
    on) ok "BRIEF_PERSONAL is on - your day leads the brief" ;;
    off) ok "BRIEF_PERSONAL is off - the brief is the news alone" ;;
    *) bad "BRIEF_PERSONAL must be on or off, not '${personal}'  (README.md#your-day)" ;;
esac
label="$(env_get PERSONAL_DIGEST_LABEL)"
if [ -n "${label}" ] && ! [[ "${label}" =~ ^[A-Za-z0-9\ _/.-]{1,64}$ ]]; then
    bad "PERSONAL_DIGEST_LABEL must be 1 to 64 letters, digits, spaces or _ / . -"
fi
if ! command -v docker >/dev/null 2>&1; then
    note "docker not found - could not check for gmail-mcp's read network"
elif docker network inspect homelab-gmail-read >/dev/null 2>&1; then
    ok "gmail-mcp network homelab-gmail-read exists"
else
    bad "network homelab-gmail-read not found - update and redeploy gmail-mcp first  (README.md#your-day)"
fi

# The same test parseShowID makes.
show="$(env_get SPOTIFY_SHOW_ID)"
if [ -z "${show}" ]; then
    note "SPOTIFY_SHOW_ID is blank - the brief goes out by email only, with no podcast"
elif [[ "${show}" =~ ^(spotify:show:)?[A-Za-z0-9]{10,64}$ ]]; then
    ok "SPOTIFY_SHOW_ID looks like a show id"
else
    bad "SPOTIFY_SHOW_ID is not a show id or spotify:show: URI  (save-to-spotify --json shows)"
fi

# The same test recordRetentionVar (records.go), voice.py and write.sh make.
# The Go jobs refuse to start on a bad value; the voice job and the writer
# delete nothing.
keep="$(env_get RECORD_RETENTION_DAYS)"
keep="${keep:-365}"
if [[ "${keep}" =~ ^[0-9]{1,4}$ ]] && { [ "$((10#${keep}))" -eq 0 ] \
    || { [ "$((10#${keep}))" -ge 30 ] && [ "$((10#${keep}))" -le 3650 ]; }; }; then
    if [ "$((10#${keep}))" -eq 0 ]; then
        ok "RECORD_RETENTION_DAYS is 0: every day's records are kept"
    else
        ok "RECORD_RETENTION_DAYS: records older than ${keep} days are deleted"
    fi
else
    bad "RECORD_RETENTION_DAYS must be 0, or a whole number from 30 to 3650, not '${keep}'"
fi

# ---------------------------------------------------------------------------

head_ "Interests"

# Gitignored, so `homelab update` never brings it. docker-compose.yml mounts
# it with create_host_path off, so a missing one stops `up` rather than
# Docker making a directory here as root. Needed even when the interests come
# from the vault (BRIEF_INTERESTS_HOST_PATH, below): it is the fallback.
if [ -L "${INTERESTS_FILE}" ] || [ ! -f "${INTERESTS_FILE}" ]; then
    bad "${INTERESTS_FILE} is missing or not a plain file - cp interests.example.md interests.md, then edit it"
elif [ ! -s "${INTERESTS_FILE}" ]; then
    bad "${INTERESTS_FILE} is empty"
elif [ "$(stat -c %s "${INTERESTS_FILE}")" -gt 16384 ]; then
    bad "${INTERESTS_FILE} is over 16 KiB; write.sh refuses it"
else
    ok "${INTERESTS_FILE} present"
fi

# ---------------------------------------------------------------------------

# The same defaults docker-compose.yml uses.
APP_UID="$(env_get APP_UID)"; APP_UID="${APP_UID:-1002}"
APP_GID="$(env_get APP_GID)"; APP_GID="${APP_GID:-100}"
ISSUES="$(env_get ISSUES_HOST_PATH)"
AUDIO="$(env_get AUDIO_HOST_PATH)"
PODCAST="$(env_get PODCAST_HOST_PATH)"
STATE="$(env_get STATE_HOST_PATH)"
PERSONAL="$(env_get PERSONAL_HOST_PATH)"
FEEDBACK="$(env_get NEWS_FEEDBACK_HOST_PATH)"

if [ -z "${ISSUES}" ] || [ -z "${AUDIO}" ] || [ -z "${PODCAST}" ] || [ -z "${STATE}" ] || [ -z "${PERSONAL}" ] || [ -z "${FEEDBACK}" ]; then
    bad "ISSUES_HOST_PATH, AUDIO_HOST_PATH, PODCAST_HOST_PATH, STATE_HOST_PATH, PERSONAL_HOST_PATH and NEWS_FEEDBACK_HOST_PATH must all be set in .env"
    printf '\nCannot check directories without them.\n'
    exit 2
fi

head_ "Directories (owner ${APP_UID}:${APP_GID})"

check_dir() {
    local path="$1" want_mode="$2" label="$3" mode uid gid

    # Docker follows a link in a bind mount's source, and podcast/days is
    # mounted into the publisher from inside a directory brief-podcast writes.
    if [ -L "${path}" ]; then
        bad "${label}: ${path} is a symlink; replace it with a directory"
        return 0
    fi
    if [ ! -d "${path}" ]; then
        if [ "${FIX}" = "1" ]; then
            mkdir -p "${path}"
            did "created ${path}"
        else
            bad_fix "${label}: ${path} does not exist  (--fix creates it)"
            return 0
        fi
    fi

    uid="$(stat -c '%u' "${path}")"
    gid="$(stat -c '%g' "${path}")"
    if [ "${uid}:${gid}" = "${APP_UID}:${APP_GID}" ]; then
        ok "${label}: owned ${APP_UID}:${APP_GID}"
    elif [ "${FIX}" = "1" ]; then
        chown -R "${APP_UID}:${APP_GID}" "${path}"
        did "${label}: ${uid}:${gid} -> ${APP_UID}:${APP_GID}"
    else
        bad_fix "${label}: owned ${uid}:${gid}, want ${APP_UID}:${APP_GID}  (--fix)"
    fi

    mode="$(stat -c '%a' "${path}")"
    if [ "${mode}" = "${want_mode}" ]; then
        ok "${label}: mode 0${want_mode}"
    elif [ "${FIX}" = "1" ]; then
        chmod "${want_mode}" "${path}"
        did "${label}: 0${mode} -> 0${want_mode}"
    else
        bad_fix "${label}: mode 0${mode}, want 0${want_mode}  (--fix)"
    fi
}

# QTS has busybox, whose realpath has no -m: resolve a folder that exists with
# cd and pwd -P, and leave a missing one as written.
canonical() {
    if [ -d "$1" ]; then (cd -- "$1" && pwd -P); else printf '%s' "$1"; fi
}

# The news feedback folder is mounted into both brief-personal and
# brief-agent, so it must be none of the other volumes or the notes folder,
# nor inside or around one: around the personal folder or the notes,
# brief-agent would see your mail or your notes. This runs before check_dir,
# so --fix never changes a folder that clashes.
feedback_clash=""
for other in "${ISSUES}" "${AUDIO}" "${PODCAST}" "${STATE}" "${PERSONAL}" "$(env_get PERSONAL_NOTES_HOST_PATH)"; do
    [ -n "${other}" ] || continue
    a="$(canonical "${FEEDBACK}")/"
    b="$(canonical "${other}")/"
    case "${a}" in "${b}"*) feedback_clash=1; bad "NEWS_FEEDBACK_HOST_PATH is or is inside ${other} - give it a folder of its own" ;; esac
    if [ "${a}" != "${b}" ]; then
        case "${b}" in "${a}"*) feedback_clash=1; bad "NEWS_FEEDBACK_HOST_PATH holds ${other} - give it a folder of its own" ;; esac
    fi
done

# Six directories, not one, because each container may see only its own:
# the agent reads the web, so it must never see /state, where each day's
# email is kept, /podcast, where the Spotify login is, or /personal, where
# what your mail said is. news-feedback is the one brief-personal writes and
# brief-agent reads: the checked News: lines of your replies. 0700 on all of
# them: one account reads them all.
check_dir "${ISSUES}"       "700" "issues"
check_dir "${AUDIO}"        "700" "audio"
check_dir "${PODCAST}"      "700" "podcast"
check_dir "${PODCAST}/days" "700" "podcast/days"
check_dir "${PODCAST}/home" "700" "podcast/home"
check_dir "${STATE}"        "700" "state"
check_dir "${PERSONAL}"     "700" "personal"
[ -n "${feedback_clash}" ] || check_dir "${FEEDBACK}" "700" "news-feedback"

# The personal volume must not be inside the issues one, or brief-agent, which
# has web access, could read what your mail said.
case "$(canonical "${PERSONAL}")/" in
    "$(canonical "${ISSUES}")/"*) bad "PERSONAL_HOST_PATH is inside ISSUES_HOST_PATH, which brief-agent reads - move it out" ;;
esac

# One folder of the vault, read-only, or none. personal.sh reads only the
# *.md files directly in it, and refuses more than 16 KiB of them.
NOTES="$(env_get PERSONAL_NOTES_HOST_PATH)"
if [ -z "${NOTES}" ]; then
    note "PERSONAL_NOTES_HOST_PATH is blank - the digest has no notes to go by  (README.md#your-day)"
elif [ -L "${NOTES}" ] || [ ! -d "${NOTES}" ]; then
    bad "PERSONAL_NOTES_HOST_PATH: ${NOTES} is not a directory"
elif [ -d "${NOTES}/.obsidian" ]; then
    bad "PERSONAL_NOTES_HOST_PATH is the whole vault - point it at one folder inside it"
else
    notes_bytes="$(find "${NOTES}" -mindepth 1 -maxdepth 1 -type f -name '*.md' -exec stat -c %s {} + | awk '{s+=$1} END {print s+0}')"
    if [ "${notes_bytes}" -gt 16384 ]; then
        bad "PERSONAL_NOTES_HOST_PATH holds ${notes_bytes} bytes of notes; personal.sh refuses over 16384"
    elif [ "${notes_bytes}" -eq 0 ]; then
        note "PERSONAL_NOTES_HOST_PATH has no .md notes in it yet"
    else
        ok "PERSONAL_NOTES_HOST_PATH: ${notes_bytes} bytes of notes"
    fi
fi

# The news writer's interests, if they come from the vault: a folder holding
# only Interests.md, mounted into brief-agent, which reads the open web. So
# not the notes folder or any of this stack's volumes, nor inside or around
# one, and nothing else in it; write.sh stops the day on anything more. Globs,
# not find: QTS has busybox.

# uid_can_read PATH DIGIT: whether APP_UID:APP_GID has the bits in DIGIT (4
# read, 5 read and enter) on PATH, by its owner, group and mode.
uid_can_read() {
    local uid gid mode bits
    read -r uid gid mode <<<"$(stat -c '%u %g %a' -- "$1")"
    mode="00${mode}"; mode="${mode: -3}"
    if [ "${uid}" = "${APP_UID}" ]; then bits="${mode:0:1}"
    elif [ "${gid}" = "${APP_GID}" ]; then bits="${mode:1:1}"
    else bits="${mode:2:1}"; fi
    [ $((bits & $2)) -eq "$2" ]
}

NEWS="$(env_get BRIEF_INTERESTS_HOST_PATH)"
news_clash=""
if [ -n "${NEWS}" ] && [ -d "${NEWS}" ]; then
    for other in "${NOTES}" "${ISSUES}" "${AUDIO}" "${PODCAST}" "${STATE}" "${PERSONAL}" "${FEEDBACK}"; do
        [ -n "${other}" ] || continue
        a="$(canonical "${NEWS}")/"
        b="$(canonical "${other}")/"
        case "${a}" in "${b}"*) news_clash="${other}" ;; esac
        case "${b}" in "${a}"*) news_clash="${other}" ;; esac
    done
fi
if [ -z "${NEWS}" ]; then
    ok "BRIEF_INTERESTS_HOST_PATH is blank - the news follows interests.md"
elif [ -L "${NEWS}" ] || [ ! -d "${NEWS}" ]; then
    bad "BRIEF_INTERESTS_HOST_PATH: ${NEWS} is not a directory"
elif [ -d "${NEWS}/.obsidian" ]; then
    bad "BRIEF_INTERESTS_HOST_PATH is the whole vault - point it at a folder that holds only Interests.md"
elif [ -n "${news_clash}" ]; then
    bad "BRIEF_INTERESTS_HOST_PATH is, is inside or holds ${news_clash} - brief-agent has the web; give Interests.md a folder of its own"
else
    news_extra=""
    for entry in "${NEWS}"/* "${NEWS}"/.[!.]* "${NEWS}"/..?*; do
        [ -e "${entry}" ] || [ -L "${entry}" ] || continue
        case "${entry##*/}" in
            Interests.md|README.txt|.DS_Store) ;;
            *) news_extra="${entry##*/}" ;;
        esac
    done
    news_note="${NEWS}/Interests.md"
    if [ -n "${news_extra}" ]; then
        bad "BRIEF_INTERESTS_HOST_PATH holds ${news_extra} as well as Interests.md - write.sh stops the day; give Interests.md a folder of its own"
    elif [ -L "${news_note}" ] || { [ -e "${news_note}" ] && [ ! -f "${news_note}" ]; }; then
        bad "BRIEF_INTERESTS_HOST_PATH: Interests.md is not a plain file"
    elif ! uid_can_read "${NEWS}" 5; then
        bad "BRIEF_INTERESTS_HOST_PATH: ${APP_UID}:${APP_GID} cannot read the folder - write.sh stops the day"
    elif [ ! -s "${news_note}" ]; then
        note "BRIEF_INTERESTS_HOST_PATH has no Interests.md yet, or it is empty - the news follows interests.md"
    elif [ "$(stat -c %h -- "${news_note}")" -ne 1 ]; then
        bad "BRIEF_INTERESTS_HOST_PATH: Interests.md has other hard links - write.sh refuses it"
    elif ! uid_can_read "${news_note}" 4; then
        bad "BRIEF_INTERESTS_HOST_PATH: ${APP_UID}:${APP_GID} cannot read Interests.md - write.sh stops the day"
    elif [ "$(stat -c %s "${news_note}")" -gt 16384 ]; then
        bad "BRIEF_INTERESTS_HOST_PATH: Interests.md is over 16 KiB; write.sh refuses it"
    else
        ok "BRIEF_INTERESTS_HOST_PATH: Interests.md present; the news follows it, not interests.md"
    fi
fi

if [ -f "${STATE}/google-token.json" ]; then
    note "state/google-token.json is from before the mailer - delete it and remove the grant in your Google Account (README.md#sending-it)"
fi
# Written by the Spotify sign-in, so on a fresh NAS its absence is expected.
if [ -n "$(env_get SPOTIFY_SHOW_ID)" ]; then
    if [ -n "$(ls -A "${PODCAST}/home/.config/save-to-spotify" 2>/dev/null)" ]; then
        ok "Spotify sign-in present"
    else
        note "no Spotify sign-in yet - run save-to-spotify auth login (README.md#setting-up)"
    fi
fi

# ---------------------------------------------------------------------------

printf '\n'
if [ "${fail}" -gt 0 ]; then
    printf '\033[31m%d problem(s)\033[0m, %d warning(s).\n' "${fail}" "${warn}"
    if [ "${FIX}" != "1" ]; then
        if [ "${fixable}" -eq "${fail}" ]; then
            printf 'All of these are repairable: re-run with --fix\n'
        elif [ "${fixable}" -gt 0 ]; then
            printf 'The ones marked --fix are repairable: re-run with --fix\n'
        fi
    fi
    exit 1
fi
printf '\033[32mAll checks passed\033[0m (%d warning(s)).\n' "${warn}"
exit 0
