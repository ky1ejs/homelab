# CI

Each stack has its own path-filtered workflow, so a change to one cannot
rebuild or republish another.

| Workflow | Triggers on | Publishes |
|---|---|---|
| `build-obsidian-vault.yml` | `obsidian-vault/**` (excluding markdown) | `ghcr.io/<owner>/homelab/obsidian-vault` |
| `build-vault-mcp.yml` | `vault-mcp/**` (excluding markdown) | `ghcr.io/<owner>/homelab/vault-mcp` |
| `build-gmail-mcp.yml` | `gmail-mcp/**` (excluding markdown) | `ghcr.io/<owner>/homelab/gmail-mcp` |
| `build-fly-mcp.yml` | `fly-mcp/**` (excluding markdown) | `ghcr.io/<owner>/homelab/fly-mcp` |
| `build-agent-runs.yml` | `agent-runs/**` (excluding markdown) | `ghcr.io/<owner>/homelab/agent-runs` (the NAS side: pull, derive, backfill). Before the build it lints the scripts, tests `preflight.sh`, runs the Go tests with the race detector and the `deadcode` dead code check, runs the derive memory test (`TestDeriveMemoryDoesNotHoldTheHistory`) in its own `memory` step because it skips itself under the race detector, and runs the exporter's tests on Linux and on a macOS runner under `/bin/bash` 3.2, each against the real binary |
| `build-dashboard.yml` | `dashboard/**` (excluding markdown), `api/**` | `ghcr.io/<owner>/homelab/dashboard`. Before the build it checks gofmt, that `go.mod` has no dependency, vet, the tests with the race detector and the `deadcode` dead code check, run by `go run` at a pinned version |
| `build-monitoring.yml` | `monitoring/**` (excluding markdown) | `ghcr.io/<owner>/homelab/monitoring` (the weekly reporter; Beszel's images are upstream, pinned by digest) |
| `build-mailer.yml` | `mailer/**` (excluding markdown) | `ghcr.io/<owner>/homelab/mailer` (the send-only SMTP relay every stack mails through) |
| `build-daily-brief.yml` | `daily-brief/**` (excluding markdown, except `agent-instructions.md`, which ships in the image) | `ghcr.io/<owner>/homelab/daily-brief` (the writer, the voice job and the publisher; the build runs the voice tests and reads one sentence aloud with the real model) |
| `build-pillar.yml` | `pillar/**` (excluding markdown) | `ghcr.io/<owner>/homelab/pillar` (the deploy agent only: Pillar's service image comes from ky1ejs/pillar's own workflow, which the agent verifies). Before the build it lints and tests `pillar/scripts/preflight.sh`, runs the agent's Go tests with the race detector, and checks the compose file |
| `pages.yml` | `pages/**` | GitHub Pages, from `main` only (a pull request runs just the packaging step): the static files in `pages/`, nothing else. Today that is `pages/obsidian/`, which opens an `obsidian://` link from an `https` one so agents can give tappable note links (see its `index.html`). Needs Pages' source set to "GitHub Actions" once in the repo's settings |
| `e2e-monitoring.yml` | `monitoring/**` (excluding markdown), `bin/homelab` | nothing — runs `homelab setup monitoring` against the pinned images and asserts the trust-boundary tables |
| `shellcheck-bin.yml` | `bin/**`, `dotfiles/**`, `.github/scripts/autorun-test.sh` | nothing — lints, asserts ASCII-only and the executable bit, and tests `homelab autorun`'s edits to `autorun.sh` against a stand-in directory |
| `check-mac.yml` | `mac/**`, `monitoring/docker-compose.yml`, `api/**`, `.github/workflows/check-mac.yml` | nothing — checks `mac/flake.lock` matches `mac/flake.nix`, evaluates the Mac Studio's nix-darwin config against that lock, lints `mac/apply`, `mac/bootstrap`, `mac/lock-screen` and the scripts in `mac/claude`, `mac/codex`, `mac/ci`, `mac/cli` and `mac/macos-signing`, runs `mac/usage`'s and `mac/diag-mcp`'s unit tests, `mac/macos-signing/test-macos-signing` (also under bash 3.2, and on a macOS runner with LibreSSL and `security import`) and `actionlint` on the release workflow template it prints and on `mac/ci/workflow-template.yml`, the diagnostics connector's Go tests with the race detector, the CI scheduler's (`mac/ci/scheduler`) formatting, vet, tests with the race detector (and again under `TZ=UTC`, `TZ=America/Los_Angeles` and `TZ=Asia/Tokyo`), `deadcode` dead code check and a darwin/arm64 build of its program in the same `go` job, the CI feed's server's (`mac/ci-feed`) formatting, vet, tests with the race detector, `deadcode` and darwin/arm64 build there too, `mac/test-apply`, `mac/cli/test-homelab` (also under bash 3.2), `mac/ci/test-runner` (the CI runner, unchanged, against stand-ins for Tart, GitHub and macOS's commands, each run serving a scheduler assignment; also under bash 3.2), `mac/ci/test-drain` (which runner phases `ci-drain` lets an apply restart; also under bash 3.2), `mac/ci/test-workflow-template` (the workflow template's runner choice, run as written against stand-ins that record any network call), `mac/ci/test-heartbeat` (that the CI heartbeat takes the *Mac CI* check down when the scheduler is not running, is stuck, has not polled Cut's queue or leaves Cut's queued jobs while a slot idles, or Cut's image is missing, and that no App's files are needed; also under bash 3.2), `mac/ci/test-build-image` (the CI image builders against a stand-in Tart: each image profile's build, Cut's setup commands and the files they leave against checked-in records, `-prev`, `--rollback` and its cut-off points, the one-build lock, and the services image per repository; also under bash 3.2), `mac/ci/test-config` (the CI agents, the scheduler's included, against checked-in records, that no entry's values reach a slot, the slots' repositories file byte for byte, the builders' file with each image profile's Xcode, that a build-only profile edit leaves the slots' file, and each of `mac/ci/repositories.nix`'s assertions), `mac/codex/test-codex` (the Studio Codex package against code mode host startup, native projectless directory creation, name collisions, settings, command rules and sandbox, on a macOS runner) and `mac/claude/test-worker-tmux` (mouse events typed at worker-shell's tmux settings), asserts ASCII-only and the executable bit, checks `mac/beszel`'s agent version matches the hub's in `monitoring/docker-compose.yml`, and evaluates and lints again with made-up hub and dashboard keys so `mac/beszel`'s and `mac/ci-feed`'s daemons are checked too. It builds the diagnostics connector's server, the CI scheduler, the CI feed's server and `mac/beszel`'s patched Beszel agent with Nix on Linux, which checks each `vendorHash` (and the agent's source hash, that its patches apply and its CPU tests), and cross-compiles the connector and the scheduler for macOS (the agent's macOS path is covered by a test that takes it on Linux), but cannot build the config, which needs a Mac. The checks run as parallel jobs that one `check` job gates on, with Nix's fetched flake inputs and Go's build cache kept between runs |
| `check-api.yml` | every pull request, its label changes and a new base; on `main`, `api/**`, `mac/ci-feed/**`, `dashboard/**` | nothing — runs `api/generate --check`, so each side's generated code is what its schema generates, shellchecks `api/generate`, and on a pull request runs `oasdiff breaking` on each schema in `api/` against the base, failing on a breaking change unless the pull request has the `breaking-api` label. `api/oasdiff-levels.txt`, read from the base, makes a new optional response field a warning, not a break, and a change to that file, to `api/generate`, `api/oapi/`, `api/tools/` or any `oapi-codegen.yaml`, or a deleted or renamed schema needs the label too ([`api/README.md`](../api/README.md)) |

Images are public, so the NAS needs no registry credential. Builds carry
provenance attestations; `obsidian-vault/scripts/deploy.sh` verifies them when `gh` is
available.

## Token permissions

Every workflow sets a top-level `permissions:`, read-only or empty, so a job
gets only what it asks for. The image builds' `build` jobs ask for
`packages: write` to push to GHCR and `id-token: write` and
`attestations: write` for the provenance attestation; `pages.yml`'s `deploy`
asks for `pages: write` and `id-token: write`. A new job that needs more than
`contents: read` asks for it in its own `permissions:`.

## Dependency updates

`.github/dependabot.yml` checks weekly and proposes a release only once it is
a week old, so a release pulled in its first days never reaches a PR.
Security updates skip that wait, once Dependabot security updates are turned
on in the repository's settings.

A person merges every major, to read its release notes and adopt what the new
version makes possible, and every GitHub Actions update, even a patch, because
an action's code runs with this repo's secrets. Minor and patch updates to Go
modules and images merge on their own once this repo has kstack's review gate
and approver app. Until then, a person merges those too. Two updates always
wait for a person, because each needs a hand edit in the same PR and the gate
holds any PR that someone other than Dependabot pushed to: `mac/diag-mcp`'s Go
modules, and Beszel, whose changelog is read first (see `monitoring/README.md`).

| Ecosystem | Covers |
|---|---|
| `github-actions` | every workflow, one grouped PR |
| `gomod` | `gmail-mcp` and `vault-mcp` in one PR, and `mac/diag-mcp` in its own: the modules with third-party requirements. A bump in `mac/diag-mcp` fails `check-mac` until `package.nix`'s `vendorHash` moves with it |
| `docker-compose` | the upstream images pinned by tag and digest in `gmail-mcp`, `vault-mcp`, `monitoring` and `mac/builds`. Beszel's hub and agent come as one PR, which fails `check-mac` until `mac/beszel/release.nix` moves to the same version |

Left out on purpose:

- **Dockerfiles.** Every base image is an `ARG` default (`ARG GO_IMAGE=...`
  then `FROM ${GO_IMAGE}`), which Dependabot's Dockerfile support does not read.
  The tools downloaded in Dockerfiles are `ARG` pins with no manifest too:
  Claude Code, supercronic, save-to-spotify, obsidian-headless and the Kokoro
  model files. Bump these by hand.
- **`daily-brief/voice/requirements.txt`.** It pins one wheel per package, by
  hash, resolved for one Python and platform with `pip download`, as its header
  says. A per-package bump would not keep that set consistent.
- **`mac/flake.lock`.** Updated monthly on the mac studio, where
  `mac/apply build` can build it, as `docs/mac-studio.md` describes. CI cannot
  build the config, so a Dependabot PR to it could not be tested before merge.
- **Images run with `docker run` in workflows** (`koalaman/shellcheck`,
  `bash`, `rhysd/actionlint`). Dependabot reads images only from Dockerfiles
  and Compose files, so bump these tags by hand.
- **`mac/macos-signing/release.yml`.** It is a template that the signing script
  prints for other repos, not a workflow here, so Dependabot does not read its
  action pins. Each repo that copies it gets its own updates.
- **The stdlib-only Go modules**, which have nothing to update.
