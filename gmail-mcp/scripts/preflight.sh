#!/usr/bin/env bash
#
# preflight.sh - assert the NAS is ready for gmail-mcp.
#
#   ./scripts/preflight.sh          # check only, change nothing
#   ./scripts/preflight.sh --fix    # also create, chown and chmod what is wrong
#
# Or from anywhere: `homelab preflight gmail-mcp [--fix]`. `homelab deploy
# gmail-mcp` runs the check first and stops if it fails.
#
# Run it on the NAS, as root, from gmail-mcp/. Run it before the first
# `-login`: the container runs as APP_UID:APP_GID, and a data directory that
# does not exist or belongs to root fails -login only at the very end, when it
# tries to save the token ("open /data/.google-token-....tmp: permission
# denied"), after Google has already issued the grant.
#
# Same shape as obsidian-vault/scripts/preflight.sh, and like it, it reads
# .env rather than hardcoding paths, so it and docker-compose.yml cannot
# disagree about where the data lives.
#
# Exit codes: 0 all good, 1 problems remain, 2 could not run the checks.

set -euo pipefail

ENV_FILE="${ENV_FILE:-./.env}"
FIX=0
[ "${1:-}" = "--fix" ] && FIX=1 || true   # `|| true` is load-bearing under set -e

fail=0
warn=0
fixable=0   # failures --fix can repair, so the summary only offers it for those

ok()    { printf '  \033[32mok\033[0m    %s\n' "$*"; }
bad()   { printf '  \033[31mFAIL\033[0m  %s\n' "$*"; fail=$((fail + 1)); }
bad_fix() { bad "$*"; fixable=$((fixable + 1)); }
note()  { printf '  \033[33mwarn\033[0m  %s\n' "$*"; warn=$((warn + 1)); }
did()   { printf '  \033[36mfixed\033[0m %s\n' "$*"; }
head_() { printf '\n\033[1m%s\033[0m\n' "$*"; }

# True when $1's domain is kept for examples and tests (RFC 2606, RFC 6761),
# so no mail to it is ever delivered: .env.example's you@example.com left in.
# Same test as daily-brief's preflight.sh.
placeholder_address() {
    local domain
    domain="$(printf '%s' "${1##*@}" | tr '[:upper:]' '[:lower:]')"
    domain="${domain%.}"
    case ".${domain}" in
        *.example | *.example.com | *.example.net | *.example.org | *.test | *.invalid | *.localhost) return 0 ;;
    esac
    return 1
}

