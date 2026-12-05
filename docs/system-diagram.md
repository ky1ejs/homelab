# System diagram

The whole homelab on one page: both hosts, every stack and service this repo
runs on them, and every outside service they talk to. Each stack's own
README has the detail; this page is the map you read first.

It is drawn from the compose files, `mac/` and the docs beside this one. When
it disagrees with them, it is the diagram that is wrong — see
[`AGENTS.md`](../AGENTS.md#keep-the-system-diagram-current).

```mermaid
%%{init: {"theme": "base", "flowchart": {"curve": "basis", "nodeSpacing": 22, "rankSpacing": 70, "padding": 14}, "themeVariables": {"fontFamily": "ui-sans-serif, system-ui, -apple-system, sans-serif", "fontSize": "14px", "lineColor": "#94a3b8", "edgeLabelBackground": "#ffffff"}}}%%
flowchart LR
    subgraph me["Me"]
        direction TB
        phone["📱 iPhone<br/><small>Claude · Obsidian</small>"]
        laptop["💻 MacBook<br/><small>Obsidian · SSH · Screen Sharing</small>"]
    end

    subgraph doors["Ways in"]
        direction TB
        anthropic["<b>Anthropic</b><br/><small>Remote Control bridge · claude.ai</small>"]
        funnel["<b>Tailscale Funnel</b><br/><small>internet → MCP servers<br/>OAuth through WorkOS</small>"]
        tailnet["<b>Tailnet</b><br/><small>tailscale serve · SSH</small>"]
    end

    subgraph hosts[" "]
        direction TB
        subgraph nas["🗄️  QNAP NAS  ·  IoT VLAN 3  ·  192.168.3.2"]
            direction TB
            vaultstack["<b>obsidian-vault</b><br/><small>vault-claude: vault, no web<br/>vault-research: web, no vault<br/>sync · snapshots · backups</small>"]
            vault[("/vault")]
            vaultmcp["<b>vault-mcp</b><br/><small>the vault as an MCP server</small>"]
            gmailmcp["<b>gmail-mcp</b><br/><small>send as a verified alias</small>"]
            brief["<b>daily-brief</b><br/><small>write → voice → podcast → email</small>"]
            mailer["<b>mailer</b><br/><small>the one Gmail send credential</small>"]
            mon["<b>monitoring</b><br/><small>Beszel hub · alerts · weekly report</small>"]
            dash["<b>dashboard</b><br/><small>status · deploy · restart</small>"]
            sock{{"Docker socket"}}
            ha["home-assistant · esphome · matter-server<br/><small>not in this repo</small>"]
        end

        subgraph mac["🖥️  Mac Studio  ·  VLAN 5  ·  192.168.40.2"]
            direction TB
            rc["<b>Remote Control</b><br/><small>worker's Claude sessions for iOS apps</small>"]
            ship["<b>app-store · builds</b><br/><small>TestFlight · ad hoc installs</small>"]
            ci["<b>iOS CI</b><br/><small>2 Tart VM runner slots</small>"]
            diag["<b>diag-mcp</b><br/><small>read-only diagnostics</small>"]
            mbeszel["<b>beszel-agent</b><br/><small>read by the NAS's hub<br/>over SSH :45876</small>"]
        end
    end

    subgraph out["Outside services"]
        direction TB
        osync["Obsidian Sync"]
        web(("the web"))
        google["Google<br/><small>Gmail · Drive</small>"]
        spotify["Spotify"]
        hc["healthchecks.io"]
        github["GitHub<br/><small>Actions · GHCR</small>"]
        asc["App Store Connect"]
    end

    phone --> anthropic
    phone & laptop --> tailnet

    anthropic <-->|sessions dial out| vaultstack
    anthropic <-->|sessions dial out| rc
    anthropic --> funnel
    funnel --> vaultmcp & gmailmcp & diag
    tailnet --> dash & mon & ship

    vaultstack --> vault
    vaultmcp --> vault
    vaultstack <--> osync
    vaultstack -->|research| web
    vaultstack -->|backups| google
    gmailmcp --> google

    brief -->|news| web
    brief --> spotify
    brief -->|internal net| mailer
    mon -->|internal net| mailer
    mailer -->|gmail.send| google
    mon -.->|heartbeat| hc

    dash --> sock
    mon -->|4 GET routes| sock
    sock -.- ha
    dash -->|pulls images| github

    rc --> ship
    ship --> asc
    ci <--> github

    classDef device fill:#ede9fe,stroke:#7c3aed,color:#2e1065,stroke-width:1.5px
    classDef door   fill:#fce7f3,stroke:#db2777,color:#500724,stroke-width:1.5px
    classDef agent  fill:#fef3c7,stroke:#d97706,color:#451a03,stroke-width:1.5px
    classDef svc    fill:#dbeafe,stroke:#2563eb,color:#172554,stroke-width:1.5px
    classDef priv   fill:#fee2e2,stroke:#dc2626,color:#450a0a,stroke-width:2px
    classDef store  fill:#dcfce7,stroke:#16a34a,color:#052e16,stroke-width:1.5px
    classDef ext    fill:#f1f5f9,stroke:#64748b,color:#0f172a,stroke-width:1.5px
    classDef ghost  fill:#ffffff,stroke:#94a3b8,color:#64748b,stroke-dasharray:4 3

    class phone,laptop device
    class anthropic,funnel,tailnet door
    class vaultstack,brief,rc agent
    class vaultmcp,gmailmcp,mailer,mon,ci,ship,diag,mbeszel svc
    class dash,sock priv
    class vault store
    class osync,google,spotify,github,asc,hc,web ext
    class ha ghost

    style hosts fill:none,stroke:none
    style me    fill:#faf5ff,stroke:#c4b5fd,color:#4c1d95
    style doors fill:#fdf2f8,stroke:#f9a8d4,color:#831843
    style nas   fill:#f8fafc,stroke:#334155,stroke-width:2px,color:#0f172a
    style mac   fill:#f8fafc,stroke:#334155,stroke-width:2px,color:#0f172a
    style out   fill:#ffffff,stroke:#94a3b8,stroke-dasharray:5 4,color:#334155
```

## Reading it

Read it left to right: me, the ways in, the two hosts, then the outside
services they call. Each box is a stack or a service, not a container; the
stack's README lists its containers.

| Colour | Means |
|---|---|
| Purple | My devices |
| Pink | The ways in. The Remote Control agents dial out to Anthropic's bridge; the MCP servers are reached through a Funnel; the dashboard, monitoring and ad hoc builds through `tailscale serve` on the tailnet. No NAS stack publishes a port beyond loopback |
| Amber | Runs a Claude Code agent |
| Blue | Every other stack or service this repo runs |
| Red | Touches the Docker socket. `dashboard` can act through it; `monitoring` gets four GET routes through a proxy |
| Green | The vault on disk |
| Grey | Outside services, and the containers on the NAS this repo does not manage |

A dotted line is a side effect or a read-only view, not the main flow of data.
The beszel hub's pull from the Mac Studio's agent is written in the agent's
box rather than drawn, because an edge from the NAS into the Mac pulls the
two hosts out of line.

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

It also does not say what is deployed: like the root README, it shows what the
repo contains. `bin/homelab status`, `hl status` and the dashboard are the
ground truth.
