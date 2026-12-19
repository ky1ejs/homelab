#!/usr/bin/env bash
#
# test-preflight.sh: the checks in scripts/preflight.sh, run against scratch
# .env files and folders. Needs nothing but bash and coreutils:
#
#   cd agent-runs && test/test-preflight.sh
#
# Folders are owned by whoever runs the test, so APP_UID and APP_GID are set
# to that user and --fix never needs root.

set -euo pipefail

here="$(cd "$(dirname "$0")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf -- "${work}"' EXIT

pass=0
die() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
ok()  { printf 'ok    %s\n' "$*"; pass=$((pass + 1)); }

# run ENV_CONTENT [ARGS]: preflight's output, colours stripped, then its exit
# code on the last line.
run() {
    printf '%s\n' "$1" > "${work}/.env"
    chmod 600 "${work}/.env"
    shift
    local code=0
    ( cd "${here}" && ENV_FILE="${work}/.env" ./scripts/preflight.sh "$@" 2>&1 ) > "${work}/out" || code=$?
    sed 's/\x1b\[[0-9;]*m//g' "${work}/out"
    printf 'exit %s\n' "${code}"
}

has() { grep -qF -- "$2" <<< "$1" || die "$3: expected a line with '$2' in:"$'\n'"$1"; }
hasnt() { ! grep -qF -- "$2" <<< "$1" || die "$3: did not expect a line with '$2' in:"$'\n'"$1"; }

key="AGE-SECRET-KEY-1QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ"
printf '# test\n%s\n' "${key}" > "${work}/identity"
chmod 400 "${work}/identity"
recipient="age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"

good="APP_UID=$(id -u)
APP_GID=$(id -g)
DATA_HOST_PATH=${work}/data
IDENTITY_HOST_PATH=${work}/identity
AGENT_RUNS_ENDPOINT=https://0123abcd.r2.cloudflarestorage.com
AGENT_RUNS_BUCKET=agent-runs-test
AGENT_RUNS_ACCESS_KEY_ID=id
AGENT_RUNS_SECRET_ACCESS_KEY=secret
AGENT_RUNS_RECIPIENT=${recipient}"

out="$(run "${good}")"
has "${out}" "FAIL  DATA_HOST_PATH: ${work}/data does not exist  (--fix creates it)" "missing data folder"
has "${out}" "exit 1" "missing data folder"
out="$(run "${good}" --fix)"
has "${out}" "fixed created ${work}/data" "--fix"
[ "$(stat -c '%a' "${work}/data")" = 750 ] || die "--fix left the data folder $(stat -c '%a' "${work}/data")"
has "${out}" "exit 0" "--fix"
ok "--fix creates the data folder 0750"

out="$(run "${good}")"
has "${out}" "ok    holds one age identity" "good identity"
has "${out}" "warn  ${work}/data is not on a CE_ volume" "not CE_"
has "${out}" "exit 0" "good settings"
hasnt "${out}" "${key}" "the key is never printed"
hasnt "${out}" "secret" "the secret is never printed"
ok "good settings pass, and neither the key nor the secret is printed"

chmod 644 "${work}/identity"
out="$(run "${good}")"
has "${out}" "FAIL  mode 0644, want 0400  (--fix)" "readable identity"
out="$(run "${good}" --fix)"
[ "$(stat -c '%a' "${work}/identity")" = 400 ] || die "--fix left the identity $(stat -c '%a' "${work}/identity")"
ok "an identity others can read fails, and --fix makes it 0400"

printf '%s\n%s\n' "${key}" "${key}" > "${work}/two"
chmod 400 "${work}/two"
out="$(run "${good}"$'\n'"IDENTITY_HOST_PATH=${work}/two")"
has "${out}" "FAIL  holds 2 AGE-SECRET-KEY lines, want 1" "two keys"
out="$(run "${good}"$'\n'"IDENTITY_HOST_PATH=${work}/data/identity")"
has "${out}" "FAIL  IDENTITY_HOST_PATH is inside DATA_HOST_PATH" "identity in data"
ln -s "${work}/identity" "${work}/link"
out="$(run "${good}"$'\n'"IDENTITY_HOST_PATH=${work}/link")"
has "${out}" "FAIL  IDENTITY_HOST_PATH: ${work}/link is a symlink" "linked identity"
ok "two keys, a key inside the data folder and a linked key fail"

out="$(run "${good}"$'\n''AGENT_RUNS_ENDPOINT=http://x.example')"
has "${out}" "FAIL  AGENT_RUNS_ENDPOINT must be" "http endpoint"
out="$(run "${good}"$'\n''AGENT_RUNS_ENDPOINT=https://x.example/bucket')"
has "${out}" "FAIL  AGENT_RUNS_ENDPOINT must be" "endpoint with a path"
out="$(run "${good}"$'\n''AGENT_RUNS_ENDPOINT=https://x.example/')"
has "${out}" "ok    AGENT_RUNS_ENDPOINT is https://<host>" "trailing slash"
out="$(run "${good}"$'\n''AGENT_RUNS_BUCKET=Bad/Bucket')"
has "${out}" "FAIL  AGENT_RUNS_BUCKET must be" "bad bucket"
out="$(run "${good}"$'\n''AGENT_RUNS_SECRET_ACCESS_KEY=')"
has "${out}" "FAIL  AGENT_RUNS_ACCESS_KEY_ID and AGENT_RUNS_SECRET_ACCESS_KEY must both be set" "no secret"
ok "the endpoint, bucket and token are checked"

out="$(run "${good}"$'\n''AGENT_RUNS_RECIPIENT=')"
has "${out}" "warn  AGENT_RUNS_RECIPIENT is blank" "blank recipient"
has "${out}" "exit 0" "blank recipient"
out="$(run "${good}"$'\n''AGENT_RUNS_RECIPIENT=age1short')"
has "${out}" "FAIL  AGENT_RUNS_RECIPIENT must be" "bad recipient"
ok "a blank recipient warns and a malformed one fails"

out="$(run "${good}"$'\n''AGENT_RUNS_INTERVAL=90m')"
has "${out}" "ok    AGENT_RUNS_INTERVAL is 90m" "90m"
out="$(run "${good}"$'\n''AGENT_RUNS_INTERVAL=hourly')"
has "${out}" "FAIL  AGENT_RUNS_INTERVAL must be" "bad interval"
ok "the interval is checked"

chmod 777 "${work}/data"
out="$(run "${good}")"
has "${out}" "FAIL  mode 0777, want 0750  (--fix)" "open data folder"
ok "a data folder others can open fails"

printf '\n%d passed\n' "${pass}"
