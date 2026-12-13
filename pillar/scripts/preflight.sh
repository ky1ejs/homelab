#!/usr/bin/env bash
#
# preflight.sh - assert the NAS is ready for pillar.
#
#   ./scripts/preflight.sh          # check only, change nothing
#   ./scripts/preflight.sh --fix    # also create, chown and chmod what is wrong
#
# Or from anywhere: `homelab preflight pillar [--fix]`. `homelab deploy
# pillar` runs the check first and stops if it fails.
#
# Run it on the NAS, as root, from pillar/. Same shape as gmail-mcp's: it
# reads .env rather than hardcoding paths, so it and docker-compose.yml
# cannot disagree about where things live, and it checks each value by the
# rule the service or the agent applies at start, so a mistake shows here
# rather than as a container restarting in a loop.
#
# It never prints a secret's value: only whether it is set and has the
# right shape.
#
# Exit codes: 0 all good, 1 problems remain, 2 could not run the checks.

set -euo pipefail

ENV_FILE="${ENV_FILE:-./.env}"
FIX=0
[ "${1:-}" = "--fix" ] && FIX=1 || true   # `|| true` is load-bearing under set -e

fail=0
warn=0
fixable=0

ok()    { printf '  \033[32mok\033[0m    %s\n' "$*"; }
bad()   { printf '  \033[31mFAIL\033[0m  %s\n' "$*"; fail=$((fail + 1)); }
bad_fix() { bad "$*"; fixable=$((fixable + 1)); }
note()  { printf '  \033[33mwarn\033[0m  %s\n' "$*"; warn=$((warn + 1)); }
did()   { printf '  \033[36mfixed\033[0m %s\n' "$*"; }
head_() { printf '\n\033[1m%s\033[0m\n' "$*"; }

# The image's user, nonroot. Fixed by the image, not by .env: distroless's
# nonroot is 65532 everywhere.
SVC_UID=65532
SVC_GID=65532

# Same test as gmail-mcp's and daily-brief's preflight.sh.
placeholder_address() {
    local domain
    domain="$(printf '%s' "${1##*@}" | tr '[:upper:]' '[:lower:]')"
    domain="${domain%.}"
    domain="${domain%>}"
    case ".${domain}" in
        *.example | *.example.com | *.example.net | *.example.org | *.test | *.invalid | *.localhost) return 0 ;;
    esac
    return 1
}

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

HOME_="$(env_get PILLAR_HOME)"
STACK="$(env_get STACK_HOST_PATH)"
while [ "${HOME_}" != "/" ] && [ "${HOME_%/}" != "${HOME_}" ]; do HOME_="${HOME_%/}"; done
while [ "${STACK}" != "/" ] && [ "${STACK%/}" != "${STACK}" ]; do STACK="${STACK%/}"; done

if [ -z "${HOME_}" ] || [ "${HOME_#/}" = "${HOME_}" ]; then
    bad "PILLAR_HOME must be an absolute path in .env"
    printf '\nCannot check directories without it.\n'
    exit 2
fi

# The agent mounts STACK_HOST_PATH at the same path and runs compose there,
# so it must be this folder, or the agent recreates the service from
# another copy of the files.
here="$(pwd -P)"
if [ -z "${STACK}" ]; then
    bad "STACK_HOST_PATH is blank: set it to ${here}"
elif [ ! -d "${STACK}" ] || [ "$(cd -- "${STACK}" && pwd -P)" != "${here}" ]; then
    bad "STACK_HOST_PATH is ${STACK}, but this folder is ${here} - set it to ${here}"
else
    ok "STACK_HOST_PATH is this folder"
fi

# PILLAR_HOME must not overlap the checkout: the agent mounts this folder of
# the checkout, and the service must not see the checkout's .env.
case "${HOME_}/" in
    "${here}/"* | "${STACK:-${here}}/"*) bad "PILLAR_HOME is inside this folder - put it outside the checkout" ;;
esac

# ---------------------------------------------------------------------------

head_ "Sign-in"

