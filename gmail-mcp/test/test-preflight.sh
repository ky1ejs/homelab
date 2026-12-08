#!/usr/bin/env bash
#
# test-preflight.sh: the GMAIL_ACCOUNT check in scripts/preflight.sh, run
# against scratch .env files. Needs nothing but bash and coreutils:
#
#   cd gmail-mcp && test/test-preflight.sh
#
# Preflight also checks NAS directories, which are not set here, so it always
# exits 1 in this test. Only the lines about GMAIL_ACCOUNT are checked.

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

printf '\n%d passed\n' "${pass}"
