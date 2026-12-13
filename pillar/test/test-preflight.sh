#!/usr/bin/env bash
#
# test-preflight.sh: the checks in scripts/preflight.sh, run against scratch
# .env files. Needs nothing but bash and coreutils, and no root:
#
#   cd pillar && test/test-preflight.sh
#
# The folders under PILLAR_HOME are not made with the owners preflight
# wants (that needs root), so preflight always exits 1 here. Only the lines
# about each setting are checked.

set -euo pipefail

here="$(cd "$(dirname "$0")/.." && pwd -P)"
work="$(mktemp -d)"
trap 'rm -rf -- "${work}"' EXIT

pass=0
die() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
ok()  { printf 'ok    %s\n' "$*"; pass=$((pass + 1)); }

base="PILLAR_HOME=${work}/home
STACK_HOST_PATH=${here}
PILLAR_GOOGLE_ACCOUNT=k@gmail.com
TS_AUTHKEY=tskey-x
PILLAR_DEPLOY_GH_TOKEN=github_pat_x
PILLAR_DEPLOY_MAIL_FROM=Pillar deploy <k@gmail.com>
PILLAR_DEPLOY_MAIL_TO=k@gmail.com"

# A stand-in for docker, first on PATH, so the test needs no daemon. What it
# does is set by files in ${work}: docker-mode says whether the service's
# image is missing, old (no check-config label) or new; for a new one,
# docker-out and docker-rc are what `check-config` prints and exits with. A
# run records its arguments in docker-args and the PILLAR_ environment it
# was given in docker-env.
mkdir -p "${work}/bin"
printf '#!/usr/bin/env bash\nw=%q\n' "${work}" > "${work}/bin/docker"
cat >> "${work}/bin/docker" <<'STANDIN'
mode="$(cat "${w}/docker-mode")"
case "$1 $2" in
    "image inspect")
        [ "${mode}" = missing ] && { echo "Error response from daemon: No such image: $5" >&2; exit 1; }
        [ "${mode}" = down ] && { echo "Cannot connect to the Docker daemon at unix:///var/run/docker.sock." >&2; exit 1; }
        [ "$3" = --format ] && [ "$4" = '{{ json .Config.Labels }}' ] || exit 98
        case "${mode}" in
            new) echo '{"dev.kylejs.pillar.check-config":"1","org.opencontainers.image.revision":"abc"}' ;;
            old) echo '{"org.opencontainers.image.revision":"abc"}' ;;
            bare) echo null ;;
        esac
        exit 0 ;;
    "run "*)
        printf '%s\n' "$@" > "${w}/docker-args"
        env | grep '^PILLAR_' | sort > "${w}/docker-env"
        cat "${w}/docker-out"
        exit "$(cat "${w}/docker-rc")" ;;
esac
echo "stand-in docker: unexpected $*" >&2
exit 99
STANDIN
chmod +x "${work}/bin/docker"
echo missing > "${work}/docker-mode"

# run EXTRA_LINES: preflight's output for base plus the lines, colours
# stripped. A later line wins, as in compose.
run() {
    printf '%s\n%s\n' "${base}" "$1" > "${work}/.env"
    chmod 600 "${work}/.env"
    ( cd "${here}" && PATH="${work}/bin:${PATH}" ENV_FILE="${work}/.env" ./scripts/preflight.sh 2>&1 || true ) |
        sed 's/\x1b\[[0-9;]*m//g'
}

has() { grep -qF -- "$2" <<< "$1" || die "$3: expected a line with '$2' in:"$'\n'"$1"; }
hasnt() { ! grep -qF -- "$2" <<< "$1" || die "$3: did not expect a line with '$2' in:"$'\n'"$1"; }

out="$(run '')"
for line in "ok    STACK_HOST_PATH is this folder" "PILLAR_GOOGLE_ACCOUNT set" "TS_AUTHKEY set" \
    "PILLAR_DEPLOY_GH_TOKEN set" "PILLAR_DEPLOY_MAIL_FROM set" "PILLAR_DEPLOY_MAIL_TO set" \
    "warn  PILLAR_GOOGLE_CLIENT_ID, _SECRET and PILLAR_TOKEN_KEY are all blank" "APNs is off"; do
    has "${out}" "${line}" "base"
done
ok "a filled-in .env with sign-in off passes its settings"

