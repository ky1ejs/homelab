#!/usr/bin/env bash
#
# test-preflight.sh: the address checks in scripts/preflight.sh, run against
# scratch .env files. Needs nothing but bash and coreutils:
#
#   cd daily-brief && test/test-preflight.sh
#
# Preflight also checks Docker networks and NAS directories, which do not
# exist here, so it always exits 1 in this test. Only the lines about
# BRIEF_FROM, BRIEF_TO, the feedback settings and the folders' places are
# checked.

set -euo pipefail

here="$(cd "$(dirname "$0")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf -- "${work}"' EXIT

pass=0
die() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
ok()  { printf 'ok    %s\n' "$*"; pass=$((pass + 1)); }

# run FROM TO [MAILER_ENV_CONTENT]: preflight's output, colours stripped.
run() {
    local env="${work}/.env" mailer="${work}/mailer.env"
    {
        printf 'IMAGE=x\nCLAUDE_CODE_OAUTH_TOKEN=tok\n'
        printf 'BRIEF_FROM=%s\nBRIEF_TO=%s\n' "$1" "$2"
        printf '%s\n' "${EXTRA-}"
    } > "${env}"
    chmod 600 "${env}"
    rm -f -- "${mailer}"
    if [ "$#" -ge 3 ]; then printf '%s\n' "$3" > "${mailer}"; fi
    ( cd "${here}" && ENV_FILE="${env}" MAILER_ENV_FILE="${mailer}" \
        INTERESTS_FILE="${work}/none" ./scripts/preflight.sh 2>&1 || true ) |
        sed 's/\x1b\[[0-9;]*m//g'
}

has()  { grep -qF -- "$2" <<< "$1" || die "$3: expected a line with '$2' in:"$'\n'"$1"; }
hasnt() { if grep -qF -- "$2" <<< "$1"; then die "$3: did not expect '$2' in:"$'\n'"$1"; fi; }

out="$(run you@example.com you@example.com)"
has "${out}" "FAIL  BRIEF_FROM is still the placeholder you@example.com" "example.com sender"
has "${out}" "FAIL  BRIEF_TO is still the placeholder you@example.com" "example.com recipient"
ok "the .env.example placeholders fail"

for addr in me@Example.ORG me@example.net me@mail.example me@box.test me@x.invalid me@host.localhost '"me@example.com"' "'me@example.com'"; do
    out="$(run real@gmail.com "${addr}")"
    has "${out}" "FAIL  BRIEF_TO is still the placeholder" "recipient ${addr}"
done
ok "every reserved domain fails, in any case or quoted"

for addr in me@example.co.uk me@examples.com me@notexample.com me@test.com; do
    out="$(run real@gmail.com "${addr}")"
    hasnt "${out}" "placeholder" "recipient ${addr}"
done
ok "real domains that only look like placeholders pass"

for addr in 'Kyle <k@gmail.com>' 'a@gmail.com,b@gmail.com' 'a@gmail.com b@gmail.com' 'nobody' \
    k@gmail.com. a..b@gmail.com .a@gmail.com 'a(b)@gmail.com' 'a;b@gmail.com'; do
    out="$(run real@gmail.com "${addr}")"
    has "${out}" "FAIL  BRIEF_TO must be one bare email address" "recipient ${addr}"
done
ok "a name, a list, no @, or what Go's net/mail would not read back unchanged fails"

for addr in "o'brien@gmail.com" a+tag@gmail.com '" k@gmail.com "'; do
    out="$(run real@gmail.com "${addr}")"
    hasnt "${out}" "BRIEF_TO must be" "recipient ${addr}"
    hasnt "${out}" "BRIEF_TO is still" "recipient ${addr}"
done
ok "a plus tag, an apostrophe, or blanks inside quotes (which main.go trims) pass"

out="$(run k@gmail.com k@gmail.com)"
has "${out}" "warn  could not read" "no mailer .env"
ok "a missing mailer .env warns"

out="$(run k@gmail.com k@gmail.com $'MAILER_ACCOUNT=\nMAILER_ALLOW_TO=')"
has "${out}" "warn  MAILER_ACCOUNT is blank" "blank MAILER_ACCOUNT"
ok "a blank MAILER_ACCOUNT warns"

out="$(run K@Gmail.com k@gmail.com 'MAILER_ACCOUNT="k@gmail.com"')"
has "${out}" "ok    BRIEF_FROM is the mailer's MAILER_ACCOUNT" "sender matches"
has "${out}" "ok    BRIEF_TO is on the mailer's recipient list" "recipient is the account"
ok "the mailer's own account passes, in any case and quoted"

out="$(run k@gmail.com Other@Work.com $'MAILER_ACCOUNT=k@gmail.com\nMAILER_ALLOW_TO=a@b.com, other@work.com')"
has "${out}" "ok    BRIEF_TO is on the mailer's recipient list" "recipient on the allow list"
ok "a recipient on MAILER_ALLOW_TO passes"

