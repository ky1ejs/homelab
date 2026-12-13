#!/usr/bin/env bash
#
# test-preflight.sh: the token, app list and OAuth checks in
# scripts/preflight.sh, run against scratch .env files. Needs nothing but bash
# and coreutils:
#
#   cd fly-logs-mcp && test/test-preflight.sh

set -euo pipefail

here="$(cd "$(dirname "$0")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf -- "${work}"' EXIT

pass=0
die() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
ok()  { printf 'ok    %s\n' "$*"; pass=$((pass + 1)); }

# run ENV_CONTENT: preflight's output, colours stripped, and its exit code on
# the last line.
run() {
    printf '%s\n' "$1" > "${work}/.env"
    chmod 600 "${work}/.env"
    local out rc=0
    out="$(cd "${here}" && ENV_FILE="${work}/.env" ./scripts/preflight.sh 2>&1)" || rc=$?
    printf '%s\nexit %s\n' "${out}" "${rc}" | sed 's/\x1b\[[0-9;]*m//g'
}

has() { grep -qF -- "$2" <<< "$1" || die "$3: expected a line with '$2' in:"$'\n'"$1"; }
hasnt() { ! grep -qF -- "$2" <<< "$1" || die "$3: did not expect a line with '$2' in:"$'\n'"$1"; }

mkdir -p "${work}/ts"
# A made-up token of the right shape: not a real macaroon, which preflight
# does not read.
tok='fm2_bG9va3NsaWtlYXRva2Vu'
good="FLY_API_TOKEN=FlyV1 ${tok}
FLY_LOGS_APPS=orca-api, orca-web
OAUTH_ISSUER=https://auth.example.com
OAUTH_RESOURCE=https://fly-logs-mcp.example.ts.net/mcp
OAUTH_ALLOWED_SUBJECTS=user_01
OAUTH_ALLOWED_CLIENTS=https://claude.ai/oauth/mcp-oauth-client-metadata
APP_UID=$(id -u)
APP_GID=$(id -g)
TS_STATE_HOST_PATH=${work}/ts"
with() { printf '%s\n%s' "${good}" "$1"; }

out="$(run "${good}")"
has "${out}" "All checks passed" "good env"
has "${out}" "exit 0" "good env exit"
hasnt "${out}" "${tok}" "good env never prints the token"
ok "a good .env passes, and the token is never printed"

out="$(run "$(with "FLY_API_TOKEN=${tok}")")"
has "${out}" "ok    FLY_API_TOKEN is shaped" "without FlyV1"
out="$(run "$(with "FLY_API_TOKEN=\"FlyV1 ${tok},${tok}\"")")"
has "${out}" "ok    FLY_API_TOKEN is shaped" "two parts, quoted"
ok "a token with or without FlyV1, in quotes or in two parts, passes"

for bad_tok in "" "Bearer abc123" "fo1_c2VjcmV0" "${tok},fo1_c2VjcmV0" "${tok}," ",${tok}" "${tok},,${tok}" "hello"; do
    out="$(run "$(with "FLY_API_TOKEN=${bad_tok}")")"
    has "${out}" "FAIL  FLY_API_TOKEN" "token '${bad_tok}'"
    has "${out}" "exit 1" "token '${bad_tok}' exit"
    if [ -n "${bad_tok}" ]; then hasnt "${out}" "${bad_tok}" "token '${bad_tok}' printed"; fi
done
ok "a blank, personal, OAuth or malformed token fails, and is never printed"

for bad_apps in "" " , " "Orca-API" "orca_api" "orca-api,orca-api" "*" "-orca"; do
    out="$(run "$(with "FLY_LOGS_APPS=${bad_apps}")")"
    has "${out}" "FAIL  FLY_LOGS_APPS" "apps '${bad_apps}'"
done
ok "a blank, mistyped, repeated or wildcard app list fails"

out="$(run "$(with "OAUTH_RESOURCE=https://fly-logs-mcp.example.ts.net/")")"
has "${out}" "FAIL  OAUTH_RESOURCE" "resource without /mcp"
out="$(run "$(with "OAUTH_ALLOWED_SUBJECTS=")")"
has "${out}" "FAIL  OAUTH_ALLOWED_SUBJECTS is blank" "no subjects"
ok "a wrong connector URL or a blank allow list fails"

rmdir "${work}/ts"
out="$(run "${good}")"
has "${out}" "FAIL  funnel state: ${work}/ts does not exist" "missing state dir"
has "${out}" "All of these are repairable" "missing state dir is fixable"
ok "a missing funnel state directory fails, repairable with --fix"

printf '\n%d checks passed\n' "${pass}"