# One key out of .env, parsed rather than sourced, as obsidian-vault's does.
env_get() {
    local key="$1" line value
    line="$(grep -E "^[[:space:]]*${key}=" "${ENV_FILE}" 2>/dev/null | tail -n1)" || true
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

# -login refuses any other account, so a placeholder fails the sign-in.
# main.go trims it, so blanks around it are fine.
account="$(env_get GMAIL_ACCOUNT)"
account="${account#"${account%%[![:space:]]*}"}"
account="${account%"${account##*[![:space:]]}"}"
if [ -z "${account}" ]; then
    bad "GMAIL_ACCOUNT is blank in .env: set it to the mailbox this server serves"
elif placeholder_address "${account}"; then
    bad "GMAIL_ACCOUNT is still the placeholder ${account}: set it to the mailbox this server serves"
else
    ok "GMAIL_ACCOUNT set"
fi

# The same defaults docker-compose.yml uses.
APP_UID="$(env_get APP_UID)"; APP_UID="${APP_UID:-1002}"
APP_GID="$(env_get APP_GID)"; APP_GID="${APP_GID:-100}"
DATA="$(env_get DATA_HOST_PATH)"
TS_STATE="$(env_get TS_STATE_HOST_PATH)"

if [ -z "${DATA}" ] || [ -z "${TS_STATE}" ]; then
    bad "DATA_HOST_PATH and TS_STATE_HOST_PATH must both be set in .env"
    printf '\nCannot check directories without them.\n'
    exit 2
fi

# ---------------------------------------------------------------------------

head_ "Directories (owner ${APP_UID}:${APP_GID})"

check_dir() {
    local path="$1" want_mode="$2" label="$3" mode uid gid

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

    if [ -n "${want_mode}" ]; then
        mode="$(stat -c '%a' "${path}")"
        if [ "${mode}" = "${want_mode}" ]; then
            ok "${label}: mode 0${want_mode}"
        elif [ "${FIX}" = "1" ]; then
            chmod "${want_mode}" "${path}"
            did "${label}: 0${mode} -> 0${want_mode}"
        else
            bad_fix "${label}: mode 0${mode}, want 0${want_mode}  (--fix)"
        fi
    fi
}

# 0700 on data: it holds the sealed refresh token. The key is in .env, so the
# directory alone opens nothing, but nobody else on the NAS needs to list it.
check_dir "${DATA}"     "700" "data"
check_dir "${TS_STATE}" ""    "funnel state"

# The token is written by -login, so on a fresh NAS its absence is expected,
# not a failure. It is still the first thing to rule out when the server
# restarts in a loop, because the server refuses to start without it.
if [ -f "${DATA}/google-token.json" ]; then
    ok "sealed Google token present"
else
    note "no Google token yet - run -login next (README.md#signing-in)"
fi

# ---------------------------------------------------------------------------

head_ "Digest labeller"

# uid_can_read PATH DIGIT: whether APP_UID:APP_GID has the bits in DIGIT (4
# read, 5 read and enter) on PATH, by its owner, group and mode. Same as
# daily-brief's preflight.sh.
uid_can_read() {
    local uid gid mode bits
    read -r uid gid mode <<<"$(stat -c '%u %g %a' -- "$1")"
    mode="00${mode}"; mode="${mode: -3}"
    if [ "${uid}" = "${APP_UID}" ]; then bits="${mode:0:1}"
    elif [ "${gid}" = "${APP_GID}" ]; then bits="${mode:1:1}"
    else bits="${mode:2:1}"; fi
    [ $((bits & $2)) -eq "$2" ]
}
canonical() {
    if [ -d "$1" ]; then (cd -- "$1" && pwd -P); else printf '%s' "$1"; fi
}

labeller="$(env_get LABELLER | tr '[:upper:]' '[:lower:]')"
KEEP="$(env_get KEEP_HOST_PATH)"
# A trailing slash would get past the symlink test below.
while [ "${KEEP}" != "/" ] && [ "${KEEP%/}" != "${KEEP}" ]; do KEEP="${KEEP%/}"; done
labeller_on=0
case "${labeller}" in
    ''|off)
        ok "LABELLER is off" ;;
    on)
        labeller_on=1
        if [ -z "$(env_get SWEEP_LABEL)" ]; then
            bad "LABELLER=on needs SWEEP_LABEL, the label it puts mail in - the server will not start"
        fi
        trial="$(env_get LABELLER_TRIAL_DAYS)"; trial="${trial:-7}"
        sweep_days="$(env_get SWEEP_AFTER_DAYS)"; sweep_days="${sweep_days:-30}"
        if ! [[ "${trial}" =~ ^[0-9]{1,2}$ ]] || [ "$((10#${trial}))" -gt 90 ]; then
            bad "LABELLER_TRIAL_DAYS must be a whole number of days from 0 to 90 - the server will not start"
        elif [[ "${sweep_days}" =~ ^[0-9]{1,3}$ ]] && [ "$((10#${trial}))" -gt "$((10#${sweep_days}))" ]; then
            bad "LABELLER_TRIAL_DAYS (${trial}) is longer than SWEEP_AFTER_DAYS (${sweep_days}) - the server will not start, because the sweep would trash the trial's oldest mail as soon as it is archived"
        fi
        ;;
    *)
        bad "LABELLER must be on, off or blank - the server will not start" ;;
esac

