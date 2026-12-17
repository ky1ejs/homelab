# CI

Each stack has its own path-filtered workflow, so a change to one cannot
rebuild or republish another.

| Workflow | Triggers on | Publishes |
|---|---|---|
| `build-obsidian-vault.yml` | `obsidian-vault/**` (excluding markdown) | `ghcr.io/<owner>/homelab/obsidian-vault` |
| `build-vault-mcp.yml` | `vault-mcp/**` (excluding markdown) | `ghcr.io/<owner>/homelab/vault-mcp` |
| `build-gmail-mcp.yml` | `gmail-mcp/**` (excluding markdown) | `ghcr.io/<owner>/homelab/gmail-mcp` |
| `build-fly-mcp.yml` | `fly-mcp/**` (excluding markdown) | `ghcr.io/<owner>/homelab/fly-mcp` |
| `build-dashboard.yml` | `dashboard/**` (excluding markdown) | `ghcr.io/<owner>/homelab/dashboard` |
| `build-monitoring.yml` | `monitoring/**` (excluding markdown) | `ghcr.io/<owner>/homelab/monitoring` (the weekly reporter; Beszel's images are upstream, pinned by digest) |
| `build-mailer.yml` | `mailer/**` (excluding markdown) | `ghcr.io/<owner>/homelab/mailer` (the send-only SMTP relay every stack mails through) |
| `build-daily-brief.yml` | `daily-brief/**` (excluding markdown, except `agent-instructions.md`, which ships in the image) | `ghcr.io/<owner>/homelab/daily-brief` (the writer, the voice job and the publisher; the build runs the voice tests and reads one sentence aloud with the real model) |
| `build-pillar.yml` | `pillar/**` (excluding markdown) | `ghcr.io/<owner>/homelab/pillar` (the deploy agent only: Pillar's service image comes from ky1ejs/pillar's own workflow, which the agent verifies). Before the build it lints and tests `pillar/scripts/preflight.sh`, runs the agent's Go tests with the race detector, and checks the compose file |
| `pages.yml` | `pages/**` | GitHub Pages, from `main` only (a pull request runs just the packaging step): the static files in `pages/`, nothing else. Today that is `pages/obsidian/`, which opens an `obsidian://` link from an `https` one so agents can give tappable note links (see its `index.html`). Needs Pages' source set to "GitHub Actions" once in the repo's settings |
| `e2e-monitoring.yml` | `monitoring/**` (excluding markdown), `bin/homelab` | nothing — runs `homelab setup monitoring` against the pinned images and asserts the trust-boundary tables |
| `shellcheck-bin.yml` | `bin/**`, `dotfiles/**`, `.github/scripts/autorun-test.sh` | nothing — lints, asserts ASCII-only and the executable bit, and tests `homelab autorun`'s edits to `autorun.sh` against a stand-in directory |
| `check-mac.yml` | `mac/**`, `monitoring/docker-compose.yml`, `.github/workflows/check-mac.yml` | nothing — checks `mac/flake.lock` matches `mac/flake.nix`, evaluates the Mac Studio's nix-darwin config against that lock, lints `mac/apply`, `mac/bootstrap`, `mac/lock-screen` and the scripts in `mac/claude`, `mac/ci`, `mac/cli` and `mac/macos-signing`, runs `mac/usage`'s and `mac/diag-mcp`'s unit tests, `mac/macos-signing/test-macos-signing` (also under bash 3.2, and on a macOS runner with LibreSSL and `security import`) and `actionlint` on the release workflow template it prints, the diagnostics connector's Go tests with the race detector, `mac/test-apply`, `mac/cli/test-homelab` and `mac/claude/test-worker-tmux` (mouse events typed at worker-shell's tmux settings), asserts ASCII-only and the executable bit, checks `mac/beszel`'s agent version matches the hub's in `monitoring/docker-compose.yml`, and evaluates and lints again with a made-up hub key so `mac/beszel`'s daemon is checked too. It builds the diagnostics connector's server with Nix on Linux, which checks its `vendorHash`, and cross-compiles it for macOS, but cannot build the config, which needs a Mac. The checks run as parallel jobs that one `check` job gates on, with Nix's fetched flake inputs and Go's build cache kept between runs |
| `loop-review.yml` | every pull request, and each review on one | nothing: sets the `loop-review` commit status on the pull request's head from the newest cold review's verdict, for an agent loop (the agent-loop plugin's `templates/ci/loop-review.yml`, copied unchanged). Main's ruleset requires that status, so a loop's pull request merges only once a cold review has cleared its current changes. A pull request outside a loop needs the same review, or a person with bypass |

Images are public, so the NAS needs no registry credential. Builds carry
provenance attestations; `obsidian-vault/scripts/deploy.sh` verifies them when `gh` is
available.
