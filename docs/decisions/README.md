# Decision records

One short record per settled choice that holds across the repo: its
context, the choice, the reason, the date and what would reopen it. A
changed decision gets a new record that supersedes the old one, and the
old one stays. A stack's own choices stay in its own record, such as
`obsidian-vault/DECISIONS.md` or `mac/ci/DESIGN.md`.

| Record | Choice |
|---|---|
| [0001](0001-extend-an-existing-health-check.md) | A new alert extends an existing Healthchecks.io check before a new check is made |
| [0002](0002-ci-feed-pulled-over-the-lan.md) | The NAS pulls the Mac Studio's CI figures over the LAN, from a listener that answers only the dashboard's key |
| [0003](0003-codex-remote-control-from-the-cli.md) | Codex Remote Control runs from the CLI under launchd, not the desktop app, and keeps its sandbox |
| [0004](0004-codex-projectless-directories.md) | Codex uses a temporary 0.180.0 floor until the monthly pin catches up, superseding 0003 on versions only |
