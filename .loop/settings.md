# Agent loop settings for this repo

Shared by every agent loop goal here (the agent-loop plugin, LOOP.md). A run copies these into its own GOAL.md at intake and then keeps its copy. Each value carries its source in square brackets.

## Repo

- Repo: ky1ejs/homelab [inferred: git remote]
- Agent guidance: AGENTS.md [inferred]
- Build and test: each stack's commands are in its own CI file under .github/; for mac/, the commands in check-mac.yml [answered 2026-12-17]
- Merge method: merge [answered 2026-12-17]
- Reverts when main breaks: ask [default]
- PR media: none yet [answered 2026-12-17]
- Workflow token: may write workflows [inferred: a workflow push on 2026-12-17 was accepted]
- Ask first: a new flake input or Go dependency; any change to the "left out" list in mac/hosts/mac-studio.nix [answered 2026-12-17]
- CI coverage: every CI file but the review gate is path-filtered, so a pull request that touches no stack's paths gets no CI and the merge gate holds it [inferred: .github/]

## Tracker

- Tool: Orca, guide trackers/orca.md [answered 2026-12-17]
- Workspace: Homelab, slug homelab, ID cmxraqfew00apgwr49ke08bed [answered 2026-12-17]
- Labels: goal cmxraqpi900argwr4fl3md1vf; follow-up cmxraqpqc00asgwr43ifxqkn9; main-fix cmxraqpxn00atgwr4jgugmfk3; loop-owned cmxraqq5d00augwr406clfnqa; blocked cmxraqqcc00avgwr4230md1wi; size:small cmxraqqk200awgwr4698wprjf; size:large cmxraqqra00axgwr4igxvewok
- Decider: Kyle, user ID cmmh64smt0000ogi7ufj8za48 [default]
- Assignment: the loop-owned label; assignee left alone [default: no separate account]
- Notify: Orca's own notification on decisions [answered 2026-12-17]

## Harness settings

- main-branch: main [inferred: git]
- branch-prefix: claude/ [answered 2026-12-17]
- merging-deploys: no [answered 2026-12-17: hl apply and the NAS's deploys are manual]