trim() { local v="$1"; v="${v#"${v%%[![:space:]]*}"}"; printf '%s' "${v%"${v##*[![:space:]]}"}"; }

cid="$(trim "$(env_get PILLAR_GOOGLE_CLIENT_ID)")"
csecret="$(trim "$(env_get PILLAR_GOOGLE_CLIENT_SECRET)")"
tkey="$(trim "$(env_get PILLAR_TOKEN_KEY)")"
set_count=0
for v in "${cid}" "${csecret}" "${tkey}"; do [ -n "${v}" ] && set_count=$((set_count + 1)); done
case "${set_count}" in
    0) note "PILLAR_GOOGLE_CLIENT_ID, _SECRET and PILLAR_TOKEN_KEY are all blank: sign-in is off until you set them" ;;
    3) ok "the Google client and token key are set" ;;
    *) bad "PILLAR_GOOGLE_CLIENT_ID, PILLAR_GOOGLE_CLIENT_SECRET and PILLAR_TOKEN_KEY are a set: $set_count of 3 set - the service will not start" ;;
esac
if [ -n "${tkey}" ]; then
    # 32 bytes as base64 (44 characters with padding, 43 without) or hex.
    if [[ "${tkey}" =~ ^[0-9a-fA-F]{64}$ ]] \
        || { [[ "${tkey}" =~ ^[A-Za-z0-9+/_-]{43}=?$ ]] && [ "$(printf '%s' "${tkey}" | tr '_-' '/+' | base64 -d 2>/dev/null | wc -c)" -eq 32 ]; }; then
        ok "PILLAR_TOKEN_KEY is 32 bytes"
    else
        bad "PILLAR_TOKEN_KEY must be 32 bytes as base64 or 64 hex digits (openssl rand -base64 32) - the service will not start"
    fi
fi

account="$(trim "$(env_get PILLAR_GOOGLE_ACCOUNT)")"
if [ -z "${account}" ]; then
    bad "PILLAR_GOOGLE_ACCOUNT is blank: set it to your address, or any verified Google account could sign in"
elif [[ "${account}" != *@* ]]; then
    bad "PILLAR_GOOGLE_ACCOUNT must be an email address - the service will not start"
elif placeholder_address "${account}"; then
    bad "PILLAR_GOOGLE_ACCOUNT is still the placeholder ${account}: set it to your address"
else
    ok "PILLAR_GOOGLE_ACCOUNT set"
fi

# ---------------------------------------------------------------------------

head_ "Pushes and reports"

