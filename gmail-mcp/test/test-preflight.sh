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
out="$(run "${base}"$'\n''LABELLER_TRIAL_DAYS=abc')"
hasnt "${out}" "LABELLER_TRIAL_DAYS" "trial days with the labeller off"
ok "the labeller is off by default, a typo fails, and the trial length matters only when it is on"

# KEEP_HOST_PATH is mounted whatever LABELLER is, so its folder is checked
# with the labeller off too.
mkdir "${work}/vault" "${work}/vault/.obsidian"
out="$(run "${base}"$'\n'"KEEP_HOST_PATH=${work}/vault")"
has "${out}" "FAIL  KEEP_HOST_PATH is the whole vault" "whole vault, labeller off"
out="$(run "${base}"$'\n'"KEEP_HOST_PATH=${work}/nowhere")"
has "${out}" "FAIL  KEEP_HOST_PATH: ${work}/nowhere does not exist" "missing folder"
ln -s "${work}/vault" "${work}/vaultlink"
out="$(run "${base}"$'\n'"KEEP_HOST_PATH=${work}/vaultlink/")"
has "${out}" "FAIL  KEEP_HOST_PATH: ${work}/vaultlink is a symlink" "linked folder with a slash"
ok "with the labeller off, a set KEEP_HOST_PATH is still checked: the vault, a missing folder, a link"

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

for bad_trial in 91 -1 abc 7days; do
    out="$(run "${on}"$'\n'"LABELLER_TRIAL_DAYS=${bad_trial}")"
    has "${out}" "FAIL  LABELLER_TRIAL_DAYS must be a whole number of days from 0 to 90" "trial ${bad_trial}"
done
out="$(run "${on}"$'\n''LABELLER_TRIAL_DAYS=8'$'\n''SWEEP_AFTER_DAYS=7')"
has "${out}" "FAIL  LABELLER_TRIAL_DAYS (8) is longer than SWEEP_AFTER_DAYS (7)" "trial longer than sweep"
out="$(run "${on}"$'\n''LABELLER_TRIAL_DAYS=30')"
hasnt "${out}" "LABELLER_TRIAL_DAYS" "trial as long as the default sweep"
ok "a bad trial length, or one longer than the sweep's, fails"

printf -- '- news@shop.com\n- @bank.co.uk\n- prose\n- a@b\n- x@y.com and more\n-\tz@y.com\n' > "${work}/keep/Keep.md"
chmod 644 "${work}/keep/Keep.md"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/keep/")"
has "${out}" "ok    LABELLER is on; the keep list has 2 sender(s)" "good keep list"
has "${out}" "warn  Keep.md has 3 list item(s) that are not an address or an @domain" "ignored items"
has "${out}" "ok    no Always.md, so only Promotions mail is labelled" "no always list"
ok "a readable Keep.md passes, and its senders are counted as the labeller reads them"

printf -- '- newsletters-noreply@linkedin.com\n- @news.example.com\n- prose\n' > "${work}/keep/Always.md"
chmod 644 "${work}/keep/Always.md"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/keep")"
has "${out}" "ok    the always list has 2 sender(s)" "good always list"
has "${out}" "warn  Always.md has 1 list item(s) that are not an address or an @domain" "ignored always items"
hasnt "${out}" "as well as Keep.md" "Always.md beside Keep.md"
ln "${work}/keep/Always.md" "${work}/alwayslink"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/keep")"
has "${out}" "FAIL  KEEP_HOST_PATH: Always.md has other hard links" "always hard link"
rm "${work}/alwayslink" "${work}/keep/Always.md"
ln -s "${work}/keep/Keep.md" "${work}/keep/Always.md"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/keep")"
has "${out}" "FAIL  KEEP_HOST_PATH: Always.md is not a plain file" "always symlink"
rm "${work}/keep/Always.md"
ok "Always.md may sit beside Keep.md, is counted, and a link or hard link fails"

for extra in Other.md .hidden.md; do
    touch "${work}/keep/${extra}"
    out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/keep")"
    has "${out}" "FAIL  KEEP_HOST_PATH holds ${extra} as well as Keep.md" "extra ${extra}"
    rm "${work}/keep/${extra}"
done
for name in Keep2 Always.md; do
    mkdir "${work}/keep/${name}"
    for env in "${on}" "${base}"; do
        out="$(run "${env}"$'\n'"KEEP_HOST_PATH=${work}/keep")"
        has "${out}" "FAIL  KEEP_HOST_PATH holds ${name}/ as well as Keep.md" "folder ${name}"
    done
    rmdir "${work}/keep/${name}"
