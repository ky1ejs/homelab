#!/usr/bin/env bash
#
# preflight.sh - assert the NAS is ready for agent-runs.
#
#   ./scripts/preflight.sh          # check only, change nothing
#   ./scripts/preflight.sh --fix    # also create, chown and chmod what is wrong
#
# Or from anywhere: `homelab preflight agent-runs [--fix]`. `homelab deploy
# agent-runs` runs the check first and stops if it fails.
#
# Run it on the NAS, as root, from agent-runs/. Same shape as
# gmail-mcp/scripts/preflight.sh: it reads .env rather than sourcing it, and
# never prints a key. It checks the settings' shapes only; whether the token
# can read the bucket and whether the identity opens the archives, the
# container finds out and `homelab logs agent-runs` says.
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

# One key out of .env, parsed rather than sourced, as gmail-mcp's does.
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

# The same rules as newS3Store in s3.go.
endpoint="$(env_get AGENT_RUNS_ENDPOINT)"
endpoint="${endpoint%/}"
if [[ "${endpoint}" =~ ^https://[A-Za-z0-9.-]+$ ]]; then
    ok "AGENT_RUNS_ENDPOINT is https://<host>"
else
    bad "AGENT_RUNS_ENDPOINT must be https://<account id>.r2.cloudflarestorage.com and nothing more - the container will not start"
fi

bucket="$(env_get AGENT_RUNS_BUCKET)"
if [[ "${bucket}" =~ ^[a-z0-9][a-z0-9.-]{1,62}$ ]]; then
    ok "AGENT_RUNS_BUCKET set"
else
    bad "AGENT_RUNS_BUCKET must be the bucket's name - the container will not start"
fi

if [ -n "$(env_get AGENT_RUNS_ACCESS_KEY_ID)" ] && [ -n "$(env_get AGENT_RUNS_SECRET_ACCESS_KEY)" ]; then
    ok "the bucket token is set (README.md#the-bucket: Object Read only)"
else
    bad "AGENT_RUNS_ACCESS_KEY_ID and AGENT_RUNS_SECRET_ACCESS_KEY must both be set - the container will not start"
fi

recipient="$(env_get AGENT_RUNS_RECIPIENT)"
if [ -z "${recipient}" ]; then
    note "AGENT_RUNS_RECIPIENT is blank: the loop does not need it, but backfill does"
elif [[ "${recipient}" =~ ^age1[a-z0-9]{58}$ ]]; then
    ok "AGENT_RUNS_RECIPIENT is an age public key"
else
    bad "AGENT_RUNS_RECIPIENT must be the identity's public key, age1... - backfill will refuse it"
fi

interval="$(env_get AGENT_RUNS_INTERVAL)"
# A Go duration. Whether it is a minute or more, the program checks.
if [ -z "${interval}" ] || [[ "${interval}" =~ ^([0-9]+(\.[0-9]+)?(h|m|s))+$ ]]; then
    ok "AGENT_RUNS_INTERVAL is ${interval:-1h}"
else
    bad "AGENT_RUNS_INTERVAL must be a duration such as 1h or 30m - the container will not start"
fi

# The same defaults docker-compose.yml uses.
APP_UID="$(env_get APP_UID)"; APP_UID="${APP_UID:-1002}"
APP_GID="$(env_get APP_GID)"; APP_GID="${APP_GID:-100}"
DATA="$(env_get DATA_HOST_PATH)"
DATA="${DATA%/}"
IDENTITY="$(env_get IDENTITY_HOST_PATH)"

if [ -z "${DATA}" ] || [ -z "${IDENTITY}" ]; then
    bad "DATA_HOST_PATH and IDENTITY_HOST_PATH must both be set in .env"
    printf '\nCannot check the data folder and the identity without them.\n'
    exit 2
fi

# ---------------------------------------------------------------------------

head_ "Data folder (owner ${APP_UID}:${APP_GID})"

if [ -L "${DATA}" ]; then
    bad "DATA_HOST_PATH: ${DATA} is a symlink - point it at the folder itself"
elif [ ! -d "${DATA}" ] && [ "${FIX}" != "1" ]; then
    bad_fix "DATA_HOST_PATH: ${DATA} does not exist  (--fix creates it)"
else
    if [ ! -d "${DATA}" ]; then
        mkdir -p "${DATA}"
        did "created ${DATA}"
    fi
    uid="$(stat -c '%u' "${DATA}")"
    gid="$(stat -c '%g' "${DATA}")"
    if [ "${uid}:${gid}" = "${APP_UID}:${APP_GID}" ]; then
        ok "owned ${APP_UID}:${APP_GID}"
    elif [ "${FIX}" = "1" ]; then
        chown -R "${APP_UID}:${APP_GID}" "${DATA}"
        did "${uid}:${gid} -> ${APP_UID}:${APP_GID}"
    else
        bad_fix "owned ${uid}:${gid}, want ${APP_UID}:${APP_GID}  (--fix)"
    fi
    # 0750: the group may read tables/ (no transcript text); raw/ is 0700
    # and every archive in it is encrypted.
    mode="$(stat -c '%a' "${DATA}")"
    if [ "${mode}" = "750" ] || [ "${mode}" = "700" ]; then
        ok "mode 0${mode}"
    elif [ "${FIX}" = "1" ]; then
        chmod 750 "${DATA}"
        did "0${mode} -> 0750"
    else
        bad_fix "mode 0${mode}, want 0750  (--fix)"
    fi
    case "${DATA}" in
        /share/CE_*) ok "on an encrypted CE_ volume" ;;
        *) note "${DATA} is not on a CE_ volume: tables/ is plaintext, and an encrypted volume keeps it so at rest" ;;
    esac
fi

# ---------------------------------------------------------------------------

head_ "Identity"

case "${IDENTITY}/" in
    "${DATA}/"*) bad "IDENTITY_HOST_PATH is inside DATA_HOST_PATH: keep the key apart from what it opens" ;;
esac

if [ -L "${IDENTITY}" ]; then
    bad "IDENTITY_HOST_PATH: ${IDENTITY} is a symlink - point it at the file itself"
elif [ ! -f "${IDENTITY}" ]; then
    bad "IDENTITY_HOST_PATH: ${IDENTITY} does not exist - make it as README.md#the-key says"
else
    # Count the key lines without printing any of them.
    keys="$(grep -c '^AGE-SECRET-KEY-1[0-9A-Z]\{58\}$' "${IDENTITY}" || true)"
    if [ "${keys}" = "1" ]; then
        ok "holds one age identity"
    else
        bad "holds ${keys} AGE-SECRET-KEY lines, want 1"
    fi
    uid="$(stat -c '%u' "${IDENTITY}")"
    if [ "${uid}" = "${APP_UID}" ]; then
        ok "owned by ${APP_UID}"
    elif [ "${FIX}" = "1" ]; then
        chown "${APP_UID}:${APP_GID}" "${IDENTITY}"
        did "owner ${uid} -> ${APP_UID}"
    else
        bad_fix "owned by ${uid}, want ${APP_UID}  (--fix)"
    fi
    # The program refuses an identity that anyone but its owner may read (main.go).
    mode="$(stat -c '%a' "${IDENTITY}")"
    if [ "${mode}" = "400" ] || [ "${mode}" = "600" ]; then
        ok "mode 0${mode}"
    elif [ "${FIX}" = "1" ]; then
        chmod 400 "${IDENTITY}"
        did "0${mode} -> 0400"
    else
        bad_fix "mode 0${mode}, want 0400  (--fix)"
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
