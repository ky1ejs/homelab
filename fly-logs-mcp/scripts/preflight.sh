#!/usr/bin/env bash
#
# preflight.sh - assert the NAS is ready for fly-logs-mcp.
#
#   ./scripts/preflight.sh          # check only, change nothing
#   ./scripts/preflight.sh --fix    # also create, chown and chmod what is wrong
#
# Or from anywhere: `homelab preflight fly-logs-mcp [--fix]`. `homelab deploy
# fly-logs-mcp` runs the check first and stops if it fails.
#
# Run it on the NAS, as root, from fly-logs-mcp/. Same shape as
# gmail-mcp/scripts/preflight.sh, and like it, it reads .env rather than
# hardcoding paths. It checks the Fly token's shape only, and never prints
# it: the server reads the token's caveats at start and refuses one that can
# do more than read, and `homelab logs fly-logs-mcp` then says why.
#
# Exit codes: 0 all good, 1 problems remain, 2 could not run the checks.

set -euo pipefail

ENV_FILE="${ENV_FILE:-./.env}"
FIX=0
[ "${1:-}" = "--fix" ] && FIX=1 || true   # `|| true` is load-bearing under set -e

fail=0
fixable=0   # failures --fix can repair, so the summary only offers it for those

ok()    { printf '  \033[32mok\033[0m    %s\n' "$*"; }
bad()   { printf '  \033[31mFAIL\033[0m  %s\n' "$*"; fail=$((fail + 1)); }
bad_fix() { bad "$*"; fixable=$((fixable + 1)); }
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
trim() { local v="$1"; v="${v#"${v%%[![:space:]]*}"}"; printf '%s' "${v%"${v##*[![:space:]]}"}"; }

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

# The same parts rule as parseFlyToken in token.go: an optional FlyV1, then
# comma-separated fm1r_, fm1a_ or fm2_ parts. Whether the token is read-only
# is in its caveats, which only the server reads.
token="$(trim "$(env_get FLY_API_TOKEN)")"
token="$(trim "${token#FlyV1 }")"
part_re='^(fm1r|fm1a|fm2)_[A-Za-z0-9+/]+={0,2}$'
token_ok=1
if [ -z "${token}" ]; then
    bad "FLY_API_TOKEN is blank: make one with \`fly tokens create readonly <org>\` (README.md#the-fly-token)"
    token_ok=0
elif [[ "${token}" == Bearer\ * ]]; then
    bad "FLY_API_TOKEN is a personal access token, which can do anything your account can - the server will not start; make one with \`fly tokens create readonly <org>\`"
    token_ok=0
else
    # An empty part (a comma at either end, or two together) is refused
    # too; read would drop a trailing one silently.
    case "${token}" in ,* | *, | *,,*) token_ok=0 ;; esac
    IFS=',' read -r -a parts <<<"${token}"
    for part in "${parts[@]}"; do
        [[ "${part}" =~ ${part_re} ]] || token_ok=0
    done
    if [ "${token_ok}" = "1" ]; then
        ok "FLY_API_TOKEN is shaped like a Fly macaroon token; the server checks it is read-only when it starts"
    else
        bad "FLY_API_TOKEN is not a Fly macaroon token (FlyV1 fm2_...) - the server will not start; make one with \`fly tokens create readonly <org>\`"
    fi
fi
unset token parts

# The same rules as loadConfig in main.go.
apps="$(env_get FLY_LOGS_APPS)"
apps_ok=1
seen=","
count=0
IFS=',' read -r -a app_list <<<"${apps}"
for a in "${app_list[@]}"; do
    a="$(trim "${a}")"
    [ -z "${a}" ] && continue
    count=$((count + 1))
    if ! [[ "${a}" =~ ^[a-z0-9][a-z0-9-]{0,62}$ ]]; then
        bad "FLY_LOGS_APPS: ${a} is not a Fly app name (lower-case letters, digits and hyphens) - the server will not start"
        apps_ok=0
    elif [[ "${seen}" == *",${a},"* ]]; then
        bad "FLY_LOGS_APPS names ${a} twice - the server will not start"
        apps_ok=0
    fi
    seen="${seen}${a},"
done
if [ "${count}" -eq 0 ]; then
    bad "FLY_LOGS_APPS is blank: name the apps whose logs may be read, such as orca-api - the server will not start"
elif [ "${count}" -gt 50 ]; then
    bad "FLY_LOGS_APPS names ${count} apps, more than 50 - the server will not start"
elif [ "${apps_ok}" = "1" ]; then
    ok "FLY_LOGS_APPS names ${count} app(s)"
fi

for key in OAUTH_ISSUER OAUTH_ALLOWED_SUBJECTS OAUTH_ALLOWED_CLIENTS; do
    if [ -z "$(trim "$(env_get "${key}")" | tr -d ', ')" ]; then
        bad "${key} is blank - the server will not start (README.md#how-this-authenticates)"
    else
        ok "${key} set"
    fi
done
resource="$(trim "$(env_get OAUTH_RESOURCE)")"
if [[ "${resource}" =~ ^https://[^/]+/mcp$ ]]; then
    ok "OAUTH_RESOURCE is a connector URL"
else
    bad "OAUTH_RESOURCE must be the connector URL exactly, https://<TS_HOSTNAME>.<tailnet>.ts.net/mcp - the server will not start"
fi

# The same defaults docker-compose.yml uses.
APP_UID="$(env_get APP_UID)"; APP_UID="${APP_UID:-1002}"
APP_GID="$(env_get APP_GID)"; APP_GID="${APP_GID:-100}"
TS_STATE="$(env_get TS_STATE_HOST_PATH)"

if [ -z "${TS_STATE}" ]; then
    bad "TS_STATE_HOST_PATH must be set in .env"
    printf '\nCannot check directories without it.\n'
    exit 2
fi

# ---------------------------------------------------------------------------

head_ "Directories (owner ${APP_UID}:${APP_GID})"

if [ ! -d "${TS_STATE}" ]; then
    if [ "${FIX}" = "1" ]; then
        mkdir -p "${TS_STATE}"
        chown "${APP_UID}:${APP_GID}" "${TS_STATE}"
        did "created ${TS_STATE}"
    else
        bad_fix "funnel state: ${TS_STATE} does not exist  (--fix creates it)"
    fi
fi
if [ -d "${TS_STATE}" ]; then
    uid="$(stat -c '%u' "${TS_STATE}")"
    gid="$(stat -c '%g' "${TS_STATE}")"
    if [ "${uid}:${gid}" = "${APP_UID}:${APP_GID}" ]; then
        ok "funnel state: owned ${APP_UID}:${APP_GID}"
    elif [ "${FIX}" = "1" ]; then
        chown -R "${APP_UID}:${APP_GID}" "${TS_STATE}"
        did "funnel state: ${uid}:${gid} -> ${APP_UID}:${APP_GID}"
    else
        bad_fix "funnel state: owned ${uid}:${gid}, want ${APP_UID}:${APP_GID}  (--fix)"
    fi
fi

printf '\n'
if [ "${fail}" -gt 0 ]; then
    printf '\033[31m%d problem(s)\033[0m.\n' "${fail}"
    if [ "${FIX}" != "1" ]; then
        if [ "${fixable}" -eq "${fail}" ]; then
            printf 'All of these are repairable: re-run with --fix\n'
        elif [ "${fixable}" -gt 0 ]; then
            printf 'The ones marked --fix are repairable: re-run with --fix\n'
        fi
    fi
    exit 1
fi
printf '\033[32mAll checks passed\033[0m.\n'
exit 0
