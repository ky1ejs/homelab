#!/usr/bin/env bash
#
# test-preflight.sh: the address checks in scripts/preflight.sh, run against
# scratch .env files. Needs nothing but bash and coreutils:
#
#   cd mailer && test/test-preflight.sh
#
# Preflight also checks the Google client and NAS directories, which are not
# set here, so it always exits 1 in this test. Only the lines about
# MAILER_ACCOUNT and MAILER_ALLOW_TO are checked.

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

has()   { grep -qF -- "$2" <<< "$1" || die "$3: expected a line with '$2' in:"$'\n'"$1"; }
hasnt() { if grep -qF -- "$2" <<< "$1"; then die "$3: did not expect '$2' in:"$'\n'"$1"; fi; }

out="$(run 'MAILER_ACCOUNT=you@example.com')"
has "${out}" "FAIL  MAILER_ACCOUNT is still the placeholder you@example.com" "example.com account"
out="$(run 'MAILER_ACCOUNT="Me@Example.ORG"')"
has "${out}" "FAIL  MAILER_ACCOUNT is still the placeholder Me@Example.ORG" "quoted uppercase account"
ok "a placeholder MAILER_ACCOUNT fails, quoted or in capitals"

out="$(run 'MAILER_ACCOUNT=k@gmail.com')"
hasnt "${out}" "placeholder" "real account"
has "${out}" "warn  MAILER_ALLOW_TO is blank" "blank allow list"
# A line after the allow-list loop: bash before 4.4 would abort in the loop.
has "${out}" "STATE_HOST_PATH must be set" "blank allow list: preflight carried on"
out="$(run $'MAILER_ACCOUNT=k@gmail.com\nMAILER_ALLOW_TO=" , ,"')"
has "${out}" "STATE_HOST_PATH must be set" "commas only: preflight carried on"
ok "a real MAILER_ACCOUNT passes, and a blank MAILER_ALLOW_TO warns and carries on"

out="$(run $'MAILER_ACCOUNT=" k@gmail.com "\nMAILER_ALLOW_TO=a@work.com,b.c+tag@home.org')"
hasnt "${out}" "MAILER_ACCOUNT must be" "blanks around the account"
has "${out}" "ok    MAILER_ALLOW_TO has 2 address(es)" "a good list"
ok "blanks around an address are fine, as the mailer trims them, and a good list passes"

out="$(run $'MAILER_ACCOUNT="Kyle <k@gmail.com>"\nMAILER_ALLOW_TO=a@work.com,a..b@work.com,c@work.com.')"
has "${out}" "FAIL  MAILER_ACCOUNT must be one bare email address" "named account"
has "${out}" "FAIL  MAILER_ALLOW_TO entry 'a..b@work.com' is not one bare email address" "double dot"
has "${out}" "FAIL  MAILER_ALLOW_TO entry 'c@work.com.' is not one bare email address" "trailing dot"
hasnt "${out}" "entry 'a@work.com'" "good entry"
hasnt "${out}" "MAILER_ALLOW_TO has" "no ok line beside a failure"
ok "an account or entry the mailer would refuse to start with fails"

out="$(run $'MAILER_ACCOUNT=k@gmail.com\nMAILER_ALLOW_TO=a@work.com, you@example.net b@box.test')"
has "${out}" "FAIL  MAILER_ALLOW_TO holds the placeholder you@example.net" "comma list"
has "${out}" "FAIL  MAILER_ALLOW_TO holds the placeholder b@box.test" "space list"
hasnt "${out}" "placeholder a@work.com" "real entry"
ok "each placeholder on MAILER_ALLOW_TO fails, split on commas and spaces"

out="$(run $'MAILER_ACCOUNT=k@gmail.com\nMAILER_ALLOW_TO=*@example.com')"
has "${out}" "FAIL  MAILER_ALLOW_TO holds the placeholder *@example.com" "glob entry"
ok "an entry is not expanded as a glob"

# The summary offers --fix only for what it repairs: a placeholder account is
# not one, a state folder's mode is.
mkdir -m 700 "${work}/s-state"
sum="MAILER_ACCOUNT=you@example.com
APP_UID=$(id -u)
APP_GID=$(id -g)
STATE_HOST_PATH=${work}/s-state"
out="$(run "${sum}")"
has "${out}" "FAIL  MAILER_ACCOUNT is still the placeholder" "placeholder only"
hasnt "${out}" "repairable" "nothing --fix repairs"
chmod 755 "${work}/s-state"
out="$(run "${sum}")"
has "${out}" "The ones marked (--fix) are repairable" "a wrong mode as well"
ok "the summary offers --fix only for what it repairs"

printf '\n%d passed\n' "${pass}"
