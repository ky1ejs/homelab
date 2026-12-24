# System diagram

The whole homelab on one page: both hosts, every stack and service this repo
runs on them, and every outside service they talk to. Each stack's own
README has the detail; this page is the map you read first.

It is drawn from the compose files, `mac/` and the docs beside this one. When
it disagrees with them, it is the diagram that is wrong — see
[`AGENTS.md`](../AGENTS.md#keep-the-system-diagram-current).

![The homelab: my devices, the ways in, the NAS and the Mac Studio with each
stack on them, and the outside services they use](system-diagram/system-diagram.png)

The PNG is generated. [`system-diagram/build.py`](system-diagram/build.py)
places every card and arrow by hand, in px, and writes it. Change the script, run it, look at the PNG, and
commit both.

## Reading it

Read it left to right: me, the ways in, the two hosts, then the outside
services. Each card is a stack or a service, not a container; the stack's
README lists its containers.

**An arrow is a flow inside the homelab**, between two of its parts. Nothing
crossing the edge of the house is an arrow. A way in is a coloured chip on
the card it reaches, and each outside service says which stacks use it.

| Mark | Means |
|---|---|
| Orange chip, *dials out to the bridge* | A Remote Control agent. It connects out to Anthropic, or to OpenAI for Codex, and the phone drives it from there. Nothing reaches in |
| Pink chip, *in through Funnel* | Public HTTPS through a Tailscale Funnel, behind WorkOS sign-in. The three MCP servers |
| Indigo chip, *on the tailnet* | `tailscale serve`, reachable only from the tailnet. No NAS stack publishes a port beyond loopback |
| Orange card | Runs a coding agent: Claude Code, and Codex too on the Mac Studio |
| Red card | Touches the Docker socket. `dashboard` acts through it; `monitoring` reads four GET routes through a proxy |
| Green card | Data at rest: the vault |
| Dashed card | On the host, not managed by this repo |
| Dashed arrow | A side effect, not a flow this repo starts |

## What it leaves out

The diagram shows what talks to what. It does not show the rules that keep
each part in its lane, and those are the point of most of this repo. Read
these before trusting an arrow's absence:

- [`docs/shared-contract.md`](shared-contract.md) — what every stack that
  touches the vault must do.
- [`obsidian-vault/ARCHITECTURE.md`](../obsidian-vault/ARCHITECTURE.md) — the
  vault stack in full, with its snapshot and backup chain.
- [`daily-brief/README.md`](../daily-brief/README.md#trust-boundary) — why the
  writing agent shares no mount with the containers that publish.
- [`docs/unifi.md`](unifi.md) — the VLANs and firewall zones the two hosts sit
  in, and the hand-made policies between them.
- [`docs/mac-studio.md`](mac-studio.md) — the tailnet policy, and each
  service's own trust boundary on the Studio.
- [`pillar/README.md`](../pillar/README.md#trust-boundary) — not drawn yet.
  The stack arrived where the PNG could not be rendered, so its card is still
  to add: a socket-holding card on the tailnet, sending through `mailer`, with
  GHCR as an outside service. Until then, its README says what it reaches.
- [`fly-mcp/README.md`](../fly-mcp/README.md#trust-boundary) — not
  drawn yet, for the same reason: a card with the Funnel chip on the NAS
  (there is room under `dashboard`, where no arrow runs), Fly.io as an
  outside service, and `fly-mcp` added to WorkOS AuthKit's users.
- [`agent-runs/README.md`](../agent-runs/README.md) — not drawn yet, for
  the same reason: a card on the NAS with no way in (it only reaches out),
  Cloudflare R2 as an outside service used by agent-runs and every runner,
  the Mac Studio's sessions among those runners.

It also does not say what is deployed: like the root README, it shows what the
repo contains. `bin/homelab status`, `hl status` and the dashboard are the
ground truth.