out="$(run "STACK_HOST_PATH=${work}")"
has "${out}" "FAIL  STACK_HOST_PATH is ${work}, but this folder is ${here}" "other folder"
ok "STACK_HOST_PATH must be this folder"

out="$(run "PILLAR_HOME=${here}/data")"
has "${out}" "FAIL  PILLAR_HOME is inside this folder" "home in checkout"
ok "PILLAR_HOME must be outside the checkout"

out="$(run 'PILLAR_GOOGLE_CLIENT_ID=x')"
has "${out}" "FAIL  PILLAR_GOOGLE_CLIENT_ID, PILLAR_GOOGLE_CLIENT_SECRET and PILLAR_TOKEN_KEY are a set: 1 of 3" "partial"
ok "a partial Google set fails"

key="$(head -c 32 /dev/urandom | base64)"
out="$(run "PILLAR_GOOGLE_CLIENT_ID=x
PILLAR_GOOGLE_CLIENT_SECRET=y
PILLAR_TOKEN_KEY=${key}")"
has "${out}" "ok    the Google client and token key are set" "full set"
has "${out}" "ok    PILLAR_TOKEN_KEY is 32 bytes" "base64 key"
hexkey="$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')"
out="$(run "PILLAR_GOOGLE_CLIENT_ID=x
PILLAR_GOOGLE_CLIENT_SECRET=y
PILLAR_TOKEN_KEY=${hexkey}")"
has "${out}" "ok    PILLAR_TOKEN_KEY is 32 bytes" "hex key"
out="$(run "PILLAR_GOOGLE_CLIENT_ID=x
PILLAR_GOOGLE_CLIENT_SECRET=y
PILLAR_TOKEN_KEY=$(head -c 16 /dev/urandom | base64)")"
has "${out}" "FAIL  PILLAR_TOKEN_KEY must be 32 bytes" "short key"
hasnt "${out}" "PILLAR_TOKEN_KEY=" "the key is never printed"
ok "PILLAR_TOKEN_KEY must be 32 bytes, base64 or hex"

out="$(run 'PILLAR_GOOGLE_ACCOUNT=you@example.com')"
has "${out}" "FAIL  PILLAR_GOOGLE_ACCOUNT is still the placeholder" "placeholder"
out="$(run 'PILLAR_GOOGLE_ACCOUNT=')"
has "${out}" "FAIL  PILLAR_GOOGLE_ACCOUNT is blank" "blank"
ok "PILLAR_GOOGLE_ACCOUNT must be a real address"

out="$(run 'PILLAR_APNS_KEY_ID=ABCDE12345')"
has "${out}" "FAIL  PILLAR_APNS_KEY_FILE, _KEY_ID and _TEAM_ID are a set: 1 of 3" "partial apns"
out="$(run 'PILLAR_APNS_KEY_FILE=/data/AuthKey.p8
PILLAR_APNS_KEY_ID=ABCDE12345
PILLAR_APNS_TEAM_ID=ABCDE12345')"
has "${out}" "FAIL  PILLAR_APNS_KEY_FILE must be under /apns/" "key on the data volume"
out="$(run 'PILLAR_APNS_KEY_FILE=/apns/AuthKey.p8
PILLAR_APNS_KEY_ID=abc
PILLAR_APNS_TEAM_ID=ABCDE12345')"
has "${out}" "FAIL  PILLAR_APNS_KEY_ID and PILLAR_APNS_TEAM_ID must each be ten" "bad key id"
# The key's owner here is whoever runs the test, never 65532, so only the
# read bit for others can make it readable by the service. (The owner-65532
# cases need root to set up.)
mkdir -p "${work}/home/apns"
p8="${work}/home/apns/AuthKey_ABCDE12345.p8"
apns='PILLAR_APNS_KEY_FILE=/apns/AuthKey_ABCDE12345.p8
PILLAR_APNS_KEY_ID=ABCDE12345
PILLAR_APNS_TEAM_ID=ABCDE12345'
printf 'stand-in\n' > "${p8}"
for mode in 444 404; do
    chmod "${mode}" "${p8}"
    out="$(run "${apns}")"
    has "${out}" "ok    the APNs key is in place" "key mode ${mode}"
done
for mode in 400 440 000; do
    chmod "${mode}" "${p8}"
    out="$(run "${apns}")"
    has "${out}" "is not readable by the service (65532)" "key mode ${mode}"
