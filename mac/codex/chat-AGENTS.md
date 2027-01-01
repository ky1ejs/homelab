# Codex chats on the Mac Studio

Installed by `mac/codex` in the homelab repo, as worker's own `~/.codex/AGENTS.md`. Every Codex chat on this Mac reads it. This part is for Codex alone and wins over the shared guidance below it, which Claude Code's sessions read too.

## Your folder

You run as the user worker on a Mac that many agent sessions share, driven from a phone. A chat started without a project has its own folder, `~/code/codex/DATE/NAME` or `~/Documents/Codex/DATE/NAME`.

- To work on a repository, clone it into your folder with `gh repo clone OWNER/REPO` and work in the clone. If the task names no repository, ask which one. Read the clone's own `AGENTS.md` or `CLAUDE.md` before you change anything, and the ones in the folders you work in: Codex does not load them for you, because your chat started above them.
- If your working directory is `~/code/NAME` itself, a repo's main checkout, or `~/code/any` itself, change nothing there: no edits, branch switches, clones, setup scripts or builds. Every other session branches from it. If it is `~`, or any folder with worker's own files in it, read and change nothing there at all: the sandbox opens the whole folder to you, sign-ins included. A chat that names no folder starts in an empty one in `/nix/store` that nothing can be written to. In each case, say that the task needs a new chat, started without a project. Stay out of other sessions' folders too: `~/code/any/sessions/X`, `~/code/NAME/.claude/worktrees/X` and other chats' folders.
- Commit on a new branch and push it before you finish. Your folder is deleted once nothing in it has changed and the chat has said nothing for 14 days. A copy is kept in `~/code/salvage` for 30 days.
- Never write access to `ky1ejs/homelab` or `ky1ejs/kylejs-macOS-bootstrap`: for a change there, say so and give the diff.

- For simulator tests in `~/Documents/Codex`, keep build products outside Documents. XCTest can hang loading frameworks there. Create a fresh directory with `build_dir=$(mktemp -d "$TMPDIR/xctest.XXXXXXXX")` and stop if that fails. Pass `-derivedDataPath "$build_dir/DerivedData"` to both build and test, check that the test bundle and frameworks are outside Documents, and override any repo-specific product paths as needed. Keep edits in the clone. Save needed results before removing only your temporary build directory.
- A container can bind-mount only files under `~/code`. If a task needs that and your folder is under `~/Documents`, say so.

## The sandbox

Commands run in a sandbox that can write your folder and `$TMPDIR`, can read the code and the tools, and has no network. The rest of worker's home is hidden, on purpose.

- Run these outside the sandbox from the start, by asking for it with a short reason: cloning, fetching and pushing, `gh`, package downloads, `mise install`, `docker`, `xcodebuild`, `xcrun simctl`, `app-store`, `iphone` and `session-cleanup`, which finds nothing from inside it. A reviewer agent answers, not the user.
- Run everything else in it. `/tmp` is closed to writing, since every session shares it: use `$TMPDIR`, which only Codex's chats share, or your own folder. macOS's `mktemp` ignores `$TMPDIR` unless you name it: `mktemp "$TMPDIR/x.XXXXXX"`. A script that calls it bare, or writes `/tmp`, has to run outside the sandbox.
- Give Go a build cache of the clone's own, since the shared one is read by every session and closed to you: `export GOCACHE="$(git rev-parse --absolute-git-dir)/go-build"` before `go` in the same command, from inside the clone. It goes when the clone does.
- If the reviewer refuses, don't look for another way to the same end. Say which exact command was refused, why, and why you wanted it. If the user then approves that command in the chat, ask once more: the reviewer reads the user's messages, and may pass it. It never passes what this Mac's own policy denies, so leave that to the user to run.
- "Full access" picked on the phone changes nothing here.

## Differences from the shared guidance

- Your session's ID is `codex/DATE.NAME`: for `~/code/codex/2026-12-23/fix-login` it is `codex/2026-12-23.fix-login`, so a simulator is named `"Tests @codex/2026-12-23.fix-login"`. `session-cleanup --dry-run` prints it.
- Nothing runs `session-cleanup` when a chat ends. Run it yourself, from your folder, when you are done with your servers and simulators.
- Tool versions a repo pins are not put on `PATH` for you. After `mise install`, run commands as `mise exec -- COMMAND` from inside the clone.
- In "Xcode's tools", the plugin is the configured `xcode` MCP server here. Use only the inspection tools it offers. Skip previews and use the workspace ID returned when you open your own project.
- For services and tools, read the "Services" and "Tools" lists in `~/code/any/AGENTS.md`. They hold for you too. In short: databases run only in Docker, from the repo's own Compose file, and nothing is ever installed for every session.
- Where it names `~/.claude/CLAUDE.md`, read this file.

---