# The folder is mounted whenever KEEP_HOST_PATH is set, labeller on or off,
# so it is checked whenever it is set.
keep_folder_ok=0
if [ -n "${KEEP}" ]; then
    keep_clash=""
    if [ -d "${KEEP}" ]; then
        for other in "${DATA}" "${TS_STATE}"; do
            a="$(canonical "${KEEP}")/"
            b="$(canonical "${other}")/"
            case "${a}" in "${b}"*) keep_clash="${other}" ;; esac
            case "${b}" in "${a}"*) keep_clash="${other}" ;; esac
        done
    fi
    if [ -L "${KEEP}" ]; then
        bad "KEEP_HOST_PATH: ${KEEP} is a symlink - point it at the real folder"
    elif [ ! -e "${KEEP}" ]; then
        # Not repairable here: the folder belongs to the vault, and Sync
        # makes it when Keep.md is made in Obsidian.
        bad "KEEP_HOST_PATH: ${KEEP} does not exist - make Keep.md in that vault folder in Obsidian, and let Sync bring it to the NAS, or fix the path"
    elif [ ! -d "${KEEP}" ]; then
        bad "KEEP_HOST_PATH: ${KEEP} is not a directory - point it at the vault folder that holds Keep.md"
    elif [ -d "${KEEP}/.obsidian" ]; then
        bad "KEEP_HOST_PATH is the whole vault - point it at a folder that holds only Keep.md"
    elif [ -n "${keep_clash}" ]; then
        bad "KEEP_HOST_PATH is, is inside or holds ${keep_clash} - give Keep.md a folder of its own"
    else
        keep_extra=""
        for entry in "${KEEP}"/* "${KEEP}"/.[!.]* "${KEEP}"/..?*; do
            [ -e "${entry}" ] || [ -L "${entry}" ] || continue
            case "${entry##*/}" in
                Keep.md|.DS_Store) ;;
                *) keep_extra="${entry##*/}" ;;
            esac
        done
        if [ -n "${keep_extra}" ]; then
            bad "KEEP_HOST_PATH holds ${keep_extra} as well as Keep.md - gmail-mcp can read the whole folder; give Keep.md a folder of its own"
        elif ! uid_can_read "${KEEP}" 5; then
            bad "KEEP_HOST_PATH: ${APP_UID}:${APP_GID} cannot read the folder - the labeller will not run"
        else
            keep_folder_ok=1
        fi
        # Made from a root shell, the folder or note is root's, and Sync,
        # which runs as the vault's owner, can no longer write Keep.md.
        for owned in "${KEEP}" "${KEEP}/Keep.md"; do
            if [ -e "${owned}" ] && [ "$(stat -c %u -- "${owned}")" = "0" ]; then
                note "${owned} is owned by root, so Obsidian Sync cannot update it - chown it to the vault's owner"
            fi
        done
    fi
fi

if [ "${labeller_on}" = "1" ]; then
    keep_note="${KEEP}/Keep.md"
    if [ -z "${KEEP}" ]; then
        bad "LABELLER=on needs KEEP_HOST_PATH: a vault folder holding Keep.md (README.md#the-digest-labeller)"
    elif [ "${keep_folder_ok}" != "1" ]; then
        : # already reported above
    elif [ ! -e "${keep_note}" ] && [ ! -L "${keep_note}" ]; then
        bad "KEEP_HOST_PATH has no Keep.md - the labeller will not run; make the note in Obsidian (empty keeps no sender) and let Sync bring it to the NAS"
    elif [ -L "${keep_note}" ] || [ ! -f "${keep_note}" ]; then
        bad "KEEP_HOST_PATH: Keep.md is not a plain file - the labeller will not run"
    elif [ "$(stat -c %h -- "${keep_note}")" -gt 1 ]; then
        bad "KEEP_HOST_PATH: Keep.md has other hard links - the labeller will not run"
    elif ! uid_can_read "${keep_note}" 4; then
        bad "KEEP_HOST_PATH: ${APP_UID}:${APP_GID} cannot read Keep.md - the labeller will not run"
    elif [ "$(stat -c %s -- "${keep_note}")" -gt 65536 ]; then
        bad "KEEP_HOST_PATH: Keep.md is over 64 KiB - the labeller will not run"
    else
        # The same rule as loadKeep in labeller.go: a list item ("- ", "* "
        # or "+ ") holding one address or one @domain.
        item_re='^[[:space:]]*[-*+] '
        sender_re="${item_re}"'[[:space:]]*(@[a-z0-9-]+(\.[a-z0-9-]+)+|[a-z0-9._%+=-]+@[a-z0-9-]+(\.[a-z0-9-]+)+)[[:space:]]*$'
        keep_items="$(grep -ciE -- "${sender_re}" "${keep_note}" || true)"
        keep_all="$(grep -cE -- "${item_re}" "${keep_note}" || true)"
        if [ "${keep_all}" -gt "${keep_items}" ]; then
            note "Keep.md has $((keep_all - keep_items)) list item(s) that are not an address or an @domain, so they keep nothing"
        fi
        ok "LABELLER is on; the keep list has ${keep_items} sender(s)"
    fi