done
chmod 644 "${p8}"
: > "${p8}"
out="$(run "${apns}")"
has "${out}" "FAIL  ${p8} is empty (0 bytes): copy the .p8 again" "empty key"
printf 'stand-in\n' > "${p8}"
ok "the APNs set: all or none, the key off the data volume, ten-character ids, not empty"

out="$(run 'PILLAR_ORCA_API_KEY=orca_short')"
has "${out}" "FAIL  PILLAR_ORCA_API_KEY must be orca_" "bad orca"
out="$(run "PILLAR_ORCA_API_KEY=orca_$(printf 'a%.0s' $(seq 43))")"
has "${out}" "ok    PILLAR_ORCA_API_KEY set" "good orca"
ok "PILLAR_ORCA_API_KEY must be orca_ and 43 characters"

out="$(run 'TS_AUTHKEY=')"
has "${out}" "FAIL  TS_AUTHKEY is blank" "no ts key"
out="$(run 'TS_EXTRA_ARGS=--advertise-tags=tag:gmail-mcp')"
has "${out}" "warn  TS_EXTRA_ARGS does not advertise tag:pillar" "wrong tag"
ok "the tailnet key and tag"

out="$(run 'PILLAR_DEPLOY_GH_TOKEN=')"
has "${out}" "FAIL  PILLAR_DEPLOY_GH_TOKEN is blank" "no gh token"
out="$(run 'PILLAR_DEPLOY_MAIL_TO=you@example.com')"
has "${out}" "FAIL  PILLAR_DEPLOY_MAIL_TO is still the placeholder you@example.com" "placeholder to"
out="$(run 'PILLAR_DEPLOY_MAIL_FROM=Pillar <you@example.com>')"
has "${out}" "FAIL  PILLAR_DEPLOY_MAIL_FROM is still the placeholder you@example.com" "placeholder from with a name"
ok "the agent's token and mail addresses"

has "$(run '')" "ok    PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN blank: deploys are not recorded" "deployments off"
has "$(run 'PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN=github_pat_y')" "ok    PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN set" "deployments on"
has "$(run 'PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN=github_pat_x')" "FAIL  PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN is the same as PILLAR_DEPLOY_GH_TOKEN" "deployments token reused"
ok "the deployments token is optional, and its own"

for v in 5m 1h 90s 1m30s; do
    out="$(run "PILLAR_DEPLOY_INTERVAL=${v}")"
    case "${v}" in
        90s|5m|1h|1m30s) hasnt "${out}" "PILLAR_DEPLOY_INTERVAL must" "interval ${v}" ;;
    esac
done
for v in 30s 2h 5 five; do
    out="$(run "PILLAR_DEPLOY_INTERVAL=${v}")"
    has "${out}" "FAIL  PILLAR_DEPLOY_INTERVAL must be from 1m to 1h" "interval ${v}"
done
out="$(run 'PILLAR_DEPLOY_HEALTH_TIMEOUT=5s')"
has "${out}" "FAIL  PILLAR_DEPLOY_HEALTH_TIMEOUT must be from 10s to 10m" "short timeout"
ok "the agent's interval and health timeout, in the agent's own ranges"

mkdir -p "${work}/home/data"
printf -- '- a@b.com\n- @c.co.uk\n- not an address\nprose\n' > "${work}/home/data/vip.md"
out="$(run '')"
has "${out}" "the VIP list has 2 sender(s)" "vip count"
has "${out}" "warn  vip.md has 1 list item(s) that are not" "vip junk"
ok "the VIP list is counted by the service's rule"

# The service's own check, through the stand-in docker. ${p8} and
# PILLAR_HOME/apns exist from the APNs cases above.
out="$(run "${apns}")"
has "${out}" "warn  no pillar-service:running yet, so the service's own check is skipped" "no image"
for m in old bare; do
    echo "${m}" > "${work}/docker-mode"
    out="$(run "${apns}")"
    has "${out}" "warn  pillar-service:running predates check-config" "${m} image"
done
[ ! -e "${work}/docker-args" ] || die "an image without the label was run"
ok "the check is skipped, with a warning, until the service's image has it"

echo down > "${work}/docker-mode"
out="$(run "${apns}")"
has "${out}" "FAIL  could not ask docker about pillar-service:running: Cannot connect to the Docker daemon" "daemon down"
ok "docker failing is a failure, not a skip"

