# 0001. Extend an existing health check before adding one

Date: 2026-12-23

## Context

The homelab's alerts are Healthchecks.io checks, each made by hand, with
its own ping URL to hand to a host and its own place in the docs and in
`hl status`. PR 223 added *Mac CI queue* beside *Mac CI* and *Mac CI
scheduler*. Kyle, on 2026-12-23: "why are we making yet another
healthcheck? I would like to avoid this, we can't keep just creating them
for every little thing, we should ladder up into existing ones".

## Decision

A new alert goes onto an existing check that is about the same part of
the system and is pinged from the same place. A new check is made only
when no existing one fits, as when every candidate is read by a workflow
that the new alert must not move (`mac/ci/DESIGN.md`, D10), and the pull
request says why.

A check that carries several alerts leads each line of a failing body
with the part that failed, so its email says which.

## Consequences

Fewer checks to make, URLs to hand over and rows to read. Healthchecks.io
emails only when a check changes state, so a second fault that starts
while the check is already down sends no email of its own; it shows in
the check's log and wherever the host reports it. The first use is
`mac/ci/DESIGN.md`'s D11, the queue on *Mac CI scheduler*.

## Reopen when

A missed second email costs an outage, or a check carries so many alerts
that its email no longer says what to do.
