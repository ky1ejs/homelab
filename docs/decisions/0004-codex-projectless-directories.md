# 0004. A temporary Codex version floor for projectless chats

2026-12-24. Supersedes only the version source in
[0003](0003-codex-remote-control-from-the-cli.md). The CLI, launch agent
and managed permissions stay in place.

Desktop build 43690 failed to resolve a remote chat folder in its fallback
path. The locked Codex 0.167.1 lacks the native `fs/createUniqueDirectory`
operation. Moving the shared unstable pin would also change Claude and CI.

[The package](../../mac/codex/package.nix) selects the checksum-pinned
Apple Silicon release 0.180.0 until the lock supplies that version or newer.
[Upstream published it](https://github.com/openai/codex/releases/tag/rust-v0.180.0)
on December 23 at 01:47 UTC. Allow seven days before deployment, through
December 30 at 01:47:07 UTC. This is a compatibility change.

Remove the override once the monthly pin catches up and passes the same
macOS tests. Revisit the diagnosis if Desktop still takes the fallback
after the [live checks](../mac-studio.md#still-to-test-1).

## 2026-12-26. Keep the pin for the first mobile turn

Matching the version alone no longer suffices. The legacy workspace
selector on a message fails after thread creation succeeds. Build the
CLI with [the worker patch](../../mac/codex/worker-workspace.patch)
and retain the matching release helpers. Switching back automatically
would drop that fix. Return to nixpkgs once the unpatched package passes
`test-codex` and a new phone chat can run `pwd` with automated review.