echo new > "${work}/docker-mode"
echo 0 > "${work}/docker-rc"
echo 'config ok: sign-in on, pushes on, Orca intake on' > "${work}/docker-out"
secret='made-up-client-secret'
orca_key="orca_$(printf 'b%.0s' $(seq 43))"
out="$(run "${apns}
PILLAR_GOOGLE_CLIENT_ID=x
PILLAR_GOOGLE_CLIENT_SECRET=${secret}
PILLAR_TOKEN_KEY=${key}
PILLAR_ORCA_API_KEY=${orca_key}")"
has "${out}" "ok    the service accepts its settings (config ok: sign-in on, pushes on, Orca intake on)" "check passes"
args="$(cat "${work}/docker-args")"
for a in --rm --pull never --network none --read-only --cap-drop ALL no-new-privileges:true --tmpfs /data \
    "type=bind,source=${work}/home/apns,target=/apns,readonly" pillar-service:running; do
    grep -qxF -- "${a}" <<< "${args}" || die "docker run lacks ${a}:"$'\n'"${args}"
done
[ "$(tail -n1 <<< "${args}")" = check-config ] || die "the command is not check-config"
for v in "${secret}" "${key}" "${orca_key}"; do
    ! grep -qF -- "${v}" <<< "${args}" || die "a secret is in docker's arguments"
done
envs="$(cat "${work}/docker-env")"
for line in "PILLAR_GOOGLE_CLIENT_SECRET=${secret}" "PILLAR_TOKEN_KEY=${key}" "PILLAR_ORCA_API_KEY=${orca_key}" \
    PILLAR_APNS_KEY_FILE=/apns/AuthKey_ABCDE12345.p8 PILLAR_LOG_LEVEL=info; do
    grep -qxF -- "${line}" <<< "${envs}" || die "docker did not get ${line%%=*} as compose gives it"
done
! grep -qF -- "${secret}" <<< "${out}" || die "preflight printed a secret"
ok "the service checks its settings from its image, secrets passed by environment only"

# The names passed are compose's, for the service, one for one.
compose_names="$(awk '/^  pillar:$/ { f = 1; next } /^  [a-z]/ { f = 0 }
    f && /^      PILLAR_[A-Z_]+:/ { sub(/^ +/, ""); sub(/:.*/, ""); print }' "${here}/docker-compose.yml" | sort)"
passed_names="$(grep -A1 -xF -- -e <<< "${args}" | grep '^PILLAR_' | sort)"
[ -n "${compose_names}" ] || die "found no names in docker-compose.yml"
[ "${compose_names}" = "${passed_names}" ] ||
    die "preflight passes other names than compose:"$'\n'"$(diff <(echo "${compose_names}") <(echo "${passed_names}") || true)"
# And compose's fixed values (the lines with no ${...}), one for one.
compose_fixed="$(awk '/^  pillar:$/ { f = 1; next } /^  [a-z]/ { f = 0 }
    f && /^      PILLAR_[A-Z_]+: / && !/\$\{/ { sub(/^ +/, ""); sub(/: /, "="); print }' "${here}/docker-compose.yml" | sort)"
[ -n "${compose_fixed}" ] || die "found no fixed values in docker-compose.yml"
while IFS= read -r line; do
    grep -qxF -- "${line}" <<< "${envs}" || die "docker did not get ${line} as compose gives it"
done <<< "${compose_fixed}"
ok "preflight passes the service the names and fixed values compose does"

echo 1 > "${work}/docker-rc"
echo 'pillar-service: apns key: not a PEM PRIVATE KEY block' > "${work}/docker-out"
out="$(run "${apns}")"
has "${out}" "FAIL  the service refuses its settings: apns key: not a PEM PRIVATE KEY block - it will not start" "check fails"
echo 125 > "${work}/docker-rc"
echo 'docker: Error response from daemon: something.' > "${work}/docker-out"
out="$(run "${apns}")"
has "${out}" "FAIL  could not run the service's own check (exit 125): docker: Error response" "docker fails"
mv "${work}/home/apns" "${work}/home/apns-away"
out="$(run '')"
has "${out}" "FAIL  cannot run the service's own check without ${work}/home/apns" "no apns folder"
mv "${work}/home/apns-away" "${work}/home/apns"
ok "a refusal, or a check that could not run, fails preflight"

printf '\n%d checks passed\n' "${pass}"