out="$(run k@gmail.com stranger@work.com $'MAILER_ACCOUNT=k@gmail.com\nMAILER_ALLOW_TO=other@work.com,a@b.com')"
has "${out}" "warn  BRIEF_TO is not MAILER_ACCOUNT or on MAILER_ALLOW_TO" "recipient not allowed"
out="$(run k@gmail.com work.com $'MAILER_ACCOUNT=k@gmail.com\nMAILER_ALLOW_TO=other@work.com')"
hasnt "${out}" "BRIEF_TO is on the mailer's recipient list" "part of an entry"
has "${out}" "warn  BRIEF_TO is not MAILER_ACCOUNT or on MAILER_ALLOW_TO" "part of an entry"
ok "a recipient the mailer refuses warns, and part of an entry does not match"

out="$(run other@gmail.com k@gmail.com 'MAILER_ACCOUNT=k@gmail.com')"
has "${out}" "warn  BRIEF_FROM is not the mailer's MAILER_ACCOUNT" "sender mismatch"
ok "a sender other than MAILER_ACCOUNT warns"

EXTRA='BRIEF_FEEDBACK_TO=k+brief@gmail.com' out="$(run k@gmail.com k@gmail.com)"
has "${out}" "ok    BRIEF_FEEDBACK_TO set" "a plus address"
for addr in K@gmail.com 'Kyle <k+brief@gmail.com>' 'a@gmail.com b@gmail.com'; do
    EXTRA="BRIEF_FEEDBACK_TO=${addr}" out="$(run k@gmail.com k@gmail.com)"
    has "${out}" "FAIL  BRIEF_FEEDBACK_TO must" "feedback address ${addr}"
done
for days in 0 91 ninety; do
    EXTRA="FEEDBACK_DAYS=${days}" out="$(run k@gmail.com k@gmail.com)"
    has "${out}" "FAIL  FEEDBACK_DAYS must" "FEEDBACK_DAYS=${days}"
done
EXTRA='FEEDBACK_DAYS=90' out="$(run k@gmail.com k@gmail.com)"
hasnt "${out}" "FEEDBACK_DAYS must" "FEEDBACK_DAYS=90"
ok "BRIEF_FEEDBACK_TO must be a bare address other than the brief's, and FEEDBACK_DAYS 1 to 90"

# The summary offers --fix only for what it repairs: a placeholder recipient is
# not one, a missing data folder is. This needs every data path set, so it
# writes its own .env.
s="${work}/s"
mkdir "${s}"
for d in issues audio podcast state personal news-feedback; do mkdir -m 700 "${s}/${d}"; done
printf 'x\n' > "${s}/interests.md"
summary() {
    {
        printf 'IMAGE=x\nCLAUDE_CODE_OAUTH_TOKEN=tok\nBRIEF_FROM=k@gmail.com\nBRIEF_TO=you@example.com\n'
        printf 'APP_UID=%s\nAPP_GID=%s\n' "$(id -u)" "$(id -g)"
        for d in issues audio podcast state personal; do
            printf '%s_HOST_PATH=%s/%s\n' "$(tr '[:lower:]' '[:upper:]' <<< "${d}")" "${s}" "${d}"
        done
        printf 'NEWS_FEEDBACK_HOST_PATH=%s\n' "${FEEDBACK_AT-${s}/news-feedback}"
        if [ -n "${NOTES_AT-}" ]; then printf 'PERSONAL_NOTES_HOST_PATH=%s\n' "${NOTES_AT}"; fi
    } > "${s}/.env"
    chmod 600 "${s}/.env"
    ( cd "${here}" && ENV_FILE="${s}/.env" MAILER_ENV_FILE="${s}/none" \
        INTERESTS_FILE="${s}/interests.md" ./scripts/preflight.sh ${FIX:+--fix} 2>&1 || true ) |
        sed 's/\x1b\[[0-9;]*m//g'
}
out="$(summary)"
has "${out}" "does not exist  (--fix creates it)" "missing data folders"
has "${out}" "The ones marked --fix are repairable" "a placeholder and missing folders"
mkdir -m 700 "${s}/podcast/days" "${s}/podcast/home"
out="$(summary)"
has "${out}" "FAIL  BRIEF_TO is still the placeholder" "placeholder only"
hasnt "${out}" "repairable" "nothing --fix repairs"
ok "the summary offers --fix only for what it repairs"

for at in "${s}/personal" "${s}/personal/feedback" "${s}"; do
    out="$(FEEDBACK_AT="${at}" summary)"
    has "${out}" "FAIL  NEWS_FEEDBACK_HOST_PATH" "news feedback at ${at}"
done
out="$(summary)"
hasnt "${out}" "FAIL  NEWS_FEEDBACK_HOST_PATH" "its own folder"
ok "the news feedback folder must be none of the other volumes, nor inside or around one"

mkdir -m 755 "${s}/vault" "${s}/vault/Brief"
printf 'notes\n' > "${s}/vault/Brief/Notes.md"
out="$(FIX=1 FEEDBACK_AT="${s}/vault" NOTES_AT="${s}/vault/Brief" summary)"
has "${out}" "FAIL  NEWS_FEEDBACK_HOST_PATH holds ${s}/vault/Brief" "notes inside the news feedback folder"
[ "$(stat -c %a "${s}/vault")" = 755 ] || die "--fix changed a news feedback folder that clashes"
ok "the news feedback folder must not hold the notes, and --fix leaves a clashing one alone"

printf '\n%d passed\n' "${pass}"
