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

# run EXTRA_LINES: preflight's output for base plus the lines, colours
# stripped. A later line wins, as in compose.
run() {
    printf '%s\n%s\n' "${base}" "$1" > "${work}/.env"
    chmod 600 "${work}/.env"
    ( cd "${here}" && ENV_FILE="${work}/.env" ./scripts/preflight.sh 2>&1 || true ) |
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
# pem KEY_HEX: a .p8-shaped PEM file on stdout, from the DER as hex.
pem() {
    local hex="$1" esc=""
    while [ -n "${hex}" ]; do esc+="\\x${hex:0:2}"; hex="${hex:2}"; done
    printf -- '-----BEGIN PRIVATE KEY-----\n'
    # shellcheck disable=SC2059 # the format is the bytes, built here
    printf "${esc}" | base64 -w 64
    printf -- '-----END PRIVATE KEY-----\n'
}
rand_hex() { head -c "$1" /dev/urandom | od -An -tx1 | tr -d ' \n'; }
# The shape of the .p8 Apple issues: PKCS#8 (version 0, id-ecPublicKey on
# prime256v1) holding a SEC1 key with its curve and public point, 150
# bytes. The scalar and point are random: the check reads the structure,
# not the numbers, and no real private key belongs in this repo.
alg='020100301306072a8648ce3d020106082a8648ce3d030107'
good_der="308193${alg}04793077020101 0420$(rand_hex 32)a00a06082a8648ce3d030107a14403420004$(rand_hex 64)"
good_der="${good_der// /}"
# openssl's: the same without the curve in the SEC1 part, 138 bytes.
openssl_der="308187${alg}046d306b0201010420$(rand_hex 32)a14403420004$(rand_hex 64)"
# And with no public point, 67 bytes: DER's short length form.
bare_der="3041${alg}04273025020101 0420$(rand_hex 32)"
bare_der="${bare_der// /}"
pem "${good_der}" > "${p8}"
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
ok "the APNs set: all or none, the key off the data volume, ten-character ids"

# key_says LINE CASE: preflight's verdict on whatever ${p8} now holds,
# readable by everyone, and then writable again for the next case.
key_says() {
    chmod 444 "${p8}"
    out="$(run "${apns}")"
    chmod 644 "${p8}"
    has "${out}" "$1" "$2"
}
bad_key() {
    local l2
    key_says "FAIL  ${p8} $1" "$2"
    hasnt "${out}" "the APNs key is in place" "$2"
    l2="$(sed -n 2p "${p8}" | tr -d '\r\0')"
    if [ -n "${l2}" ]; then hasnt "${out}" "${l2}" "$2: the key is never printed"; fi
}

chmod 644 "${p8}"
pem "${good_der}" > "${p8}"
key_says "ok    the APNs key is in place and is a P-256 private key" "Apple's shape"
pem "${openssl_der}" > "${p8}"
key_says "ok    the APNs key is in place" "openssl's shape"
pem "${bare_der}" > "${p8}"
key_says "ok    the APNs key is in place" "no public point"
body_line="$(sed -n 2p "${p8}")"
hasnt "${out}" "${body_line}" "the key is never printed"
# The service's pem.Decode takes CRLF lines and text before the block.
{ printf 'Bag Attributes\r\n'; pem "${good_der}" | sed 's/$/\r/'; } > "${p8}"
key_says "ok    the APNs key is in place" "crlf and a preamble"
printf '%s' "$(pem "${good_der}")" > "${p8}"
key_says "ok    the APNs key is in place" "no final newline"
ok "a .p8-shaped key passes, and none of it is printed"

: > "${p8}"
bad_key "is empty (0 bytes)" "empty"
head -c 20000 /dev/zero > "${p8}"
bad_key "is 20000 bytes, over 16 KiB" "too big"
printf 'not a key\n' > "${p8}"
bad_key "is not a PEM PRIVATE KEY block" "no block"
{ printf -- '-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n'; pem "${good_der}"; } > "${p8}"
bad_key "is not a PEM PRIVATE KEY block" "another block first"
pem "${good_der}" | sed 's/BEGIN PRIVATE/BEGIN EC PRIVATE/; s/END PRIVATE/END EC PRIVATE/' > "${p8}"
bad_key "is not a PEM PRIVATE KEY block" "SEC1 label"
pem "${good_der}" | sed '$d' > "${p8}"
bad_key "has no END PRIVATE KEY line" "no END line"
pem "${good_der}" | sed '2s/^..../!!!!/' > "${p8}"
bad_key "is not valid base64" "bad base64"
pem "${good_der}" | sed '3d' > "${p8}"
bad_key "is cut short or has extra bytes" "a line lost"
pem "308194${good_der#308193}00" > "${p8}"
key_says "ok    the APNs key is in place" "a longer key whose header agrees"
pem "${good_der}00" > "${p8}"
bad_key "is cut short or has extra bytes" "a trailing byte"
pem "${bare_der}00" > "${p8}"
bad_key "is cut short or has extra bytes" "a trailing byte, short form"
pem "3081${bare_der#30}" > "${p8}"
bad_key "is not a PKCS#8 key on P-256" "a long form under 128"
pem "308187020100301006072a8648ce3d020106052b81040022$(rand_hex 129)" > "${p8}"
bad_key "is not a PKCS#8 key on P-256" "P-384 curve"
pem "308187020100300d06092a864886f70d0101010500$(rand_hex 129)" > "${p8}"
bad_key "is not a PKCS#8 key on P-256" "RSA"
# Real keys from openssl, where it is installed (CI's runner has it).
if command -v openssl > /dev/null 2>&1; then
    openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "${p8}" 2> /dev/null
    key_says "ok    the APNs key is in place" "openssl P-256"
    openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-384 -out "${p8}" 2> /dev/null
    bad_key "is not a PKCS#8 key on P-256" "openssl P-384"
    openssl genpkey -algorithm ED25519 -out "${p8}" 2> /dev/null
    bad_key "is not a PKCS#8 key on P-256" "openssl Ed25519"
    openssl ecparam -name prime256v1 -genkey -noout -out "${p8}" 2> /dev/null
    bad_key "is not a PEM PRIVATE KEY block" "openssl SEC1"
fi
ok "an empty, cut, mislabelled or other-curve key fails"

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

printf '\n%d checks passed\n' "${pass}"
