#!/usr/bin/env bash
#
# deploy.sh - deploy the pillar stack: the agent, the sidecar and the
# settings. Run on the NAS from pillar/, or `homelab deploy pillar`, which
# hands over to this script.
#
#   ./scripts/deploy.sh
#
# What it does NOT do is choose the service's image. That is the agent's
# job alone: it verifies each :main digest before pulling it and tags the
# good one pillar-service:running, which is what docker-compose.yml runs.
# This script starts the agent, and on a first deploy the agent's second
# check, about 5 minutes after it starts, installs the service.
#
# What it does do for the service: recreate it if .env changed, so a secret
# you add takes effect, from the image the agent last put there.

set -euo pipefail

cd "$(dirname "$0")/.."

log() { printf '[deploy] %s\n' "$*" >&2; }
die() { log "$*"; exit 1; }

compose() {
    docker compose -p pillar --project-directory "$(pwd -P)" -f "$(pwd -P)/docker-compose.yml" "$@"
}

# Parsed by key, never sourced: see obsidian-vault/scripts/deploy.sh.
env_get() {
    local key="$1" line value
    line="$(grep -E "^[[:space:]]*${key}=" .env 2>/dev/null | tail -n1)" || true
    value="${line#*=}"
    [ -n "${line}" ] || value=""
    value="${value%%[[:space:]]#*}"
    value="${value#"${value%%[![:space:]]*}"}"
    value="${value%"${value##*[![:space:]]}"}"
    printf '%s' "${value}"
}

[ -f .env ] || die "no .env here - copy .env.example and fill it in first"

log "preflight"
./scripts/preflight.sh || die "preflight failed - fix what it lists above (./scripts/preflight.sh --fix repairs folders)"

image="$(env_get IMAGE)"
[ -n "${image}" ] || die "IMAGE not set in .env"

log "pulling the agent (${image}) and the tailscale sidecar"
compose pull pillar-deploy pillar-tailscale

# The same check, and the same posture, as `homelab deploy` gives every
# stack's own image: refuse one that did not come from this repo's
# workflow, warn when gh is not here to check. The service's image is
# verified by the agent with stricter rules, every time, whatever happens
# here.
owner="$(env_get GITHUB_OWNER)"
if command -v gh >/dev/null 2>&1 && [ -n "${owner}" ]; then
    log "verifying the agent image's build provenance"
    gh attestation verify "oci://${image}" --owner "${owner}" \
        || die "provenance verification failed - not deploying"
else
    log "WARNING: skipping the agent image's provenance check (needs gh and GITHUB_OWNER in .env)"
fi

log "starting the sidecar and the agent"
compose up -d pillar-tailscale pillar-deploy

if docker image inspect pillar-service:running >/dev/null 2>&1; then
    # Recreated only if its settings changed. The image stays the agent's.
    log "applying settings to the service"
    compose up -d --no-deps pillar
else
    log "no verified service image yet: the agent installs one within about 5 minutes"
    log "follow it with: homelab logs pillar pillar-deploy -f"
fi

compose ps
log "what runs and why: docker exec pillar-deploy pillar-deploy status"
