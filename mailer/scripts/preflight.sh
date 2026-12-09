#!/usr/bin/env bash
#
# preflight.sh - assert the NAS is ready for mailer.
#
#   ./scripts/preflight.sh          # check only, change nothing
#   ./scripts/preflight.sh --fix    # also create, chown and chmod what is wrong
#
# Or from anywhere: `homelab preflight mailer [--fix]`. `homelab deploy
# mailer` runs the check first and stops if it fails.
#
# Run it on the NAS, as root, from mailer/, before `login`: the container
# runs as APP_UID:APP_GID, and a state directory that belongs to root fails
# `login` only at the very end, after Google issued the grant.
#
# Same shape as daily-brief/scripts/preflight.sh, and like it, it reads .env
# rather than hardcoding paths, so it and docker-compose.yml cannot disagree.
#
# Exit codes: 0 all good, 1 problems remain, 2 could not run the checks.

set -euo pipefail

ENV_FILE="${ENV_FILE:-./.env}"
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

# One key out of .env, parsed rather than sourced, as the other stacks' do.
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

for key in IMAGE MAILER_ACCOUNT GMAIL_CLIENT_ID GMAIL_CLIENT_SECRET MAILER_TOKEN_KEY; do
    if [ -n "$(env_get "${key}")" ]; then
        ok "${key} set"
    else
        bad "${key} is blank in .env  (README.md#setting-up)"
    fi
done

# The same test parseKey makes, so a key the mailer will refuse is caught here.
key="$(env_get MAILER_TOKEN_KEY)"
if [ -n "${key}" ]; then
    if [[ "${key}" =~ ^[0-9a-fA-F]{64}$ ]] \
        || [ "$(printf '%s' "${key}" | base64 -d 2>/dev/null | wc -c)" = "32" ]; then
        ok "MAILER_TOKEN_KEY is 32 bytes"
    else
        bad "MAILER_TOKEN_KEY is not 32 bytes as hex or base64  (openssl rand -base64 32)"
    fi
fi

# The mailer refuses to start unless MAILER_ACCOUNT and every MAILER_ALLOW_TO
# entry is one bare address, and a placeholder is never delivered to.
account="$(trim "$(env_get MAILER_ACCOUNT)")"
if [ -z "${account}" ]; then
    :
elif ! bare_address "${account}"; then
    bad "MAILER_ACCOUNT must be one bare email address, like you@gmail.com: the mailer will not start"
elif placeholder_address "${account}"; then
    bad "MAILER_ACCOUNT is still the placeholder ${account}: set it to the Gmail account the mailer sends as"
fi

allow="$(env_get MAILER_ALLOW_TO)"
if [ -z "$(trim "${allow}")" ]; then
    note "MAILER_ALLOW_TO is blank - the mailer will only send to MAILER_ACCOUNT"
else
    # The mailer splits it on commas and spaces, as here.
    IFS=', ' read -r -a entries <<< "${allow}"
    allow_ok=1
    # ${entries[@]+...}: bash before 4.4 calls an empty array unbound.
    for entry in ${entries[@]+"${entries[@]}"}; do
        entry="$(trim "${entry}")"
        if ! bare_address "${entry}"; then
            bad "MAILER_ALLOW_TO entry '${entry}' is not one bare email address: the mailer will not start"
            allow_ok=0
        elif placeholder_address "${entry}"; then
            bad "MAILER_ALLOW_TO holds the placeholder ${entry}: no mail to it is ever delivered"
            allow_ok=0
        fi
    done
    if [ "${allow_ok}" -eq 1 ]; then
        ok "MAILER_ALLOW_TO has ${#entries[@]} address(es)"
    fi
fi

# ---------------------------------------------------------------------------

APP_UID="$(env_get APP_UID)"; APP_UID="${APP_UID:-1002}"
APP_GID="$(env_get APP_GID)"; APP_GID="${APP_GID:-100}"
STATE="$(env_get STATE_HOST_PATH)"

if [ -z "${STATE}" ]; then
    bad "STATE_HOST_PATH must be set in .env"
    printf '\nCannot check directories without it.\n'
    exit 2
fi

head_ "Directories (owner ${APP_UID}:${APP_GID})"

if [ -L "${STATE}" ]; then
    bad "state: ${STATE} is a symlink; replace it with a directory"
else
    if [ ! -d "${STATE}" ]; then
        if [ "${FIX}" = "1" ]; then
            mkdir -p "${STATE}"
            did "created ${STATE}"
        else
            bad_fix "state: ${STATE} does not exist  (--fix creates it)"
        fi
    fi
    if [ -d "${STATE}" ]; then
        owner="$(stat -c '%u:%g' "${STATE}")"
        if [ "${owner}" = "${APP_UID}:${APP_GID}" ]; then
            ok "state: owned ${APP_UID}:${APP_GID}"
        elif [ "${FIX}" = "1" ]; then
            chown -R "${APP_UID}:${APP_GID}" "${STATE}"
            did "state: ${owner} -> ${APP_UID}:${APP_GID}"
        else
            bad_fix "state: owned ${owner}, want ${APP_UID}:${APP_GID}  (--fix)"
        fi
        mode="$(stat -c '%a' "${STATE}")"
        if [ "${mode}" = "700" ]; then
            ok "state: mode 0700"
        elif [ "${FIX}" = "1" ]; then
            chmod 700 "${STATE}"
            did "state: 0${mode} -> 0700"
        else
            bad_fix "state: mode 0${mode}, want 0700  (--fix)"
        fi
        # Written by `login`, so on a fresh NAS its absence is expected.
        if [ -f "${STATE}/google-token.json" ]; then
            ok "sealed Google token present"
        else
            note "no Google token yet - run login next (README.md#setting-up)"
        fi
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
            printf 'The ones marked (--fix) are repairable: re-run with --fix\n'
        fi
    fi
    exit 1
fi
printf '\033[32mAll checks passed\033[0m (%d warning(s)).\n' "${warn}"
exit 0