fi

# ---------------------------------------------------------------------------

head_ "Feedback filer"

# The same rules as checkFeedbackConfig in filer.go.
trim() { local v="$1"; v="${v#"${v%%[![:space:]]*}"}"; printf '%s' "${v%"${v##*[![:space:]]}"}"; }
fb_label="$(trim "$(env_get BRIEF_FEEDBACK_LABEL)")"
fb_to="$(trim "$(env_get BRIEF_FEEDBACK_TO)" | tr '[:upper:]' '[:lower:]')"
sweep_label="$(trim "$(env_get SWEEP_LABEL)")"
if [ -z "${fb_label}" ]; then
    if [ -n "${fb_to}" ]; then
        bad "BRIEF_FEEDBACK_TO needs BRIEF_FEEDBACK_LABEL, the label the filer puts feedback in - the server will not start"
    else
        ok "BRIEF_FEEDBACK_LABEL is blank: the feedback filer is off"
    fi
else
    fb_up="$(printf '%s' "${fb_label}" | tr '[:lower:]' '[:upper:]')"
    if ! [[ "${fb_label}" =~ ^[A-Za-z0-9\ _/.-]{1,64}$ ]]; then
        bad "BRIEF_FEEDBACK_LABEL must be 1 to 64 letters, digits, spaces or _ / . - - the server will not start"
    elif [[ "${fb_up}" =~ ^(INBOX|STARRED|IMPORTANT|SENT|DRAFT|SPAM|TRASH|UNREAD|CHAT|CATEGORY_.*)$ ]]; then
        bad "BRIEF_FEEDBACK_LABEL must be a label you made, not Gmail's own - the server will not start"
    elif [ -n "${sweep_label}" ] && [ "${fb_up}" = "$(printf '%s' "${sweep_label}" | tr '[:lower:]' '[:upper:]')" ]; then
        bad "BRIEF_FEEDBACK_LABEL is SWEEP_LABEL, whose old mail the sweep trashes - the server will not start"
    elif [ -n "${fb_to}" ] && { ! [[ "${fb_to}" =~ ^[a-z0-9._%+=-]{1,64}@[a-z0-9-]{1,63}(\.[a-z0-9-]{1,63})+$ ]] || [ "${fb_to}" = "$(printf '%s' "${account}" | tr '[:upper:]' '[:lower:]')" ]; }; then
        bad "BRIEF_FEEDBACK_TO must be a plain address other than GMAIL_ACCOUNT, such as you+brief@gmail.com - the server will not start"
    else
        ok "BRIEF_FEEDBACK_LABEL set: your replies to the daily brief are filed under it; make that label in Gmail if you have not"
        if [ -z "${sweep_label}" ]; then
            note "with no SWEEP_LABEL, the token needs gmail.modify for the filer: run -login again (README.md#the-feedback-filer)"
        fi
    fi
fi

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
