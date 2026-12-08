#!/usr/bin/env bash
#
# test-preflight.sh: the GMAIL_ACCOUNT and labeller checks in
# scripts/preflight.sh, run against scratch .env files. Needs nothing but bash and coreutils:
#
#   cd gmail-mcp && test/test-preflight.sh
#
# Preflight also checks NAS directories, which are not set here, so it always
# exits 1 in this test. Only the lines about GMAIL_ACCOUNT and the labeller
# are checked.

set -euo pipefail

here="$(cd "$(dirname "$0")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf -- "${work}"' EXIT

pass=0
die() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
ok()  { printf 'ok    %s\n' "$*"; pass=$((pass + 1)); }

# run ENV_CONTENT: preflight's output, colours stripped.
run() {
    printf '%s\n' "$1" > "${work}/.env"
    chmod 600 "${work}/.env"
    ( cd "${here}" && ENV_FILE="${work}/.env" ./scripts/preflight.sh 2>&1 || true ) |
        sed 's/\x1b\[[0-9;]*m//g'
}

has() { grep -qF -- "$2" <<< "$1" || die "$3: expected a line with '$2' in:"$'\n'"$1"; }
hasnt() { ! grep -qF -- "$2" <<< "$1" || die "$3: did not expect a line with '$2' in:"$'\n'"$1"; }

out="$(run 'GMAIL_ACCOUNT=')"
has "${out}" "FAIL  GMAIL_ACCOUNT is blank" "blank account"
ok "a blank GMAIL_ACCOUNT fails"

out="$(run 'GMAIL_ACCOUNT=you@example.com')"
has "${out}" "FAIL  GMAIL_ACCOUNT is still the placeholder you@example.com" "example.com account"
out="$(run "GMAIL_ACCOUNT='Me@Mail.Example'")"
has "${out}" "FAIL  GMAIL_ACCOUNT is still the placeholder Me@Mail.Example" "quoted subdomain"
ok "a placeholder GMAIL_ACCOUNT fails, quoted or in capitals"

out="$(run 'GMAIL_ACCOUNT=k@gmail.com')"
has "${out}" "ok    GMAIL_ACCOUNT set" "real account"
out="$(run 'GMAIL_ACCOUNT=" k@gmail.com "')"
has "${out}" "ok    GMAIL_ACCOUNT set" "blanks inside quotes"
out="$(run 'GMAIL_ACCOUNT=" you@example.com"')"
has "${out}" "FAIL  GMAIL_ACCOUNT is still the placeholder you@example.com" "placeholder with a blank"
ok "a real GMAIL_ACCOUNT passes, with blanks around it as main.go trims them"

# The labeller needs directories to reach its section, owned by whoever runs
# the test so the read checks pass.
mkdir -p "${work}/data" "${work}/ts" "${work}/keep"
base="GMAIL_ACCOUNT=k@gmail.com
APP_UID=$(id -u)
APP_GID=$(id -g)
DATA_HOST_PATH=${work}/data
TS_STATE_HOST_PATH=${work}/ts"

out="$(run "${base}")"
has "${out}" "ok    LABELLER is off" "labeller unset"
out="$(run "${base}"$'\n''LABELLER=maybe')"
has "${out}" "FAIL  LABELLER must be on, off or blank" "labeller typo"
ok "the labeller is off by default, and a typo fails"

on="${base}
LABELLER=on
SWEEP_LABEL=Digest"
out="$(run "${base}"$'\n''LABELLER=On')"
has "${out}" "FAIL  LABELLER=on needs SWEEP_LABEL" "no sweep label"
has "${out}" "FAIL  LABELLER=on needs KEEP_HOST_PATH" "no keep path"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/keep")"
has "${out}" "FAIL  KEEP_HOST_PATH has no Keep.md" "no keep note"
hasnt "${out}" "needs SWEEP_LABEL" "sweep label set"
ok "LABELLER=on needs SWEEP_LABEL, KEEP_HOST_PATH and a Keep.md"

printf -- '- news@shop.com\n- @bank.co.uk\n- prose\n' > "${work}/keep/Keep.md"
chmod 644 "${work}/keep/Keep.md"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/keep")"
has "${out}" "ok    LABELLER is on; the keep list has 2 sender(s)" "good keep list"
ok "a readable Keep.md passes and its senders are counted"

touch "${work}/keep/Other.md"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/keep")"
has "${out}" "FAIL  KEEP_HOST_PATH holds Other.md as well as Keep.md" "extra note"
rm "${work}/keep/Other.md"
mkdir "${work}/keep/.obsidian"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/keep")"
has "${out}" "FAIL  KEEP_HOST_PATH is the whole vault" "whole vault"
rmdir "${work}/keep/.obsidian"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/data")"
has "${out}" "FAIL  KEEP_HOST_PATH is, is inside or holds ${work}/data" "data dir"
ln -s "${work}/keep/Keep.md" "${work}/Keep.md"
mkdir "${work}/linked" && mv "${work}/Keep.md" "${work}/linked/Keep.md"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/linked")"
has "${out}" "FAIL  KEEP_HOST_PATH: Keep.md is not a plain file" "symlinked note"
head -c 65537 /dev/zero > "${work}/keep/Keep.md"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/keep")"
has "${out}" "FAIL  KEEP_HOST_PATH: Keep.md is over 64 KiB" "big note"
ok "other files, the whole vault, the data folder, a link or a big note fail"

if [ "$(id -u)" != 0 ]; then
    : > "${work}/keep/Keep.md"
    chmod 600 "${work}/keep/Keep.md"
    out="$(run "${on/APP_UID=$(id -u)/APP_UID=$(( $(id -u) + 1 ))}"$'\n'"KEEP_HOST_PATH=${work}/keep")"
    has "${out}" "cannot read Keep.md" "unreadable note"
    ok "a Keep.md the container user cannot read fails"
fi

printf '\n%d passed\n' "${pass}"
