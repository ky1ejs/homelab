# 0002. The NAS pulls the Mac Studio's CI figures over the LAN

Date: 2026-12-23

## Context

Kyle wants the Mac Studio's CI figures (the slots, each entry's queue,
waits over the day and week) on the NAS dashboard, and later on home
screens such as an ESPHome display, "as long as security concerns are
managed". The figures live on the Studio, in mac/diag-mcp's collector.
Asked how they should reach the NAS, he answered: "doesn't the NAS
already collect beszel data from the studio? Can't we re-use that
approach?"

Beszel's approach (`mac/beszel`): the hub on the NAS connects to
`192.168.40.2:45876`, the agent runs as `nobody`, listens on the LAN
address alone and answers only the hub's public key, and the gateway lets
only the NAS reach the port. The Studio starts nothing. Beszel's agent
cannot carry these figures itself: its stats are a fixed set of fields.

## Decision

`mac/ci-feed` is a second listener built the same way, on
`192.168.40.2:45877`, but as `_cifeed`, a hidden user of its own rather
than Beszel's `nobody`: anything running as `nobody` could otherwise read
the server's key, or stop the server and take its port, and answer the
dashboard as the Studio. One read-only endpoint, `GET /v1/ci`, declared in `api/ci-feed.yaml`, with the server's and the
dashboard's code generated from it. The caller proves a key in TLS 1.3:
the Studio holds only the dashboard's public key
(`mac/keys/dashboard-ci.pub`) and its own server key, which it makes and
never sends anywhere; the dashboard holds its private key in its `.env`
and pins the server's public key. Neither side checks a certificate
chain.

The feed carries numbers, the scheduler's entry names, repository names
and runner phase words, each against a pattern, and nothing else: no job
or branch name, no log or error text, no path. The collector writes it,
and the server decodes it strictly into the schema's types and checks
every pattern again before it answers.

## Why, over the other ways

- **The tailnet** (`tailscale serve` on the Studio's host node): no
  gateway rule, but whether a NAS container reaches a `100.x` address
  through QTS's Tailscale was never checked, and the Studio's host node
  would gain a service that every grant to it reaches. The LAN path is the
  one Beszel already proves works from a NAS container.
- **SSH on port 22,** already allowed: a forced-command key on `kylejs`,
  the Studio's only admin account. A mistake in that key's restrictions is
  an admin login.
- **The Studio pushing to the NAS:** the Studio can start nothing towards
  the NAS, and a receiving endpoint is a write that something would have
  to authenticate.
- **A listener with no authentication:** the NAS routes the tailnet to
  `192.168.40.2`, so a gateway rule naming the NAS also lets every tailnet
  device through. The port's own key check has to be enough.
- **Beszel's sensors or a patched agent:** smuggling queue counts through
  temperature fields, or growing the patch set the agent already carries.

## Consequences

One more gateway rule, NAS to `192.168.40.2:45877`, made by hand like
Beszel's. One more key pair to make on setup and to rotate by replacing
both halves. The dashboard's web role, which parses untrusted HTTP, holds a
key that reads these figures and nothing else. Home screens read the
figures through the NAS, never from the Studio directly, so the Studio's
port keeps one caller.

## Reopen when

The figures need to reach a device the NAS cannot relay to, the gateway
can no longer tell the NAS from other callers, or a field needs free text.
