# 0003. Codex Remote Control from the CLI, under launchd

Date: 2026-12-23

## Context

Kyle wants the Mac Studio to take remote Codex sessions as it takes remote
Claude Code ones. OpenAI documents two ways to drive a Mac's Codex from a
phone: the ChatGPT desktop app, and the Codex CLI's own remote control.
OpenAI's guide starts with the desktop app. Kyle, on 2026-12-23: "I want to
do something more container based like we have with claude code remote
control rather than having to manage the lifecycle of a desktop app".

## Decision

`mac/codex` runs the CLI's server, `codex app-server --remote-control`, as a
launchd agent in worker's session, at the version `mac/codex/package.nix` selects, and
extends the Claude setup's heartbeat, sweep and `session-cleanup` rather
than adding its own.

Two choices within it:

- **`codex app-server`, not `codex remote-control start`.** `start` leaves a
  daemon running that updates itself, outside both launchd and the pin.
  `codex remote-control --no-daemon` stays in the foreground, but on a
  private socket that `codex remote-control pair` cannot reach.
- **A sandbox, though Claude's sessions have none.** Claude's Bash sandbox
  blocks CoreSimulator, so they run without one, behind a classifier. Codex
  can run a single command outside its sandbox once a reviewer agent passes
  it, so it keeps one: a chat's ordinary commands get no network and cannot
  read worker's secrets. The sandbox lists what may be read. With a list of
  what may not, Codex 0.167.1 refuses to leave the sandbox at all, and no
  simulator could run.

Rejected: the desktop app, which needs its own sign-in and updates and a
window in worker's session; and SSH from the laptop's Codex, which needs the
laptop.

## Consequences

What worker runs outside the sandbox treats a chat's folder as untrusted: the
sweep goes by its age and never runs git in it, so a chat's pushed work stays
on disk for 14 days where a Claude session's goes after 4.

The monthly flake pin originally supplied Codex 0.167.1. On 2026-12-24
we added a temporary floor of 0.180.0 for Desktop's native projectless
directory creation RPC. This leaves Claude and CI on the existing lock.
The monthly pin supplies Codex again when it catches up. An update can
change its remote control, its log lines (which the heartbeat reads) or its
settings, so `mac/codex/test-codex` runs the pinned version against the
settings in CI. Its connection is not tested there: the heartbeat finds that
broken after an apply.

A phone was paired with a server started by hand on 2026-12-23, with this
command and version, and ran a chat.

## Reopen when

OpenAI drops the CLI's remote control or limits it to the desktop app, or
Codex can hold back listed paths and still run a command outside its
sandbox.