done
mkdir "${work}/keep/.obsidian"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/keep")"
has "${out}" "FAIL  KEEP_HOST_PATH is the whole vault" "whole vault"
rmdir "${work}/keep/.obsidian"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/data")"
has "${out}" "FAIL  KEEP_HOST_PATH is, is inside or holds ${work}/data" "data dir"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/ts")"
has "${out}" "FAIL  KEEP_HOST_PATH is, is inside or holds ${work}/ts" "funnel state dir"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}")"
has "${out}" "FAIL  KEEP_HOST_PATH is, is inside or holds" "folder holding data"
ln "${work}/keep/Keep.md" "${work}/hardlink"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/keep")"
has "${out}" "FAIL  KEEP_HOST_PATH: Keep.md has other hard links" "hard link"
rm "${work}/hardlink"
ln -s "${work}/keep/Keep.md" "${work}/Keep.md"
mkdir "${work}/linked" && mv "${work}/Keep.md" "${work}/linked/Keep.md"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/linked")"
has "${out}" "FAIL  KEEP_HOST_PATH: Keep.md is not a plain file" "symlinked note"
head -c 65537 /dev/zero > "${work}/keep/Keep.md"
out="$(run "${on}"$'\n'"KEEP_HOST_PATH=${work}/keep")"
has "${out}" "FAIL  KEEP_HOST_PATH: Keep.md is over 64 KiB" "big note"
ok "other files, the whole vault, the data or funnel folders, a link, a hard link or a big note fail"

if [ "$(id -u)" != 0 ]; then
    : > "${work}/keep/Keep.md"
    chmod 600 "${work}/keep/Keep.md"
    out="$(run "${on/APP_UID=$(id -u)/APP_UID=$(( $(id -u) + 1 ))}"$'\n'"KEEP_HOST_PATH=${work}/keep")"
    has "${out}" "cannot read Keep.md" "unreadable note"
    chmod 700 "${work}/keep"
    out="$(run "${on/APP_UID=$(id -u)/APP_UID=$(( $(id -u) + 1 ))}"$'\n'"KEEP_HOST_PATH=${work}/keep")"
    has "${out}" "cannot read the folder" "unreadable folder"
    chmod 755 "${work}/keep"
    ok "a Keep.md or folder the container user cannot read fails"
fi

# The summary offers --fix only for what it repairs. A missing vault folder or
# Keep.md is not one: --fix cannot make a note in the vault.
mkdir -m 700 "${work}/s-data"
mkdir "${work}/s-ts"
sum="GMAIL_ACCOUNT=k@gmail.com
APP_UID=$(id -u)
APP_GID=$(id -g)
DATA_HOST_PATH=${work}/s-data
TS_STATE_HOST_PATH=${work}/s-ts"
out="$(run "${sum}"$'\n'"KEEP_HOST_PATH=${work}/nowhere")"
has "${out}" "make Keep.md in that vault folder in Obsidian" "missing folder: what to do"
hasnt "${out}" "repairable" "missing folder only"
mkdir "${work}/s-keep"
out="$(run "${sum}"$'\n''LABELLER=on'$'\n''SWEEP_LABEL=Digest'$'\n'"KEEP_HOST_PATH=${work}/s-keep")"
has "${out}" "FAIL  KEEP_HOST_PATH has no Keep.md" "missing note"
hasnt "${out}" "repairable" "missing note only"
chmod 755 "${work}/s-data"
out="$(run "${sum}")"
has "${out}" "All of these are repairable" "a wrong mode only"
out="$(run "${sum}"$'\n'"KEEP_HOST_PATH=${work}/nowhere")"
has "${out}" "The ones marked --fix are repairable" "a wrong mode and a missing folder"
hasnt "${out}" "All of these are repairable" "a wrong mode and a missing folder"
ok "the summary offers --fix only for what it repairs, and not for a missing keep folder or note"

# Ownership as any user: a stat on PATH that says root owns everything.
mkdir "${work}/rootstat"
cat > "${work}/rootstat/stat" <<'SH'
#!/bin/sh
case "$2" in %u) echo 0 ;; *) exec /usr/bin/stat "$@" ;; esac
SH
chmod 755 "${work}/rootstat/stat"
: > "${work}/s-keep/Keep.md"
out="$(PATH="${work}/rootstat:${PATH}" run "${sum}"$'\n'"KEEP_HOST_PATH=${work}/s-keep")"
has "${out}" "${work}/s-keep is owned by root, so Obsidian Sync cannot update it" "root-owned folder"
has "${out}" "${work}/s-keep/Keep.md is owned by root" "root-owned note"
out="$(run "${sum}"$'\n'"KEEP_HOST_PATH=${work}/s-keep")"
[ "$(id -u)" = 0 ] || hasnt "${out}" "is owned by root" "a keep folder you own"
ln -s "${work}/s-keep" "${work}/keep-link"
out="$(run "${sum}"$'\n'"KEEP_HOST_PATH=${work}/keep-link")"
has "${out}" "is a symlink - point it at the real folder" "symlinked keep folder"
: > "${work}/keep-file"
out="$(run "${sum}"$'\n'"KEEP_HOST_PATH=${work}/keep-file")"
has "${out}" "${work}/keep-file is not a directory" "keep path is a file"
ok "a root-owned keep folder or note warns, and a symlink or file in its place says so"

printf '\n%d passed\n' "${pass}"