kfile="$(trim "$(env_get PILLAR_APNS_KEY_FILE)")"
kid="$(trim "$(env_get PILLAR_APNS_KEY_ID)")"
team="$(trim "$(env_get PILLAR_APNS_TEAM_ID)")"
set_count=0
for v in "${kfile}" "${kid}" "${team}"; do [ -n "${v}" ] && set_count=$((set_count + 1)); done
# Whether the service's user can read a file: its owner with the owner's read
# bit, or anyone with the read bit for others. (Group membership is not
# checked: nothing here gives the service a group.)
readable_by_service() {
    local uid mode
    uid="$(stat -c '%u' -- "$1")"
    mode=$((8#$(stat -c '%a' -- "$1")))
    if [ "${uid}" = "${SVC_UID}" ]; then
        (( mode & 8#400 ))
    else
        (( mode & 8#004 ))
    fi
}

# Whether a file holds what the service's apns.ParseKey accepts: one PEM
# block of type PRIVATE KEY, PKCS#8, on curve P-256. It reads the file but
# never prints any of it, and returns a reason rather than the contents.
# ParseKey's pem.Decode takes the first block, so the first BEGIN line must
# be PRIVATE KEY's.
#
# PKCS#8 for P-256 is a DER SEQUENCE that opens with its length, then
# version 0 (02 01 00) and the algorithm, id-ecPublicKey with prime256v1
# (30 13 06 07 2a8648ce3d0201 06 08 2a8648ce3d030107), then the private
# key's OCTET STRING tag (04). The .p8 Apple issues, 150 bytes with its
# curve and public point, and openssl's, 138 bytes, use the long length
# form, 30 81 LL. A key with no public point, 67 bytes, uses the short one,
# 30 LL. Either way the header and the 25 bytes after it fall on 3-byte
# boundaries in base64: four characters that carry LL, then a fixed 32.
# That lets the check read the algorithm and the length with bash alone:
# no openssl, which the NAS is not known to have, and no od. It does not
# check the private number inside, which only the service can.
b64_index() {  # CHAR: its value in base64, 0 to 63
    local a='ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/' i
    i="${a%%"$1"*}"
    printf '%s' "${#i}"
}
apns_key_problem() {
    local file="$1" size line inside=0 begun=0 ended=0 body="" c1 c2 want len
    size="$(stat -c '%s' -- "${file}")"
    if [ "${size}" -eq 0 ]; then
        printf 'is empty (0 bytes): copy the .p8 again'; return 0
    fi
    if [ "${size}" -gt 16384 ]; then
        printf 'is %s bytes, over 16 KiB: a .p8 is about 250' "${size}"; return 0
    fi
    while IFS= read -r line || [ -n "${line}" ]; do
        line="${line%$'\r'}"
        line="${line%"${line##*[![:space:]]}"}"
        if [ "${inside}" = 1 ]; then
            if [[ "${line}" == -----END* ]]; then
                [ "${line}" = "-----END PRIVATE KEY-----" ] && ended=1
                break
            fi
            body+="${line//[[:space:]]/}"
        elif [[ "${line}" == -----BEGIN* ]]; then
            [ "${line}" = "-----BEGIN PRIVATE KEY-----" ] || break
            begun=1; inside=1
        fi
    done < "${file}"
    if [ "${begun}" = 0 ]; then
        printf 'is not a PEM PRIVATE KEY block: its first BEGIN line is not BEGIN PRIVATE KEY'; return 0
    fi
    if [ "${ended}" = 0 ]; then
        printf 'has no END PRIVATE KEY line: it may be cut short'; return 0
    fi
    if ! [[ "${body}" =~ ^[A-Za-z0-9+/]+=*$ ]] \
        || ! len="$(printf '%s' "${body}" | base64 -d 2>/dev/null | wc -c)"; then
        printf 'is not valid base64 between its BEGIN and END lines'; return 0
    fi
    len="${len//[[:space:]]/}"
    # Long form: 30 81 LL 02 | 01 00 30 ... 07 04.  "MIG" holds 30 81 and
    # LL's top two bits (10, so LL is 128 to 191); the fourth character
    # holds LL's low six.
    if [ "${body:0:3}" = "MIG" ] && [ "${body:4:32}" = "AgEAMBMGByqGSM49AgEGCCqGSM49AwEH" ]; then
        want=$((3 + 128 + $(b64_index "${body:3:1}")))
    # Short form: 30 LL 02 | 01 00 30 ... 07 04.  "M" holds 30's top six
    # bits, then LL's top four, its low four, and 02.
    elif [ "${body:0:1}" = "M" ] && [ "${body:3:1}" = "C" ] \
        && [ "${body:4:32}" = "AQAwEwYHKoZIzj0CAQYIKoZIzj0DAQcE" ]; then
        c1="$(b64_index "${body:1:1}")"
        c2="$(b64_index "${body:2:1}")"
        if [ "${c1}" -gt 7 ] || [ $((c2 % 4)) -ne 0 ]; then
            printf 'is not a PKCS#8 key on P-256, which a .p8 from Apple is'; return 0
        fi
        want=$((2 + c1 * 16 + c2 / 4))
    else
        printf 'is not a PKCS#8 key on P-256, which a .p8 from Apple is'; return 0
    fi
    if [ "${len}" -ne "${want}" ]; then
        printf 'is cut short or has extra bytes: its key is %s bytes, its header says %s' "${len}" "${want}"
        return 0
    fi
    return 1
}

case "${set_count}" in
    0) ok "APNs is off (no key yet)" ;;
    3)
        if ! [[ "${kid}" =~ ^[A-Z0-9]{10}$ && "${team}" =~ ^[A-Z0-9]{10}$ ]]; then
            bad "PILLAR_APNS_KEY_ID and PILLAR_APNS_TEAM_ID must each be ten capital letters or digits - the service will not start"
        fi
        case "${kfile}" in
            /apns/*) host_key="${HOME_}/apns/${kfile#/apns/}"
                if [ -L "${host_key}" ] || [ ! -f "${host_key}" ]; then
                    bad "PILLAR_APNS_KEY_FILE: ${host_key} is not a file - put the .p8 there"
                else
                    key_ok=1
                    if ! readable_by_service "${host_key}"; then
                        if [ "${FIX}" = "1" ]; then
                            chown "${SVC_UID}:${SVC_GID}" "${host_key}"; chmod 400 "${host_key}"
                            did "${host_key} -> ${SVC_UID}:${SVC_GID} 0400"
                        else
                            bad_fix "${host_key} is not readable by the service (${SVC_UID})  (--fix)"
                            key_ok=0
                        fi
                    fi
                    # Root reads any file. Only a run as another user lands here.
                    if [ ! -r "${host_key}" ]; then
                        bad "${host_key} cannot be read by this check: run preflight as root"
                        key_ok=0
                    elif why="$(apns_key_problem "${host_key}")"; then
                        bad "${host_key} ${why} - the service will not start (README.md#pushes)"
                        key_ok=0
                    fi
                    if [ "${key_ok}" = 1 ]; then ok "the APNs key is in place and is a P-256 private key"; fi
                fi ;;
            *) bad "PILLAR_APNS_KEY_FILE must be under /apns/ (PILLAR_HOME/apns on the NAS), off the data volume" ;;
        esac ;;
    *) bad "PILLAR_APNS_KEY_FILE, _KEY_ID and _TEAM_ID are a set: ${set_count} of 3 set - the service will not start" ;;
esac

orca="$(trim "$(env_get PILLAR_ORCA_API_KEY)")"
if [ -z "${orca}" ]; then
    ok "PILLAR_ORCA_API_KEY is blank: reports are stored and none is sent"
elif [[ "${orca}" =~ ^orca_[A-Za-z0-9_-]{43}$ ]]; then
    ok "PILLAR_ORCA_API_KEY set"
else
    bad "PILLAR_ORCA_API_KEY must be orca_ and 43 characters - the service will not start"
fi

level="$(trim "$(env_get PILLAR_LOG_LEVEL)")"
case "${level}" in
    ''|debug|info|warn|error) ;;
    *) bad "PILLAR_LOG_LEVEL must be debug, info, warn or error - the service will not start" ;;
esac

# ---------------------------------------------------------------------------

head_ "Tailnet"

if [ -z "$(trim "$(env_get TS_AUTHKEY)")" ]; then
    bad "TS_AUTHKEY is blank: a tagged key for tag:pillar (README.md#the-tailnet-address)"
else
    ok "TS_AUTHKEY set"
fi
extra="$(env_get TS_EXTRA_ARGS)"
if [ -n "${extra}" ] && [[ "${extra}" != *"tag:pillar"* ]]; then
    note "TS_EXTRA_ARGS does not advertise tag:pillar, so the policy's grants for that tag do not apply to this node"
fi

# ---------------------------------------------------------------------------

head_ "Deploy agent"

if [ -z "$(trim "$(env_get PILLAR_DEPLOY_GH_TOKEN)")" ]; then
    bad "PILLAR_DEPLOY_GH_TOKEN is blank: gh will not verify without a token (README.md#the-github-token)"
else
    ok "PILLAR_DEPLOY_GH_TOKEN set"
fi
deployments_token="$(trim "$(env_get PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN)")"
if [ -z "${deployments_token}" ]; then
    ok "PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN blank: deploys are not recorded on GitHub (optional, README.md#deploys-on-github)"
elif [ "${deployments_token}" = "$(trim "$(env_get PILLAR_DEPLOY_GH_TOKEN)")" ]; then
    bad "PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN is the same as PILLAR_DEPLOY_GH_TOKEN: make it a token of its own - the agent will not start"
else
    ok "PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN set: deploys are recorded on GitHub"
fi
for key in PILLAR_DEPLOY_MAIL_FROM PILLAR_DEPLOY_MAIL_TO; do
    v="$(trim "$(env_get "${key}")")"
    addr="${v##*<}"; addr="${addr%>}"
    if [ -z "${v}" ]; then
        bad "${key} is blank - the agent will not start"
    elif [[ "${addr}" != *@* ]]; then
        bad "${key} must be an email address - the agent will not start"
    elif placeholder_address "${addr}"; then
        bad "${key} is still the placeholder ${addr}: the mailer refuses it"
    else
        ok "${key} set"
    fi
done
duration_in() {  # value min_s max_s: a Go duration of whole s, m or h units
    local v="$1" total=0 n u
    [[ "${v}" =~ ^([0-9]+[smh])+$ ]] || return 1
    while [[ "${v}" =~ ^([0-9]+)([smh])(.*)$ ]]; do
        n="$((10#${BASH_REMATCH[1]}))"; u="${BASH_REMATCH[2]}"; v="${BASH_REMATCH[3]}"
        case "${u}" in s) total=$((total + n)) ;; m) total=$((total + n * 60)) ;; h) total=$((total + n * 3600)) ;; esac
    done
    [ "${total}" -ge "$2" ] && [ "${total}" -le "$3" ]
}
iv="$(trim "$(env_get PILLAR_DEPLOY_INTERVAL)")"
if [ -n "${iv}" ] && ! duration_in "${iv}" 60 3600; then
    bad "PILLAR_DEPLOY_INTERVAL must be from 1m to 1h, like 5m - the agent will not start"
fi
ht="$(trim "$(env_get PILLAR_DEPLOY_HEALTH_TIMEOUT)")"
if [ -n "${ht}" ] && ! duration_in "${ht}" 10 600; then
    bad "PILLAR_DEPLOY_HEALTH_TIMEOUT must be from 10s to 10m, like 90s - the agent will not start"
fi

# ---------------------------------------------------------------------------

head_ "Directories under ${HOME_}"

check_dir() {
    local path="$1" owner="$2" want_mode="$3" label="$4" mode now

    if [ -L "${path}" ]; then
        bad "${label}: ${path} is a symlink - make it a real folder"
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
    now="$(stat -c '%u:%g' "${path}")"
    if [ "${now}" = "${owner}" ]; then
        ok "${label}: owned ${owner}"
    elif [ "${FIX}" = "1" ]; then
        chown -R "${owner}" "${path}"
        did "${label}: ${now} -> ${owner}"
    else
        bad_fix "${label}: owned ${now}, want ${owner}  (--fix)"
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

if [ ! -d "${HOME_}" ] && [ "${FIX}" = "1" ]; then
    mkdir -p "${HOME_}"
    chmod 755 "${HOME_}"
    did "created ${HOME_}"
fi
check_dir "${HOME_}/data"      "${SVC_UID}:${SVC_GID}" "700" "data"
check_dir "${HOME_}/apns"      "${SVC_UID}:${SVC_GID}" "700" "apns"
check_dir "${HOME_}/tailscale" "0:0"                   ""    "tailscale state"
check_dir "${HOME_}/deploy"    "0:0"                   "700" "deploy state"

# ---------------------------------------------------------------------------

head_ "VIP list"

vip="${HOME_}/data/vip.md"
if [ -L "${vip}" ]; then
    bad "${vip} is a symlink - the service treats it as an empty list"
elif [ ! -e "${vip}" ]; then
    if [ "${FIX}" = "1" ] && [ -d "${HOME_}/data" ]; then
        cat >"${vip}" <<'EOF'
# VIP list

Pillar alerts you, time-sensitive, for mail from anyone listed here. One
sender per list item: an address, or @domain for a whole domain and its
subdomains. Other lines are notes. The service rereads this file when it
changes; no restart.

<!-- - someone@example.com -->
<!-- - @example.com -->
EOF
        chown "${SVC_UID}:${SVC_GID}" "${vip}"
        chmod 644 "${vip}"
        did "made an empty ${vip} (README.md#the-vip-list)"
    else
        note "no ${vip} yet: an empty list until you make one  (--fix makes an empty one)"
    fi
elif [ ! -f "${vip}" ]; then
    bad "${vip} is not a plain file - the service treats it as an empty list"
elif [ "$(stat -c %s -- "${vip}")" -gt 65536 ]; then
    bad "${vip} is over 64 KiB - the service treats it as an empty list"
else
    item_re='^[[:space:]]*[-*+] '
    sender_re="${item_re}"'[[:space:]]*(@[a-z0-9-]+(\.[a-z0-9-]+)+|[^[:space:]@]+@[a-z0-9-]+(\.[a-z0-9-]+)+)[[:space:]]*$'
    items="$(grep -ciE -- "${sender_re}" "${vip}" || true)"
    all="$(grep -cE -- "${item_re}" "${vip}" || true)"
    if [ "${all}" -gt "${items}" ]; then
        note "vip.md has $((all - items)) list item(s) that are not an address or an @domain"
    fi
    ok "the VIP list has ${items} sender(s)"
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
