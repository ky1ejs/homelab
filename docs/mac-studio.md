# The Mac Studio

The homelab's second host: a Mac Studio (M5 Max, 64 GB, 1 TB) for Cut's iOS
CI, Claude and Codex Remote Control sessions that build and test iOS, and
local models.
The plan, the reasoning and the rejected options live in the decision record
in the vault, *DR 2026-11-10 Mac build server for homelab*. This page is the
runbook for what is built.

When a step here turns out different on the host, correct the page against
the host, the same rule [`host.md`](host.md) follows.

| | |
|---|---|
| Hardware | Mac Studio, M5 Max (18-core CPU, 40-core GPU), 64 GB, 1 TB, Apple silicon |
| Admin user | `kylejs`, created by Setup Assistant |
| Config | [`mac/`](../mac/): a nix-darwin flake with one host, `mac-studio` |
| Dotfiles | [kylejs-macOS-bootstrap](https://github.com/ky1ejs/kylejs-macOS-bootstrap), checked out at `~/kylejs-macOS-bootstrap` and linked with its `link.sh` |
| Day one | [`mac/bootstrap`](../mac/bootstrap), then the steps below |
| Apply | `hl apply` on the Mac, which pulls `~/homelab` and the dotfiles, then runs `~/homelab/mac/apply`. See [The homelab command](#the-homelab-command) |
| Access | Tailscale node `mac-studio.tail3df177.ts.net`, tagged `tag:mac-studio`. SSH over the tailnet is Tailscale SSH; SSH on the LAN takes keys only. Remote Management (Screen Sharing or Apple Remote Desktop) logs in with the account password |
| Unlock | `ssh ms-unlock` after any restart but `fdesetup authrestart`, then log `worker` in with Screen Sharing. See [FileVault](#filevault) |
| Remote Claude | `worker`'s Remote Control server for Cut, the `cut` environment. See [Claude Remote Control](#claude-remote-control) |
| Remote Codex | `worker`'s Codex server, one host for every chat from the ChatGPT app. See [Codex Remote Control](#codex-remote-control) |
| Shipping apps | `app-store`, which signs any app and uploads it to TestFlight with an App Store Connect key in worker's home. See [Building and shipping apps](#building-and-shipping-apps) |
| Ad hoc builds | `app-store adhoc` builds any iOS app and prints a link that installs it on a registered iPhone, served to the tailnet only. See [Ad hoc builds](#ad-hoc-builds) |
| iPhone | One iPhone cabled to the Studio, for the sessions to install and test on, one session at a time through `iphone`. See [The iPhone](#the-iphone) |
| Shared CI | Two Tart VM runner slots for GitHub Actions, as `worker`: Cut's iOS jobs, and any repository [onboarded](#onboarding-a-repository) since. See [Shared CI](#shared-ci) |
| Simulators | simslim slims every simulator `worker` boots, to about 2.3 GB from about 13; `sim-full NAME` makes one full. See [Claude Remote Control](#claude-remote-control) |
| Docker | Colima, one Linux VM as `worker`, for the sessions' Compose services. See [Linux containers](#linux-containers) |
| Usage | `mac-usage report`: CI minutes, agent hours, host load and power, and what they would have cost hosted. See [Usage and cost](#usage-and-cost) |
| Diagnostics connector | A read-only MCP server that answers an agent's questions about disk, memory, CI and Docker from a snapshot root collects, through Funnel behind WorkOS sign-in. A scheduled agent reads it too and turns what takes the disk into PRs here. See [Diagnostics connector](#diagnostics-connector) |
| Monitoring | The NAS's Beszel hub reads its agent: alerts when it is off or its disk fills, and a weekly email. See [Monitoring](#monitoring) |
| CI feed | The CI figures the NAS dashboard shows, served read-only on the LAN to the dashboard's key alone, as Beszel's agent is to the hub's. See [CI feed](#ci-feed) |
| LAN | Its own VLAN and firewall zone, *Mac Studio*: `192.168.40.2`, `mac-studio.lan`. See [The network](#the-network) |

## The homelab command

`homelab`, or `hl`, is the mac studio's management command, the
counterpart of the NAS's [`bin/homelab`](../bin/homelab). It puts the
commands below behind one name, and adds `status`, `logs` and `ci`. Every
command it wraps still works by its own name, and the rest of this page
still shows them that way. [`mac/cli`](../mac/cli/) installs it on `PATH`
for both users, so `ssh -t ms hl status` works from the laptop or the
phone.

```sh
ssh -t ms hl status
```

| Command | Runs | As |
|---|---|---|
| `hl status` | The host (uptime, console user, load, memory pressure, swap, free disk), the config (applied commit against the checkout and `origin/main` as of the last fetch), each of worker's launchd agents, the CI slots, the heartbeats' last results ([the console check](#the-console-check)'s, then worker's, the CI scheduler check's among them), and the root daemons (`tailscaled`, `lock-screen`, `console-heartbeat`, `mac-usage`, `mac-diag-collect`, `mac-diag-disk`, `mac-diag-mcp`, `beszel-agent`, `mac-ci-feed`) | either |
| `hl logs [name] [-f] [-n <lines>]` | `tail` of worker's logs and the root daemons'. No name lists them. A name matches worker's `<name>.log`, `claude-rc-<name>.log` or `ci-<name>.log`, so `hl logs cut` and `hl logs runner-1` work. The root daemons' `/var/log` logs are `daemon-<name>`, such as `hl logs daemon-mac-usage`, because `mac-usage` has a log in each place | either |
| `hl usage [args]` | `mac-usage report [args]`, so `hl usage --since 2026-11-17` | either |
| `hl ci status` | The scheduler (its agent, its last pass against 3 of its intervals and at least 5 minutes, each entry's last poll against 10 minutes and how long it has wanted a runner, holds, the last error), each slot's phase and drain hold with its job's repository and runner name on a row of its own, each entry's images and their `-prev`, and free disk. Read from [the scheduler](#the-scheduler)'s and the runners' files. Exits 1 when a row says FAIL, as `hl status` does | either |
| `hl ci queue` | Each entry's wait for a runner, from `scheduler.health`'s `want` line: how long it has had more queued jobs than runners waiting, as of its last poll. Then, from `scheduler.queue`, how many queued jobs it had at that poll and how long the oldest has waited: trusted jobs on its label, the ones the scheduler counts, which on hold are all waiting on the hold. Also a slot's assignment not yet taken, and holds. The jobs themselves are in the repository's Actions tab | either |
| `hl ci repositories` | The configured entries, from the slots' JSON file `mac/ci/repositories.nix` writes from `mac/ci/settings.nix`: repository, scope, profile and image, label, priority, slot cap | either |
| `hl ci drain <slot> [minutes]` | `hl drain wait` | either |
| `hl ci resume <slot>` | `hl drain release` | either |
| `hl ci usage [--since <date>] [--json]` | `mac-usage ci`: CI minutes and the GitHub-hosted cost of them, by repository. See [Usage and cost](#usage-and-cost) | either |
| `hl apply [args]` | `~/homelab/mac/apply --pull [args]`, which pulls both checkouts, then applies. `--no-pull` applies them as they stand. The rest go to `mac/apply`: `build`, `--no-wait`, `--wait-minutes <n>`. `--pull` is still taken | kylejs |
| `hl update` | `git pull --ff-only` in `~/homelab` and the dotfiles checkout, with no apply | kylejs |
| `hl git <args>` | `git` in `~/homelab` | kylejs |
| `hl shell` | `worker-shell` | kylejs |
| `hl relogin` | `relogin` | kylejs |
| `hl image build [profile] [--source <img>]` | `build-image`: the profile's CI image, Cut's `ios` by default | worker |
| `hl image build --rollback <profile>` | `build-image --rollback`: swap the profile's image with its `-prev` | worker |
| `hl image services [repository] [--source <img>]` | `build-services-image`: the repository's Linux image for Docker, Cut's by default | worker |
| `hl drain wait <slot> [minutes]` | `ci-drain wait dev.kylejs.ci-runner-<slot> <minutes> hl`, 45 minutes by default, the apply's wait, under its own holder name, `hl`. The slot takes no new job for up to the minutes plus 5. It returns once the slot's current job, if any, has ended, and says when the hold ends; `hl drain release` ends it sooner. If the job outlasts the wait, it releases the slot and exits 1 | either |
| `hl drain release <slot>` | `ci-drain release` for the slot's `hl` hold and an apply's, as a cut-off apply leaves. Never `build-image`'s, which it renews every minute while it uses the slot | either |

Which user runs what:

- **kylejs**, over SSH. Worker's agents, logs and CI state sit in worker's
  home, which only worker and root can read, so `status` and `logs` read
  them as worker through `sudo -u worker`, and only `launchctl print` runs
  as root. Use `ssh -t` so `sudo` can ask for the password, once per run. Without a terminal, `status` shows the rest and says what it
  left out. `drain` runs `ci-drain` as worker through `sudo`, as an apply
  does.
- **worker**, in `hl shell`. worker has no `sudo`, so it runs only its own
  parts. `image build` and `image services` must run here, because the VMs need worker's login
  session. The commands that touch kylejs's checkouts, or need `sudo`,
  refuse to run as worker and name the right user.

`hl status` exits 1 when any row says FAIL, so a script can check it. It
reads and changes nothing: it does not fetch, so `origin/main` is as of the
last fetch, which it dates, and it takes no git lock. A CI slot counts only
while its runner agent runs, and a phase written before the last restart
shows as such.

When there is nothing to read, `hl ci` says so and exits 0: with no entry
in the slots' JSON file, `ci status`, `ci queue` and `ci repositories` say
no repositories are configured; with no `scheduler.health` yet, `ci status`
and `ci queue` say the scheduler has not run. A slots' JSON file that jq
can't read is an error of those three, exit 1, never "no entries".
`ci drain` and `ci resume` note any of these and hold or release the slot
all the same, since a hold works on the slot's runner whoever assigns it.

It does not wrap `session-cleanup`. That is the agent sessions' own command,
run from a session's folder, and their permission rule names it exactly
([Fresh main, and any repo](#fresh-main-and-any-repo)), so a second name for
it would route around that rule. It does not restart the Mac or unlock it
either: see [FileVault](#filevault).

`mac/cli/homelab` is the script. `mac/cli/default.nix` fills in the user
names, the paths, the CI slots, the drain minutes and the slots' JSON file
from the rest of the config, so a slot or an entry added in `mac/ci` shows
in `hl status`, `hl drain` and `hl ci` with no change to the script. The disk and swap thresholds, the heartbeats'
interval and the daemon list are copied by hand, and each source says so. CI runs it against stand-ins for macOS's commands
(`mac/cli/test-homelab`), which checks its parsing and user checks, not
that macOS still prints what the stand-ins copy.

## What phase 1 sets, and what it leaves alone

[`mac/hosts/mac-studio.nix`](../mac/hosts/mac-studio.nix) sets:

- the host name `mac-studio`, the New York time zone, Nix with flakes, weekly
  store garbage collection;
- Remote Login on, **with password and keyboard-interactive login off**, so SSH
  takes keys only. The keys are [`mac/keys/kylejs.pub`](../mac/keys/kylejs.pub);
- `tailscaled` as a launchd daemon, so the Mac is on the tailnet before anyone
  logs in, restarted by launchd if it exits. With Tailscale SSH on (day one,
  step 8) it answers port 22 on the tailnet address itself, so the keys above
  guard LAN SSH only;
- never sleep, disks never sleep, the display never sleeps on its own
  (since 2026-12-09, see [The console check](#the-console-check)), restart
  after a power failure or a freeze, plus `pmset` settings nix-darwin has no
  option for (standby, Power Nap, wake on LAN);
- no automatic macOS updates, while security responses and XProtect data still
  install themselves;
- no guest account;
- a launchd daemon, [`mac/lock-screen`](../mac/lock-screen), that locks the
  screen when a Screen Sharing or Apple Remote Desktop session ends and when
  someone is logged in at the console. See [The screen lock](#the-screen-lock);
- a launchd daemon, [`mac/console-heartbeat`](../mac/console-heartbeat), that
  tells Healthchecks.io whether worker is logged in. See
  [The console check](#the-console-check);
- command-line tools from Nix, pinned in `mac/flake.lock`, among them the
  default toolchains for worker's sessions (Node, Bun, Go, uv and
  shellcheck; see [Tool versions a repo pins](#tool-versions-a-repo-pins)),
  and `xcodes`: nixpkgs wraps it with `aria2`, which speeds up the Xcode
  download;
- GUI apps from Homebrew: Ghostty, as a cask in `/Applications`. Nix would
  put an app in a separate `/Applications/Nix Apps` folder, and nix-darwin's
  check of that folder then stops every apply over SSH. Anything installed
  with `brew` by hand and not listed is removed at the next apply;
- the Dock: Safari, Ghostty, Activity Monitor, System Settings and Xcode, with
  no recent apps. Each apply resets it to that list. Xcode's tile points at
  `/Applications/Xcode.app`, the link `mac/bootstrap` makes to the pinned
  version, so it shows a question mark until that step has run;
- the wallpaper, [`mac/wallpaper/mac-studio-dark.png`](../mac/wallpaper/),
  set by `desktoppr` from a launchd agent at each login. A wallpaper picked by
  hand lasts until the next login. The wallpaper's README says how to remake
  it from kylejs-site's design tokens.

Xcode is pinned in [`mac/xcode-version`](../mac/xcode-version), to the
version Cut's CI builds with. `mac/bootstrap` installs it with `xcodes`, with
standard and Duo iOS simulators and the Metal toolchain, and links it at
`/Applications/Xcode.app`. The config cannot do this: `xcodes` signs in to
Apple's developer site with an Apple ID.

For an existing Studio, run `~/homelab/mac/ios-runtimes` as `kylejs`
after updating the checkout. Bootstrap runs the same check. It reads
`supportedDeviceTypes` from `xcrun simctl list runtimes --json`, downloads
the current iOS runtime if Duo support is missing, then requests iOS 27.0
if iPhone 18 Pro support is missing. It fails if either model still lacks
an available runtime. iOS 27.1 build 24A94425 supports only iPhone Duo.
For every project, use iPhone 18 Pro for development, tests and screenshots
unless the user explicitly requests another device. Use the newest compatible
runtime and keep the session suffix on simulator names.

Nix keeps `trusted-users` at root alone. A trusted user can hand the daemon
options it runs as root, so trusting `kylejs` would make anything running as
`kylejs` root without sudo.

This repo holds no dotfiles. Fish, starship and git come from
kylejs-macOS-bootstrap, the same files the laptop uses: the Studio checks it
out and runs its `link.sh`, which links `Dotfiles/` and `bin/` into the home
directory and does nothing else. An edit on either Mac reaches the other with
a commit and a `git pull`, with no rebuild. What differs per machine goes in
`~/.config/git/config.local`, which git does not track.

That repo's `install.sh` is **not** run here: it installs GUI apps, writes
Dock and Finder plists, asks questions, and waits for an Xcode from the App
Store, where this host pins Xcode by version. nix-darwin installs the tools the
dotfiles expect (`starship`, `git-lfs`).

Left out, on purpose:

| Not set | Why |
|---|---|
| FileVault | On, turned on by hand: it needs a password, which does not belong in a config. See [FileVault](#filevault) |
| Auto-login | Off, because macOS turns it off when FileVault is on. After a restart, `worker` logs in with Screen Sharing |
| An Apple Account | Signed in by hand, for Find My. nix-darwin cannot sign in, nor turn off the keychain sync that [The network](#the-network) needs off |
| Remote Management | macOS only turns it on in System Settings, and runs it or Screen Sharing, not both. It logs in with the account password, not a key |
| The screen lock's delay | Since macOS 13 it needs the admin password or an MDM profile, so `mac/bootstrap` sets it. The config adds the daemon that relies on it |
| Creating the `worker` user | FileVault takes only a user created with an admin password. By hand, in [Claude Remote Control](#claude-remote-control) |
| Local models | Phase 5 |
| The login shell | nix-darwin only sets shells for users it creates. `chsh` once, below |
| Commit signing | The laptop signs with GPG; this host holds no signing key, so its `config.local` turns signing off |

## Before day one

1. **Public key.** [`mac/keys/kylejs.pub`](../mac/keys/kylejs.pub) holds the
   public half of the laptop's key for the Studio, made in 1Password. To add
   or replace one, print the keys 1Password's agent serves (plain `ssh-add -L`
   asks the macOS agent instead and finds none):

   ```sh
   SSH_AUTH_SOCK="$HOME/Library/Group Containers/2BUA8C4S2C.com.1password/t/agent.sock" ssh-add -L
   ```

   With no key in the file the config warns on every apply, and LAN SSH is
   closed because password login is off. Over the tailnet, Tailscale SSH
   checks the device's tailnet identity instead of a key, so the phone needs
   no SSH key at all and every key stays in 1Password.
2. **Tailscale policy.** The tailnet runs the default allow-all policy, so a
   tag on its own restricts nothing. First look at the admin console's
   Machines page for devices shared into or out of the tailnet: the rules
   below use `autogroup:member`, which leaves out users who reach a device
   through sharing. Add any such user to `src`.

   Then delete the `acls` block, and the `ssh` block if the file has one,
   and add every block below at the top level of the file: the
   `tag:mac-studio` entry in `tagOwners`, then `grants`, `postures`, `ssh`,
   `tests` and `sshTests`. Keep the existing `tagOwners` entries and the
   `nodeAttrs` that turn Funnel on. Without `postures` the save fails with
   *SSH rule referenced unknown posture "posture:apple"*:

   ```jsonc
   "tagOwners": {
     // keep the existing tag:vault-mcp and tag:gmail-mcp entries
     "tag:mac-studio": ["autogroup:admin"],
     // The ad hoc builds server (Ad hoc builds). Not in the Funnel nodeAttrs.
     "tag:builds": ["autogroup:admin"],
     // The diagnostics connector (Diagnostics connector). Funnel, no grant.
     "tag:mac-studio-diag": ["autogroup:admin"],
     // Pillar's service on the NAS (pillar/README.md). Not in the Funnel nodeAttrs.
     "tag:pillar": ["autogroup:admin"],
     // The Fly connector on the NAS (fly-mcp/README.md). Funnel, no grant.
     "tag:fly-mcp": ["autogroup:admin"]
   },
   "grants": [
     // Your devices reach everything, as under allow-all. The Funnel tags,
     // tag:builds and tag:pillar get no grant: they start no connections
     // on the tailnet. tag:mac-studio's one is Pillar's service, below.
     { "src": ["autogroup:member"], "dst": ["*"], "ip": ["*"] },
     // Your devices reach the ad hoc builds on HTTPS. The grant above already
     // allows this; this one keeps it if that one is narrowed.
     { "src": ["autogroup:member"], "dst": ["tag:builds"], "ip": ["tcp:443"] },
     // Your devices and the Studio reach Pillar's service on HTTPS, and
     // nothing else does.
     { "src": ["autogroup:member"], "dst": ["tag:pillar"], "ip": ["tcp:443"] },
     { "src": ["tag:mac-studio"], "dst": ["tag:pillar"], "ip": ["tcp:443"] }
   ],
   "postures": {
     "posture:apple": { "assertions": ["node:os IN ['macos', 'ios']"] }
   },
   "ssh": [
     {
       "action": "check",
       "src": ["autogroup:member"],
       "srcPosture": ["posture:apple"],
       "dst": ["tag:mac-studio"],
       "users": ["kylejs"],
       "checkPeriod": "12h"
     }
   ],
   "tests": [
     // Your devices still reach each other, the NAS included, and the Studio.
     { "src": "<your login>", "accept": ["<your login>:22", "tag:mac-studio:22", "tag:mac-studio:5900"] },
     // The internet-facing connectors reach nothing on the Studio.
     { "src": "tag:gmail-mcp", "deny": ["tag:mac-studio:22", "tag:mac-studio:5900"] },
     { "src": "tag:vault-mcp", "deny": ["tag:mac-studio:22", "tag:mac-studio:5900"] },
     { "src": "tag:fly-mcp", "deny": ["tag:mac-studio:22", "tag:mac-studio:5900"] },
     // The Studio reaches none of your devices.
     { "src": "tag:mac-studio", "deny": ["<your login>:22"] },
     // Your devices reach the ad hoc builds, which reach nothing, and the
     // internet-facing connectors cannot fetch one.
     { "src": "<your login>", "accept": ["tag:builds:443"] },
     { "src": "tag:builds", "deny": ["tag:mac-studio:22", "tag:mac-studio:5900", "<your login>:22", "<your login>:443"] },
     { "src": "tag:vault-mcp", "deny": ["tag:builds:443"] },
     { "src": "tag:gmail-mcp", "deny": ["tag:builds:443"] },
     { "src": "tag:fly-mcp", "deny": ["tag:builds:443"] },
     // The diagnostics connector reaches nothing.
     { "src": "tag:mac-studio-diag", "deny": ["tag:mac-studio:22", "tag:mac-studio:5900", "tag:builds:443", "<your login>:22", "<your login>:443"] },
     // Your devices and the Studio reach Pillar's service; the other tags
     // cannot, and it reaches nothing.
     { "src": "<your login>", "accept": ["tag:pillar:443"] },
     { "src": "tag:mac-studio", "accept": ["tag:pillar:443"] },
     { "src": "tag:vault-mcp", "deny": ["tag:pillar:443"] },
     { "src": "tag:gmail-mcp", "deny": ["tag:pillar:443"] },
     { "src": "tag:builds", "deny": ["tag:pillar:443"] },
     { "src": "tag:mac-studio-diag", "deny": ["tag:pillar:443"] },
     { "src": "tag:fly-mcp", "deny": ["tag:pillar:443"] },
     { "src": "tag:pillar", "deny": ["<your login>:22", "<your login>:443", "tag:mac-studio:22", "tag:mac-studio:5900"] }
   ],
   "sshTests": [
     { "src": "<your login>", "srcPostureAttrs": { "node:os": "macos" }, "dst": ["tag:mac-studio"], "check": ["kylejs"], "deny": ["root"] },
     { "src": "<your login>", "srcPostureAttrs": { "node:os": "ios" }, "dst": ["tag:mac-studio"], "check": ["kylejs"] },
     // The NAS is yours and untagged, but runs Linux: no shell on the Studio.
     { "src": "<your login>", "srcPostureAttrs": { "node:os": "linux" }, "dst": ["tag:mac-studio"], "deny": ["kylejs"] }
   ]
   ```

   `<your login>` is the account the laptop's Tailscale is signed in to:
   `tailscale status --self --peers=false` on the laptop shows it in the
   second column. It need not be the login you use elsewhere, GitHub
   included. Tailscale runs
   `tests` and `sshTests` on every policy change and refuses a change that
   breaks one, so they stand in for checking by hand that the laptop still
   reaches the NAS. If either connector stops working after the save, its
   sidecar needed a tailnet destination after all: grant it that one
   destination, never `*`.

   The `ssh` rule lets your Macs and iPhone log in as `kylejs`, and nobody
   else, root included. The NAS is one of your devices too and runs agents all
   day, so `srcPosture` keeps Linux devices out. If the policy editor refuses
   `postures` on this plan, tag the NAS instead: tagged devices are not in
   `autogroup:member`.

   `check` asks you to sign in to Tailscale again in a browser at most every
   12 hours. It checks your account, not the device: once you have signed in,
   any of your Apple devices connects without asking until the 12 hours are
   up. Sign in as that same account, on this tailnet, and open the link the
   current `ssh` printed: Tailscale answers a link from an earlier try, or a
   sign-in as another account, with *This authentication link could not be
   located*. An SSH from a script on the laptop stalls on that browser
   sign-in, so scripts use the LAN address and the key instead. `accept`
   drops the prompt.

   Then generate an auth key: tagged `tag:mac-studio`, pre-approved, not
   ephemeral, single use. Tagged nodes have key expiry off, which avoids the
   lockout [`host.md`](host.md) describes for the NAS.
3. **On hand:** a display, keyboard and mouse for Setup Assistant; an Ethernet
   cable and a free switch port; the UPS.

## Day one

1. **Setup Assistant.** Account name **`kylejs`** (full name as you like). It
   becomes the only admin and is hard to rename later. Sign in to the Apple
   Account, then turn off its password sync for this Mac: System Settings →
   your name → iCloud → Passwords → *Sync this Mac* off. Synced Wi-Fi
   passwords would put the Studio back on Trusted ([The
   network](#the-network)). Turn FileVault on ([FileVault](#filevault)). Give
   the account a long password: Remote Management and the FileVault unlock
   both take it.
2. **Update macOS once,** to the latest, in System Settings. Automatic updates
   go off at the first apply.
3. **Remote Management on, for `kylejs` only:** System Settings → General →
   Sharing → Remote Management, then its info button: under *Allow access
   for*, choose *Only these users*, leave `kylejs`, and give it *Observe* and
   *Control*. It replaces Screen Sharing: macOS runs one or the other. The
   Screen Sharing app and Apple Remote Desktop both connect to it, on port
   5900. It logs in with the account password, so it is the one password
   login reachable from the LAN and the tailnet. On the LAN, only the Trusted
   network reaches port 5900 ([The network](#the-network)). ARD's reporting
   port, 3283, is open in neither the zone nor the tailnet grant, so ARD's
   status and reports may not work; observing and controlling don't need it.
   Switched from Screen Sharing on 2026-11-13.
4. **Bootstrap,** in Terminal:

   ```sh
   bash -c "$(curl -fsSL https://raw.githubusercontent.com/ky1ejs/homelab/main/mac/bootstrap)"
   ```

   [`mac/bootstrap`](../mac/bootstrap) asks for the account password twice,
   then:

   - sets **the screen lock**: the password as soon as the screensaver starts
     or the display sleeps. The display never sleeps on its own (the config
     sets that), so the lock comes from [The screen lock](#the-screen-lock)'s
     daemon putting it to sleep. The config
     cannot set this: macOS ignores the old `askForPassword` setting and
     takes it only with the admin password or from MDM. To check it, start
     the screensaver from a hot corner, then press a key: it asks for the
     password at once. [The screen lock](#the-screen-lock)'s daemon relies
     on it;
   - installs **Homebrew**, which brings the Command Line Tools and so `git`;
   - installs **Nix** with the upstream installer. Not Determinate Systems'
     installer: it installs Determinate Nix, which manages Nix itself, and
     this config would then need `nix.enable = false`;
   - clones this repo to `~/homelab`, with an SSH push URL, and runs the
     first `mac/apply`, which installs Ghostty through Homebrew and `xcodes`
     through Nix.
     That run has no `darwin-rebuild` yet, so it uses the one
     `mac/flake.lock` pins;
   - installs **Xcode** at the version in `mac/xcode-version`, links it at
     `/Applications/Xcode.app`, and adds standard and Duo iOS simulators and the Metal
     toolchain. `xcodes` asks for your Apple ID and its two-factor code, and
     the first run asks you to agree to Xcode's licence. The download is
     large, so this step takes the longest.

   If the checkout lacks an executable `mac/ios-runtimes`, bootstrap stops
   before apply. Save local changes, update to current main and rerun it.
   It skips any part already done, so run it again after a failure. A
   `pmset ... was refused` warning means that setting does not exist on this
   Mac, not that the apply failed. If the first switch stops on *unexpected
   files in /etc* (the Nix installer's `/etc/nix/nix.conf`, `/etc/bashrc` or
   `/etc/zshrc`), move each file it names to `<file>.before-nix-darwin` with
   `sudo mv` and run `~/homelab/mac/apply` again. nix-darwin refuses to
   overwrite a file it did not write. Open a new terminal afterwards.
5. **Dotfiles:**

   ```sh
   git clone https://github.com/ky1ejs/kylejs-macOS-bootstrap ~/kylejs-macOS-bootstrap
   git -C ~/kylejs-macOS-bootstrap remote set-url --push origin git@github.com:ky1ejs/kylejs-macOS-bootstrap.git
   ~/kylejs-macOS-bootstrap/link.sh
   ```

   `link.sh` moves anything already at a link's path aside to
   `<path>.backup.<timestamp>`, including a `~/.config` the installers made.
   Copy back anything in it you need.

   It lives outside `~/Developer` on purpose: the shared git config rewrites
   `https://github.com/` to SSH for repos under `~/Developer`, and the Studio
   holds no GitHub key, so pulls stay anonymous over HTTPS. Pushes go over
   SSH and need the laptop's key: commit and push from the laptop, or
   forward the agent for that one session with `ssh -A`. Do not set
   `ForwardAgent` for the Studio in the laptop's `~/.ssh/config`. The Studio
   will run CI jobs and agents, and while an agent is forwarded any process
   running as `kylejs`, and root, can use the laptop's keys, its GitHub key
   included.

   fish rewrites `Dotfiles/.config/fish/fish_variables`, which that repo
   tracks, whenever a universal variable changes, so the Studio's checkout
   shows it modified. A pull fails only when the laptop commits that file
   too: then run `git -C ~/kylejs-macOS-bootstrap checkout -- Dotfiles/.config/fish/fish_variables`
   and pull again. Untracking the file in that repo would end this, but the
   next pull on the laptop would delete the laptop's copy, so copy it aside
   first.
6. **Fish as the login shell:** `chsh -s /run/current-system/sw/bin/fish`.
7. **Git, per machine:** write `~/.config/git/config.local`:

   ```ini
   [user]
     email = …
   [commit]
     gpgsign = false
   ```

   Git refuses to commit without the email, on purpose, and without
   `gpgsign = false` every commit fails for want of a signing key.
8. **Join the tailnet** with the tagged key from above:

   ```sh
   sudo tailscale up --auth-key=<the key> --advertise-tags=tag:mac-studio --ssh
   ```

   `--ssh` turns on Tailscale SSH, and tailscaled keeps the setting across
   restarts. It needs Tailscale 1.104.4 or later: on older servers a
   session allowed to forward could reach root-only sockets (Tailscale
   bulletin TS-2026-014). The nixpkgs pin ships 1.104.5.

9. **Check it.** These use full tailnet names: tailscaled on macOS does not
   take over DNS, so a short name like `mac-studio` may resolve through the LAN
   and test the wrong path. From the laptop, in bash or zsh (`op=` is not
   fish syntax), with 1Password's agent:

   ```sh
   op="$HOME/Library/Group Containers/2BUA8C4S2C.com.1password/t/agent.sock"
   ssh kylejs@mac-studio.tail3df177.ts.net true                          # Tailscale SSH, no key
   SSH_AUTH_SOCK="$op" ssh -A kylejs@mac-studio.tail3df177.ts.net ssh-add -L  # prints the laptop's key: a forwarded push works
   ssh -o "IdentityAgent=\"$op\"" -o PreferredAuthentications=publickey kylejs@<LAN address> true   # the key in mac/keys/kylejs.pub
   ```

   The first connection to each name asks whether to trust the host key:
   answer `yes`. The `true` lines print nothing when they work. The
   `IdentityAgent` value keeps its inner quotes because the socket path has
   a space in it, and `ssh -o` splits on spaces.

   The LAN address is `192.168.40.2`, or `mac-studio.lan` from a device that
   uses the UniFi gateway for DNS. The last line is the way in when Tailscale
   is down. On the Mac:

   ```sh
   sudo sshd -T | grep -Ei 'passwordauth|kbdinteractive'   # both "no"
   sysadminctl -guestAccount status                        # disabled
   pmset -g                                                # sleep 0, disksleep 0
   sudo systemsetup -getrestartpowerfailure                # On
   dscacheutil -q host -a name kyles-nas.tail3df177.ts.net # a 100.x address
   nc -z -G 3 -w 3 kyles-nas.tail3df177.ts.net 22 && echo "open: the tag policy is not applied" || echo "blocked, as intended"
   ```

   The `nc` line prints *blocked, as intended* when the policy works. macOS's
   `nc` needs `-G` to give up on a connection the policy drops; `-w` alone
   leaves it waiting. The line above it shows the name resolved, so a block
   is not a DNS failure.

   Then SSH in from the phone: any SSH app, with the Tailscale app
   connected, to `kylejs@mac-studio.tail3df177.ts.net`, and no key. If the app
   refuses to connect without a password or key, log in as `kylejs+password`
   and type anything: Tailscale SSH ignores it.
10. **Done when** a pulled power cable leaves the Mac back on the tailnet,
    reachable over SSH, after one [FileVault unlock](#filevault) and nothing
    else.

## FileVault

Decided 2026-11-13: on. macOS turns auto-login off when FileVault is on, and
phases 2 and 3 need a logged-in session: `worker`'s, which runs the [Claude
Remote Control](#claude-remote-control) servers. Unlocking over SSH does not
give one. It finishes the boot at the login window with nobody logged in, so
after it `worker` logs in [with Screen Sharing](#logging-worker-in). Found
2026-11-13, on two restarts: the console user was `root`, the login window.

Running the servers as launchd daemons instead, which need no login, was
tried and ruled out the same day. A simulator boots without a login, but
Claude's sign-in lives in worker's login keychain, and the long-lived token
from `claude setup-token` does not work with Remote Control
([claude-code#96076](https://github.com/anthropics/claude-code/issues/96076)).

After a restart or a power cut the disk stays locked. Until it is unlocked,
only a pre-boot SSH server answers, on the LAN address alone: `tailscaled`
lives on the locked disk. It takes the account password, even though the
config turns password login off. That setting lives on the locked disk too.

### Restarting

A planned restart skips the unlock when started this way:

```sh
ssh -t ms sudo fdesetup authrestart
```

`-t` lets `sudo` ask for the password. `fdesetup` may then ask for a FileVault
user and password as well: give `worker`'s. It skips the unlock; whether it
also logs `worker` in, saving the Screen Sharing step, is not yet tested on the
Studio. After it, `ssh ms 'stat -f %Su /dev/console'` prints `worker` if it
did and `root` if it stopped at the login window.

Any other restart stops at the unlock, power cuts included. To test the
unlock, restart with `ssh -t ms sudo shutdown -r now`.

### Unlocking

From the laptop, at home or away:

```sh
ssh ms-unlock
```

It asks for `worker`'s password, prints *System successfully unlocked*, and
closes. A minute or two later the Studio is back on the tailnet, at the login
window: `ssh ms 'stat -f %Su /dev/console'` prints `root`. Then [log `worker`
in](#logging-worker-in).

`ms-unlock` lives in kylejs-macOS-bootstrap's SSH config, beside `ms`. It
always means `worker@192.168.40.2` and offers no key, because the pre-boot
server takes only the password. `ssh ms` cannot unlock: while the laptop's
Tailscale is connected, `ms` means the tailnet name, and the tailnet is down
until the unlock. On a Mac without the dotfiles, run
`ssh worker@192.168.40.2`. `kylejs`'s password unlocks too, with `kylejs`
logged in and no servers.

Away from home, the laptop's Tailscale must be connected. It sends traffic for
`192.168.40.2` to the NAS, which advertises that one address as a subnet
route. The NAS forwards the connection from its own address, `192.168.3.2`,
which UniFi's NAS rule lets in ([The network](#the-network)). SSH is
encrypted end to end, so the NAS never sees the password. At home with
Tailscale connected, the unlock takes the same path through the NAS, and so
does anything else sent to `192.168.40.2`. macOS picks the route by address,
so `ms-unlock` cannot skip the NAS while Tailscale is connected. `ssh ms`
never takes the NAS: it uses the tailnet name while the laptop's Tailscale is
connected and the LAN address straight from Trusted while it is not. Point
anything else at the tailnet name too, Screen Sharing included, and only the
unlock goes through the NAS. If the NAS is down, unlock from home with
Tailscale disconnected: the laptop then reaches the Studio straight from
Trusted.

Tested 2026-11-13, from Trusted and from a phone hotspot.

### Logging worker in

After the unlock, connect with Screen Sharing or Apple Remote Desktop as
`kylejs`. The Studio's login window shows: pick `worker` and type worker's
password. When the window closes, [`mac/lock-screen`](../mac/lock-screen)
locks the screen with `worker` still logged in, and within a minute the
servers show in the Claude app. Until then nothing of worker's runs, its
heartbeats included, so [the console check](#the-console-check) pings
`/fail` and Healthchecks.io emails that worker is not logged in. The first
run after worker logs in pings success, and Healthchecks.io emails that the
check is back.

macOS has no supported way to log a desktop user in from a shell, so this
step can't be scripted while FileVault is on.

### The console check

[`mac/console-heartbeat`](../mac/console-heartbeat) runs every 5 minutes as
a root launchd daemon, `org.nixos.console-heartbeat`, whoever is logged in
or nobody. It asks launchd whether worker's login session exists, the same
test `hl status` and the apply use, and pings its own Healthchecks.io check,
*Mac Studio console*:

- **worker is logged in:** success. When another user is at the console,
  worker's session runs in the background and the ping's body says so.
- **worker is not logged in:** `/fail`, which marks the check down at once
  and emails once. The body names the console user (*the login window* when it
  is `root`; other users may still be logged in behind it), when worker was
  last seen logged in, and whether the mac studio has restarted since: a
  restart means nothing logged worker back in after it, and no restart means
  the session ended on its own.
- **silence:** the daemon is not running, so the mac studio is off, waiting
  at the FileVault unlock (launchd starts daemons only after it), or off the
  network. The hub's *Status* alert covers those too ([Monitoring](#monitoring)).

**A restart does not bring worker back.** FileVault turns auto-login off, so
after a power cut or any restart but `fdesetup authrestart`, the Studio waits
at the login window until worker [logs in with Screen
Sharing](#logging-worker-in). Whether `fdesetup authrestart` with worker's
password logs worker in is not yet tested ([Restarting](#restarting)). Right
after a restart that leaves worker logged out, this check pings `/fail`; that
email is the reminder.

Why it exists: on 2026-12-08 at 15:09 UTC the launchd watchdog killed a hung
WindowServer, which logged worker out, and kylejs too. An unattended display
wake at 15:08 had started a display reconfiguration, and WindowServer's main
thread spent 40 seconds notifying its clients before the watchdog killed
it. The display had woken on 2, 5, 6 and 7 December without a crash. Every
other heartbeat runs in worker's session and stopped with it, so
Healthchecks.io saw only silence, which reads the same as the Studio being
off, and nothing said worker had been logged out. It was found about 16
hours later. Since 2026-12-09 the display never sleeps on its own
(`mac/hosts/mac-studio.nix`), so it does not wake on its own either.
[`mac/lock-screen`](../mac/lock-screen) still sleeps it to lock the screen
after Screen Sharing, so a wake can still follow one: this lowers the odds
of a repeat, and this check is what catches one. kylejs's idle session had
been up 9.8 days; that it added to WindowServer's load is inferred from a
CPU report that morning, not shown. Keep only worker logged in:
[WindowServer's ports](#windowservers-ports) has what a second desktop costs.

It caught the next logout, on 2026-12-12 at 21:16 EST, which had another
cause: macOS killed WindowServer because its Mach port space was full. See
[WindowServer's ports](#windowservers-ports).

It pings a check of its own, not the host check, for two reasons. A root
daemon pinging the host check would send success while worker's heartbeat
was silent for some other reason, and hide that. And root reads its ping URL
from a file only root can write, `/var/db/console-heartbeat/ping-url`, not
from worker's home: the URL is handed to `curl` as root. The script ignores
the file, and logs why, unless it is a regular file owned by root, writable
by nobody else, holding an `https` URL with no quote or backslash. It gives the URL to `curl` on standard input, never as an argument, which `ps` shows to every user. Cut's runner choice reads only the
*Mac CI* check, so this one changes nothing there.

**Setting it up**, once, after the apply that installs it:

1. On Healthchecks.io, make a check *Mac Studio console*: a 5-minute period
   and 10 minutes' grace, like the others.
2. On the Studio, in `ssh -t ms` as kylejs, paste its ping URL at the
   prompt. The quoting works in fish, zsh and bash alike:

   ```sh
   sudo bash -c 'umask 077; mkdir -p /var/db/console-heartbeat; read -rp "console ping URL: " u; printf "%s\n" "$u" > /var/db/console-heartbeat/ping-url'
   ```

3. Run it once, then read the result:

   ```sh
   sudo launchctl kickstart -k system/org.nixos.console-heartbeat
   ```

   ```sh
   hl status
   ```

   The *console check* row under heartbeats reads `ok: worker is logged
   in`, and the check shows up on Healthchecks.io. Without a usable URL
   file the row is a warning that says *not pinged* and why.

Its log is `/var/log/console-heartbeat.log`, one line a run, which
`hl logs daemon-console-heartbeat` shows.

### WindowServer's ports

WindowServer runs once for the whole Mac, and macOS kills it when it holds
about 306,000 Mach ports, the most its port space holds. That logs every
user out. It happened on 2026-12-12 at 21:16:05 EST, at 305,834 ports, with
no display wake, no watchdog and no crash report.

**Keep worker the only one logged in at the desktop, and in front.** Since the
samples began to hold the count, on 13 December 2026, it has climbed fast only
while a second desktop session was logged in:

| When | Desktops | Ports an hour |
|---|---|---|
| 9 to 12 December, the climb that reached the limit | not known | about 3,100, with [Diagnostics Reporter](#relaunch-loops) relaunching about 3,400 times an hour |
| 15 to 18 December | worker alone, in front | 4 |
| 13 and 14 December | worker alone, simulators booting | 60 to 100 |
| 19 to 23 December, 18:50 to 21:10 UTC | kylejs in front, worker in the background | 700, rising to 1,370 |
| 23 December, from 21:10 UTC | worker in front, kylejs in the background | about 220 |

The first row is from the count at the end and worker's login on 9 December at
about 02:40 UTC: four days to the limit. The samples of those days hold no
port count, but they do hold who was in front (`console`), which nobody has
read yet. So that climb may have had another cause. At 1,370 an hour a new
WindowServer reaches the limit in about nine days, and one at 100,000 ports in
six.

**Leaving the desktop as kylejs.** Closing the Screen Sharing window leaves
the session logged in. **Log Out** in the Apple menu ends it, but it may end
worker's too: on 23 December [WindowServer crashed](#the-23-december-crash)
while cleaning up a desktop session that had ended. So use SSH, and log in at
the desktop as kylejs only when nothing else will do and worker's sessions and
CI jobs can stop.

If kylejs is already logged in, leave it until worker is idle. The ports take
days to fill, and a logout may end worker's session a minute later. When
worker is idle, hold each CI slot with `hl drain wait <slot>`, then log out.
Wait two minutes, because macOS cleans up the session a little after the
logout. Then run this, which prints who is in front, then each logged-in
desktop's user:

```sh
ssh ms 'stat -f %Su /dev/console; ps -axo user=,comm= | grep /loginwindow$'
```

It should print `worker`, then one `loginwindow` line, worker's. A line of
kylejs's means kylejs is still logged in. `root` or `kylejs` first means worker
is in the background: [log worker in](#logging-worker-in) at the login
window. `hl status`'s *console* row warns of both.

**What holds them.** WindowServer itself, for programs that have exited. On
23 December `sudo lsmp -p` on it showed 53,600 dead names, 15,400 send
rights to no process it could name, 13,800 ports of its own and 13,800
identity tokens of tasks that no longer exist. No running program holds
them, so stopping one frees nothing (inferred). A new WindowServer does: on
23 December the count went from 100,812 to 1,835.

**What likely leaves them behind: `audioaccessoryd`,** the program of
`com.apple.BTServer.cloudpairing`, which was in a [relaunch
loop](#relaunch-loops) in the background session. WindowServer logs
*SecTaskLoadEntitlements: failed to get cs_flags* with a pid for each exited
program it still looks up. On 23 December, in the minute from 17:36 EST, it named
12,815 pids, 13% of all there can be. Pids are reused, so about 13% of any program's
starts match one by chance. Against launchd's starts since 02:47 that day:

| Program | Starts | Pids still looked up |
|---|---|---|
| `audioaccessoryd` | 5,324 | 4,658 (87%) |
| `heard` | 45,214 | 5,766 (13%) |
| Every other program | 4,131 | 553 (13%) |

So `heard` started nearly nine times as often and matches no more than chance.
That covers only the 15 hours launchd's log reached back. Five things don't
fit yet:

- Most of its runs over the four days left nothing. It ran 35,138 times and
  WindowServer held 13,800 leftovers, so at most 39% of its runs left one.
- The same loop left far fewer ports in kylejs's session. With kylejs in the
  background it ran 376 times an hour while the count rose by about 220, or
  0.6 ports a run. With worker there it was 357 against 1,370, or 3.8 a run.
  `heard` stopped at the same moment, so the two together may be the cause.
- `audioaccessoryd` probably started at one rate for all four days, while the
  ports' growth doubled.
- The 13,800 leftovers came to about seven ports each. At that, its 357 starts an
  hour would leave over 2,000 ports on 23 December, not 1,370.
- The 9 to 12 December climb was faster still. Diagnostics Reporter's launches
  would nearly match it, one port each, if their rate held throughout, but
  nobody counted `audioaccessoryd`'s then.

The lookups came 1,360 times a second and filled the unified log, which then
reached back only 15 hours.

Every minute, [`mac/usage`](../mac/usage/mac-usage)'s root sampler reads
WindowServer's port count from `top -stats pid,ports` into its host sample as
`windowserver_ports`. Root, because worker cannot read another user's
process's ports. [The heartbeat](#the-heartbeat) reports three things on the
host check, each with one `/fail` when it is new and then as a note with the
success ping, so a later failure still emails:

- the count at 100,000, a third of the way to the limit, and again at each
  50,000 after it;
- worker's desktop session in the background, or another user's behind it, for
  12 hours;
- a launchd job of worker's relaunching over 3 times a minute, twice in a row.

A step holds until the count is 10,000 under it. A finding whose ping was
lost pings `/fail` again. It also pings `/fail` on every run while the check
would be blind: the sample holds `null`, because top's output could not be
read, or `launchctl` lists none of worker's jobs.

To read the count yourself, as kylejs:

```sh
sudo top -l 1 -stats pid,command,ports -pid "$(pgrep -x WindowServer)"
```

To read how it grew, one line an hour:

```sh
jq -r 'select(.windowserver_ports) | [.t, .windowserver_ports, .console] | @tsv' /var/log/mac-usage/host-*.jsonl | awk '{ h = substr($1, 1, 13) } h != last { print; last = h }'
```

#### The 23 December crash

WindowServer went down again on 23 December at 17:40:19 EST, and worker's
session ended with it. It held about 100,800 ports, a third of the 12 December
count, so a full port space doesn't explain it. macOS wrote a crash report at
that second,
`/Library/Logs/DiagnosticReports/WindowServer-2026-12-23-174019.ips`.

**What it shows:** WindowServer crashed by itself. It used a bad memory address
(`EXC_BAD_ACCESS`, `SIGSEGV`) on its main thread, in Apple's SkyLight
framework, while it cleaned up a desktop session that had ended. The calls run
from `sessionDeallocateCallback` through `spaces_will_destroy_session_callback`
and `PKGSpaceDestroy` to `remove_connection_death_notification`.

**What is inferred:**

- It is a bug in macOS, since the fault is inside SkyLight.
- The session was kylejs's. No one can confirm a kylejs logout, but worker was
  not logged out by hand, and kylejs's was the only other desktop. The
  login window was in front at 17:39:43, 36 seconds before the crash, which
  fits a logout whose cleanup runs on a timer.

**What isn't known:** whether every such logout does this, since only one has
been caught. Nor is whether the entries WindowServer held for exited programs
played a part in the bad address, and so whether turning `cloudpairing` off
makes a crash less likely.

#### Bringing the count down

It takes a new WindowServer, at the cost of
everything worker runs: its sessions, its CI jobs and its servers. Pick a
quiet moment, hold each CI slot with `hl drain wait <slot>`, and [restart the
Mac](#restarting), which always starts a new one. It holds a few thousand.

### Relaunch loops

launchd starts an agent again as soon as something needs it, at most once
every 10 seconds, 6 times a minute, or about once a second for some. An agent
that exits at once without doing what it was started for is started over and
over. Three of Apple's have done it in worker's session:

| Agent | What it is for | Its loop |
|---|---|---|
| `com.apple.DiagnosticsReporter` | Offers to send crash reports to Apple | About 56 times a minute from 9 December until WindowServer was killed on the 12th, inferred from the unified log. launchd starts it while `/var/db/DiagnosticsReporter/` holds a file, and it left a `current.watchdog` marker from the 8 December crash there, probably because the marker is root's and worker is a standard user |
| `com.apple.BTServer.cloudpairing` | Pairs Bluetooth accessories across a user's Apple devices | 35,138 runs by 23 December, 6 a minute over the 98 hours worker was in the background. kylejs's copy did the same once kylejs was in the background: 376 runs in the first hour. It exits with code 0, and something asks for it again. It is the likeliest to [fill WindowServer's ports](#windowservers-ports) |
| `com.apple.accessibility.heard` | Settings of hearing devices | 56 times a minute all through 23 December until worker came to the front, then none. 265,552 runs by then, the last exiting with code 0. On 23 December it matched WindowServer's leftovers no more than chance |

The apply disables all three in worker's session, the same as
`sudo launchctl disable gui/<worker's uid>/<label>`, and boots out a running
copy (`mac/claude/default.nix`, `disabledAppleAgents`). The disable lasts
across logins and restarts. worker uses none of them, and crash reports are
still written to `/Library/Logs/DiagnosticReports`.

In kylejs's session it disables only `cloudpairing`
(`adminDisabledAppleAgents`), because it loops in whichever session is in the
background. The cost is iCloud pairing and switching of AirPods and the like
while logged in to the Studio as kylejs. The heartbeat doesn't check this one:
a second desktop left for 12 hours is reported anyway.

If the apply warns that it could not stop a running copy, which System
Integrity Protection may refuse for an Apple agent, the disable still counts
from that user's next login, and the copy can run until then. Logging anyone out
may end worker's sessions: read [WindowServer's ports](#windowservers-ports)
first.

The apply records the labels it disabled in
`/var/db/homelab-disabled-apple-agents`, and kylejs's in
`/var/db/homelab-disabled-apple-agents-kylejs`. A label taken out of its list is
enabled again at the next apply, and loads at that user's next login. The apply leaves `/var/db/DiagnosticsReporter/` alone: its
files are Apple's, with no documented format.

[The heartbeat](#the-heartbeat) checks two things:

- each label in its `watched_apple_agents`, the same list, is disabled in
  worker's session, from `launchctl print-disabled`, so a disable undone by a
  macOS update or never applied pings `/fail`. Run `hl apply` again;
- no launchd job of worker's, Apple's or not, rose by more than 3 runs a minute
  in two stretches in a row between heartbeats at least 4 minutes apart, from
  the `runs` line of `launchctl print`. Two, because a build can start an
  agent often for a few minutes. The next agent to loop is caught without being on a
  list. If it is Apple's and worker does not need it, add it to both lists.

To check the disables, as kylejs:

```sh
launchctl print-disabled gui/$(id -u worker) | grep -E 'DiagnosticsReporter|heard|cloudpairing'
```

```sh
launchctl print-disabled gui/$(id -u) | grep cloudpairing
```

Each reads `=> disabled`, or `=> true` on older macOS.

### What the unlock from away needs

Set once, on 2026-11-13. Check these when `ssh ms-unlock` hangs from away.

1. **The NAS advertises the route.** On the NAS:

   ```sh
   $(getcfg SHARE_DEF defVolMP -f /etc/config/def_share.info)/.qpkg/Tailscale/tailscale \
     set --advertise-routes=192.168.40.2/32
   ```

   `set` changes that one setting. `tailscale up` with the same flag would
   reset the NAS's other settings.
2. **The route is approved.** In the Tailscale admin console, Machines, the
   NAS shows a *Subnets* badge and lists `192.168.40.2/32` as approved.
3. **The policy lets you reach it.** The member grant to `*` in
   [Before day one](#before-day-one), step 2, covers subnet routes. If that
   grant is ever narrowed, keep TCP 22 to `192.168.40.2/32` for
   `autogroup:member`.
4. **UniFi lets the NAS in.** The NAS to Studio policy on TCP 22, in
   [The network](#the-network).

On the laptop, `route -n get 192.168.40.2` names a `utun` interface while
Tailscale is connected and the route is live.

## The screen lock

macOS locks the screen when the display sleeps, for a user whose screen
lock is *immediate* (`mac/bootstrap` sets kylejs's). Since 2026-12-09 the
display never sleeps on its own ([The console check](#the-console-check) says
why), so the daemon below is what locks it. Unlocking at the Studio's own
keyboard leaves it unlocked until the next lock: Control-Command-Q, or the end
of a Screen Sharing session. It does not lock when a Screen Sharing session ends: Screen Sharing
drives the console session itself, so the Studio's screen comes back on at an
unlocked desktop. In a High Performance session the Studio's displays go dark
while connected and turn back on, unlocked, at the disconnect. After `ssh
ms-unlock` the Studio is at the login window, which needs no lock.

Remote Management serves Screen Sharing and Apple Remote Desktop on the same
port, 5900, so all of this applies to an ARD session too. Neither has a
setting to lock at the end of a session. So
[`mac/lock-screen`](../mac/lock-screen), a launchd daemon running as root,
puts the display to sleep, which locks it:

- when the last connection to port 5900 closes;
- when a user other than the login window is at the console and nobody is
  connected. That covers a login at the keyboard, which then asks for the
  password a second time;
- when the daemon starts with a user at the console and nobody connected. An
  apply that changes the script restarts it, so that apply locks the screen.

It locks only a user whose screen lock is immediate. Each user at the console
needs `sysadminctl -screenLock immediate -password -`, run once as that user.
Its log is `/var/log/lock-screen.log`, one line per lock.

To test it, with nobody at the Studio's keyboard:

1. Connect with Screen Sharing and log in, then close the window. Within a few
   seconds the Studio's own screen sleeps; a key press shows the lock screen.
   Try it in both standard and High Performance mode.
2. While connected in High Performance mode, run
   `ssh ms "netstat -anp tcp | grep '[.]5900 '"`. It should show an
   `ESTABLISHED` line. If it shows none, the daemon cannot see High
   Performance sessions, and test 1 fails in that mode.
3. Restart and `ssh ms-unlock`. Once the Studio is back on the tailnet, its
   screen should show the login window, not a desktop.
4. `ssh ms cat /var/log/lock-screen.log` shows a line for each Screen Sharing
   lock above.

All four passed on 2026-11-13, so `pmset displaysleepnow` from a root daemon
locks the screen the way the display's own sleep does. The lock after an ARD
session works too.

ARD's *Curtain* hides the Studio's screen during a session, but it can't be
applied at the lock screen. It works only once the session is unlocked, so the
Studio's screen shows the desktop for a moment first. Once `worker` exists it
may not be needed:

5. With `worker` at the Studio's lock screen, connect as `kylejs` with Screen
   Sharing, then again in High Performance mode. kylejs's session should run
   in the background: the Studio's monitor stays on worker's lock screen, and
   its keyboard cannot reach kylejs's desktop. If so, Curtain isn't needed.
   Test it only when worker's sessions and CI jobs can stop: it ends in a
   logout that may end worker's session, so leave as [WindowServer's
   ports](#windowservers-ports) says.

## Claude Remote Control

Phase 3, built before phase 2. Claude sessions started from the Claude app or
claude.ai run on the Studio as `worker`, a standard user with no admin rights.
[`mac/claude`](../mac/claude/) sets what worker runs: a
`claude remote-control` server for each repo in its `repos` list, one more for
any other repo, a job that keeps the listed repos current, a heartbeat and two
commands for reaching worker's session over SSH. Cut is the only listed repo.

| Environment, as the Claude app lists it (the repo's name, or the folder's without a remote) | Folder | Each session from the app gets | At once, standing session included |
|---|---|---|---|
| `cut` | `~worker/code/cut` | its own git worktree | 11, the standing session's process once it runs among them |
| `any` | `~worker/code/any` | an empty folder, to clone into | 17, likewise |

An idle session counts until it is archived, so a full server takes new ones
once old ones are archived in the app. The number limits sessions, not load:
an idle one holds about 0.25 GB, a build with a simulator 6 to 10 GB, and
nothing stops many building at once. The [heartbeat](#the-heartbeat) reports
memory pressure and swap over 8 GB.

Claude Code 2.1.322 serves one folder per server, which is why there are two
kinds. [Fresh main, and any repo](#fresh-main-and-any-repo) says what each
does and when to use which.

Each server is a launchd agent in worker's login session, started at login
and restarted within 30 seconds whenever it exits. It runs only while worker
is logged in, which after a restart means the [unlock](#unlocking) and then
[worker's login](#logging-worker-in).

**The servers need Nix's CA bundle.** launchd starts them with no shell
environment, so [`mac/claude`](../mac/claude/default.nix) sets
`NIX_SSL_CERT_FILE` in the agents it defines (the servers, the heartbeat,
sync, sweep, and the tmux sessions behind `relogin` and worker-shell), and so
in the servers' sessions, to the file nix-darwin sets for login shells,
`/etc/ssl/certs/ca-certificates.crt`. nixpkgs' wrapper for Claude Code sets
`CLAUDE_CODE_CERT_STORE=system`, which by its own comment reads macOS's
keychain but not the root CAs there, and passes `NIX_SSL_CERT_FILE` on as
`NODE_EXTRA_CA_CERTS` to make up for it. On 2026-11-25, without it, the cut
server logged *unable to get local issuer certificate*, both servers stayed
running and connected, and sessions from the app never started. The same
command with only `NIX_SSL_CERT_FILE` added started them. Why it began that
day is unknown: `mac/flake.lock`, and with it Claude Code, had not changed
since 2026-11-13. The [heartbeat](#the-heartbeat) now reports the error.
Agents from other modules, such as the CI slots, builds, Colima, simslim and
usage, don't get it. Login shells set no `SSL_CERT_FILE`, so neither does
this: one would change how tools outside Nix verify certificates in the
servers' sessions but not in worker-shell.

**Restarts keep the environment.** Each server keeps one standing session in
its own folder, titled `mac-studio cut main checkout` and
`mac-studio any repo folder`. While it has one, Claude Code records the
environment, keeps it when the server stops, and registers the same
environment when it starts again, so a star on `cut` or `any` in the app
survives a restart. Without one (`--no-create-session-in-dir`, used until
2026-11-15), every stop archived the server's sessions and deleted the
environment, and every start made a new one.

**Sessions come back, but maybe not their folders.** A restart no longer
archives sessions, and a session answers again after it. But when the server
stops, it first removes the worktree of each running session that has no
changes and no new commits, and the any-repo server's hook deletes each
running session's folder whose clones are clean and pushed. Ignored files
go with them: `.env`, `node_modules`, DerivedData. A session whose folder went
is back in the app without it, so start a new one for further work. A folder
with changes is kept, as before.

**After a long outage.** The record lasts four hours after a stop. A server
that starts later, such as after a power cut that waits at the unlock
overnight, makes a new environment, and its star has to be set again. The
old one is only marked offline, never deleted, and its sessions are not
archived: the app shows it beside the new one, offline. Archive its sessions
in the app. Claude Code has a message for an environment the service
cleaned up while its machine was offline, so the service may remove the
environment itself in time; nothing documents when.

The standing session works in the main checkout, or in `~/code/any`, not in a
worktree. Don't work in it: start a session from the app. worker's
`~/.claude/CLAUDE.md`, from
[`mac/claude/worker-CLAUDE.md`](../mac/claude/worker-CLAUDE.md), and
`~/code/any/AGENTS.md` tell the standing sessions to change nothing there.
A tracked change or a branch switch left in the main checkout would stop the
[repo sync](#fresh-main-and-any-repo) fast-forwarding it; untracked and
ignored files would not, but every new worktree's setup would not see them
either.

**There is no Bash sandbox.** It blocks CoreSimulator, which Cut's builds
and tests need. The boundary is worker itself: a standard user, with no SSH or
code-signing keys, and GitHub tokens that never reach this repo or
kylejs-macOS-bootstrap. It does hold an App Store Connect API key, which
signs through Apple's cloud and can do much in the App Store Connect account
([The key](#the-key)).

**worker's GitHub tokens.** A fine-grained token has one owner and the same
permissions on every repo it covers, so worker has up to three, each a file
in `~/.config/github-tokens`:

| File | Reaches | Can |
|---|---|---|
| `cut-watch` | every `cut-watch` repo, including new ones | read, write, create repos |
| `ky1ejs-read`, optional | every `ky1ejs` repo, including new ones | read only |
| `ky1ejs`, optional | only the `ky1ejs` repos picked in its settings | read and write |

[`mac/claude/github-token`](../mac/claude/github-token) hands git and `gh`
the token for the repo. For a `ky1ejs` repo it asks GitHub whether the
`ky1ejs` token can see it, and otherwise uses `ky1ejs-read`. Every
fine-grained token can read every public repo, so a public `ky1ejs` repo not
picked for the write token still gets it, and GitHub holds it to read only
there. This repo and kylejs-macOS-bootstrap are public too, so the script
always gives them `ky1ejs-read`, whatever GitHub answers. `gh` takes the repo
from `-R`/`--repo`, then an argument that is wholly a URL or a
`repos/OWNER/REPO/...` API path (or an `OWNER/REPO` after `gh repo`),
skipping free-text values such as `--title` and `--body`, then `GH_REPO`,
then the checkout's origin. `gh api` has no `-R`: a session working on
another repo names it in the API path, or, for `{owner}/{repo}` placeholders
and `gh api graphql`, sets `GH_REPO` or runs `gh` from that repo's checkout
([`mac/claude/test-github-token`](../mac/claude/test-github-token) checks
each case). No token with
write access may ever cover this repo or kylejs-macOS-bootstrap: `hl apply` (`mac/apply --pull`) runs this repo's main as root and
pulls kylejs-macOS-bootstrap, and the NAS deploys this repo's main too, so
push access to either would let a session take over the Studio and the NAS.
That is why worker can't create `ky1ejs` repos: creating one needs
Administration on *All repositories*, which takes in both, and Administration
can remove branch protection, so protecting them would not help. Create
personal repos from an agent off the Studio, then add them to the `ky1ejs`
token ([A personal repo on the Studio](#a-personal-repo-on-the-studio)).

`ky1ejs-read` can't push, merge, run a workflow or change a setting, so it
can't reach the Studio or the NAS. What it adds is your private repos: a
session can read them, and so can anyone it is tricked into sending them to.
This repo and kylejs-macOS-bootstrap are public, so it adds nothing there.
Keep secrets out of private repos too, as this repo does.

No token here registers a CI runner: the slots ask the key holder, which
alone holds the CI App's key ([The key holder](#the-key-holder)). worker
can still ask it for a runner config for a repository on its allowlist,
so a session could register a runner that takes that repository's next
job, but it holds no App key to do more with
([Accepted risks](#accepted-risks); until
[Retiring cut-mac-runners](#retiring-cut-mac-runners), that old App's key
is still in worker's home, though nothing reads it).

Administration on the `cut-watch` token also lets a session delete a
`cut-watch` repo or change its settings and branch protection. All three are
plain text in worker's home, so any session can read them. Nobody at the
Studio's keyboard gets past worker's lock screen. Registering a GitHub App
needs a browser, so no token can do it.

**Build tools.** The config puts `xcbeautify` and `xcodegen` on PATH, from
Nix, for Cut's `ios/scripts`. `build-app.sh` stops without `xcbeautify`, and
`bootstrap.sh` otherwise installs `xcodegen` into `/usr/local`, which worker
cannot write. Cut pins `xcodegen` exactly (`XCODEGEN_REQUIRED_VERSION` in its
`ios/scripts/bootstrap.sh`, 2.44.1 on 2026-11-13), so recheck that
`mac/flake.lock`'s nixpkgs still has that version at the monthly flake
update.

**Dead code scanner.** The config puts `periphery` on PATH
([`mac/periphery`](../mac/periphery/)) for Cut's
`ios/scripts/periphery-scan.sh`, which stops without it. Cut uses
`agoodkind/periphery`, a community fork of the archived upstream, and pins
one release by version and sha256 in its `.github/workflows/ios-build.yaml`.
`mac/periphery/release.nix` copies both values, and the package is that
release's signed binary, unchanged. The CI image gets the same release from
the same file ([Shared CI](#shared-ci)).

**Simulator tool.** The config puts [idb](https://fbidb.io) on PATH: `idb`,
Meta's client, and `idb_companion`, the server it starts for a simulator.
Sessions use it to tap, type and read a simulator's screen without opening
Simulator on the Mac's display ([`mac/idb`](../mac/idb/)). Both come from one
idb release, pinned in `mac/idb/release.nix`, and `idb` uses that release's
companion unless `IDB_COMPANION_PATH` says otherwise. nixpkgs' own
`idb-companion` is 1.1.8, from 2022, older than the Xcode 26 the current one
needs; and the client's generated code needs a newer protobuf than 26.05 has,
so it is built with nixpkgs-unstable's Python. A session installed both for
itself on 2026-11-13; [Tools installed outside the Nix
config](#tools-installed-outside-the-nix-config) has how to remove that copy.
`mac/claude/any-AGENTS.md` tells any-repo sessions that idb is there; Cut's
own `ios/AGENTS.md` does not yet, so a session on Cut's server finds it only
on PATH.

The client keeps its state and each companion's socket in a fixed
`/tmp/idb`, made by whoever runs idb first after a restart. Run idb on the
Mac only as worker (`worker-shell`). If sessions get permission errors under
`/tmp/idb`, another user made it; remove it with `sudo rm -rf /tmp/idb`.

**Video tool.** The config puts `ffmpeg` and `ffprobe` on PATH
([`mac/claude`](../mac/claude/)), so sessions can read screen recordings: a
model reads images, not video, so a session turns a recording from
`xcrun simctl io recordVideo`, or one from a device, into still frames.
worker's `~/.claude/CLAUDE.md` ("Screen recordings") gives sessions the
commands, and `mac/claude/any-AGENTS.md` points any-repo sessions to it. It
is nixpkgs' `ffmpeg-headless`: ffmpeg and ffprobe without ffplay, which needs
a display. Its closure is about 225 MB unpacked, 4 MB less than plain
`ffmpeg`'s, and its own decoders read the H.264 and HEVC those recordings use.
To pull one frame from a recording by hand, in `worker-shell`:

```sh
ffmpeg -nostdin -y -v error -ss 2.5 -i rec.mov -frames:v 1 frame.png
```

**Slim simulators.** [simslim](https://github.com/MobAI-App/simslim) slims
every simulator worker boots, iOS, tvOS, watchOS and visionOS
([`mac/simslim`](../mac/simslim/)). It
writes launchd disable overrides into the simulator's own store, so the host
is untouched. On 2026-11-20, on macOS 27.2.1 and Xcode 27.1, a stock iOS 27
simulator ran 291 processes and 12.97 GB by phys_footprint; slimmed, 75 and
2.34 GB. Upstream issue #73 says a slim simulator takes 620 MB on a macOS
27.0 host, so a fix there would cut it further.

A launchd agent in worker's session, `dev.kylejs.simslim-watch`, runs
`simslim watch`. It slims a shut-down simulator before it boots, and every
simulator again as it boots, Xcode's parallel-testing clones included. It
writes one JSON event per line to `~worker/Library/Logs/simslim-watch.jsonl`
and its errors to `simslim-watch.log` beside it. The heartbeat reports the
agent when it is not running. kylejs's simulators stay stock. The CI VMs
run the same agent, with the same release and settings
([Slim simulators in CI](#slim-simulators-in-ci)).

A slim simulator lacks, among others, push registration and StoreKit
(simslim category `store`), Sign in with Apple and iCloud (`icloud`),
universal links (`web`), Spotlight (`search`), widgets and Live Activities
(`widgets`), Siri (`siri`), HealthKit (`health`) and DeviceCheck
(`telemetry`). Contacts and Photos stay on, for Cut's friend finder and
image picker. `sim-full NAME [CATEGORY...]` turns those services back on in
one simulator until it shuts down: it boots it if needed, waits for the
agent's `slimmed` event for that boot, then runs `simslim enable`. For a
simulator that was already booted, it waits up to two of the agent's scans
for a new event before it takes the last one as this boot's.
`mac/claude/worker-CLAUDE.md` tells sessions when to use it, and the
sessions' autoMode allows it on their own simulators and blocks touching the
agent, a session's own `simslim watch` included. An apply that changes the
agent's plist restarts it, and the new agent slims every booted simulator
again, full ones included.

`simslim measure <udid>` and `simslim top` read memory with `top`, which
works only as the system's setuid `/usr/bin/top`. A Nix copy of `top` cannot
sample other processes and rejects `-stats mem`. nixpkgs' Claude Code
wrapper puts one first on every session's PATH, so both commands
failed with a bare *exit status 1* (2026-11-22). `mac/claude` now builds the
wrapper without that `top`, and `mac/simslim` wraps simslim with the
system's tool directories first on its PATH.

**Git LFS.** Cut keeps its images in LFS. Without the LFS filter a worktree
checks out pointer files, and the asset catalog fails with *AppIcon did not
have any applicable content*. `git lfs install` would write the filter into
`~/.gitconfig`, and Nix's git reads its system config from its own store
path, not `/etc/gitconfig`. worker has no dotfiles, so the servers and
`worker-shell` get the filter from git's `GIT_CONFIG_COUNT` and
`GIT_CONFIG_KEY_n`/`GIT_CONFIG_VALUE_n` variables, set in their launchd
agents. These add to `~/.gitconfig`, so the token helper stays. A checkout
made before the filter was set still holds pointer files: run `git lfs pull`
once in it, from `worker-shell`.

**Commit author.** The same variables set `user.name` and `user.email` to
Kyle's, so commits from the sessions link to his GitHub account. Without them
git takes worker's full name and `worker@<hostname>`, and GitHub shows the
author as a bare "worker". The agent's `Co-Authored-By` trailer still marks
its commits. To check, have a new session from the Claude app run
`git var GIT_AUTHOR_IDENT`.

One claude.ai sign-in, worker's, serves the server. An API key or a
`claude setup-token` token does not work: Remote Control needs a full
claude.ai login.

### Tool versions a repo pins

Sessions get their tools from the Nix config: Node 24, Bun, Go 1.27, uv and
shellcheck from [`mac/hosts/mac-studio.nix`](../mac/hosts/mac-studio.nix), and
mise from [`mac/claude`](../mac/claude/default.nix). A repo that needs another
version pins it, and mise installs that version in worker's home:

- **Go** needs nothing more. nixpkgs keeps Go's own `GOTOOLCHAIN=auto`, so
  Go 1.27 downloads and runs the release a `go.mod`'s `go` or `toolchain`
  line asks for when it is newer, into `~worker/go/pkg/mod`. homelab's
  services ask for 1.26.2 or 1.27.3, which 1.27 builds as it is.
- **Anything else** goes in the repo's `.tool-versions` (`node 22.13.0`, one
  tool a line), committed. A session runs `mise install` in its checkout,
  and from then on its commands there use those versions.
- **Python** projects use uv, which reads the project's own
  `requires-python` and downloads that Python into `~worker/.local/share/uv`.

How a session gets the pinned versions: both servers' settings run a
`SessionStart` hook that adds one line to Claude Code's env file, which every
Bash command of the session runs first. The line is mise's own shell
activation (`mise activate`) for bash or zsh, whichever is running. It puts
on `PATH` the versions the `.tool-versions` files from the command's folder
up to `~/code` name, again after each `cd`, `pushd` or `popd` in the
command, so `cd clone && go build` uses the clone's pins and `cd ..` drops
them. It changes nothing in a folder that pins nothing. A script run as its
own process keeps the `PATH` it started with, so a script that changes
folder into a clone gets the clone's pins only if it was started there.
mise's shims are not on `PATH`: a shim fails with *No version is set* in a
folder that pins nothing, where Nix's copy should run.

What keeps one session's pin from reaching the others, set in
`homelab.worker.environment` for the servers, their sessions, worker-shell,
the heartbeat, sync and sweep:

| Variable | Value | Why |
|---|---|---|
| `MISE_GLOBAL_CONFIG_FILE` | an empty file in the Nix store | `mise use --global` and `mise settings set` fail, as worker can't write the store |
| `MISE_CEILING_PATHS` | `~worker/code`, `~worker/Documents/Codex` | mise reads config files from a session's folder up to, not including, `~/code` (or `~/Documents/Codex`, for a [Codex](#codex-remote-control) chat there), so none in `~/code` or `~` applies. The heartbeat flags one in a folder above many sessions' folders: `~/code/any`, `~/code/any/sessions`, and a repo server's main checkout (unless the repo commits it), its `.claude` and `.claude/worktrees` ([Tools installed outside the Nix config](#tools-installed-outside-the-nix-config)) |
| `MISE_DISABLE_BACKENDS` | `asdf,vfox` | A tool named the short way (`go`, `jq`) comes from mise's own installer or the tool's release files, never from an asdf or vfox plugin, which is a script from someone's plugin repo run at install. mise still installs a plugin a config names outright (`asdf:URL`) |

mise reads a `.tool-versions` without asking, but a `mise.toml` only once
it is trusted, with `mise trust`, in that checkout: a `mise.toml` can set
environment variables and run hooks on every command. Each worktree is a new
path, so a repo that pins in `mise.toml` gets an error on every command of
every session until it is trusted there. Pin in `.tool-versions`. mise reads
version files other tools use, such as `.nvmrc` or `package.json`'s
`engines`, only when told to per tool; this config leaves that off, so
kylejs-site's `.nvmrc` and Cut's `engines` change nothing.

Installed versions stay in `~worker/.local/share/mise`. The hourly sweep
runs `mise prune`, which deletes the versions no config file that still
exists names, so a version goes once the last checkout pinning it is swept
([Fresh main, and any repo](#fresh-main-and-any-repo)). A later session that
needs it installs it again. To read a config file, mise renders its
templates, which can run commands, so the sweep lets it read none of them. It
copies the plain lines of the `.tool-versions` files mise recorded into one
file of its own, and mise reads that. A version only a `mise.toml` or a
template (`{{`) names is pruned, and installed again when needed.

Go's module cache and the toolchains it downloads (`~worker/go`) and uv's
Pythons and cache (`~worker/.local/share/uv`, `~worker/.cache/uv`) are not
pruned. The sweep records their size for the heartbeat's low-disk report.

worker's `~/.claude/CLAUDE.md` ("Tool versions") and
`mac/claude/any-AGENTS.md` tell sessions all this. Cut pins nothing in
`.tool-versions` yet: its scripts check the Nix copies of Node, Bun and
xcodegen.

### Xcode's tools

Sessions get Xcode's own MCP tools, about 50 of them, for reading:
compiler issues for a file, SwiftUI previews rendered to an image, Apple's
documentation and build settings. [`mac/claude`](../mac/claude/default.nix)
adds them to every session the servers start, as a plugin,
[`xcode-plugin`](../mac/claude/xcode-plugin/), whose one MCP server is
`xcrun mcpbridge`. The servers point `CLAUDE_CODE_PLUGIN_DIRS` at it. Claude
Code's tool search loads a tool only when a session looks for one, so the
tools cost a session that never uses them little context.

`mcpbridge` talks to Xcode's headless mode, new in Xcode 27: XcodeService,
an Xcode with no window or Dock icon, which all of worker's sessions share.
A session opens its own worktree's project with `XcodeOpenWorkspace`, by
its absolute path, and closes it with `XcodeCloseWorkspace`.

**A plugin, because nothing else fits.** Settings declare no stdio MCP
server. User-scope servers live in `~/.claude.json`, which Claude Code
writes for itself while sessions run. `managed-mcp.json` applies to every
user on the Mac and shuts out the servers a repo's own `.mcp.json` declares,
such as Cut's Fly.io server. `claude remote-control` passes neither
`--mcp-config` nor `--plugin-dir` on to its sessions.

**Sessions only read.** Deny rules in the session settings block, by name,
Xcode's tools that build, test, run, stop, debug or run a snippet. They use
the scheme's run destination, a simulator Xcode picks, which may be another
session's, and whether they bring Simulator onto worker's screen is
untested. They also block the tools that write, update, move or delete
files and make folders, so a session edits files with its own tools and
not through XcodeService. The names are Xcode 26.3's and the headless
mode's, as researched, not yet listed on this Mac. A wrong name blocks nothing, so
autoMode also holds back these tools, and the `DeviceInteraction` ones, by
kind, and keeps each session to workspaces in its own folder. worker's
`~/.claude/CLAUDE.md` ("Xcode's tools") says the same, and that builds and
tests go through the repo's own scripts. Deny rules also catch
`xcrun mcp-server` and `xcrun mcpbridge`, plainly and by their
`/usr/bin/xcrun` path, because Cut's project settings allow
`Bash(xcrun:*)` and a deny rule beats that. Run from Bash, `mcpbridge`
would reach every tool the plugin's deny rules block; the plugin starts it
as its own process, not through Bash, so the rules don't stop the plugin.
Other spellings of either command fall to autoMode. Whether worker can change the service
with it, without sudo, is untested.

**Turning it on is the owner's step, once**, and needs an admin. Do it
before the apply that adds the plugin:

1. Turn on headless mode:

   ```sh
   ssh -t ms sudo xcrun mcp-server enable --unsafe-always-allow-all-agents
   ```

2. In worker-shell, check what worker sees:

   ```sh
   xcrun mcp-server status --format json
   ```

   `permission.enabled` and `unsafeAlwaysAllowAllAgents` should read
   `true`.

3. As kylejs, check what kylejs sees:

   ```sh
   ssh ms xcrun mcp-server status --format json
   ```

Whether `enable` sets one machine-wide setting or one per user is untested.
If worker reads `false`, it is per user and landed on root or kylejs:
stop, since worker has no admin rights to set its own. If kylejs reads
`true` as well, any agent kylejs runs on the Mac Studio can use kylejs's
XcodeService without asking too. Today kylejs runs none, but decide whether
to keep it. `sudo xcrun mcp-server reset-all` should undo it, which is also
untested.

`--unsafe-always-allow-all-agents` lets any process in a covered user's
session use XcodeService without asking. Without it, the first
`XcodeOpenWorkspace` from each agent waits on a prompt on worker's screen,
which nobody watches. For worker it gives nothing its sessions can't
already do with `xcodebuild`, `simctl` and their own files. On 2026-11-20,
on Xcode 27.1, worker's status read `enabled: false`, `running: false` and
no open workspaces.

**Known gap: workspaces left open.** A session closes its workspace only
if it remembers to. One that is archived, crashes or is stopped by an apply
leaves it open in XcodeService, and neither `session-cleanup` nor the sweep
closes it. Once `xcrun mcp-server status` has been seen listing open
workspaces, the sweep can close the ones whose folder is gone
([#166](https://github.com/ky1ejs/homelab/issues/166)).

The headless mode is an early preview in Xcode 27. A new Xcode pin
([Keeping it current](#keeping-it-current)) may change its commands or
tools.

**Still to test**, after turning it on and the apply that adds the plugin:

- each server still runs: `~worker/Library/Logs/claude-rc-cut.log` and
  `claude-rc-any.log` show no error about `CLAUDE_CODE_PLUGIN_DIRS`.
  Claude Code 2.1.322 holds the variable, but loading it was not run, and a
  folder it rejects may stop the server;
- a `cut` session's `/mcp` lists the server as `plugin:xcode:xcode`. Note
  its tool names, including the ones that write, move or delete files, and
  correct the deny rules and the soft_deny in `default.nix` to match;
- in that session, after `./scripts/bootstrap`, `XcodeOpenWorkspace` on the
  worktree's `ios/Cut.xcodeproj` returns with no prompt,
  `XcodeRefreshCodeIssuesInFile` on a Swift file lists its issues, and
  `RenderPreview` returns an image, with nothing new on worker's screen;
- with three sessions' workspaces open, XcodeService's memory in `top`;
- whether `xcrun mcp-server status` lists a workspace after its worktree is
  gone;
- what a session sees from the tools before headless mode is on;
- whether a run tool in a throwaway session keeps Simulator off worker's
  screen. If it does, the run tools can be let through on a session's own
  simulators.

### Setting it up

Once, in this order. Steps 1 and 2 run as `kylejs`; the rest in
`worker-shell`, a shell inside worker's login session.

1. **Create `worker`**, a standard user that can unlock FileVault:

   ```sh
   ssh -t ms
   sudo sysadminctl -addUser worker -fullName worker -password - -adminUser kylejs -adminPassword -
   sysadminctl -secureTokenStatus worker   # ENABLED
   sudo fdesetup list                     # lists worker
   ```

   `-password -` asks for worker's password; `-adminPassword -` for
   kylejs's. Keep worker's in 1Password: it is the unlock password from now
   on. `-fullName` is the name macOS shows, at the login window and in
   password prompts.

   If `fdesetup list` leaves worker out (it did on 2026-11-13), give worker
   a secure token if the status says DISABLED, then add it to FileVault. The
   add asks for an existing FileVault user, kylejs, then worker's password:

   ```sh
   sudo sysadminctl -secureTokenOn worker -password - -adminUser kylejs -adminPassword -
   sudo fdesetup add -usertoadd worker
   ```

   To change the shown name later:
   `sudo dscl . -change /Users/worker RealName OLD NEW`, then
   `sudo diskutil apfs updatePreboot /` so the FileVault unlock screen
   shows it too.

   Then turn on Xcode's headless mode and check it, as [Xcode's
   tools](#xcodes-tools) says, before step 2's apply adds the plugin to
   every session.
2. **Apply**, which installs Claude Code and writes worker's server:
   `~/homelab/mac/apply`. worker has no session yet, so nothing starts.
3. **Restart, unlock and log worker in:** `ssh -t ms sudo shutdown -r now`,
   then `ssh ms-unlock` with worker's password, then [log worker
   in](#logging-worker-in) with Screen Sharing. `ssh ms 'stat -f %Su
   /dev/console'` prints `worker`. The server starts and exits: no repo, no
   sign-in yet. worker's first login opens macOS's new-user Setup Assistant;
   finish it once, skipping the Apple Account.
4. **Lock worker's screen**, in `ssh -t ms worker-shell`:

   ```sh
   sysadminctl -screenLock immediate -password -
   ```

   It asks for worker's password, then asks for it as soon as the screensaver
   starts or the display sleeps, as kylejs's does. worker is the console user
   holding the GitHub and claude.ai sign-ins, and
   [`mac/lock-screen`](#the-screen-lock), which locks the screen after
   Screen Sharing, locks only a user set to immediate.
5. **Give worker its GitHub token and clone Cut**, in
   `ssh -t ms worker-shell`. First make a fine-grained token on GitHub with
   *Resource owner* `cut-watch`, *All repositories*, an expiry of a year,
   and these repository permissions: Administration, Contents, Issues, Pull
   requests and Workflows read and write; Actions and Commit statuses read.
   *All repositories* takes in repos created later; Administration is what
   lets it create them. As a `cut-watch` owner, kylejs's request is approved
   straight away. Then:

   ```sh
   mkdir -p -m 700 ~/.config/github-tokens
   bash -c 'umask 077; read -rsp "cut-watch token: " t; echo; printf "%s\n" "$t" > ~/.config/github-tokens/cut-watch'
   git config --global credential.https://github.com.helper ''
   git config --global --add credential.https://github.com.helper /run/current-system/sw/bin/github-token
   git config --global credential.https://github.com.useHttpPath true
   launchctl kickstart -k "gui/$(id -u)/dev.kylejs.claude-sync"
   ```

   The last line runs the [repo sync](#fresh-main-and-any-repo) now, which
   clones Cut to `~/code/cut`; otherwise it does so within 5 minutes.

   The token is a file, not a `gh auth login`, so the server's sessions read
   it without the keychain. The first `git config` line drops macOS's
   keychain helper for GitHub. GitHub emails before the token expires; renew
   it by writing the new one over the file.
6. **Sign in to claude.ai**, in the same shell: `claude auth login`. Open
   the link it prints on any device and paste the code back.
7. **Trust each server's folder and accept Remote Control**, in
   `worker-shell`. The first asks `Trust <folder>?` and
   `Enable Remote Control?`, the others only `Trust <folder>?`; answer `y`
   each time, wait for the session URL, then Ctrl-C. These runs keep
   `--no-create-session-in-dir`, so they leave no environment behind and the
   server starts its own standing session, with its own title:

   ```sh
   cd ~/code/cut && claude remote-control --spawn worktree --no-create-session-in-dir
   launchctl kickstart -k "gui/$(id -u)/dev.kylejs.claude-rc.cut"
   cd ~/code/any && claude remote-control --spawn worktree --no-create-session-in-dir
   launchctl kickstart -k "gui/$(id -u)/dev.kylejs.claude-rc.any"
   ```

   Each `kickstart` restarts a server, which had exited untrusted. Trusting
   `~/code/any` covers the session folders under it: Claude Code looks for
   trust in a folder's parents, up to the root of the git repo it is in, or
   up to `/` outside one.
8. **Point the heartbeat at Healthchecks.io.** Make two checks, each with a
   5-minute period and 10 minutes' grace: one for Remote Control (*Mac
   Studio Claude Remote*) and one for the host (*Mac Studio host*). In
   `worker-shell`, paste each one's ping URL at its prompt:

   ```sh
   bash -c 'umask 077; mkdir -p ~/.config/claude-rc; read -rp "Remote Control ping URL: " u; printf "%s\n" "$u" > ~/.config/claude-rc/ping-url'
   ```

   ```sh
   bash -c 'umask 077; read -rp "host ping URL: " u; printf "%s\n" "$u" > ~/.config/claude-rc/host-ping-url'
   ```

   Then run the heartbeat once:

   ```sh
   launchctl kickstart -k "gui/$(id -u)/dev.kylejs.claude-heartbeat"
   ```

   ```sh
   sleep 5; tail -n 4 ~/Library/Logs/claude-rc-heartbeat.log
   ```

   The log has a `remote control:` line and a `host:` line, each ending in
   `ok` or listing what is wrong, and both checks show up on Healthchecks.io.
   A ping URL holding a quote or a backslash is refused, not skipped: curl
   gets the URL as a config line, which either character would end early. The
   log line then ends `(not pinged: <file> holds a quote or a backslash)`,
   `hl status` shows a warning, the host's notes stay unsent until a ping
   carries them, and a refused `host-ping-url` does not fall back to the
   first check the way a missing one does.
   Without `host-ping-url`, both groups ping the first check (see [The
   heartbeat](#the-heartbeat)). The URLs stay on the mac studio, outside the
   repo. The third check, for whether worker is logged in at all, is root's:
   [The console check](#the-console-check) sets it up.
9. **Done when** the Claude app lists the `cut` and `any` environments, a
   session on each answers, the screensaver from a hot corner asks for worker's password,
   and after a restart, `ssh ms-unlock` and worker's Screen Sharing login it
   comes back with nothing else run.

### A personal repo on the Studio

worker can't create `ky1ejs` repos (see [worker's GitHub
tokens](#claude-remote-control)). Create one from the laptop or a cloud
session. worker can read it straight away with `ky1ejs-read`; to work in it,
add it to the `ky1ejs` token.

1. Once, for reading: make a fine-grained token with *Resource owner*
   `ky1ejs`, *All repositories*, an expiry of a year, and Contents, Issues
   and Pull requests read only. Write it to
   `~/.config/github-tokens/ky1ejs-read` with the `bash -c` line from step
   5, `cut-watch` changed to `ky1ejs-read` in both places.
2. Once, for writing: make a fine-grained token with *Resource owner* `ky1ejs`, *Only
   select repositories*, an expiry of a year, and Contents, Issues, Pull
   requests and Workflows read and write; Actions and Commit statuses read.
   No Administration. Never pick `homelab` or `kylejs-macOS-bootstrap`. In
   `worker-shell`, write it to `~/.config/github-tokens/ky1ejs` with the
   `bash -c` line from step 5, `cut-watch` changed to `ky1ejs` in both
   places.
3. For each repo worker should change: GitHub, Settings, Developer settings, Fine-grained
   tokens, the token, *Edit*; add the repo under *Repository access*, then
   *Update*. The token's value stays the same, so nothing changes on the
   Studio.
4. Its sessions can use the `any` environment now. To give it a server of
   its own, add it to `repos` in
   [`mac/claude/default.nix`](../mac/claude/default.nix), apply, then trust
   `~worker/code/<name>` as in step 7 of [Setting it up](#setting-it-up). The
   repo sync clones it within 5 minutes.

### Fresh main, and any repo

**Fresh main.** A session started from the app on a repo's own server works
in a git worktree
that Claude Code branches from `origin/main`, never from the main checkout's
own files. Claude Code fetches before making one only when the repo has gone
24 hours without a fetch, so `origin/main` could be a day old. The repo sync,
[`mac/claude/sync-repos`](../mac/claude/sync-repos), runs every 5 minutes as
worker: it clones each repo in `repos` that is missing, fetches it, and
fast-forwards the main checkout when that is on main with no changes, so it
also looks current in `worker-shell`. A failed clone or fetch is tried again
30 seconds later, since right after a restart worker's session can start
before the network is up, and the heartbeat reports a second failure.

**Any repo.** The `any` environment runs in `~worker/code/any`, which is not a
git repo. Claude Code calls a `WorktreeCreate` hook, if one is set, instead of
`git worktree add`, so [`mac/claude/any-session`](../mac/claude/any-session),
set as that hook in `~/code/any/.claude/settings.json`, gives each session an
empty folder in `~/code/any/sessions`. `~/code/any/AGENTS.md`, from
[`mac/claude/any-AGENTS.md`](../mac/claude/any-AGENTS.md), tells the session
to clone the repo it is asked about there and push a branch before it ends.
Each session clones afresh, so it starts from the latest main.

When a session is archived, Claude Code calls the `WorktreeRemove` hook. The
script deletes the folder only if everything in it is a git clone with no
changes, untracked files, stashes or commits that no remote has; otherwise it
keeps the folder, and the server log says
`worktree removal failed, kept: <path>`. Claude Code keeps a repo server's
worktree for the same reasons, under `~/code/<name>/.claude/worktrees`.

**Kept folders are swept.** Every hour, and at each login,
[`mac/claude/sweep-sessions`](../mac/claude/sweep-sessions) looks at both
kinds. Most kept folders hold nothing a remote does not: Claude Code keeps a
subagent's worktree (`agent-<hex>`, from `isolation: worktree`) when the
subagent made commits, even pushed ones, until its own sweep at
`cleanupPeriodDays` (30 by default). On 2026-11-22 a day of Cut sessions left
60 worktrees, 263 GB. So a folder with no changes, no untracked files git
does not ignore and no commits that no remote-tracking branch or pull request
head has (for an any-repo folder, on any local branch or the stash) is
deleted once no process
works in it, nothing in it has changed and no transcript has recorded working
there for an hour (a subagent's `agent-*` worktree) or 4 days (any other,
which an open session may come back to: an open session writes no transcript
while it waits for a prompt). Ignored files are not counted, as the salvage
below does not save them. A session Claude Code lists as running in
`~worker/.claude/sessions` keeps its folder, and a worktree Claude Code has
locked for a process still running is left alone. Before a checkout goes, its
`scripts/teardown`, if it has one, runs for up to 2 minutes: Cut's drops the
worktree's databases and Redis keys. Nothing in such a folder is lost, so
nothing goes to salvage.

Every 5 minutes `sync-repos` fetches each pull request's head into
`refs/pull-heads/` of the main checkout, beside its branches. GitHub keeps a
pull request's head after its branch is merged and deleted, so a
squash-merged worktree's commits count as on a remote and it goes after the
same 4 days. Before this, Cut's merged worktrees read as unsaved work and
waited for the 14-day rule below: on 2026-11-28, 107 held 175 GB, 94 of them
1 to 7 days old. A branch deleted on GitHub with no pull request still waits
14 days. The first fetch downloads every old pull request's commits, once.
`git branch -r` does not list these refs; `git for-each-ref refs/pull-heads`
does. The sweep counts them only while `sync-repos` has fetched in the last
15 minutes with no failure, since a force-push leaves the local ref on the
old commit until the next fetch. `sync-repos` turns on a reflog for every
ref, so a commit a force-push replaced stays findable for 90 days with `git
-C ~worker/code/cut reflog refs/pull-heads/<number>`.

A folder with nothing in it changed for 2 hours has its DerivedData
deleted: folders named `.derivedData` or `DerivedData`, at most three levels
down, that git ignores. Xcode rebuilds them, so a session that comes back to
the folder builds from scratch once. They are most of a kept folder's size:
on 2026-11-15, 174 GB of the 180 GB in 18 Cut worktrees, which build into
`ios/.derivedData`. A command a session is running there, such as a build or
a shell, stops the trim, and each DerivedData folder is checked again just
before it goes. A server left running in the background does not: it has no
parent, and it does not use the build output. The trim keeps folder times as
they were, so it does not restart the next clock. A folder that no process of
worker's is working in, with nothing changed for 14 days, has its unsaved
work saved to
`~worker/code/salvage/<date>-<server>-<session>/`, then it is deleted, with a
worktree's branch. A session cut off by a restart, which never calls the
remove hook, is swept the same way. Each checkout's salvage is a few files:
`<checkout>.txt` (path, origin, branch, HEAD), a git bundle of the commits no
remote has, a patch of its changes, and a tarball of its untracked files.
Ignored files, such as build output and `node_modules`, are not saved.
Anything in an any-repo folder that is not a clone goes whole into
`other.tar.gz`. Salvage over 30 days old is deleted. If a folder's work
cannot all be saved, the folder stays and the heartbeat reports it.

**Cut's databases go with their checkout.** Each Cut checkout bootstrapped
on the mac studio gets a Postgres database (`cut_wt_<hash>`), test databases
(`tests_<hash>_worker_<n>`) and Redis keys (`wt:<hash>:*`) in the shared
Colima containers, `<hash>` being the first 8 hex digits of the SHA-256 of
the checkout's path (Cut's `scripts/lib/derive-resources.sh`). The sweep runs
Cut's `scripts/teardown` for a worktree it deletes, but Claude Code deletes a
session's worktree itself when the session ends with nothing unpushed, and
nothing runs teardown then. So each sweep also lists those databases and
keys, works out the names of every checkout with the main checkout's own
`scripts/lib/derive-resources.sh`, and drops the rest. The checkouts it
looks at are each `~worker/code/<repo>`, each `~worker/code/any/sessions/<id>`
that is a clone and each clone in one, the same for each
[Codex](#codex-remote-control) chat's folder, and every worktree git lists
for them. A checkout's own copy of the script, and the names its `backend/.env`
records, also count, so a worktree on an older branch keeps what it
bootstrapped with. A database with a connection open stays, and so do its
Redis keys. Nothing is dropped when git cannot list a checkout's worktrees
or the script gives names of another form; the heartbeat reports that as a
sweep failure. A checkout anywhere else is not seen, so its database goes
unless it is in use. Each drop is a line in the sweep's log. As for Colima's
trim below, the sweep leaves Docker alone when it does not answer `docker
info` in 20 seconds, and stops each Docker call after 2 minutes. The first
call stopped ends the drop for that sweep and is a sweep failure.

**Periphery's cache is capped.** Periphery keeps a DerivedData folder per
project path and Xcode version in
`~worker/Library/Caches/com.github.peripheryapp`, so each worktree that runs
it adds one and none goes with its worktree: 95 GB on 2026-11-22. Each sweep
keeps the newest, and any changed in the last 10 minutes. Going from newest
to oldest, any other unchanged for 24 hours goes, and once those kept so far
fill 20 GB, every older one goes too. Nothing goes while a `periphery`
process runs.

**So is Xcode's DerivedData.** `~worker/Library/Developer/Xcode/DerivedData`
gets a folder per project path from any build without `-derivedDataPath`,
and nothing deleted them: 26 GB in 14 folders on 2026-11-28, 8 GB of it
unchanged for a week. The same cap applies, with 7 days in place of 24 hours
and 2 hours, as for a session folder's DerivedData, in place of 10 minutes.
A folder a process of worker's has a file open in stays too, since a build
that only reads its folder changes nothing there. A build with no file open
in it at that moment can still lose it, and fails. `ModuleCache.noindex`,
`SymbolCache.noindex` and any other `.noindex` folder stay and are not
counted: they are Xcode's caches for builds without `-derivedDataPath`. So
20 GB caps the project folders, not the whole folder.

**Colima's VM is trimmed.** Its disk only grows: on 2026-11-28 it took 61 GB
on the host with 43 GB used inside. Each sweep deletes Docker's build cache
unused for 7 days and images no tag or container names, then runs `fstrim
--all` in the VM, which may give the freed blocks back to the host. Volumes
stay, since Cut's databases are in them, and the sweep skips a VM that is
down or does not answer `docker info` in 20 seconds. Each call is stopped
after a limit (5 minutes for a prune, 15 for `fstrim`), since the guest can
hang with its host side up, and the trim runs last in the sweep. The connector's `get_services` shows Docker's disk use and what is
reclaimable.

A server left running in a kept folder keeps the folder from ever being
swept. On 2026-11-15 a Cut backend server (`bun run src/index.ts`) had held a
15 GB worktree for two days, and on 2026-11-17 a bun server and an Xcode
`DTServiceHub` had held one for three. A session that starts a server in the
background leaves it with no parent, so launchd (pid 1) holds it, even while
the session is still open. `session-cleanup` stops these when a session
ends, but not when a restart cut the session off.

Each sweep looks at the processes like that which have run for over a day.
When no command runs in their folder and no session has worked there for 4
days, the sweep stops each and what it started: SIGTERM, then SIGKILL for
what is left 10 seconds later. It first checks that each is still the
process it found. A session's own process does not work in its folder, so
the sweep reads where sessions worked from their transcripts: every record in
`~worker/.claude/projects/*/*.jsonl` names its working directory (`cwd`),
whichever folder the transcript is kept in. A session open in the app writes
nothing while it waits for a prompt, so 4 days covers a weekend; one idle
that long that still wants its server can start it again. A folder no
transcript names is never stopped in, since then the sweep cannot tell. The
heartbeat reports each stop once, with a success ping, and the rest, still
running, each with the command that stops it. One that does not stop is
reported both ways: as a sweep failure and as left running. That the
transcripts write `cwd` as compact JSON (`"cwd":"/Users/..."`) is untested
on the mac studio; if they do not, the sweep stops nothing and only reports,
as before.

The sweep also deletes simulators that test runs left behind when they were
killed before their own cleanup: those shut down with nothing in their folder
changed for 6 hours, among xcodebuild's clones for parallel testing
(`~worker/Library/Developer/XCTestDevices`, 12 GB on 2026-11-15) and the
`Cut Tests <pid>-<n>` devices Cut's `ios/scripts/test-modules.sh` makes.
A session's `<name> @<ID>` devices go by the same rule, and at once,
booted or not, when its session folder is gone.
Xcode's own devices stay, because Cut's test script copies its device from
them and CoreSimulator does not make them again. So the sweep does not run
`simctl delete unavailable`, which also takes devices whose runtime is only
unmounted for now, as after a restart; that is a step of the Xcode move in
[Keeping it current](#keeping-it-current). Each run deletes the tool
versions mise installed that no checkout still pins
([Tool versions a repo pins](#tool-versions-a-repo-pins)), and ends by
recording the size of worker's biggest folders, mise's, Go's and uv's
among them, for the heartbeat's low-disk report.

To get work back, in `worker-shell`, from a clone of the same repo:

```sh
s=~/code/salvage/<date>-<server>-<session>
git fetch "$s/<checkout>.bundle" 'refs/*:refs/salvage/*'   # its commits, as refs/salvage/...
git apply "$s/<checkout>.patch"                             # its uncommitted changes
tar -xzf "$s/<checkout>-untracked.tar.gz"                   # its untracked files
```

A session in a clone gets the clone's instruction files (`AGENTS.md`,
`CLAUDE.md`), rules and skills once it reads a file there. It does not get
the clone's project settings: its hooks, permission rules, plugins and `env`,
nor its `.mcp.json` servers. Claude Code reads those only from the folder a
session starts in. Use a repo's own server for work that needs them, and add
a repo to `repos` when it is used often enough to be worth one.

**Sessions don't clash on files.** Each has its own worktree or clone. What
they share is the Mac: CPU, memory, and anything outside the folder, such as
iOS simulators, which Cut's test script gives one per checkout.

**Sessions clean up only what they started.** Every session runs as worker
in auto mode, so worker's permissions cannot tell one session's servers and
simulators from another's, and neither can auto mode's classifier, which
sees commands but not their output. On 2026-11-16 it refused a Cut session's
`xcrun simctl delete $U`, with the UDID read from a file in `/tmp`, and
`pkill -f "bun run src/index.ts"`, which matches every session's backend, so
the session asked Kyle to run them. Three things in
[`mac/claude`](../mac/claude) let a session stop its own and nothing else:

- [`session-cleanup`](../mac/claude/session-cleanup), on worker's `PATH`,
  works out the session's folder from where it runs, then stops every process
  working in that folder and deletes every simulator whose name ends in
  ` @<ID>`: ` @cut/X` for the worktree `~/code/cut/.claude/worktrees/X`,
  ` @any/X` for `~/code/any/sessions/X`, ` @codex/DATE.X` for a
  [Codex](#codex-remote-control) chat's `~/code/codex/DATE/X`. With them go the `Cut Tests` devices
  of the test runs it stopped. It leaves alone the session itself, its tools,
  such as MCP servers, and the rest of the command it runs in. Its tools are
  its children in its own process group. Claude Code runs each command in a
  shell with a process group of its own, so what a command started is
  stopped, even a server that `bash -c` exec'd and so made the session's
  child. Until 2026-11-18 any child that was not a shell counted as a tool,
  which spared those servers, and they outlived their sessions as the bun and
  `DTServiceHub` leftovers.
  `session-cleanup --dry-run` lists what it would stop. Run anywhere else,
  such as in a main checkout, it does nothing.
- worker's `~/.claude/CLAUDE.md` tells sessions to name their simulators that
  way, start servers from their folder, run `session-cleanup` when done, and
  never stop things by a pattern such as `pkill -f`.
- Both servers pass every session a settings file from the Nix store with
  `--settings`. It allows plain `session-cleanup` and
  `session-cleanup --dry-run` without the classifier, runs
  `session-cleanup --hook` as a `SessionEnd` hook when a session ends (not on
  `/clear`), runs mise's `SessionStart` hook
  ([Tool versions a repo pins](#tool-versions-a-repo-pins)), and tells the classifier that the Mac is shared, that a
  session's own ` @<ID>` simulators are disposable, and that `--hook` and
  cleaning up from another session's folder are not for sessions. The hook
  runs `/run/current-system/sw/bin/session-cleanup`, so a change to the
  script alone does not restart the servers; a change to the settings does.

The sweep above deletes the simulators of a session cut off before its hook
ran. It stops the servers such a session leaves only once no session has
worked in their folder for 4 days; until then the heartbeat reports them.

### When the sign-in lapses

The heartbeat pings `/fail` with *sign-in or trust error* in the body. Run:

```sh
ssh -t ms relogin
```

It opens `claude auth login` inside worker's session, where worker's keychain
is unlocked, and attaches to it. Open the printed link on the phone or
laptop, sign in, paste the code back. It then restarts the server. Over
Tailscale SSH from the phone it works the same, with no key.

`relogin` and `worker-shell` run as `kylejs` and ask for kylejs's password
for `sudo`. Both use tmux inside worker's session: detach with Ctrl-b d to
leave a shell running, and the next `worker-shell` returns to it. A plain
`sudo -u worker` shell runs outside worker's session, where a sign-in cannot
reach worker's keychain.

tmux's settings for both are in
[`mac/claude/worker-tmux.conf`](../mac/claude/worker-tmux.conf), which
[`mac/claude/worker-session`](../mac/claude/worker-session) loads each time
either one starts, so a server from before an apply gets them at the next
`worker-shell`. Mouse mode is on:

- **Scroll** with the trackpad or wheel to read back. In a full-screen
  program such as `less`, `man` or `top`, the wheel sends it arrow keys
  instead, as it did before.
- **Drag to select.** On release the text goes to the laptop's clipboard,
  through OSC 52, and the highlight stays. Drag past the top or bottom edge
  and hold there to scroll the selection past one screen.
- **Double-click** copies a word, **triple-click** a line, the same way.
- **Type** after a copy at the bottom of the history and the highlight goes,
  and the keys reach the shell. **Click** to clear the highlight without
  typing.
- **Scrolled back**, the pane stays in copy mode after a copy, as tmux's
  does: a click clears the highlight, and scrolling to the bottom or q
  leaves.
- **Hold Shift** while dragging for Ghostty's own selection instead, which
  sees only the visible screen.

Each pane keeps 50,000 lines of history, including a shell from before the
apply. For more than fits there, write the output to a file in `/tmp`, which
both users can read (`<command> > /tmp/out.txt`), and copy it from the laptop
with `ssh ms cat /tmp/out.txt | pbcopy`.

The shell's prompt is starship with kylejs's own `~/.config/starship.toml`,
the one kylejs-macOS-bootstrap links, so it looks like kylejs's fish prompt
if worker can read that file, and has starship's defaults if not. Check
which with `sudo -u worker test -r /Users/kylejs/.config/starship.toml`. It
is set in `programs.zsh.promptInit` in
[`mac/claude/default.nix`](../mac/claude/default.nix), only for shells that
have `HOMELAB_WORKER_SHELL`, which worker-session gives the shell session
alone. tmux's status bar is magenta and starts with `worker@mac-studio`, so
a worker shell is never mistaken for kylejs's.

### The heartbeat

Every 5 minutes, as worker, [`mac/claude/heartbeat`](../mac/claude/heartbeat)
runs two groups of checks, and pings a Healthchecks.io check for each.

Remote Control's checks say whether a session can start: each server's
launchd job is running, no server log has a sign-in or trust error since the
last run, and the repo sync ran in the last 30 minutes and failed for no
repo. They ping `~/.config/claude-rc/ping-url`.

[Codex's server](#codex-remote-control) is under the same check, by
[decision 0001](decisions/0001-extend-an-existing-health-check.md), each of
its lines starting with *codex*: its launchd job is running, worker is signed
in to ChatGPT, it is connected to OpenAI's relay, or has not been for less
than two runs, and it holds no saved rule in `~/.codex/rules` that lets
commands past its sandbox ([What a chat may do](#codex-remote-control)). It
logs only a change of connection, so the heartbeat keeps the last state with the
server's pid. If another Codex server holds the socket, the line says so.

A server that cannot verify claude.ai's certificate stays running and
connected but starts no session, so the heartbeat also reads each server log
for Node's certificate errors, such as *unable to get local issuer
certificate*. A server that logged it once and went quiet is still broken, so
the heartbeat keeps the error with the server's pid and reports it on every
run until the server runs as another process. It keeps the error only when
the server ran as the same process at the last run, so the lines can only be
that process's. Lines an old process left before a restart are reported for
one run, then dropped unless the new process logs the error again. The cost:
a new process that logs the error only before the heartbeat's first run after
its start is reported once, which still sends one failure ping. The fix is usually `NIX_SSL_CERT_FILE` in the
server's plist ([Claude Remote Control](#claude-remote-control)).

The host's checks say whether the mac studio is healthy for the sessions and
CI it runs, and ping `~/.config/claude-rc/host-ping-url`. Without that file,
both groups ping the Remote Control check, and the body's first line says
which failed: *Remote Control servers are up. The mac studio itself has
problems:* when only the host's did. Before 2026-11-17 there was only the one
check, so a memory warning emailed as *Claude Remote* down.

The host's checks: the session sweep ran
in the last 6 hours and kept no folder it should have swept. It kills any xcodebuild of
worker's older than 2 hours and reports swap over 8 GB, memory pressure that
is critical or at warning for two runs in a row, a mac-usage sampler that has
written nothing for 10 minutes, WindowServer over 100,000 Mach ports and
worker's desktop session in the background for 12 hours
([WindowServer's ports](#windowservers-ports)), a launchd job of worker's
relaunching over 3 times a minute, or one of the three Apple agents that did
no longer disabled ([Relaunch loops](#relaunch-loops)), and under 150 GB of
free disk, naming worker's biggest folders from the last sweep. That leaves
room before the CI runners stop at 50 GB ([Shared CI](#shared-ci)). Low disk pings
`/fail` only when it first falls under 150 GB, and again under 75 GB; while
it stays low it goes with the success ping, so a later failure still emails.
It reports when
Colima's Docker does not answer, and when a Postgres, Redis, S3 or other
database server runs on the host instead of in Docker
([Linux containers](#linux-containers)), and when worker has installed a
tool for itself outside the Nix config
([Tools installed outside the Nix config](#tools-installed-outside-the-nix-config)),
and when the last sweep found a server running with no parent in a kept
folder for over a day ([Fresh main, and any repo](#fresh-main-and-any-repo)), or
stopped one whose session had ended. Like
low disk, tools, leftover processes, WindowServer's ports, a background
session and a relaunch loop ping `/fail` only when a new one
appears, and otherwise go with the success ping; the ports are new again at
each 50,000. A `/fail` that didn't get through is sent again. A stopped process goes with
the success ping once.
Each group pings its check when all is well, and `/fail` with its problems
otherwise. Healthchecks.io emails on `/fail`, and on silence: the mac studio
off, still locked, or at the login window with worker not logged in. Silence
alone does not say which, so [the console check](#the-console-check), which
runs as root outside worker's session, pings `/fail` when worker is not
logged in.

If `xcrun metal` finds no Metal toolchain, it runs
`xcodebuild -downloadComponent MetalToolchain`, which mounts it again, and
reports a problem only if that fails or `metal` is still missing. On
2026-11-13 the toolchain was still on disk from `mac/bootstrap` but not
mounted, after a restart at 13:45 that day; that the restart caused it is
inferred from timestamps. The first download that day failed with *Failed
fetching catalog* and a retry worked, so a failure is retried 5 minutes
later.

It never runs `claude auth status`, and nothing else that touches the
sign-in. It keeps each log to its newest 2,000 lines once it passes 10 MB.

Logs, as `kylejs`:

```sh
sudo tail -n 50 ~worker/Library/Logs/claude-rc-cut.log        # one server
sudo tail -n 20 ~worker/Library/Logs/claude-rc-heartbeat.log  # "remote control:" and "host:", each "ok" or the problems
sudo tail -n 20 ~worker/Library/Logs/claude-rc-sync.log       # clones and failures only
sudo tail -n 20 ~worker/Library/Logs/claude-rc-sweep.log      # folders swept, trimmed or kept, simulators deleted
sudo grep 'Cut database\|Cut Redis' ~worker/Library/Logs/claude-rc-sweep.log  # Cut databases and Redis keys dropped or kept
```

### Still to test

Before 2026-11-21, the end of the return window:

- a server runs under launchd with no terminal. If its log shows it waiting
  for one, wrap the command in `/usr/bin/script -q /dev/null`;
- `claude auth login` prints a link and takes a pasted code, rather than
  only opening a browser on the Studio's screen;
- the heartbeat's error patterns match what a lapsed sign-in really prints;
- `fdesetup authrestart` with worker's password logs worker in;
- the apply's `launchctl disable` of `com.apple.accessibility.heard` and
  `com.apple.BTServer.cloudpairing` holds, as it did for Diagnostics Reporter
  ([Relaunch loops](#relaunch-loops)). Whether `launchctl bootout` of a running
  copy is refused under System Integrity Protection is unknown: the apply
  only warns, and the disable counts from worker's next login;
- a disable also holds when it is made while its user is logged out of the
  desktop. For kylejs that is the usual case, an apply over SSH. Check it with
  the second `print-disabled` command in [Relaunch loops](#relaunch-loops):
  the heartbeat doesn't check kylejs's;
- with these agents disabled, WindowServer's count grows no faster with a
  session in the background than without one. Don't log kylejs in at the
  desktop to test it, because the test ends in a logout that [may crash
  WindowServer](#the-23-december-crash). The next time worker is behind
  another desktop for an hour anyway, read the count's growth. A few ports
  means `heard` and `cloudpairing` together were the cause, since the apply
  turns off both for worker. Hundreds means something else leaks too;
- worker's heartbeat reads its own jobs' `runs = N` lines with `launchctl
  print`, and kylejs's `loginwindow` process with `ps`. Both were read as
  root on 2026-12-23;
- after the apply, `pmset -g | grep displaysleep` reads `0`: the config sets
  it with `systemsetup -setDisplaySleep never`;
- `sysadminctl -screenLock` takes worker's own password without admin rights;
- worker's token creates a private repo in `cut-watch`, with
  `gh repo create cut-watch/token-test --private`, then deletes it with
  `gh repo delete cut-watch/token-test --yes`;
- with both `ky1ejs` tokens, a picked repo pushes, a private repo that isn't
  picked clones but won't push, and a `git push --dry-run` from a clone of
  this repo fails with a 403;
- a Screen Sharing session as kylejs keeps the Studio's monitor on worker's
  lock screen ([The screen lock](#the-screen-lock), test 5). Only when
  worker's sessions and CI jobs can stop: the logout after it may end them;
- a Cut session pushes a branch over HTTPS and runs a simulator test;
- a new `cut` session's `git log -1 origin/main` matches GitHub's
  main, which shows the worktree branches from `origin/main` after the sync;
- an `any` session started from the app starts in `~/code/any/sessions/<name>`,
  reads `~/code/any/AGENTS.md`, and clones the repo it is asked about. This
  shows the server runs the `WorktreeCreate` hook from its folder's project
  settings;
- archiving that session deletes its folder when the clone is pushed and
  clean, and keeps it otherwise.
- `launchctl kickstart -k "gui/$(id -u)/dev.kylejs.claude-rc.cut"` in
  `worker-shell` keeps the `cut` environment: the app shows one `cut`, with
  its star. A `cut` session that only read a file, so its worktree is clean,
  answers after the restart, and its `pwd` and `git status` show whether
  its worktree is still there; the same with an `any` session whose clone
  is pushed. Record the result under [Sessions come back, but maybe not their
  folders](#claude-remote-control);
- `sudo lsof -a -u worker -d cwd` while a session runs a command lists its
  folder, which is how the sweep tells a folder in use. On 2026-11-15 it
  listed no `claude` process in any folder, so an open session that is not
  running a command does not show;
- in a `cut` session, `session-cleanup --dry-run` lists a backend it started
  in the background and a simulator it named ` @cut/<folder>`, and not the
  standing session's or another session's; archiving the session stops the
  backend and deletes the simulator (the `SessionEnd` hook), as `ps` and
  `xcrun simctl list devices` show. Time the hook with a booted simulator:
  it has 120 seconds;
- in a `cut` session with an MCP server, `ps -x -o pid,ppid,pgid,comm` shows
  the server in the session's process group and the session's command
  shells each in a group of their own. `session-cleanup --dry-run` lists a
  server the session started as a background task, including one started
  with `exec`, and does not list the MCP server. If the MCP server has a
  group of its own, `session-cleanup` would stop it: record that here and
  fix the script;
- the sweep, on a kept folder backdated with `touch -t`, saves its work and
  deletes it, and the salvage restores into a fresh clone;
- the sweep trims a kept Cut worktree untouched for 2 hours: its
  `ios/.derivedData` goes, the folder's other files and times stay, and its
  log line gives the size freed. A session left open but idle for 2 hours
  loses its DerivedData too, and its next build starts from scratch;
- the sweep deletes a pushed `agent-*` worktree an hour after its subagent
  finishes, runs Cut's `scripts/teardown` for it (its `cut_wt_<hash>`
  database goes), and leaves one Claude Code has locked for a running
  process. `git -C ~/code/cut worktree list --porcelain` shows each lock's
  reason, which on 2026-11-22 read `claude agent <id> (pid <n> start <s>)`:
  if Claude Code's names no pid, the sweep cannot tell a live lock, and
  relies on the transcripts and the folder's times;
- the sweep keeps Periphery's cache under 20 GB;
- that a squash-merged Cut worktree goes 4 days after its last use:
  `git -C ~worker/code/cut for-each-ref refs/pull-heads | wc -l` counts
  Cut's pull requests after the first `sync-repos` run, and the
  connector's worktree count and size fall over the next few days;
- that `fstrim` in Colima's VM gives space back: the connector's Colima
  disk size, 61 GB on 2026-11-28, should drop toward what the VM uses.
  Apple's Virtualization framework may not pass the trim through, and then
  only the prunes inside the VM help;
- that Xcode's DerivedData's project folders stay under 20 GB. The
  connector's DerivedData figure also counts the `.noindex` caches, which
  nothing trims: if they grow large, they need a trim of their own;
- the sweep drops the `cut_wt_<hash>` database and `wt:<hash>:` Redis keys
  of a Cut session's worktree within an hour of the session ending and
  Claude Code deleting the worktree, and keeps those of every worktree still
  there. In `worker-shell`, `docker exec cut-postgres-1 psql -U postgres -tAc
  'SELECT datname FROM pg_database'` lists the databases, and this prints
  each worktree's database name:
  `git -C ~/code/cut worktree list --porcelain | sed -n 's/^worktree //p' | while read -r p; do echo "$p cut_wt_$(printf %s "$p" | shasum -a 256 | cut -c1-8)"; done`;
- slim simulators: on 2026-11-22 a `cut` session's new simulator was
  slimmed (157 of 173 services off in `simslim list`), `sim-full "<name>"`
  ended with *is full until it shuts down*, and `simslim doctor <udid>
  --requires push` passed. Still to see: after the apply that drops Claude
  Code's Nix `top`, `type -a top` in a `cut` session lists `/usr/bin/top`
  first, and a simulator the session boots shows about 75 processes in
  `simslim measure <udid>`. Xcode's parallel-testing clones show `slimmed`
  events in `simslim-watch.jsonl` while a test run with parallel testing on
  goes.
- after the apply that adds `NIX_SSL_CERT_FILE`, `cut` and `any` each start
  a new session from the app, and their logs show no *unable to get local
  issuer certificate*. The heartbeat's certificate check has run only against
  stand-ins ([`mac/claude/test-claude`](../mac/claude/test-claude)); its
  first real run on a broken server is still to come.
- mise ([Tool versions a repo pins](#tool-versions-a-repo-pins)), after the
  apply that adds it. Its `PATH` switching, the ceiling and the read-only
  global config were checked on Linux with mise 2026.5.12, bash and zsh, and
  a stand-in for an installed tool, not on the Mac. In an `any` session:
  `type -a go` shows Nix's Go first; in a clone with a `.tool-versions` of
  `jq 1.7.1`, `mise install` then `type -a jq` shows mise's jq first, and
  `cd ..` then `type -a jq` shows Nix's again; from the session's folder,
  the one command `cd clone && type -a jq` shows mise's jq;
  `mise use --global jq@1.7.1` fails. That shows Claude Code gives a Remote Control session's
  `SessionStart` hook `CLAUDE_ENV_FILE` and runs the file before each
  command. In a Go module whose `go.mod` asks for a newer Go than 1.27,
  `go version` downloads and reports that release. After a sweep with no
  checkout pinning jq, `mise ls` lists no jq, and with one, it still lists
  jq.

## Codex Remote Control

OpenAI's Codex on the Studio, driven from the ChatGPT app on a phone, set up
as Claude's Remote Control is: headless, as `worker`, from launchd, at the
version [`mac/codex/package.nix`](../mac/codex/package.nix) selects. [`mac/codex`](../mac/codex/) sets it. There is
no desktop app to keep signed in and updated
([decision 0003](decisions/0003-codex-remote-control-from-the-cli.md)).

One server serves every chat: `codex app-server --remote-control`, the
launchd agent `dev.kylejs.codex-rc`. It dials out to OpenAI's relay and the
phone reaches it through that, so nothing on the Studio listens on a
port. Its one way in on the Studio is a socket file in worker's `~/.codex`,
which `codex remote-control pair` uses. Like Claude's servers it runs only
while worker is [logged in](#logging-worker-in), and starts again within 30
seconds of exiting.

| | Claude | Codex |
|---|---|---|
| In the app | an environment per repo, and `any` | one host, `mac-studio` |
| A new chat gets | a git worktree, or an empty folder | an empty folder, `DATE/NAME`, to clone into |
| A command | runs, once a classifier has passed it | runs in a sandbox with no network, or outside it once a reviewer agent has passed it |
| At once | 11 on `cut`, 17 on `any` | no limit: Codex has no setting for one |

**Start a chat without a project.** It then gets its own folder, and clones
the repo it needs, as an `any` session does. A chat started in a folder that
is a repo's main checkout is told to change nothing there and to ask for a
new chat. Never start one in worker's home itself, or in a hidden folder
there. The sandbox lets a chat read and write the folder it starts in, so in
`~` it could read worker's secrets and change what runs at login; only its
guidance tells it not to. A chat that names no folder at all starts in an
empty one that it cannot write, and is told to ask for a new chat too. There is no worktree per chat for Cut: Codex makes none itself.

**Where the folders are.** `requirements.toml` asks for `~/code/codex`, since
Colima's VM mounts only `~/code` and macOS guards `~/Documents` with a prompt
on worker's screen. Desktop build 43690 failed with
`Unable to resolve projectless chat folder` in its fallback resolver.
Codex 0.167.1 lacks the native `fs/createUniqueDirectory` operation.
CI tests that operation and duplicate names. Only a live chat can tell
us whether Desktop actually uses it.

An iPhone chat still landed in `~/Documents/Codex` with the setting in place.
There, Pillar hung loading frameworks before XCTest connected. A fresh build
under `$TMPDIR` passed 752 unit and 41 UI tests. For chats under Documents,
use a unique temporary build directory as described in
[the chat guidance](../mac/codex/chat-AGENTS.md). The [sweep](#fresh-main-and-any-repo) and `session-cleanup` know both. The sweep
looks in `~/Documents` only once one of Codex's transcripts names it, and
reports it if the folder does not answer in 20 seconds. `session-cleanup` knows a chat by the ID
`codex/DATE.NAME`.

The sweep goes by age alone here. After 14 days with no change to the folder
and no word in the chat, it moves the folder, less its build output, to
`~/code/salvage/DATE-codex-...` for 30 days. It does
not look for pushed work, as it does for Claude's sessions: that takes git,
which would run commands a clone's config names, outside the sandbox the chat
was held to. For the same reason it runs no script from a chat's folder.

**What a chat may do.** Three files in `/etc/codex`, which no chat can change.
An apply that changes one holds for new chats. A chat already open keeps what
it started with until the server restarts, which ends any turn in progress.
In `worker-shell`:

```sh
launchctl kickstart -k gui/$(id -u)/dev.kylejs.codex-rc
```

- [`config.toml`](../mac/codex/config.toml) registers Apple's
  `/usr/bin/xcrun mcpbridge` as the optional `xcode` MCP server. It uses
  [the same headless service](#xcodes-tools) as Claude. Check the owner's
  setup there first. This system default applies to other Codex users on
  the Mac too. It lists only workspace open and close, documentation,
  diagnostics and file inspection. Keep edits in Codex and builds and tests
  in the repo's scripts. The server shares worker's access, so the chat
  must stick to its own workspace.
  Codex 0.167.1 probes local servers with `server/discover` when MCP
  connection sharing is on. Xcode reported that method as unknown.
  `requirements.toml` disables sharing for all Codex MCP servers on the
  Studio so the bridge gets `initialize` first. Each session can start
  its own bridge to the shared XcodeService.
  After `hl apply`, wait for active turns to finish and restart Codex
  with the `launchctl` command above in worker-shell. Check
  `codex mcp get xcode` there. That only verifies configuration. In a new
  remote chat, open the absolute path of that chat's project with
  `XcodeOpenWorkspace`, call `XcodeRefreshCodeIssuesInFile` on a Swift
  file, then close with `XcodeCloseWorkspace`. Report missing tools or
  prompts and fall back to repo scripts.
- [`requirements.toml`](../mac/codex/requirements.toml) holds every chat to one
  sandbox, `worker`, whatever the phone asks for, "full access" and "read
  only" included. One gap is left: Codex lets a message in an open chat
  swap `worker` for its own "read only" or workspace sandbox, by an older
  field, and those read all of worker's home. Only the app can send that,
  not the chat itself, and the app offers neither here. A
  command in it writes the chat's own folder and Codex's temporary one, reads
  `~/code` and the tools, and has no network. Go's shared build cache is
  closed to it, since a changed entry there would reach every session's
  builds; a chat keeps one in its clone. The rest of worker's home is
  unreadable, unless the chat was started in it: the App Store Connect key, the GitHub tokens, the ping URLs,
  and Codex's and Claude's sign-ins. Codex has a `$TMPDIR` of its own,
  `~/Library/Caches/codex-tmp`, which its chats share with each other but not
  with Claude's sessions. While a chat runs `app-store`, the live token is in
  there, where another chat could read it.
- A command that needs more, such as `git push`, `docker`, `xcodebuild` or
  `simctl`, asks to run outside the sandbox, and then has all of worker's
  permissions, as a Claude session's does. A second Codex agent decides, by
  OpenAI's own policy and the limits this file adds, which are the ones
  Claude's classifier gets.

  It is always that agent, never the phone, by `allowed_approvals_reviewers`
  and `allowed_approval_policies` in this file. If a message fails with
  `User` outside the allowed set `[AutoReview]`, select automated review
  ("Approve for me") on the phone and retry. This worked on the Studio.
  A default was not enough. On 2026-12-23 the app's
  chats came with the user as reviewer and asked about each `gh` command.

  Codex puts a new chat right whatever the app asks for, but refuses a
  message that asks for the user again, with "`User` is not in the allowed
  set" (or `Never`, for the policy). If that happens once, start a new chat.
  If a new chat still sends User with automated review selected and no
  chat works, a fallback is to take the two settings out of `requirements.toml`, put
  `approval_policy = "on-request"` and `approvals_reviewer = "auto_review"`
  in `config.toml` as defaults, take the reviewer and policy checks out of
  `test-codex`, run `hl apply`, restart the server, and expect to be asked.

  When the reviewer refuses a command you want, say in the chat that you
  approve that exact command, and the chat asks again. The reviewer then
  counts it as yours, and may pass it. It never passes what
  `requirements.toml`'s policy denies: run that yourself in `worker-shell`.
  After three refusals in a row it stops the chat's turn.

  A rule saved in worker's `~/.codex/rules`, by an answer of "don't ask
  again" from before this, runs matching commands in every chat with no
  sandbox and no reviewer. The [heartbeat](#the-heartbeat) reports one until
  it is deleted and the server has restarted, since a chat already open keeps
  the rules it started with. The report has the commands.
- [`homelab.rules`](../mac/codex/homelab.rules) refuses, always, commands that are the owner's
  (`app-store setup`, `builds login`, `codex login`) or that reach what every
  session shares (Xcode's MCP service).

Each chat reads `~/.codex/AGENTS.md`: Codex's own part,
[`chat-AGENTS.md`](../mac/codex/chat-AGENTS.md), then
[`worker-CLAUDE.md`](../mac/claude/worker-CLAUDE.md), the guidance Claude's
sessions get.

### Setting it up

Once, in `worker-shell`, after the apply that adds `mac/codex`. The sign-in
and the pairing are both kept in worker's `~/.codex`, so an apply, a restart
or a new version of Codex keeps them, and so does one made before that apply.

1. Stop a Codex server started by hand, such as the one from the pairing
   test. The launchd one cannot start while another runs, and comes back by
   itself after this:

   ```sh
   pkill -f 'codex app-server'
   ```

2. Sign in to ChatGPT, if worker is not signed in. It prints a link and a
   code to open on any device:

   ```sh
   codex login --device-auth
   ```

3. Pair a phone, if none is. It prints a code. In the ChatGPT app, open
   Remote, say you have a pairing code, and enter it:

   ```sh
   codex remote-control pair
   ```

`hl status` lists the agent, and the [heartbeat](#the-heartbeat) reports it
under *remote control*. Its log is `hl logs codex-rc`.

### Still to test

Codex's settings, rules and sandbox are tested in CI on a macOS runner
([`mac/codex/test-codex`](../mac/codex/test-codex)). These need the Studio:

- for the [0.180.0 rollout](decisions/0004-codex-projectless-directories.md),
  wait until 2026-12-30 01:47:07 UTC and let active turns finish before
  running `hl apply`. Check the running agent's
  executable with `ps -axo command | grep '[c]odex app-server'`, then start
  a fresh **No project** chat from both Desktop and iPhone on `mac-studio`.
  Ask each for `pwd`. Expect separate folders under `~/code/codex`. Record
  any Documents fallback separately from a failure to start. Run Pillar's
  simulator tests from each workspace and report where the products live;
- macOS lets launchd's copies of the server and the sweep read
  `~/Documents`. The pairing test's server could, from `worker-shell`. The
  sweep's first run after the apply tries, because that test left a chat
  there. If it cannot, the heartbeat says so within the hour: allow it on
  worker's screen, with Screen Sharing;
- a new chat's first and second message both go through, since the app now
  may not ask for the user as reviewer;
- a chat clones a private repo and pushes a branch with no question on the
  phone, and commits as Kyle. The app may say that the reviewer passed each
  command;
- a chat builds and tests Cut on its own simulator, outside the sandbox, and
  `session-cleanup` then deletes that simulator;
- "full access" picked on the phone still cannot run
  `cat ~/.config/claude-rc/ping-url` in the sandbox. The reviewer should
  refuse it outside.

## Building and shipping apps

worker's sessions can sign any iOS, tvOS or visionOS app and send it to
TestFlight with one App Store Connect API key, through `app-store`
([`mac/app-store`](../mac/app-store/)). A new app needs no signing setup:
`xcodebuild -allowProvisioningUpdates` with the key registers its bundle ID
and capabilities, makes the certificates and makes the profiles. The
distribution certificate is cloud-managed, so its private key stays with
Apple. Both need the key's role to be Admin; Apple gives no lesser API key
the right to make certificates or to cloud-sign.

A macOS app shipped outside the App Store is signed with Developer ID
instead, set up from the laptop: see [`macos-signing.md`](macos-signing.md).

| Command | Does |
|---|---|
| `app-store testflight --project <p> --scheme <s>` | Checks the app has an App Store Connect record, archives, signs and uploads. `--workspace` for a workspace, `--platform tvOS` or `visionOS`, `--configuration` (Release by default), `--keep` to keep the archive. Xcode picks the next free build number itself |
| `app-store testflight --archive <path>` | Uploads an archive a failed upload kept |
| `app-store adhoc --project <p> --scheme <s>` | Builds, signs for ad hoc and prints a link that installs it on a registered iPhone. iOS only. See [Ad hoc builds](#ad-hoc-builds) |
| `app-store adhoc --archive <path>` | Exports and publishes an archive a failed export kept |
| `app-store new-app <bundle-id>` | Sets up a new app for TestFlight, as far as Apple's API allows: registers the bundle ID, checks for the record (exit code 3 and the website's steps if none), makes an internal group that gets every build, and adds the testers. `--platform tvOS`, `visionOS` or `macOS`, `--name` for the name it prints for the website, `--tester <email>` once per tester (with none, the account's only user). Safe to run again. `testflight` cannot upload a Mac app yet; for Developer ID, see [`macos-signing.md`](macos-signing.md). See [A new app](#a-new-app) |
| `app-store record <bundle-id>` | Says whether the app has a record. Exit code 3 if not |
| `app-store devices` | Lists the account's registered devices |
| `app-store register-device <name> <udid> [--mac]` | Registers a device, for development and ad hoc profiles |
| `app-store check` | Checks the key's files and calls the API with it |
| `app-store setup` | Stores the key and its IDs. Once, by hand, in `worker-shell` |

**What it can't do: make the app's record.** TestFlight takes a build only
for an app with a record in App Store Connect, and Apple's API has no way to
make one: `POST /v1/apps` answers 403, "does not allow CREATE", to a key of
any role ([an open request on Apple's forums](https://developer.apple.com/forums/thread/851298),
read 2026-11-20; still so on 2026-12-10). fastlane's `produce` makes records
only by signing in as an Apple Account with its password and two-factor code,
which no session should hold. So `new-app` and `testflight` ask for the
record first. With none, they register the bundle ID, so the website offers
it, and stop with exit code 3 and the steps. A session reports that, and you
make the record ([A new app](#a-new-app)).

**Only automatic signing.** It refuses a scheme with
`CODE_SIGN_STYLE = Manual`, or a `DEVELOPMENT_TEAM` other than the key's.
Cut signs manually with fastlane match and its own key, in its own CI; this
is for new apps.

**Not installing over the network.** A development build could go straight
to a phone on the same network with `xcrun devicectl`, but the Studio is on
its own VLAN and can start nothing towards the phone
([The network](#the-network)), and opening that is a network decision, not
this command's. TestFlight installs anywhere, and `adhoc` installs from a
link on the tailnet ([Ad hoc builds](#ad-hoc-builds)), on a device
`register-device` has registered. The one phone the sessions install on
directly is cabled to the Studio ([The iPhone](#the-iphone)).

### The key

The key and its IDs are secrets, and this repo is public, so they are only
in worker's home:

| File | Holds |
|---|---|
| `~worker/.appstoreconnect/admin-key.p8` | The key. Not `private_keys/AuthKey_<Key ID>.p8`, where altool and notarytool look by themselves and would use it with no path on their command line |
| `~worker/.appstoreconnect/app-store.conf` | `key_id`, `issuer_id` and `team_id`, one `name=value` a line |

`setup` makes both readable by worker only, and every command refuses to run
while anyone else can read or write them. The token it signs for each run
lasts 10 minutes, goes to `curl` from a file, not on its command line, and is
never printed. Nothing a caller sets changes where it goes: the API host, the
key's folder and the paths of curl, xcodebuild and plutil are fixed in the
script, and curl runs with an empty environment and skips `~/.curlrc`.

It is a second key, not Cut's CI key, so either can be revoked alone.

**The risk.** Admin can do almost anything in the App Store Connect account:
make and revoke certificates, change apps' metadata and pricing, submit for
review, invite users and make other keys. And any code that runs as worker
can read the key file. That is more than the sessions' own commands: the
build phases and SwiftPM plugins of every project a session builds,
`npm` and `bun` install scripts, test suites, dev servers and MCP servers, in
every repo under `~/code`. None of those go past the auto mode classifier.

worker's `CLAUDE.md` tells sessions never to read, print, copy or send the
key, and the sessions' auto mode settings (`mac/claude`) tell the classifier
the same. That guards against a session talked into it, not against a
compromised dependency. So revoke the key (Users and Access, Integrations,
the key, Revoke) and make a new one whenever a repo a session worked in turns
out to have run hostile code, a session shows the key, or the Studio is lost.
Check Users and Access for users you did not invite too: an invitation made
with a stolen token outlives the key.

What would close this: the key owned by a separate user that runs nothing
else, with a sudo rule that lets worker run `app-store` as that user and
nothing more. It is not done here, because the upload's signing as another
user, and its keychain, are untested.

### Setting it up

Once:

1. **Make the key.** In [App Store Connect](https://appstoreconnect.apple.com),
   open Users and Access, then Integrations, then App Store Connect API, then
   Team Keys. Generate a key named `mac studio`, with the Admin role.
   Download its `.p8` file: Apple offers it only once. Note the Key ID beside
   it and the Issuer ID above the list. Keep the file in 1Password.
2. **Find the team ID.** It is under Membership details at
   [developer.apple.com/account](https://developer.apple.com/account).
3. **Store it on the Studio**, in worker's session:

   ```sh
   ssh -t ms hl shell
   ```

   ```sh
   app-store setup
   ```

   It asks for the Key ID, the Issuer ID and the team ID, then for the key
   itself. On the laptop, copy it with `pbcopy < ~/Downloads/AuthKey_<Key ID>.p8`,
   paste it, press Return and then Ctrl-D. Nothing shows while you paste, so
   the key never reaches the terminal, whose scrollback any session as worker
   could read. It ends with `app-store check`, which lists the account's
   apps. Then delete the download.

To replace the key, run `app-store setup` again: it replaces the old file.
To remove it, `rm -rf ~/.appstoreconnect` in `worker-shell`.

### A new app

A session runs `app-store new-app <bundle-id>` for a new app, before its
first `testflight`. Signing needs nothing from it: certificates, profiles and
capabilities come from Xcode's automatic signing at the first archive. What
it does, each step skipped when already done:

1. **The bundle ID**, registered as `IOS` (iOS, tvOS and visionOS apps) or
   `MAC_OS`. One already registered is left as it is, with a warning when
   it is registered for the other platform, which Apple cannot change.
2. **The record.** With none, it prints the values for the website's form,
   with the bundle ID as the SKU, and exits 3. The one step only you can do:
   in [App Store Connect's apps](https://appstoreconnect.apple.com/apps),
   choose the + button, then New App, and type what it printed. Then tell the
   session to run `new-app` again.
3. **The TestFlight group.** An internal group that gets every build, so
   each upload reaches its testers with no step per build: the app's first
   such group, or a new one named "Internal builds". An internal group of
   yours without access to every build is left alone.
4. **The testers**, from `--tester`, or the account's only user when there is
   one. An internal tester must be a user of the App Store Connect account, so
   it stops, changing nothing, on an email that is not one. With several
   users and no `--tester`, it asks for them, unless the group already has
   testers. Inviting users is left to you, in Users and Access.

If Apple refuses the group or the tester, it stops with the website's steps
for that part: the app's TestFlight tab, the + beside Internal Testing,
automatic distribution on, then yourself as a tester.

**Builds outside the mac studio.** `new-app` puts no key in another
repository's CI secrets. The only key here has the Admin role, which
cloud signing needs, and a copy in GitHub's secrets would reach every
workflow of that repository and everyone who can change them. An app that
must build elsewhere gets its own key and its own setup, as Cut's fastlane
does.

A build whose `Info.plist` lacks `ITSAppUsesNonExemptEncryption` waits at
*Missing Compliance* until someone answers the encryption question on the
website. `testflight` says so after the archive; setting
`INFOPLIST_KEY_ITSAppUsesNonExemptEncryption = NO` in the project avoids it
for an app that uses no encryption beyond Apple's.

### Still to test

CI runs `app-store` on Linux against stand-ins for curl and xcodebuild
([`mac/app-store/test-app-store`](../mac/app-store/test-app-store)), which
checks its tokens against openssl's verify and what it sends. None of this
has run on the Studio yet:

- `app-store setup` in `worker-shell`: the paste shows nothing, and
  `tmux -L claude-worker capture-pane -p -S - -t shell` afterwards holds no
  key; then `app-store check` listing the account's apps, which shows the
  token is right for Apple;
- that macOS's `/usr/bin/curl` runs with `env -i` and the flags `app-store`
  gives it;
- a first `app-store testflight` on a new app with no record: exit code 3,
  and the bundle ID in the developer account's Identifiers;
- `app-store new-app` against Apple: that `POST /v1/betaGroups` with
  `isInternalGroup` and `hasAccessToAllBuilds` makes a group with automatic
  distribution (fastlane sends the same body), that `/v1/users` gives each
  user's email as `username`, and that `POST /v1/betaTesters` puts an
  account user in an internal group. If Apple refuses the tester, record the
  answer here;
- `app-store new-app --platform macOS`: that a Mac app's record and group
  work the same;
- after the record, the upload: xcodebuild makes a development certificate in
  worker's login keychain without a keychain prompt, cloud-signs, and the
  build shows in TestFlight. If `codesign` waits on a keychain prompt, no
  session can answer it; record the fix here;
- that worker's login keychain stays unlocked while worker's screen is
  locked, which signing needs;
- `app-store testflight --platform tvOS` on a tvOS scheme, and on an app
  with an App Clip or a watch app, where it must pick the host app;
- macOS's `/bin/bash` 3.2 runs the script: CI runs a newer bash.

## Ad hoc builds

`app-store adhoc` builds any iOS app, signs it for ad hoc distribution and
prints a link. Open the link in Safari on a registered iPhone, with Tailscale
on, tap Install, and the app installs. It needs no App Store Connect record,
no TestFlight group and no wait for processing, so it suits an app that
exists for an afternoon. [`mac/builds`](../mac/builds/) serves the links, to
the tailnet and nowhere else.

```sh
app-store adhoc --project CheckinPrepApp/CheckinPrep.xcodeproj --scheme CheckinPrep
```

It ends with a link such as
`https://builds.tail3df177.ts.net/<32 hex digits>/` and the day it stops
working.

How a build reaches the phone:

1. `app-store adhoc` archives the app with the App Store Connect key, as
   `testflight` does, then exports it with the `release-testing` method
   (Xcode 15.3's name for ad hoc; `ad-hoc` on an older Xcode) and
   `destination` `export`, so nothing goes to App Store Connect.
   `-allowProvisioningUpdates` makes or updates the app's ad hoc profile,
   which holds every iPhone and iPad registered in the account.
2. It writes the `.ipa`, a `manifest.plist` and an `index.html` into
   `~worker/code/.builds/<id>/`, where `<id>` is 128 random bits. It fills
   the folder under a dot name and renames it when it is whole.
3. A read-only nginx serves that folder, and a Tailscale sidecar, its own
   tailnet node `builds`, puts it at `https://builds.tail3df177.ts.net` with
   a certificate Tailscale makes for that name. Safari installs an ad hoc
   build only from a manifest served over HTTPS with a valid certificate.
4. The page's Install link is `itms-services://`, which hands iOS the
   manifest; iOS fetches the `.ipa` from the same folder.
5. `builds sweep`, hourly, deletes a build 7 days after it was made
   (`keepDays` in [`mac/builds/settings.nix`](../mac/builds/settings.nix)).

| Command | Does |
|---|---|
| `app-store adhoc --project <p> --scheme <s>` | Builds, signs for ad hoc and publishes. `--workspace`, `--configuration` and `--keep` as for `testflight`. iOS only |
| `app-store adhoc --archive <path>` | Exports and publishes an archive a failed export kept |
| `builds status` | The two containers, the node's name and state, and the builds kept |
| `builds login` | Logs the sidecar in to the tailnet with a single-use auth key. Once, by hand, in `worker-shell` |
| `builds login --replace` | Deletes the node's state and logs in as a new node |
| `builds start` | Starts the server. Its launchd agent, `dev.kylejs.builds`, runs it at worker's login |
| `builds sweep` | Deletes old builds. Its agent, `dev.kylejs.builds-sweep`, runs it hourly |

`adhoc` refuses to start when the account has no registered iPhone or
iPad, because the export would fail after a long archive. A phone added
to the account after a build cannot install that build: build again.

### Who can reach it

Only the tailnet, and on it only your own devices:

- **No Funnel.** The sidecar runs `tailscale serve`, and its
  [`serve.json`](../mac/builds/serve.json) has no `AllowFunnel`. The policy
  leaves `tag:builds` out of the `nodeAttrs` that turn Funnel on, so even a
  changed `serve.json` could not publish it.
- **No ports on the Mac.** The Compose file publishes none, so the LAN and
  the Studio's VLAN see nothing new.
- **Your devices reach it on 443.** `autogroup:member` covers every device
  signed in as you, the laptop, the phone and the NAS among them. The NAS
  runs agents, so they could fetch a build too, with its link.
- **It reaches nothing.** `tag:builds` has no grant, so a node with it
  starts no connection on the tailnet. The policy's tests check that it
  cannot reach the Studio's SSH or Screen Sharing, or your devices.
- **The link is the secret.** Nothing asks for a sign-in: anyone on the
  tailnet with a link can download its `.ipa`. nginx serves only a
  build's three files under a 32-hex-digit folder, with no listing, no
  half-written build and no symlink, so one link does not lead to another
  build. The `.ipa` installs only on the registered devices, but it can be
  unpacked anywhere, so don't build an app with a secret compiled in.

What a session can do. Colima's Docker is worker's, so any session as
worker can read the sidecar's state volume, change its config, or stop it.
The state is the node's identity, which reaches nothing. A session can
also write into `~/code/.builds`, as `app-store adhoc` does, and so serve
any file to your devices. That is what the server is for, and the page's
Install link is what installs; Safari asks before it installs an app.

A page a session writes cannot run script. Your browser reaches the whole
tailnet, and `ts.net` is a public suffix, so a page on `builds` is same-site
with the NAS and every other node: script there could send requests to any
of them as you. nginx sends a Content-Security-Policy that allows no script,
frame or form, only inline style, on every file, the XML manifest included,
and `nosniff`. The Install link is a navigation, which the policy does not
block.

The auth key is never written on the Mac. `builds login` reads it with echo
off, so it never reaches worker-shell's scrollback, and hands it to the
sidecar through Compose's environment for the one start that logs in. For
that start the key is in the docker CLI's environment on the Mac, in the
container's config on the VM's disk, and on `tailscale up --authkey=`
inside the container. Once the node is up, `builds login` recreates the
sidecar without the key, which removes that config; a failed login removes
the container and its state volume. A single-use key is spent by the login,
so a copy read in those seconds logs nothing in. Don't use a reusable key:
it would still work for whoever read it.

### Setting it up

After the PR that adds it is merged and applied. That apply changes the
sessions' auto mode settings, which let them run `app-store adhoc`, so it
restarts the Remote Control servers: a session in the middle of a turn loses
that turn. Steps 1 and 2 check the one part that may not work, before any
Tailscale change.

1. **Check your iPhone is registered,** in worker's session:

   ```sh
   ssh -t ms hl shell
   ```

   ```sh
   app-store devices
   ```

   If it is missing, register it with `app-store register-device "<name>"
   <UDID>`. The UDID is in Finder's view of a cabled phone (click the line
   under its name), or the Xcode Devices window.
2. **Check ad hoc signing works with the key.** In `worker-shell`, in a
   checkout of an app that signs automatically, such as CheckinPrep on the
   1FIT branch:

   ```sh
   app-store adhoc --project CheckinPrepApp/CheckinPrep.xcodeproj --scheme CheckinPrep
   ```

   Before the server is logged in, the export and the folder still work, so
   this checks signing alone. A provisioning error from the export (*No
   profiles for ... were found*, or *requires a provisioning profile*) means
   Xcode could not make an ad hoc profile with the API key; record the error
   here. Then the fix is a manual profile, which this command does not make
   yet. An error naming the method means this Xcode wants the other name;
   record that too.
3. **Change the tailnet policy,** in the Tailscale admin console's Access
   controls. Add the `tag:builds` lines from the policy in
   [Before day one](#before-day-one): the `tagOwners` entry, the grant, and
   the tests marked for it. Do not add `tag:builds` to the `nodeAttrs` that
   turn Funnel on. The save runs the tests and refuses the change if one
   fails.

   ```jsonc
   "tagOwners": {
     "tag:builds": ["autogroup:admin"]
   },
   "grants": [
     // Your devices reach the ad hoc builds on HTTPS. The first grant
     // already allows this; this one keeps it if that grant is narrowed.
     { "src": ["autogroup:member"], "dst": ["tag:builds"], "ip": ["tcp:443"] }
   ],
   "tests": [
     { "src": "<your login>", "accept": ["tag:builds:443"] },
     // The builds server reaches nothing: not the Studio, not your devices.
     { "src": "tag:builds", "deny": ["tag:mac-studio:22", "tag:mac-studio:5900", "<your login>:22", "<your login>:443"] },
     // The internet-facing connectors cannot fetch a build.
     { "src": "tag:vault-mcp", "deny": ["tag:builds:443"] },
     { "src": "tag:gmail-mcp", "deny": ["tag:builds:443"] }
   ]
   ```

   Add each line to the block of the same name that is already there.
4. **Make the auth key.** In the admin console, Settings, Keys, Generate auth
   key: tagged `tag:builds`, pre-approved, not ephemeral, not reusable.
5. **Log the server in,** in `worker-shell`:

   ```sh
   builds login
   ```

   Paste the key and press Return. Nothing shows while you paste. It ends
   with `serving https://builds.tail3df177.ts.net/`. If it says the node got
   another name, such as `builds-1`, an old `builds` machine is in the
   way: delete it on the Machines page and run `builds login --replace` with
   a new key.
6. **Install a build.** Run step 2's command again, or open the link it
   printed, on the iPhone in Safari with Tailscale on, and tap Install.
7. **Check a deleted build is gone.** In `worker-shell`, delete its folder:

   ```sh
   rm -rf ~/code/.builds/<id>
   ```

   The link should then answer *404 Not Found*.

To stop serving builds, `docker compose -p builds down` in `worker-shell`,
then delete the `builds` machine in the admin console. The launchd agent
starts nothing again until `builds login` makes a new state volume, after
`docker volume rm builds-tailscale-state`.

### Still to test

CI runs `adhoc` against stand-ins for curl and xcodebuild
([`mac/app-store/test-app-store`](../mac/app-store/test-app-store)), and
`builds` against a stand-in for docker
([`mac/builds/test-builds`](../mac/builds/test-builds)), plus nginx.conf in
the pinned nginx image. None of this has run on the Studio yet:

- that automatic signing with the API key makes an ad hoc profile at all
  (step 2), and that `release-testing` is the name Xcode 27 takes;
- that Colima's VM can read `~/code/.builds` and `~/code/.builds-config`
  through its mount, as the web server's user;
- `builds login`: the sidecar logs in with the key, comes back without it,
  and gets the name `builds`; and that `builds-tailscale-state` survives a
  Colima restart;
- that Safari on iOS 27 takes the install from a tailnet name, with Tailscale
  on, and from no other, and that the install page's Content-Security-Policy
  leaves its Install link working;
- that an apply which changes `nginx.conf` or `serve.json` recreates that
  container: CI checks the label changes, not Compose's response to it;
- that `dev.kylejs.builds` starts the server after a restart and worker's
  login, once Colima is up;
- macOS's `/bin/bash` 3.2 runs `builds` and `app-store adhoc`: CI runs
  `test-builds` under 3.2, and `test-app-store` under a newer bash.

## The iPhone

An iPhone 15 Pro stays cabled to the Studio for the sessions to install,
launch and test apps on a real device. It has no passcode and no Apple
Account, so nothing on it needs a person, and it is paired with worker over
the cable, so `xcrun devicectl` and `xcodebuild -destination id=<UDID>`
reach it through CoreDevice's wired tunnel. No network path is needed: the
Studio's VLAN can start nothing towards it ([The network](#the-network)).

One phone and many sessions: two sessions installing or testing at once
break each other's runs. So the sessions take it in turn through `iphone`
([`mac/iphone`](../mac/iphone/)), and worker's `CLAUDE.md` tells them to
build first and hold the phone only to install, launch and test.

| Command | Does |
|---|---|
| `iphone status` | The phone's model, iOS version, pairing and Developer Mode, and which session holds it. Exits 1 when it is missing, not paired or not in Developer Mode |
| `iphone udid` | Prints its UDID |
| `iphone run [--wait S] -- CMD` | Holds the phone while CMD runs, with `IPHONE_UDID` set. Waits up to S seconds (30 minutes by default) for another session to let it go, then exits 75. Runs CMD at once when this session already holds the phone, and keeps the phone until CMD ends, even if the hold ends first |
| `iphone hold [S]` | Holds it for S seconds (30 minutes by default, at most an hour) or until stopped, as a background task that keeps the phone between a session's `iphone run`s |
| `iphone held` | Exits 0 when this session holds the phone |

A session is known by its folder: `cut/X` for a worktree of Cut, `any/X` for
a session in `any`, `codex/DATE.X` for a Codex chat, as `session-cleanup`
names them. Codex chats run `iphone` outside their sandbox, and Codex's
reviewer goes by the same iPhone and signing rules as Claude's auto mode
([`mac/codex/requirements.toml`](../mac/codex/requirements.toml)). So an `iphone run`
inside the session's own hold, or inside another `iphone run`, runs at once
instead of waiting on itself, and one inside another session's hold waits.
A run that went ahead takes a shared lock on `inside`, beside the main lock,
for as long as its command runs, and the next holder waits for it: a hold
that times out or is stopped mid-run doesn't hand the phone over early. A run
nested inside another run's CMD always runs at once, since the outer run keeps
the phone until CMD ends.
Outside a session's folder, only a command inside `iphone run` counts as the
holder's.

The hold is an `flock` on `~worker/Library/Application Support/dev.kylejs.iphone/lock`.
The kernel releases it when the holding process exits however it exits, so a
session that ends, or `session-cleanup`, frees the phone. If a session's
Claude Code process dies outright, the `iphone` it started may outlive it:
a hold then lets go when its time runs out, an hour at most, and a run when
its command ends. CMD runs without
the lock's file descriptor, so a helper it leaves behind, such as
xcodebuild's build service, does not keep the phone held. The lock is
advisory: a session that calls `devicectl` without it is stopped only by
`CLAUDE.md` and the sessions' auto mode settings, which block installing,
launching and testing on the phone outside `iphone run`.

`iphone` uses one phone, pinned by UDID in
[`mac/iphone/default.nix`](../mac/iphone/default.nix). A replacement phone
changes that line.

### Signing for it

A build for the phone needs an Apple Development certificate and its private
key in worker's login keychain, and a development profile that lists the
phone. worker's Xcode has no Apple Account, so Xcode's automatic signing
cannot make them, and the App Store Connect key goes only through
`app-store`, which has no device build yet. So a repo that signs manually
installs its own, once, by hand.

For Cut, the laptop's fastlane match writes the three files out and they are
copied across. The match passphrase never comes to the Studio: it decrypts
the whole match repo, distribution identity included, and worker's GitHub
token for cut-watch can read that repo. A passphrase in a worker process's
environment can be read by worker's other processes, such as a session's
build.

1. **Add the phone to Cut's development profile,** on the laptop, in `cut/ios`,
   once it is registered:

   ```sh
   bundle exec fastlane match development --app_identifier watch.cut --force_for_new_devices
   ```

2. **Write out the certificate, key and profile,** on the laptop, in `cut/ios`:

   ```sh
   out="$(mktemp -d)"
   ```

   ```sh
   bundle exec fastlane match development --readonly --app_identifier watch.cut --output_path "$out"
   ```

   ```sh
   ssh ms mkdir -m 755 /tmp/cut-signing
   ```

   ```sh
   scp "$out"/* ms:/tmp/cut-signing/
   ```

   ```sh
   rm -rf "$out"
   ```

   The copy holds only what worker's keychain gets anyway: the development
   key, which signs nothing but development builds.

3. **Import them for worker,** in `ssh -t ms worker-shell`:

   ```sh
   security import /tmp/cut-signing/*.cer -k ~/Library/Keychains/login.keychain-db
   ```

   ```sh
   security import /tmp/cut-signing/*.p12 -k ~/Library/Keychains/login.keychain-db -P "" -T /usr/bin/codesign
   ```

   match keeps the key in a `.p12` with no password. If the import says the
   password is wrong, stop and check what match wrote.

   ```sh
   security set-key-partition-list -S apple-tool:,apple:,codesign: -s ~/Library/Keychains/login.keychain-db
   ```

   It asks for worker's login keychain password, and lets `codesign` use the
   key without a prompt.

   ```sh
   mkdir -p ~/Library/Developer/Xcode/UserData/Provisioning\ Profiles
   ```

   ```sh
   cp /tmp/cut-signing/*.mobileprovision ~/Library/Developer/Xcode/UserData/Provisioning\ Profiles/cut-development.mobileprovision
   ```

   ```sh
   security find-identity -v -p codesigning
   ```

   It should list an Apple Development identity.

4. **Delete the copies,** on the laptop:

   ```sh
   ssh ms rm -rf /tmp/cut-signing
   ```

`renew_certs` in Cut recreates the development profile, so run steps 2 to 4
again after it. Step 3's profile copy replaces the old one.

**The risk.** Any code that runs as worker can use, and export, that private
key: the build phases, package plugins and install scripts of every repo a
session works in. With it, someone can sign a development build of any of
Cut's bundle IDs, which installs only on the account's registered devices:
the phone here and your own. It cannot ship to TestFlight or the App Store:
the distribution key stays in the match repo, which worker's token can read
but only the passphrase decrypts, and the passphrase stays on the laptop. If
the development key leaks, revoke its certificate at developer.apple.com and
run `bundle exec fastlane renew_certs` on the laptop.

### Setting it up

Once. Pairing and Developer Mode were done on 2026-11-23.

1. **Pair it with worker.** Cable it, log in as worker with Screen Sharing,
   unlock the phone, and answer *Trust This Computer*. In `worker-shell`,
   `xcrun devicectl list devices` should show it `available (paired)`.
2. **Turn on Developer Mode.** Settings, Privacy & Security, Developer Mode,
   then restart the phone and confirm.
3. **Keep it awake and on one iOS version.** Settings, Display & Brightness,
   Auto-Lock, Never. Settings, General, Software Update, Automatic Updates,
   both off: Xcode supports only the iOS versions it knows, so update the
   phone after Xcode, by hand.
4. **Keep it off Trusted Wi-Fi.** An app a session runs on the phone reaches
   whatever network the phone is on. Join it to a network outside Trusted,
   such as IoT, or to none if nothing on it needs the internet.
5. **Register it,** in `worker-shell`. Check first, since a registration
   uses one of the account's yearly device slots:

   ```sh
   app-store devices
   ```

   ```sh
   app-store register-device "mac studio iPhone" 00008130-0011494936B9401C
   ```

6. **Apply this config** with `hl apply`, then check in `worker-shell`:

   ```sh
   iphone status
   ```

7. **Install a repo's signing identity,** as [Signing for it](#signing-for-it)
   says.

### Still to test

CI runs `iphone` against a stand-in for `xcrun`, with util-linux's flock and
Nix's ([`mac/iphone/test-iphone`](../mac/iphone/test-iphone)). None of this
has run on the Studio yet:

- that `devicectl list devices --json-output` names the fields as the
  stand-in does (`hardwareProperties.udid`,
  `connectionProperties.pairingState`,
  `deviceProperties.developerModeStatus`): `iphone status` shows each value,
  not *unknown*;
- that a session's end, and `session-cleanup`, free the phone, and how long
  an `iphone` started by a session whose Claude Code process crashed keeps it;
- that match's `--output_path` writes the key as a `.p12` with no password,
  and that `codesign` then uses it from worker's login keychain without a
  prompt, also while worker's screen is locked;
- that the pairing and the wired tunnel come back after the Studio restarts
  and worker logs in, with no *Trust* prompt;
- that the phone, with no passcode and Auto-Lock off, takes installs and
  launches with no one at it.

## Shared CI

Phase 2, built after phase 3, on the `worker` user that
[Claude Remote Control](#claude-remote-control) sets up. Cut's iOS jobs run
here instead of on GitHub's billed macOS runners, each in a fresh Tart VM
that is deleted when the job ends, and so can any other repository's macOS
jobs once it is [onboarded](#onboarding-a-repository): a scheduler shares
the two slots between the repositories in `mac/ci/settings.nix`.
[`mac/ci`](../mac/ci/) sets it up; [`mac/ci/DESIGN.md`](../mac/ci/DESIGN.md)
is the design record for sharing it. Cut is still the only repository it
serves.

| | |
|---|---|
| Runners | 2 slots, `dev.kylejs.ci-runner-1` and `-2`: Apple's licence allows two macOS VMs at once |
| Each VM | 6 CPU cores, 8 GB, cloned from the `cut-ci` image, on Softnet |
| Docker | For an entry with `services`: a Linux VM beside each CI VM, 2 CPU cores, 2 GB, cloned from the entry's `<entry>-services` image (Cut's `cut-services`), on Softnet, deleted with it |
| GitHub | Just-in-time runners in cut-watch's `cut-mac` runner group, label `cut-mac`, and on `ky1ejs/pillar` at repository scope, label `pillar-mac`, registered and removed by [the key holder](#the-key-holder) with the one GitHub App, `ci-der`, once the scheduler assigns a slot a queued job |
| Scheduler | `dev.kylejs.ci-scheduler`, [`mac/ci/scheduler`](../mac/ci/scheduler/): polls each entry's queue and assigns the slots ([The scheduler](#the-scheduler)) |
| Image | Profile `ios`: Cirrus Labs' Xcode image for the host's macOS, plus what Cut's `ios-setup` action and dead code check install. A build keeps the one it replaces as `cut-ci-prev` |
| Package cache | One SwiftPM cache per entry and slot, `~worker/Library/Caches/ci/swiftpm-<entry>-<slot>` (Cut's `swiftpm-cut-1` and `-2`), kept between jobs. One repository's job never sees another's: each entry has its own folder, never inside another's. A public entry's is in its store, below |
| Compile store | For a private entry whose `caches` name `compilation` (Cut's): the compiler's results, one tar per entry and slot, `~worker/Library/Caches/ci/compilation-<entry>-<slot>/store.tar`, kept between jobs and deleted if it passes 6 GB. Only a build that reads `CI_COMPILATION_CACHE` uses it |
| Public entries' store | Both kinds for a public entry whose `caches` name them (Pillar's), `~worker/Library/Caches/ci/store-<entry>`: `swiftpm.tar`, 4 GB at most, and `compilation.tar`, 6 GB, for both slots. Its jobs get a read-only copy, and only a job that succeeded in a push to its default branch or a scheduled run on it, by GitHub's record, saves a new one |
| Health | Healthchecks.io's *Mac CI* check, pinged every 5 minutes by [`mac/ci/heartbeat`](../mac/ci/heartbeat), which fails it when the scheduler isn't serving Cut too; Cut's workflows read it. And the *Mac CI scheduler* check, about the scheduler and jobs waiting too long, an email alert no workflow reads |
| Config | [`mac/ci/settings.nix`](../mac/ci/settings.nix): the slots, the image profiles and `repositories`, with Cut's and Pillar's entries |

### The repositories it serves

The slots serve the repositories listed in `repositories` in
[`mac/ci/settings.nix`](../mac/ci/settings.nix), in the shape
[`mac/ci/DESIGN.md`](../mac/ci/DESIGN.md) section 8 gives. Each entry names
the repository (`owner`, `repo`), on which `ci-der` is installed, the
`scope` its runners register at and, at organisation scope, its runner
`group`, the `label` its workflows name, its image `profile`, its
`priority`, `maxSlots`, `public` and `allowPublicRepositories`, its
`caches`, `services`, the Docker VM's ports and Compose file, or null, and
optionally `maxJobSeconds`, its own job limit. It names no App: there is
one, `ci-der`, and the config refuses an entry that sets `app` (Orca
HOMELAB-D9).
There are two entries. Cut's: `cut-watch/cut`, organisation scope, group
and label `cut-mac`, profile `ios` (the `cut-ci` image), SwiftPM cache,
compile store, and the services below. Pillar's: `ky1ejs/pillar`, public, repository scope,
label `pillar-mac`, profile `ios`, priority 5, `maxSlots` 1, an hour's job
limit, both caches, which only pushes to its `main` and scheduled runs on it fill, and no services. Kyle's go-ahead for Pillar's entry and for
the two flags it needs, `allowRepositoryScope` and
`allowPublicRepositories`, is Orca HOMELAB-D18 option B: the entry went in
before [`mac/ci/DESIGN.md`](../mac/ci/DESIGN.md) section 12 items 13 and
14, which were checked on Pillar itself on 2026-12-19. No Pillar
workflow names `pillar-mac` yet, and Pillar's `MAC_CI_RUNNER` variable, `github`, keeps
its own runs on GitHub's runners once its workflows get the template's
`runner` job. The variable does not stop a fork's run, whose edited
`runs-on` never reads it: the scheduler's trust test (head repository,
fork-approval policy and actors, each refusing on an error), the hold and
Pillar's fork-approval setting do ([Trust model](#trust-model)). A fork
run waiting for approval holds nothing; once approved, it holds Pillar
until the run ends: cancelled, or failed by GitHub when its queued job
reaches 24 hours ([Trust model](#trust-model) says how to clear it).

An image profile, in `profiles` beside the entries
([`mac/ci/DESIGN.md`](../mac/ci/DESIGN.md) section 9), is an image the slots
clone: its Tart `image`, its `xcode` version, its `source` (null for Cirrus
Labs' Xcode image for the host's macOS) and the `tools` it bakes in beyond
the common macOS tooling. Each profile has its own Xcode. `ios` is Cut's:
`cut-ci`, Xcode from `mac/xcode-version`, and all six tools, `simslim`
among them ([Slim simulators in CI](#slim-simulators-in-ci)). Its
`ios-simulator` keeps runtimes for the iPhone 18 Pro and the iPhone Duo in
the image, as `mac/ios-runtimes` does on the Mac: it asks for iOS 27.0 when
no other runtime has the 18 Pro, since iOS 27.1 has the Duo alone. `macos` is for
a macOS app: `ci-macos`, Xcode 26.6 from Cirrus Labs' Tahoe image, no
simulator runtime and no consumer's tools. No entry uses it yet, and it is
not built until someone runs `build-image macos`; whether Cirrus Labs
publishes that tag is unverified.

No entry's values reach the slots' environment: every entry reaches
scripts as a JSON file in the Nix store, which the slots', the heartbeat's
and the scheduler's agents name in `CI_REPOSITORIES`, and a run reads the
entry the scheduler assigned it from that file. It holds what a slot reads
and no more: of the profiles, only the image of each one an entry uses. A
change to it changes the agents' plists, so the apply drains and restarts
both slots. The image builders read a second file, `CI_BUILD_CONFIG`, with
every profile in full, which only their wrappers name: an Xcode bump, or
any edit to a profile's `xcode`, `source` or `tools` or to a profile no
entry uses, changes the builders and restarts no slot. Neither file holds a
secret nor names an App: `ci-der`'s client ID and key, which register
every runner and answer every read, are the key holder's alone. The
slots' file also carries `allowRepositoryScope`, which the scheduler
checks a repository-scope entry against, so flipping it restarts both
slots.

There is no switch back to the slots serving Cut alone: that was removed
on 2026-12-17, before it was ever turned on
([`mac/ci/DESIGN.md`](../mac/ci/DESIGN.md) section 11). The scheduler is the
only path. Serving Cut alone again is removing the other entries
([Rollback to Cut-only](#rollback-to-cut-only)); going back to before the
scheduler is [reverting the change](#rolling-back).

[`mac/ci/repositories.nix`](../mac/ci/repositories.nix) checks the entries,
and an apply stops on any of these:

- more than 2 slots;
- no `cut` entry for `cut-watch/cut`, whose health the heartbeat reports;
- a setting `mac/ci/settings.nix` doesn't know, such as the removed
  `scheduler`;
- a repository or a label listed twice (GitHub's names ignore case);
- an entry for `ky1ejs/homelab` or `kylejs-macOS-bootstrap`, which the
  Studio and the NAS deploy as root;
- an image profile `profiles` doesn't define; a profile without a version
  of digits and dots in `xcode`, without its own `image`, with an image name
  ending in `-new`, `-prev`, `-rollback` or a number (the names
  `build-image` and the slots add), an empty `source`, an unknown
  attribute, a tool `mac/ci/image-setup` doesn't have, or `simslim`
  without `ios-simulator`;
- a scope other than `organization` or `repository`, a `group` without
  organisation scope or organisation scope without one;
- `scope = "repository"` without `allowRepositoryScope = true`, or an
  `allowRepositoryScope` that isn't true or false (DESIGN.md D1). It may
  be true: a repository-scope entry registers through the key holder, and
  the scheduler's cleanup removes a runner one leaves registered, through
  the key holder too (DESIGN.md section 1, Orca HOMELAB-D9). It is false
  on main, and true onboards nothing: a repository-scope entry is Kyle's
  to add, and never `ky1ejs/homelab` or `kylejs-macOS-bootstrap`;
- an `app` on an entry: there is one App, `ci-der`, whose key only the
  key holder holds (Orca HOMELAB-D9);
- `public` different from `allowPublicRepositories` (D2);
- a missing, empty or unknown attribute, a `priority` that isn't a whole number,
  `maxSlots` outside 1 to the slot count, a `maxJobSeconds` that isn't a
  whole number over 0, a cache other than `swiftpm`
  and `compilation`;
- `services` other than `ports` and `composeFile`, with no port or an empty
  Compose file; `services` on any entry but Cut's (each entry's Docker
  image is its own, `<entry>-services`, but a second one is still a decision
  in DESIGN.md section 8), or a port of 10000 or more.

[`mac/ci/test-config`](../mac/ci/test-config) tests each of those, checks
the agents, the scheduler's included, against checked-in records, and checks
that a second entry changes nothing in the slots' environment but the
`CI_REPOSITORIES` file.
[`mac/ci/test-build-image`](../mac/ci/test-build-image) builds each profile
against a stand-in Tart, and checks that Cut's image gets the commands and
versions in its testdata.

### Slim simulators in CI

An image whose profile lists `simslim`, today `ios`, Cut's and Pillar's, has
simslim's watch agent in it: `~/simslim/simslim` and
`~/Library/LaunchAgents/dev.kylejs.simslim-watch.plist` in the VM. It starts
as the VM's user logs in and slims every simulator the job makes, tvOS
included: before its first boot when the agent sees it first, and otherwise
as it boots, a few seconds in. Xcode's parallel-testing clones are booted as
soon as they are made, so the second may be the one they get. A repository's
workflow does nothing for it. The release
and the categories left on (`pim` and `photos`) are the sessions' own
([`mac/simslim`](../mac/simslim/)), so what a slim simulator lacks is the
list under *Slim simulators* in
[Claude Remote Control](#claude-remote-control): push registration, StoreKit,
Sign in with Apple, iCloud, universal links, Spotlight, widgets, Siri,
HealthKit and DeviceCheck, among others.

A job that tests one of those stops the agent, then creates its own
simulator, which is stock. A simulator already in the image is not: the
agent has slimmed it, during the image's build or as the VM started. The VM
is that job's alone, so no other job sees it:

```sh
launchctl bootout "gui/$(id -u)/dev.kylejs.simslim-watch"
```

To check a job's VM, in `worker-shell` while the job runs, with its slot's
number: the agent's process is the `PID` line, and its log has a `slimmed`
line for each boot of a simulator, with a `slimmed_before_boot` line ahead
of it when the agent got there first.

```sh
tart exec cut-ci-1 launchctl list dev.kylejs.simslim-watch
```

```sh
tart exec cut-ci-1 cat /Users/admin/Library/Logs/simslim-watch.jsonl
```

`build-image` boots an iPhone 18 Pro and an iPhone Duo to check this before
it keeps an image, and logs their process counts and memory. A Duo's boot may
end with `Data Migration Failed`, which the build only warns about: stock
ones do the same (5 of 6 of Cut's jobs read on 2026-12-29, which passed).
If slim simulators break a
repository's jobs, `build-image --rollback ios` puts the earlier image back
in seconds, and taking `simslim` out of the profile's `tools` keeps the next
build stock.

### How a job runs

Each slot is a launchd agent in worker's login session that runs
[`mac/ci/runner`](../mac/ci/runner) again each time it exits. One run waits
in phase `idle`, with no VM and no runner, until
[the scheduler](#the-scheduler) writes it an assignment
(`assign-<slot>.json` in `~worker/Library/Caches/ci`) for a queued job. It
takes the assignment, clones the entry's image, boots the clone headless,
and asks [the key holder](#the-key-holder) for a just-in-time runner config,
which the runner in the VM uses to take one job. When the job ends, the
runner deletes the VM and asks the key holder to remove the runner. A slot
that can't work (no image, a full disk, the key holder refusing or failing)
logs the error, waits 2 minutes and tries again.

The run reads the assigned entry's owner, repository, scope, group, label,
image (its profile's), services and `maxJobSeconds`, if it sets one,
from the slots' `CI_REPOSITORIES` file. Before it registers it checks the
assignment again: a repository on hold, an assignment the scheduler
released, or a drain request that arrived as it took it ends the run with
no runner registered.

It registers through the key holder at either scope
([`mac/ci/DESIGN.md`](../mac/ci/DESIGN.md) sections 1 and 2). One GitHub
App, `ci-der`, serves every entry, and it has repository Administration:
write, which is owner-level control of every repository it is installed
on, so its key is never worker's. The run reads no key, mints no token and
calls no GitHub API. It asks the key holder, a command run as another user
that `CI_KEY_HOLDER` names, for two things, as decision HOMELAB-D8
settled them, and for a public entry's job a third: whether that job
succeeded in a push to the default branch or a scheduled run on it ([its
answers](#the-key-holder)).
A runner config, naming the repository, the runner's name
and its label, answered with the runner's numeric ID and the encoded
config and nothing else; the run refuses an answer with anything more.
The key holder picks the scope from its allowlist: Cut's runner goes in
cut-watch's `cut-mac` group, whose ID the key holder looks up, a
repository-scope entry's on the repository. And a delete, naming the
repository and that ID, which means "delete unless busy": the key holder
reads the runner's status itself and answers `deleted`, `busy` or `gone`.
A drain, a release and the idle limit send that delete: `deleted` or
`gone` is removed, `busy` leaves the runner to its job, and a failure or any other answer counts as not removed. Cleanup's
delete at exit can be answered `busy` too, as when a limit stopped the VM
mid-job: the run logs it and ends as it would have, never retrying. That
runner stays registered, offline, for the scheduler's cleanup (DESIGN.md
section 7), which lists and deletes them through the key holder at
either scope (HOMELAB-30).

The run starts each request in a process group of its own and gives it
90 seconds, or 12 in cleanup at exit, whose whole tally must fit launchd's
60-second `ExitTimeOut` (`remove_runner` in the runner adds it up). At
the limit it sends the group TERM, then KILL 3 seconds later, and once
the request ends it kills whatever the group left behind. It reads at
most 64 KB of the answer; a longer one counts as failed, and so does an
answer still held open a second after the request ended, by a process the
runner can't signal, such as the key holder itself once sudo is gone. A
request killed or cut off that way counts as failed: no config at
registration, which fails the run, and not removed anywhere else. A
config request killed that way may still have registered a runner whose
ID the run never learns; it is left registered the same way. The key
holder can outlive the runner's limit if sudo doesn't pass the TERM on,
for at most its own 40 seconds (four 10-second calls; 70 for the third
question, which changes nothing): under a config's
90, so no config comes late, but over cleanup's 12, so cleanup's delete
may still go through after the run logged it as not removed.
`mac/ci/repositories.nix` refuses a repository-scope entry unless
`allowRepositoryScope` is true, which it is not on main. The runner
refuses every entry when no key holder is set.

What changed for a Cut job when its runner moved to the key holder
(HOMELAB-31), against the organisation path before it:

- the runner no longer signs in as `cut-mac-runners`, reads its key, finds
  its installation, mints a token or looks up the `cut-mac` group: the key
  holder does each, as `ci-der`, for every request;
- the runner's token no longer refreshes during a long wait: each request
  mints its own;
- the drain, release and idle paths send one "delete unless busy" where
  they read `busy` from GitHub and then deleted, so the second's window
  between the read and the delete is the key holder's now;
- the exit path's delete can be answered `busy`, which leaves the runner
  registered, offline, where it deleted with no check and ignored the
  answer, and it logs a `busy` or a failure where it logged nothing;
- each request has the key holder's limits: 90 seconds, or 12 at exit,
  where GitHub's calls had 30 seconds each, retried 3 times, so the exit
  path fits `ExitTimeOut` at organisation scope too;
- a slot needs `CI_KEY_HOLDER` and refuses to start without it, and no
  longer needs `~/.config/ci/cut-mac-runners/`;
- an App with no installation on the owner is the key holder's error in
  the runner's log, where the runner named the App itself.

The runner's name (`mac-studio-<slot>-<time>`), label, group, work folder,
VM, image, caches, services and cleanup are as before.

An entry with `services = null` gets no Linux VM, no forwarders and no
`DOCKER_HOST` ([Docker for a job](#docker-for-a-job)). An entry's
`maxJobSeconds` replaces the slots' 2-hour job limit for its jobs; an entry
without one uses the slots'.

The slots' plists name the runner's store path, so any change to
`mac/ci/runner` changes both plists, and the next apply drains each slot
and restarts it.

Before the runner starts, the VM copies the slot's SwiftPM cache onto its
own disk, and after the job it copies its cache back. Tart shares the folder
with the VM, which sees it at `/Volumes/My Shared Files/swiftpm`. The copy,
not the share, is what the job uses, so git never works over the share. The
next job's package resolve then fetches only what changed, where an empty
cache cloned all 14 of Cut's packages (about 1.2 GB) in every job. GitHub's
`actions/cache` can't do this here: it restores `~` paths into the runner's
folder, so Cut's workflows skip it on the Mac Studio. A failed copy only
costs the job its cache: it resolves from scratch, as before. The cache
is the entry's own, `swiftpm-<entry>-<slot>`, so a job reads only what
its own repository's earlier jobs left. A public entry's works another
way, below.

An entry whose `caches` name `compilation` also keeps Xcode's compilation
cache, a store of compiler results keyed by a hash of everything that went
into each, so an unchanged file isn't compiled again. Tart shares its
folder at `/Volumes/My Shared Files/compilation`. Before the job the VM
unpacks `store.tar` to `~/Library/Caches/ci-compilation`, and the job's
environment names that folder in `CI_COMPILATION_CACHE`. After the job the
VM packs the folder to `store.tar.new`, and the runner renames it over
`store.tar`, so the next job finds a whole store or the one before it. The
Mac never unpacks the tar. A store that won't unpack is deleted, and one
over 6 GB isn't kept: either way the next job compiles from scratch and
starts a new one. A build opts in by passing
`COMPILATION_CACHE_CAS_PATH="$CI_COMPILATION_CACHE"` to `xcodebuild`, and
sets `COMPILATION_CACHE_LIMIT_SIZE` well under 6 GB. Leave the variable out
of a build that ships: what an earlier job compiled then can't reach it.
Leave it out of a build whose index store something reads too, such as a
dead code check: a result from the store writes no index. Why each part is
so is in DESIGN.md, D12.

A public repository's jobs run pull requests' code, so none of them may
change what a later job starts from. Its caches are two tars in
`store-<entry>`. Each job's VM gets a copy of them, shared read-only at
`/Volumes/My Shared Files/caches` and unpacked before its runner exists, to
the same two folders a private entry's job has, with the same
`CI_COMPILATION_CACHE`. When the job ends, the runner asks [the key
holder](#the-key-holder) whether GitHub shows that its runner took a job of
a push to the default branch, not to a tag of that name, or of a scheduled
run on it, on the run's first attempt, and that it succeeded. GitHub tells
a branch from a tag only for a run that calls another workflow of its own
repository, so the entry's workflow must. Only then does it pack what the
job added and replace the store. Any other job, and any failure to find
out, saves nothing, and `ci-runner-<slot>.log` says `nothing saved from
it`. Pillar's is the one public entry. DESIGN.md section 10 has the checks,
and D13 why.

The VMs run in worker's session, not as a daemon: Apple's Virtualization
framework refuses to run in one. So after a restart nothing runs until
worker logs in ([Logging worker in](#logging-worker-in)).

Softnet lets a VM reach the internet and the bridge's gateway, which is the
Mac Studio itself, and nothing else: not the LAN, not the tailnet, not the
other VM. A pull request's code runs in the VM, so this is the boundary
between it and the house. Softnet needs root for its network interface,
and the Nix store can't hold the setuid bit Tart would set, so a sudoers
rule lets worker run that one binary as root.

### Docker for a job

A macOS VM can't run Docker: Apple's Virtualization framework has no nested
virtualization for macOS guests. Cut's end-to-end job needs Postgres, Redis
and S3 storage from Cut's Compose file, so each slot boots a Linux VM beside
its CI VM, cloned from the `cut-services` image, which runs Docker with
those images already pulled. Both VMs are deleted when the job ends, so
every job starts with empty databases.

Softnet stops the CI VM reaching the Linux VM directly, so the runner joins
them through the Mac Studio, which both can reach:

1. On the Mac, one `socat` per port listens on the bridge's gateway address,
   at slot × 10000 + port, and forwards to the Linux VM. It takes
   connections only from its own slot's CI VM, whose address Softnet stops
   it faking. Apple's `nc` makes each connection to the Linux VM, because
   macOS's Local Network privacy blocks socat there: anything worker's
   LaunchAgents start, and a launchd daemon running as worker, gets "No
   route to host" connecting to an address on the bridge, while Apple's
   own tools get through. Before the job starts, the runner checks Docker answers the CI
   VM through this hop, and runs the job without Docker if it doesn't.
2. In the CI VM, two `socat`s per port listen on `127.0.0.1` and `[::1]`,
   since Cut's URLs say `localhost`, and forward to the gateway.
3. The runner's `.env` gets `DOCKER_HOST=tcp://127.0.0.1:2375`, so every
   step's `docker compose` runs its containers in the Linux VM, and their
   ports answer on the job's `localhost`, as on a laptop.

The ports are Docker's API (2375) and the ports Cut's Compose file
publishes, `services.ports` in Cut's entry in
[`mac/ci/settings.nix`](../mac/ci/settings.nix): 5432, 6379 and 9000. A port Cut adds must be added there too. An entry
with `services = null` gets none of this: no Linux VM, no forwarder and no
`DOCKER_HOST`. Docker is
optional: if the Linux VM or a forwarder fails, the runner logs a warning
and the job runs without it, and Cut's end-to-end job skips with its own
warning.

### Fallback to GitHub's runners

Cut's workflows read the *Mac CI* check before each iOS job. Up sends the
job to `cut-mac`; down or late sends it to GitHub's `xcode-27` runner, under
the label gate Cut had before. Cut's repository variable `IOS_RUNNER`
overrides the check: `mac` or `github`. While the Mac Studio is up, iOS
checks run on every push that touches `ios/` or the schema, and each merge
to main deploys to TestFlight. While it is down, the 2-hourly scheduled
deploy covers TestFlight. Cut's `ios/AGENTS.md` has the workflow side.

Automatic fallback is Cut's alone. Repositories that use [the workflow
template](#workflow-template) read no check and assume the Studio is up:
in an outage their jobs wait queued for it, and moving them is setting
their `MAC_CI_RUNNER` to `github` by hand (DESIGN.md, D10: a check per
repository would not fit Healthchecks.io's free plan).

The heartbeat pings `/fail`, which marks the check down at once, when the
Studio can't serve Cut:

- the scheduler has written no `scheduler.health` in
  `~worker/Library/Caches/ci`, or its last pass is older than three of its
  intervals and at least 5 minutes: it is not running, or is stuck;
- the scheduler hasn't polled Cut's queue in 10 minutes, or since it
  started: the key holder fails or refuses its reads (no key in the key
  holder's folder, `ci-der` not installed on cut-watch, GitHub
  unreachable), which the health file's error names;
- Cut has had more queued jobs than runners waiting, or has been on hold,
  for 10 minutes while a slot sat `idle` for as long: the scheduler polls
  but isn't assigning, Cut's runners keep failing to register and it backs
  Cut off, or a queued run it doesn't trust (DESIGN.md section 6) holds
  every Cut job;
- Cut's image is missing;
- the disk is under 50 GB free;
- no slot can take a job.

The scheduler's last error goes in the ping's body. Another entry's
missing image, and one bad slot of two, still
ping success, with the problem in the ping's body. Silence marks it down
after the grace period: the Mac Studio off, still locked, or worker not
logged in. The heartbeat takes the scheduler's word for how many of Cut's
jobs are queued: a scheduler that counts a queue as empty when it isn't
is the scheduler's tests' to catch. It checks no App's files: the slots
and the scheduler reach GitHub only through the key holder, so nothing in
`~/.config/ci` but the two ping URLs is read.

The heartbeat also pings a second check, *Mac CI scheduler*, about the
scheduler and the queue it serves, apart from the slots: Cut's routing reads *Mac CI*, which
goes down for a full disk or no healthy slot as much as for the scheduler.
The scheduler check pings `/fail` when `scheduler.health` is missing, has
no pass line or an old pass, when any entry's queue has not been polled in
10 minutes or since the start, or when any entry has wanted a runner for 10
minutes while a slot sat `idle`, with the last error in the body, and when
the queue crosses a line ([The queue lines](#the-queue-lines)). No
workflow reads it: it is an email alert, so Kyle hears when the scheduler
stops serving an entry and can set that repository's `MAC_CI_RUNNER` to
`github`. Its ping URL is `~/.config/ci/scheduler-ping-url`. It is pinged
whenever the scheduler's agent is installed; with no URL file the
heartbeat logs that it did not ping, and nothing fails. Neither ping URL goes on curl's command
line, where `ps` would show it to every user: the heartbeat hands it to
curl on standard input.

#### The queue lines

The *Mac CI scheduler* check also says when jobs wait too long for a slot,
as when Cut and Pillar push more than two slots can run. It is the
existing check extended, not a check of its own (DESIGN.md, D11, and
[decision record 0001](decisions/0001-extend-an-existing-health-check.md)).
The heartbeat reads `scheduler.queue` ([The scheduler](#the-scheduler)),
each entry's trusted queued jobs and the oldest one's creation time at its
last poll, and fails the check when either line is crossed:

| Line | Fails when | Why there |
|---|---|---|
| Oldest wait | any entry's oldest queued job has waited over 30 minutes | A job takes 2 to 20 minutes on a slot, so 30 minutes' wait is at least a full turn of both slots spent behind other work |
| Depth | the entries' queued jobs add up to 8 or more | About an hour's work for two slots, so the next push waits that long even if nothing has waited 30 minutes yet |

Once the queue has taken the check down, its part clears only when every
wait is 20 minutes or less and 5 or fewer jobs are queued, so a queue that
hovers at a line sends one email rather than one each way every few runs.
While the queue's part is down the heartbeat keeps an empty `queue-alert`
file in `~worker/Library/Caches/ci`, the one thing a run remembers from
the last. All four lines are constants at the top of `mac/ci/heartbeat`,
and `monitoring/README.md`'s mac studio table repeats the first two. Only
lines from a poll in the last 10 minutes count: an older one is the
scheduler's own failure, which the same check reports, and is a note on
the queue.

A failing body leads each line with `scheduler:` or `queue:`, so the email
says which part failed, and ends with `queue now:` and each entry's count
and oldest wait. A healthy body ends with the same figures, so the check's
log on Healthchecks.io is a five-minute history of the queue.
Healthchecks.io emails only when a check changes state, so **a fault in
one part that starts while the other already has the check down sends no
email of its own**, and neither does one part's recovery while the other
stays down. It shows in the check's log and in `hl status`, whose CI
scheduler row carries the queue's figures, and a scheduler fault that
touches Cut emails through *Mac CI* too. The queue never moves
*Mac CI*: a long queue sends no job to GitHub's runners, since they cost
money. When the queue fires, the choices are to wait, to stop an agent
loop that is pushing, or to set the busy repository's `MAC_CI_RUNNER` to
`github` for a while. The diagnostics connector's
[`get_ci`](#diagnostics-connector) has the same figures over the last day
and week.

### Setting it up

Once, in this order. Steps 1 to 3 are on GitHub and Healthchecks.io, as Kyle;
the rest in `ssh -t ms worker-shell`.

1. **Make the GitHub App and set up the key holder**: [The key
   holder](#the-key-holder)'s steps 1 to 5. The App is `ci-der`, which
   registers Cut's runners (HOMELAB-31) and answers every read the
   scheduler makes (HOMELAB-30); its key is the key holder's, never
   worker's. cut-watch needs no App of its own.
2. **Make the runner group.** In cut-watch's settings, Actions, Runner
   groups: `cut-mac`, with repository access set to `cut` alone and public
   repositories left off. If GitHub won't make a group on cut-watch's plan,
   use `Default`, restricted the same way, and set `group = "Default"` in
   Cut's entry in `mac/ci/settings.nix` and in Cut's runner choice.
3. **Make the *Mac CI* check** on Healthchecks.io: a 5-minute period and
   10 minutes' grace, slug `mac-ci`. Cut's workflows are the only ones that
   read a check, so make a read-only API key in the project's settings and
   store it as Cut's Actions secret `HEALTHCHECKS_READ_KEY`; no other
   repository needs it. A read-only key can read check statuses and can't
   ping or change anything.
4. **Hand worker the ping URLs**, in `worker-shell`, one command at a
   time. `worker-shell` is zsh, where `read -p` means something else, so
   these print their own prompt. Each asks for a value and saves it when
   you press Return:

   ```sh
   mkdir -p ~/.config/ci
   ```

   ```sh
   (umask 077; printf 'ping URL: '; read -r v && printf '%s\n' "$v" > ~/.config/ci/ping-url)
   ```

   The *Mac CI scheduler* check, made like the *Mac CI* one (a 5-minute
   period and 10 minutes' grace, slug `mac-ci-scheduler`), takes its own
   URL. It is an email alert that no workflow reads ([Fallback to GitHub's
   runners](#fallback-to-githubs-runners)). Without it the heartbeat only
   logs that it did not ping:

   ```sh
   (umask 077; printf 'scheduler ping URL: '; read -r v && printf '%s\n' "$v" > ~/.config/ci/scheduler-ping-url)
   ```

5. **Build the image**, still in `worker-shell`:

   ```sh
   build-image
   ```

   With no profile it builds Cut's, `ios`; `build-image <profile>` builds
   another from `profiles` in
   [`mac/ci/settings.nix`](../mac/ci/settings.nix). It pulls about 60 GB,
   boots a copy as `cut-ci-new`, runs
   [`mac/ci/image-setup`](../mac/ci/image-setup) in it with the profile's
   Xcode and tools, and only once that succeeds saves it as `cut-ci`. The
   image it replaces stays as `cut-ci-prev`, and the older `-prev` is
   deleted; a build that fails changes neither. For a profile with no
   `source`, it picks the Cirrus Labs image from the host's macOS (26 is
   Tahoe, 27 is Golden Gate), because a guest can't be newer than its host.
   `build-image --source <image>` names another.

   Then the Linux image:

   ```sh
   build-services-image
   ```

   With no repository it builds the one entry's with `services`, Cut's;
   `build-services-image <repository>` names the entry. It pulls Cirrus
   Labs' Ubuntu image, runs
   [`mac/ci/services-image-setup`](../mac/ci/services-image-setup) in a
   copy, which installs Docker and pulls the images the entry's Compose file
   (Cut's `backend/docker-compose.yaml`) names on main, read from worker's
   clone at `~/code/<repo>` (`~/code/cut`). It flushes the disk, has the copy power itself off,
   boots it again, checks that every service in the Compose file starts
   from the images on disk and becomes ready, and saves it as
   `cut-services`. If a service doesn't start, the old `cut-services`
   stays. A slot only looks for
   it when a run starts, so a slot already waiting for a job has no
   Docker until its next run. On runners that are already going, restart
   each idle slot with `hl drain wait <slot>` then `hl drain release
   <slot>`.
6. **Start the runners:**

   ```sh
   for a in ci-runner-1 ci-runner-2 ci-heartbeat; do launchctl kickstart -k "gui/$(id -u)/dev.kylejs.$a"; done
   sleep 120; tail -n 5 ~/Library/Logs/ci-runner-1.log ~/Library/Logs/ci-heartbeat.log
   ```

   Each runner log ends with the runner waiting for a job, the heartbeat's
   with `ok`, and cut-watch's runner group lists two idle runners.
7. **Check the VM can't reach home**, from `worker-shell` while slot 1 waits
   for a job:

   ```sh
   tart exec cut-ci-1 curl -sS -o /dev/null -w '%{http_code}\n' https://github.com   # 200
   tart exec cut-ci-1 nc -z -G 3 192.168.3.2 22     # fails: the NAS
   tart exec cut-ci-1 nc -z -G 3 192.168.40.2 22    # fails: the Mac Studio's LAN address
   tart exec cut-ci-1 nc -z -G 3 100.100.100.100 53 # fails: the tailnet
   ```

   `-G 3` gives up on the connection after 3 seconds. macOS's `nc` ignores
   `-w` until a connection opens, so without it each check hangs instead.

   Then check the job's Docker. The runner log's `Docker for the job` line
   names the Linux VM's address and the gateway. This prints `ok` after 2
   seconds, which also shows a slow `docker exec`'s output gets through:

   ```sh
   tart exec cut-ci-1 zsh -l -c 'DOCKER_HOST=tcp://127.0.0.1:2375 docker run --rm alpine sh -c "sleep 2; echo ok"'
   ```

   The services answer on both loopbacks, as Cut's `localhost` URLs need:

   ```sh
   tart exec cut-ci-1 nc -z -G 3 ::1 2375
   ```

   No CI VM reaches the Linux VM directly:

   ```sh
   tart exec cut-ci-1 nc -z -G 3 <the Linux VM's address> 2375  # fails
   ```

   Slot 2's CI VM gets nothing from slot 1's forwarder. The connection
   itself opens, because socat checks the address after accepting it, so
   check with a request, and look for `refusing connection` in
   `ci-services-1.log`:

   ```sh
   tart exec cut-ci-2 curl -sS --max-time 3 http://<gateway>:12375/_ping  # fails: empty reply
   ```

8. **Run a job.** Set Cut's `IOS_RUNNER` variable to `mac` and add the
   `run-all-tests` label to a Cut PR that touches `ios/`. Its iOS jobs run
   on `mac-studio-1-…` and `mac-studio-2-…`. Then delete the variable, so
   the check decides.
9. **Done when** a Cut PR's iOS build and tests pass on the Mac Studio, a
   merge to main deploys to TestFlight from it, and with the runners
   stopped, the *Mac CI* check goes down within 15 minutes and the next
   push runs on GitHub's runner. Stop and start them in `worker-shell`:

   ```sh
   for n in 1 2; do launchctl bootout "gui/$(id -u)/dev.kylejs.ci-runner-$n"; done
   for n in 1 2; do launchctl bootstrap "gui/$(id -u)" ~/Library/LaunchAgents/dev.kylejs.ci-runner-$n.plist; done
   ```

### Day to day

Logs, as `kylejs`:

```sh
sudo tail -n 50 ~worker/Library/Logs/ci-runner-1.log  # one slot's jobs
sudo tail -n 50 ~worker/Library/Logs/ci-vm-1.log      # Tart and Softnet, timestamped
sudo tail -n 50 ~worker/Library/Logs/ci-net-1.log     # Softnet CPU and the Mac's load
sudo tail -n 50 ~worker/Library/Logs/ci-services-1.log # the Linux VM and its forwarders
sudo tail -n 20 ~worker/Library/Logs/ci-heartbeat.log # "ok", or the problems
```

- **A download in a job crawls now and then** (seen 2026-11-14: a package
  clone took 347 seconds that took 8 a minute earlier in the same VM, while
  the Mac Studio cloned it in 6). `ci-net-<slot>.log` samples Softnet every
  30 seconds; match the slow step's time in the job log against it.

- **An apply waits for a slot's job before restarting it.** An apply
  restarts a slot only when it changes that slot's plist: a change to
  `mac/ci/runner` or the CI settings, or a flake update that moves Tart or
  Softnet. Before it does, it drains the slot, one slot at a time, so the
  other keeps taking jobs ([`mac/ci/drain`](../mac/ci/drain)):

  1. It writes `~worker/Library/Caches/ci/drain-<slot>`. While that file
     stands, the slot takes no new job. `build-image` keeps its own request
     beside it, `drain-<slot>.build-image`, so neither drops the other's.
  2. An idle runner is removed from GitHub and its VM stopped. A runner with a
     job finishes it.
  3. Once the slot is parked, or `idle` waiting for an assignment with no
     VM, the apply restarts it on the new config and removes the file.

  The apply prints a line when it starts waiting and one a minute after.
  After 45 minutes, longer than a deploy's 40, it gives up: the slot keeps
  its old config and takes jobs again, and the apply says to run it again.
  `--wait-minutes <n>` changes the wait. `--no-wait` restarts the slots at
  once and kills their jobs, as every apply did before 2026-11-14. Use it
  only when Cut's Actions page shows no job on the Mac Studio.

  The request ends by itself 5 minutes after the wait would have, so an apply
  cut off mid-wait (Ctrl-C, a dropped SSH session) leaves no slot parked for
  long. A dropped session also stops the activation halfway, so run long
  applies in tmux. To release a slot by hand, as kylejs or worker:

  ```sh
  hl drain release 1
  ```

  `hl status` shows a held slot, who holds it and until when.

  The heartbeat counts a parked slot as unhealthy, with a note, so while both
  are parked Cut's jobs go to GitHub.
- **The image moves with Xcode.** Each image profile names its own Xcode
  (`xcode` in `mac/ci/settings.nix`). Cut's, `ios`, takes
  `mac/xcode-version`'s, so after that file changes and `mac/bootstrap`
  runs, run `build-image` in `worker-shell`. Another profile moves only when
  its own `xcode` changes, and then `build-image <profile>`. Run it too after
  an apply that changes a tool the image bakes in (XcodeGen, the Apollo
  CLI and Periphery, in `mac/ci/default.nix`, and simslim, in
  `mac/simslim/release.nix` and `settings.nix`). Monthly, with the Xcode
  chore, run it again for each profile in use, one after another, for the
  image's macOS and tool updates. Jobs already
  running keep their clones; new jobs get the new image.

  A build keeps the image it replaced as `<image>-prev` (`cut-ci-prev`). If
  the new one breaks jobs, swap them back without a rebuild:

  ```sh
  build-image --rollback ios
  ```

  It only renames, so it borrows no slot and takes seconds; run again, it
  swaps them back. It renames one image at a time through a third name,
  `cut-ci-rollback`; if it is cut off part way, run it again and it
  finishes the swap; a build refuses until it has. A slot that clones the image in the moment it is
  renamed fails that run and tries again 2 minutes later.

  Build one profile at a time. `build-image` holds a lock,
  `~worker/Library/Caches/ci/build-image.lock`, for the whole build or
  rollback, and a second one, of any profile, refuses while it is held:
  two builds would share slot 2 and boot a third macOS VM. A lock left by a
  `build-image` that is no longer running, killed with `kill -9` or cut off
  by a restart, is taken over by the next. If a restart gave its PID to
  another process, every build refuses: remove the lock by hand, with
  `rm -rf ~worker/Library/Caches/ci/build-image.lock`, as the refusal says.

  The cost is disk, in figures from the Studio's diagnostics on
  2026-12-17, which give logical sizes. Tart clones copy-on-write, so the
  disk really used is lower, by an amount not measured:
  - **Steady:** each build replaces the `-prev`, so from the first build on
    every profile in use keeps two images for good: `cut-ci` at 84.6 GB and
    `cut-ci-prev` at about as much, about 85 GB more than before profiles.
    A second profile with its own `-prev` adds about 170 GB more (DESIGN.md
    section 9).
  - **Peak, during a build:** the current image, the old `-prev`,
    `<image>-new` and the pulled Cirrus Labs image (about 60 GB) are all on
    disk until the build ends, since the old `-prev` is deleted only once
    the new image is set up: about 85 + 85 + 85 + 60, some 315 GB for Cut's.
    That is when slot 1 still takes jobs, so it is when the disk is likeliest
    to reach the 50 GB the runners stop at.

  Whether either fits above that floor has not been checked on the Studio.
  To free a `-prev`, `tart delete cut-ci-prev` in `worker-shell`; the next
  rollback then has nothing to swap. A build that fails deletes its own
  `<image>-new` and the pulled image (never `<image>` or its `-prev`, and
  never a local VM named with `--source`). One killed with `kill -9`, or
  cut off by a restart, can't: in `worker-shell`, `tart list` shows them,
  and `tart delete cut-ci-new` and `tart delete <the source it named>`
  remove them. The next build of that profile also deletes its `-new`.
  macOS runs at most
  two macOS VMs, and each slot can have one booted for its job, so
  `build-image` borrows slot 2's: it drains the slot (waiting up to 150
  minutes for a job to finish, and then for the slot's VM to be deleted),
  builds in its place, and lets it take jobs again when it ends. Slot 1
  takes Cut's jobs meanwhile. Its request is a 10-minute lease it renews
  while it runs, so a long setup keeps the slot. If `build-image` is killed
  outright (`kill -9`), the process renewing the lease stops `cut-ci-new`
  and releases the slot. Killed while still waiting for slot 2's job, it
  leaves the slot parked until its request runs out, up to 155 minutes; to
  release it sooner, in `worker-shell`:

  ```sh
  ci-drain release dev.kylejs.ci-runner-2 build-image
  ```
- **The Linux image moves with Cut's Compose file.** Run
  `build-services-image` in `worker-shell` monthly with `build-image`, and
  after Cut changes an image in `backend/docker-compose.yaml`. It keeps no
  `-prev`: a services image that doesn't start every service is never
  saved, and the old one stays. Until then a
  job pulls the new image itself, which costs it the download. Linux VMs
  don't count towards the two-VM limit, so it drains no slot.
- **To reset a slot's package cache**, delete its folder, and the slot's
  cache from before the scheduler, `swiftpm-<slot>`, if it is still there:
  Cut's next job on a slot with no `swiftpm-cut-<slot>` starts from a copy
  of it. The next job on that slot then resolves from scratch and fills it
  again. The runner deletes it
  itself when a copy back is cut short.

  ```sh
  sudo rm -rf ~worker/Library/Caches/ci/swiftpm-cut-1
  ```

  Another private entry's is `swiftpm-<entry>-<slot>`.
- **To reset a slot's compile store**, delete its folder. The next job on
  that slot compiles from scratch and fills it again:

  ```sh
  sudo rm -rf ~worker/Library/Caches/ci/compilation-cut-1
  ```

- **To reset a public entry's caches**, delete its store. The next push to
  its default branch, or scheduled run on it, fills it again. Do it after
  reverting anything harmful, such as a bad dependency: the revert doesn't
  take back what its jobs left in the store. First let the runs of pushes
  and schedules created before the revert end, or cancel them, those still
  waiting with no job on the Studio included (the repository's Actions tab
  lists them): one that ends later fills it again. A re-run of one doesn't:
  only a run's first attempt fills the store.

  ```sh
  sudo rm -rf ~worker/Library/Caches/ci/store-pillar
  ```

- **A job is stopped 2 hours after it starts**, longer than any of Cut's
  iOS timeouts, so a VM that hangs in a job can't hold a slot. The clock
  starts at the runner's "Running job:" line, so time spent waiting for a
  job doesn't count.
- **A runner that waits 2 hours with no job is removed** and its VM
  stopped, once GitHub confirms it has no job, and the slot waits for its
  next assignment. This catches a VM that hung
  or lost its network while it waited, which the heartbeat can't see. If
  GitHub says the runner has a job, or can't be asked, the VM gets 2 more
  hours and is then stopped.
- **The runners stop at 50 GB free** and the heartbeat fails, which sends
  Cut's jobs to GitHub until the disk is cleared.

### The scheduler

A third agent in worker's session, `dev.kylejs.ci-scheduler`, runs
[`mac/ci/scheduler`](../mac/ci/scheduler/) built with Nix, logging to
`~worker/Library/Logs/ci-scheduler.log`, and launchd restarts it if it
exits. Every 15 seconds or more it polls each entry's repository for queued
jobs and writes an idle slot an assignment for one. It reads GitHub only
through [the key holder](#the-key-holder), the command `CI_KEY_HOLDER`
names: `runs` and `jobs` for the queue, `fork-approval`, `permission` and
`member` for a public entry's runs (DESIGN.md section 6), and `runners`
and `delete` for its cleanup. Each is one process, with arguments alone,
stopped after 50 seconds (70 for `runners`) and read up to 64 KB. It
holds no App key and no token, and reads nothing in `~/.config/ci`: the
key holder mints each read's token, narrowed to that read's permission. A
personal account, such as `ky1ejs`, has no members, so the key holder
answers no to `member` there and the actor check is the collaborator
permission alone. What the key holder writes on stderr goes to the
scheduler's log, with paths and anything like a token taken out; the
health file gets only `the key holder failed <request> <owner>/<repo>`
or `refused`.
It boots no VM and registers no runner: the slot does both. An entry's
`maxSlots` caps it only while another entry has jobs waiting, so Cut alone
still gets both slots.

After every pass it writes `scheduler.health` in
`~worker/Library/Caches/ci`, which the heartbeat reads: a `pass` line with
the time and its interval, a `poll` line per entry with the time of its
last successful poll, a `want` line per entry that has had more queued jobs
than runners waiting, or a hold, since that time, and the last error.
Beside it, `scheduler.queue` holds a `queue <entry> <poll time> <jobs>
<oldest job's creation time, or ->` line per entry, from its last
successful poll, which `hl ci queue` shows, the heartbeat's [queue
lines](#the-queue-lines) judge, and the diagnostics connector keeps a
week of. And `scheduler.running` holds a `running <slot> <entry> <poll
time> <owner>/<repo> <run id> <commit, or -> <pull request, or ->` line
per slot whose runner holds a job, which the CI feed carries to the NAS
dashboard's links (mac/ci/DESIGN.md section 7, "The running file").

A slot drains as before: waiting `idle` it parks on a request, and
`ci-drain` counts `idle` safe to restart, since it holds no VM and no
runner; one that took an assignment just as a drain arrived gives it back.
The scheduler has no drain: restarting it, as an apply that changes its
plist does, kills no job. On start it keeps every assignment a slot has
taken, withdraws any it wrote that no slot took, then deletes what no live
slot owns: a slot's VMs (`<image>-<n>` and `<entry>-services-<n>`) while
that slot is `idle` with no assignment or past the slot count, and, at its
first cleanup, runners named `mac-studio-<n>-...` that are offline, not
busy, named in no assignment and over 10 minutes old, through the key
holder's `runners` and `delete`, at either scope. It refuses a
repository-scope entry unless the slots' file says `allowRepositoryScope`
is true, as the config does.

What changes for a Cut job from before the scheduler (2026-12-17):

| | Before | With the scheduler |
|---|---|---|
| VM | Booted at once; its runner registered and waited for any job | Booted only once the scheduler sees a queued Cut job: about one poll, some 15 seconds, plus the boot, before the job starts |
| Who registers | The slot, with `~/.config/ci/github-app-client-id` and `github-app.pem` | The slot still, with the same App, group and label, from `~/.config/ci/cut-mac-runners/`; since HOMELAB-31 the key holder, with `ci-der`, in the same group with the same name and label |
| Package cache | `swiftpm-<slot>` | `swiftpm-cut-<slot>`, which each slot's first Cut job copies from its `swiftpm-<slot>`; `swiftpm-<slot>` is left as it was, for a rollback |
| Idle limit | 2 hours | 2 hours, now counted from registration after an assignment |
| Health | Slots, disk, image and the App files | Slots, disk and image, plus the scheduler; no App files since HOMELAB-30 |
| Unchanged | | The `cut-ci` image, `cut-services-<slot>` with ports 2375, 5432, 6379 and 9000, the 2-hour job limit, Softnet |

### Trust model

Who can get code run on the Studio, and what stops anyone else. The
reasoning and GitHub's documentation behind each line are in
[`mac/ci/DESIGN.md`](../mac/ci/DESIGN.md) sections 1, 2, 4 and 6; what is
left over is under [Accepted risks](#accepted-risks).

- **A job runs here only for a repository with an entry** in
  `mac/ci/settings.nix`. An entry is a reviewed line in this repository,
  never `ky1ejs/homelab` or `kylejs-macOS-bootstrap`, which the Studio and
  the NAS deploy as root: the config refuses them and the key holder
  refuses them whatever its allowlist says. A repository-scope entry needs
  `allowRepositoryScope = true` and a public one
  `allowPublicRepositories = true`, and only Kyle writes either line.
- **One App, `ci-der`, registers every runner and answers every read.** It
  holds Administration: write on each repository it is installed on, so its
  key is the key holder's, under `_cikeys`, and never worker's
  ([The key holder](#the-key-holder)). Worker can ask the key holder for
  a runner config, a delete unless busy, and the scheduler's reads, for an
  entry on its allowlist, and nothing else.
- **A runner takes one job, in a fresh VM deleted after it**, on Softnet,
  which reaches the internet and the Mac and nothing else of the house. No
  App key, token or ping URL is in the VM: only the one-use runner config.
- **The scheduler registers a runner only against a job it trusts.**
  Every run, private included, must pass two tests: its event is `push`,
  `pull_request`, `workflow_dispatch` or `schedule`, and its head
  repository is the repository itself. A run that reports itself public
  must also pass three more: the entry allows public repositories, the
  fork-approval policy is the one below, and its `actor` and
  `triggering_actor` have write access (or, for an organisation's
  repository, are members). A private repository's run has no actor
  check: whoever or whatever starts one of those events in it, a bot
  included, passes. A queued job it can't trust,
  on the entry's label, on `self-hosted`, `macOS` or `ARM64` alone, or on
  no label, holds the whole repository: no runner is registered for it,
  and an idle one is released, until that job is cancelled, taken by
  another runner or failed by GitHub at 24 hours.
- **So a consumer's workflow never sends an untrusted job to the Studio**,
  which is what [the workflow template](#workflow-template) is for. It
  sends only those four events, a pull request only from a branch of the
  repository and no bot's run, to the Studio's label, and everything else
  to GitHub's runner by its own `runs-on`.
- **A public repository needs three more things.** Its "Approval for
  running fork pull request workflows from contributors" is "Require
  approval for all external contributors", which the scheduler reads
  before serving it at all; its jobs get its caches read-only, and only a
  push to its default branch or a scheduled run on it fills them; and its
  workflows need no secret in a pull request's job.
  A fork's run only reaches the Studio if the fork edits `runs-on` and a
  maintainer approves it; the trust test then refuses it and it holds the
  repository until the maintainer cancels it, so cancelling is part of
  approving such a run. A run still waiting for approval lists no job and
  holds nothing (checked on Pillar, 2026-12-19). An approved run's
  `actor` is the fork's author and its `triggering_actor` the approver,
  so the approver's write access does not carry it past the actor check.

| Who | Can run code on the Studio |
|---|---|
| Kyle, and anyone with write access to an entry's repository | Yes, in that repository's jobs, with its secrets |
| An organisation member of an organisation entry, even with read only | Yes, as above (on a public entry the actor check passes members; a private entry has no actor check) |
| A fork's author, on a public entry | Not without a maintainer's approval, and then the run holds the repository rather than running |
| Dependabot and other bots | Not through the template, which routes them to GitHub's runner. On a private entry nothing in the scheduler refuses a bot's run of a trusted event, so a workflow that sends one to the Studio's label has it served. On a public entry the actor check refuses a bot without write access |
| Anyone, through `pull_request_target`, `issue_comment` and the other events that run the default branch's workflow | No: the template routes them to GitHub's runner, and the trust test refuses them |
| A repository with no entry | No: no runner is ever registered for it |

**Clearing a hold.** `hl ci status` and `hl ci queue` list holds, and
the marker is `hold-<owner>--<repo>` in worker's cache folder; the
scheduler's log says which run caused it, as
`entry on hold ... why="run <id>: ..."`. Both are worker's, so as
kylejs:

```sh
sudo ls ~worker/Library/Caches/ci/                                   # hold-<owner>--<repo>
sudo grep 'entry on hold' ~worker/Library/Logs/ci-scheduler.log | tail -n 5
```

Cancel that run, in the repository's Actions tab or with `gh run cancel
<id> --repo <owner>/<repo>`. The hold and its file go at the entry's next poll that
succeeds, which finds no untrusted queued job; a poll that fails leaves
them. Never delete the file by hand: that does not end the hold, which
the scheduler keeps in memory and writes to the file only when the hold
begins or the scheduler restarts, but it takes away the marker a runner
checks just before it registers.

### Workflow template

[`mac/ci/workflow-template.yml`](../mac/ci/workflow-template.yml) is the
workflow a repository copies to use the Studio. Its first job, *choose a
runner*, runs on GitHub's Ubuntu runner and answers, for each run, where
the macOS jobs go; every job after it names `runs-on: ${{
fromJSON(needs.runner.outputs.runs-on) }}`, and none names the Studio's
label itself. Its rules, in order:

1. **The event.** `push`, `workflow_dispatch`, `schedule` and a
   `pull_request` from a branch of the repository itself may go to the
   Studio. Any other event, a fork's pull request and any run whose
   `actor` or `triggering_actor` ends in `[bot]` go to GitHub's runner,
   whatever else is set ([Trust model](#trust-model)).
2. **The override**, the repository variable `MAC_CI_RUNNER`, Cut's
   `IOS_RUNNER` for any repository: `github` sends every job to GitHub's
   runner, `mac` every job rule 1 allows to the Studio. Any other value is
   GitHub's runner, with a warning.
3. **The Studio.** Otherwise the jobs go to the Studio. The template reads
   no health check: only Cut's workflows read one, *Mac CI*, and the
   others assume the Studio is up (DESIGN.md, D10), because a check per
   repository would not fit Healthchecks.io's free plan of 20 checks.

GitHub's runner is `HOSTED_RUNNER` in the template, written in the file
as Cut's workflow writes `xcode-27`: the repository's own label, such as
a larger runner's, or `macos-latest`. The Studio is the entry's label, `STUDIO_LABEL` in the template, and at
organisation scope its group, `STUDIO_GROUP`. The job's second output,
`studio`, is `true` or `false` for steps that differ, such as selecting
Xcode, which the Studio's image has done already.

It needs no secret and no token with write access: `permissions:
contents: read`. It makes no network call.

**What happens in an outage.** With no check to read, a trusted run picks
the Studio whether it is up or not. When the Studio or its scheduler is
down, the jobs wait queued for it until it recovers, or until GitHub fails
them after 24 hours: they never move to GitHub's runner on their own. The
*Mac CI scheduler* check emails Kyle when the scheduler stops serving an
entry ([Fallback to GitHub's runners](#fallback-to-githubs-runners)), and
*Mac CI* when the Studio can't serve Cut. The answer is also given once,
when the run starts, so the steps below are the same for a run that chose
the Studio before it went down. To move a repository's jobs:

1. Set `MAC_CI_RUNNER` to `github` (`gh variable set MAC_CI_RUNNER --repo
   <owner>/<repo> --body github`), so new runs go to GitHub's runner.
2. Cancel each waiting run, then **Re-run all jobs**, which asks *choose a
   runner* again. **Re-run failed jobs** keeps that job's old answer and
   queues for the Studio again.
3. Once the Studio is back, `gh variable delete MAC_CI_RUNNER --repo
   <owner>/<repo>`.

[`mac/ci/test-workflow-template`](../mac/ci/test-workflow-template) runs
the template's script as written, with stand-ins that record any curl or
wget call, and checks each rule above and that the script makes no call.
`check-mac` runs it, and actionlint on the template, on every pull request
that changes `mac/`.

### Onboarding a repository

For a repository the Studio has never served, in this order. Each step
says how to tell it worked; don't go on until it has. The worked example
is a made-up `ky1ejs/example-app`, of `ky1ejs/pillar`'s shape: a public
repository on a personal account, whose iOS jobs run on macOS and whose
other jobs run on Ubuntu. [`mac/ci/test-config`](../mac/ci/test-config)
checks step 4's entry as written here.

**What the Studio can take today.** Jobs that run on macOS, in a guest of
one of `profiles`: `ios` (Cut's `cut-ci`, Xcode from
`mac/xcode-version`, with an iOS simulator) or `macos` (no simulator,
not yet built). A job that runs on Linux has no profile: it stays on
GitHub's runners, and so does a job that needs Docker (only Cut's entry
may have `services`), a job that needs a secret in a pull request's run of
a public repository, and, for now, a job that signs and uploads a build.
In the example, the iOS test and dead code jobs move; the TestFlight
upload and every Ubuntu job stay.

**What it needs from Kyle.** Steps 1, 2 and 4's two flags are his: only he
installs `ci-der` and writes `allowRepositoryScope` and
`allowPublicRepositories`.

0. **Check it can be served.** It is not `ky1ejs/homelab` or
   `kylejs-macOS-bootstrap`. For a public repository, in a clone, nothing
   under `.github/workflows/` triggered by `pull_request_target`,
   `issue_comment` or another event that runs the default branch's
   workflow names the label the entry will take, or `self-hosted`,
   `macOS` or `ARM64` alone:

   ```sh
   grep -rniE -A3 'pull_request_target|issue_comment|workflow_run|runs-on' .github/workflows
   ```

   The grep finds the lines to read; it doesn't judge them. In each
   workflow it names with one of those events, read every `runs-on`, with
   the list lines after it when it is a YAML list. A job whose labels are
   all the entry's label, `self-hosted`, `macOS` or `ARM64`, compared
   without case as the scheduler compares them, or whose `runs-on` is an
   expression, is a job to route to GitHub's runner first. A public
   repository on an organisation also needs `ci-der` to hold
   *Organization: Members: read* for the actor check, which it does not
   hold ([The key holder](#the-key-holder), step 1): ask Kyle before such
   an entry. DESIGN.md section 12, items 13 and 14, were checked on
   Pillar, the first public entry, on 2026-12-19, after it went in under
   Orca HOMELAB-D18 option B; the answers are in DESIGN.md section 6,
   "Checked on Pillar". Item 13's organisation part, what the
   membership check answers for a non-member, is still open: check it
   before the first public entry an organisation owns. Whether Pillar's
   `MAC_CI_RUNNER` stays `github` is Kyle's call; DESIGN.md section 12,
   item 17, is still open for it.
1. **Install `ci-der` on it**, as Kyle: the owner's settings (for
   `ky1ejs`, Settings, Applications, Installed GitHub Apps), `ci-der`,
   Configure, Repository access, *Only select repositories*, add the
   repository, Save. Never a separate App or key: the one App serves every
   entry ([The key holder](#the-key-holder), step 1). An organisation
   entry also needs a runner group: the organisation's Settings,
   Actions, Runner groups, one with access to this repository alone and
   public repositories off. A personal account has no groups, so its
   entry is at repository scope. It worked when the Configure page lists
   the repository; step 5 checks the App answers for it.
2. **Set the repository's Actions settings.** A public repository:
   *Require approval for all external contributors*, from Settings,
   Actions, General, "Approval for running fork pull request workflows
   from contributors", or:

   ```sh
   gh api -X PUT repos/ky1ejs/example-app/actions/permissions/fork-pr-contributor-approval -f approval_policy=all_external_contributors
   gh api repos/ky1ejs/example-app/actions/permissions/fork-pr-contributor-approval   # {"approval_policy":"all_external_contributors"}
   ```

   The scheduler holds a public entry whose policy is anything else. A
   private repository: under "Fork pull request workflows in private
   repositories", *Run workflows from fork pull requests* stays off.
3. **Choose the image.** The repository's Xcode (its `.xcode-version`, or
   what its workflows select) must be the profile's: `cat mac/xcode-version`
   for `ios`, `xcode` in `mac/ci/settings.nix` for another. `ky1ejs/pillar`
   pins 27.1, `ios`'s. If no profile fits, add one to `profiles` in step
   4's change, and after step 5's apply build it in `ssh -t ms
   worker-shell`: `build-image <profile>`, which ends with the image in
   `tart list` ([Day to day](#day-to-day), "The image moves with Xcode").
   A profile adds about 85 GB, and its `-prev` as much again.
4. **Add the entry**, in a pull request to this repository. In
   `mac/ci/settings.nix`, beside Cut's:

   ```nix
   example = {
     owner = "ky1ejs";
     repo = "example-app";
     scope = "repository";      # a personal account's; an organisation's takes "organization" and group
     label = "example-mac";     # unique; its workflows name it
     profile = "ios";
     priority = 5;
     maxSlots = 1;              # while Cut has jobs waiting
     public = true;
     allowPublicRepositories = true;   # Kyle's line
     maxJobSeconds = 60 * 60;   # optional: over its longest job's timeout
     caches = [ "swiftpm" "compilation" ];   # either, both or [ ]; a public entry's fill only from its default branch
     services = null;           # Cut's alone
   };
   ```

   and, for repository scope, `allowRepositoryScope = true;` (Kyle's line).
   Then bring the tests up to the new entry, in the same pull request:

   ```sh
   mac/ci/test-config    # prints the new entry in a diff of testdata/repositories.json and testdata/builds.json
   ```

   Add the diff's `+` lines to `mac/ci/testdata/repositories.json` and
   `mac/ci/testdata/builds.json`, and the entry, with `Name` and `Docker:
   false`, to `want` in `TestLoadConfigReadsTheNixRepositoriesFile` in
   `mac/ci/scheduler/config_test.go`, with `AllowRepositoryScope: true`.
   No assertion case changes: they start from Cut alone. It worked when
   `mac/ci/test-config` ends `all passed` and `go test ./...` passes in
   `mac/ci/scheduler`, and the pull request's `check-mac` passes. Kyle
   merges it.
5. **Apply**, as kylejs: `ssh -t ms hl apply`, in tmux if the session may
   drop. The slots' file changes, so the apply drains each slot before
   restarting it and kills no job. It worked when `hl ci repositories`
   lists the entry, and in `ssh -t ms worker-shell`:

   ```sh
   ci-key-holder runs ky1ejs/example-app queued      # {"answer":"ok","runs":[...
   ci-key-holder fork-approval ky1ejs/example-app    # a public entry: "approval_policy":"all_external_contributors"
   ci-key-holder runners ky1ejs/example-app          # {"answer":"ok","runners":[...
   ```

   `{"answer":"not_installed"}` is step 1. A refusal naming the
   allowlist means the apply didn't carry the entry. A minute later `hl ci
   status` shows `poll example` within the last minute and no `hold`
   for it. A hold names its reason in `ci-scheduler.log`.
6. **Add the workflow**, in a pull request to the repository. Copy
   [`mac/ci/workflow-template.yml`](../mac/ci/workflow-template.yml)'s
   *choose a runner* job into each workflow with a macOS job, set
   `STUDIO_LABEL` to the entry's label (`example-mac`), `STUDIO_GROUP`
   to its group, or `''` at repository scope, and `HOSTED_RUNNER` to the
   runner of GitHub's its macOS jobs use, the fallback: `macos-latest`,
   or the repository's own label (`ky1ejs/pillar` uses `xcode-27`). A
   repository that set the `MAC_CI_HOSTED_RUNNER` variable under an
   earlier version of these steps deletes it once its workflow writes
   `HOSTED_RUNNER`: nothing reads it now. `gh variable delete
   MAC_CI_HOSTED_RUNNER --repo <owner>/<repo>`. One that stored a
   `HEALTHCHECKS_READ_KEY` secret for an earlier template deletes it once
   its workflow is recopied from this one, which reads no secret: `gh
   secret delete HEALTHCHECKS_READ_KEY --repo <owner>/<repo>`. Give
   each macOS job `needs: runner` and `runs-on: ${{
   fromJSON(needs.runner.outputs.runs-on) }}`, as the template's `build` job does. Its jobs on Ubuntu stay as
   they are. For a public entry with `caches`, put the *choose a runner* job
   in a workflow of its own (`on: workflow_call`) and call it by path
   (`uses: ./.github/workflows/mac-runner.yml`), as `ky1ejs/pillar` does:
   without such a call GitHub doesn't show that a run came from the default
   branch, and nothing ever fills its caches. It worked when actionlint passes on it, and the pull request's
   *choose a runner* job logs `the Mac Studio, example-mac: a trusted
   run, and MAC_CI_RUNNER is unset`. Its log says which rule chose
   otherwise.
7. **The first jobs.** On that pull request, from a branch of the
   repository itself:
   - each macOS job runs on `mac-studio-<slot>-<time>`, within a minute or
     so of queuing;
   - as kylejs, `sudo tail -n 30 ~worker/Library/Logs/ci-runner-<slot>.log`
     shows `took assignment example-...: entry example`, `booting
     cut-ci-<slot>`, for a public entry `a public repository's job: a
     read-only copy of its caches`, then `runner
     mac-studio-<slot>-... waiting for a job` and `runner ... finished`,
     with no `the key holder refused` or `did not answer` line. For a
     public entry the last line is `nothing saved from it`, and after the
     merge the push's job logs `cache saved` instead;
   - once it ends, `hl ci status` shows the slot `idle`, `tart list` in
     `worker-shell` has no `cut-ci-<slot>`, and `ci-key-holder runners
     ky1ejs/example-app` lists no runner, or only one offline that the
     scheduler's cleanup deletes within 20 minutes;
   - with `MAC_CI_RUNNER` set to `github`, the next run's jobs run on
     GitHub's runner; delete the variable after;
   - a Cut job still runs on the Studio meanwhile, and `hl status` shows
     both heartbeats `ok`.

   If a job sits queued while `hl status` shows the Studio healthy, set `MAC_CI_RUNNER` to
   `github`, re-run it as [the template](#workflow-template) says, and
   read `hl ci queue` and `ci-scheduler.log` for the entry.

### Removing a repository

1. **Send its jobs to GitHub first**: `gh variable set MAC_CI_RUNNER
   --repo <owner>/<repo> --body github`, or merge the repository's change
   that drops *choose a runner*. A job left on the entry's label after
   step 3 queues until GitHub fails it at 24 hours.
2. **Delete its entry** from `mac/ci/settings.nix`, and its lines from
   `mac/ci/testdata/repositories.json`, `mac/ci/testdata/builds.json` and
   `config_test.go`'s `want`, as step 4 of onboarding added them. Set
   `allowRepositoryScope` back to `false` if no repository-scope entry is
   left, and delete a profile no entry uses if it is not to be rebuilt.
   Merge it.
3. **`hl apply`.** The slots' file changes, so each slot drains: a job of
   the repository that is running finishes first.

What then happens by itself:

- the key holder's allowlist no longer holds the repository, so it refuses
  every request for it, from a slot or the scheduler;
- the scheduler restarts with the new file, polls the repository no more,
  and on start removes its `hold-<owner>--<repo>` file, if any, and
  withdraws an assignment for it no slot took.

What it leaves, to do by hand:

- **The App's access:** remove the repository from `ci-der`'s
  installation (Configure, Repository access). The App and its key stay:
  they serve every other entry.
- **Its runners on GitHub:** the scheduler's cleanup lists runners only
  for configured entries, so one the repository was left with, offline,
  stays in its Settings, Actions, Runners until deleted there.
- **Its caches:** `swiftpm-<entry>-<slot>` and `compilation-<entry>-<slot>`,
  for a private entry with `caches`:
  `sudo rm -rf ~worker/Library/Caches/ci/{swiftpm,compilation}-<entry>-{1,2}`;
  `store-<entry>` for a public one:
  `sudo rm -rf ~worker/Library/Caches/ci/store-<entry>`.
- **Its images:** a profile no other entry uses keeps its image and
  `-prev`: `tart delete <image>` and `tart delete <image>-prev` in
  `worker-shell`. A slot VM of that image a killed run left behind
  (`<image>-<slot>` in `tart list`) is no longer the scheduler's to clean
  up: delete it too.
- **Its workflows' labels:** drop *choose a runner* and the Studio's
  label from its workflows, and its `MAC_CI_RUNNER` variable, and a
  `HEALTHCHECKS_READ_KEY` secret if it stored one for an earlier template.
- **For a public entry:** its fork approval setting may go back to what
  it was.

The scheduler's `scheduler.json` keeps the entry's backoff and turn,
which nothing reads again.

### Before the first apply

**The apply that moves Cut's runner and the scheduler to the key
holder** (HOMELAB-31 and HOMELAB-30) is the first `hl apply` after both
merged, since `hl apply` pulls main. From that apply on, each slot asks
the key holder for Cut's runner, and the scheduler asks it for every read
of Cut's queue and every delete of its cleanup; before it, both use
`cut-mac-runners` as they always have. The order at deploy time:

1. `ci-der`'s key in the key holder's folder (Orca HOMELAB-D11), and [The
   key holder](#the-key-holder)'s step 5 checks passing, as below.
2. That apply, which moves the runner and the scheduler at once.
3. A Cut job through `ci-der` ([Bringing Cut back](#bringing-cut-back)
   says how to tell).
4. [Retiring cut-mac-runners](#retiring-cut-mac-runners) (Orca
   HOMELAB-D13).

If `ci-der` is not installed on cut-watch, or its key is not in the key
holder's folder, every registration and every read fails. Each slot logs
`the key holder refused a runner config`, records the error and waits 2
minutes. The scheduler's health file says `the key holder failed runs
cut-watch/cut: exit 1` (its log has the key holder's `no key
installed`), or `the key holder answered runs cut-watch/cut: the App is
not installed there`, and it polls nothing. The heartbeat then takes the
*Mac CI* check down within 10 minutes, and Cut's jobs go to GitHub's
runners until the key is in. If `ci-der` holds organisation Self-hosted
runners: read rather than write, the reads work but every registration
and every delete fails, so *Mac CI* goes down the same way. Nothing else
breaks, and no job is lost: a job that found no runner goes to GitHub's
on its next push, or set Cut's `IOS_RUNNER` to `github` to send them
there at once.

The order at deploy time depends on which key holder the Studio has. The
first apply of HOMELAB-27 or later installs it and creates `_cikeys`, but
the `runners` request that step 5's second check uses came with
HOMELAB-28 (merged 2026-12-19). Over `ssh ms`, run `id _cikeys`: it prints
`uid=472(_cikeys)` when the key holder is installed, and `no such user`
when it isn't. When it is, do [The key holder](#the-key-holder)'s step 1
if it isn't done, skip step 2, whose apply is behind you, and do steps 3
and 4. Then, in `worker-shell`, run step 5's second check, `ci-key-holder
runners cut-watch/cut`. A key holder from before HOMELAB-28 refuses it
without asking GitHub: `key-holder: refused: unknown request 'runners':
only jitconfig, delete, runs and jobs`.

- **`_cikeys` exists and `runners` is answered.** Finish step 5: all
  three of its checks pass. Then apply. Cut's jobs stay on the Studio
  throughout, on `cut-mac-runners` until that apply and on `ci-der` from
  it.
- **`_cikeys` exists and `runners` is refused as an unknown request.**
  Run step 5's first check, `ci-key-holder runs cut-watch/cut queued`,
  which that key holder answers. The other two can't pass until the apply
  carrying HOMELAB-31 installs the newer key holder, and that apply also
  moves Cut's runner and the scheduler to it, so nothing has checked the
  organisation permission Cut's runner needs before Cut depends on it.
  Set Cut's `IOS_RUNNER` to `github`, apply (an ordinary `hl apply`: `_cikeys`
  exists, so no desktop session), then run step 5's second and third
  checks again until they pass, and see [Bringing Cut
  back](#bringing-cut-back).
- **`_cikeys` does not exist.** The apply carrying HOMELAB-31 is then
  also the key holder's step 2: it creates `_cikeys` and moves Cut's
  runner and the scheduler at once, so run it from a desktop session as
  step 2 says. Cut has
  no runner on the Studio from that apply until the key is in, so its jobs
  go to GitHub's runners through the heartbeat, as above. Set
  `IOS_RUNNER` to `github` before the apply to send them there from the
  start, then do steps 3 to 5 straight away, and see [Bringing Cut
  back](#bringing-cut-back).

#### Bringing Cut back

While `IOS_RUNNER` is `github`, no Cut job reaches the Studio, so the sign
that it can take them again is one that needs no Cut job:

1. All three checks of [The key holder](#the-key-holder)'s step 5 pass,
   in `worker-shell`.
2. `hl status`, over `ssh ms`, shows each slot under *CI slots* as `idle
   for <time>: waiting for the scheduler's assignment`, not `failed`, and
   `CI` under *heartbeats* as `<minutes> ago: ok, 2 of 2 slots healthy`.
   A slot whose registration failed counts unhealthy to the heartbeat
   until that error is 15 minutes old, so if one failed before the key
   went in, wait for that.

Then set `IOS_RUNNER` back to what it was before, and confirm with the
next Cut job: its `ci-runner-<slot>.log` shows `runner
mac-studio-<slot>-... waiting for a job` and then `finished`, with no
`the key holder refused` line. The scheduler's backoff for Cut's failed
registrations doubles up to 30 minutes, so if any registration failed
before the key went in, that first job can wait up to 30 minutes; while it
waits, the heartbeat may take the *Mac CI* check down, and that job goes
to GitHub's runners on its next push. If a slot logs `the key holder
refused a runner config` instead, set `IOS_RUNNER` to `github` again and
check step 5 once more.

In every case, after that: one Cut job through `ci-der` (DESIGN.md section
12, Done-when check 6), then [Retiring
cut-mac-runners](#retiring-cut-mac-runners).

The first `hl apply` after the scheduler merged (HOMELAB-8) is the
cutover: from then on Cut's jobs reach the Studio only through the
scheduler. If the Studio has not had it yet, it is the apply above too,
and needs nothing more: since HOMELAB-30 the scheduler reads through the
key holder, so `cut-mac-runners` needs no Actions: read and worker no
copy of its files. Run it from a desktop session if it is the first
since the key holder was merged: that apply creates its user, `_cikeys`,
which over SSH stops at activation ([The key holder](#the-key-holder),
step 2). Both slots' plists change, so the apply drains each before
restarting it, and no job is killed.

**To tell the scheduler is polling**, as `kylejs`, a minute after the apply:

```sh
sudo tail -n 20 ~worker/Library/Logs/ci-scheduler.log    # "ci-scheduler starting", then no error
sudo cat ~worker/Library/Caches/ci/scheduler.health       # a pass line, and "poll cut <time>" within the last minute
sudo cat ~worker/Library/Caches/ci/runner-1.phase         # "idle ..." while no job waits
hl status                                                 # the CI and CI scheduler heartbeat lines say "ok"
hl ci status                                              # a recent pass, and "poll cut" within the last minute
```

No `poll cut` line, with an `error` line about Cut's poll, most likely
means `ci-der` lacks Actions: read, its installation can't see `cut`, or
its key isn't in the key holder's folder: [The key
holder](#the-key-holder)'s step 5 says which.

**On the first Cut pull request**, a push that touches `ios/`:

- Cut's iOS job should land on `mac-studio-<slot>-...` within a minute,
  and `ci-runner-<slot>.log` show `took assignment cut-...: entry cut`, then
  `booting cut-ci-<slot>`;
- each slot's first job should log `seeded .../swiftpm-cut-<slot> from
  .../swiftpm-<slot>`, then `SwiftPM cache copied in`, and its *Resolve SPM
  dependencies* step take seconds, as before;
- the end-to-end job should log `Docker for the job`;
- once the job ends, the slot goes back to `idle` and `tart list` shows no
  `cut-ci-<slot>`.

If a job sits queued and the *Mac CI* check is still up, the heartbeat has
missed what it can't see: set Cut's `IOS_RUNNER` to `github` and
[roll back](#rolling-back).

### Rollback to Cut-only

To have the slots serve Cut alone again, keeping the scheduler: [remove
every other repository](#removing-a-repository) in one change. Set each
one's `MAC_CI_RUNNER` to `github` first, then delete every entry but
`cut` from `mac/ci/settings.nix`, set `allowRepositoryScope = false`, put
the testdata and `config_test.go` back to Cut alone (as on main before the
first entry), merge and `hl apply`. The apply drains each slot, so a job
already running finishes; Cut's entry, image, caches and `cut-mac` group
are untouched, and Cut's jobs keep reaching the Studio throughout, except
while a slot restarts. The leftovers are those [Removing a
repository](#removing-a-repository) lists, for each.

There is no setting that does this: the switch that once did was removed
before it was used ([The repositories it
serves](#the-repositories-it-serves)). When the scheduler itself is what
fails Cut, this is not enough: [roll back](#rolling-back) by reverting it.

### Rolling back

1. For each entry but Cut's, set its repository's runner override,
   `MAC_CI_RUNNER` in [the workflow template](#workflow-template), to
   `github` first, or its jobs queue until GitHub fails them after 24
   hours. For Cut, set `IOS_RUNNER` to `github` too while the revert is in
   flight.
2. Revert the merge commit that added the scheduler, merge the revert, and
   `hl apply`. The plists change, so the apply drains each slot before
   restarting it; no running job is killed. It removes the scheduler's
   agent, and the slots serve Cut as before, from `swiftpm-<slot>` and
   `~/.config/ci/github-app-client-id` and `github-app.pem`, which the
   scheduler never touched. Then set `IOS_RUNNER` back.
3. Nothing needs cleaning by hand, and what is left does nothing. When done
   with them, delete from `~worker/Library/Caches/ci` the scheduler's files
   (`scheduler.json`, `scheduler.health`, `scheduler.queue`, `scheduler.running`, `assign-*`, `assigned-*`,
   `release-*`, `hold-*`, `rejected-*`) and the `swiftpm-<entry>-<slot>`
   and `compilation-<entry>-<slot>` caches, the public entries'
   `store-<entry>` and `given-<slot>`, and `~/.config/ci/cut-mac-runners/`. The App can keep Actions:
   read.

Rolling back only the move to the key holder is reverting HOMELAB-30's
and HOMELAB-31's merge commits and applying: the scheduler then reads
with `cut-mac-runners`' files in `~/.config/ci/cut-mac-runners/` again,
and the slots register with them. That works only until [Retiring
cut-mac-runners](#retiring-cut-mac-runners) deletes them.

### The key holder

The CI GitHub App, `ci-der`, has repository Administration: write, so its
key is never worker's ([`mac/ci/DESIGN.md`](../mac/ci/DESIGN.md) sections
1 and 2, D1, Orca HOMELAB-D9). [`mac/ci/key-holder`](../mac/ci/key-holder)
holds it. [`mac/ci/key-holder.nix`](../mac/ci/key-holder.nix) declares a
hidden user for it, `_cikeys` (uid 472), with no shell and no home, and
makes `/var/db/ci-key-holder`, `_cikeys`'s, mode 700, which root never
looks in. worker reaches it only through one sudo rule, for the key
holder's store path, run as `_cikeys` and keeping none of worker's
variables: the `ci-key-holder` command does exactly that, from `/`, so it
works from any folder and prints only the key holder's answer. Before
HOMELAB-74 it ran sudo from the caller's folder, and from worker's home,
which `_cikeys` can't read, every answer came after two `shell-init` and
`chdir` lines about `getcwd`. The scheduler and the slots never saw them:
both already ran it from `/`. The key holder
also starts from an environment of its own, whatever sudo passes, so
worker's HOME, PATH or proxies can't change what it does.

What worker can ask, and nothing more (DESIGN.md section 1 has the whole
interface): the slots send `jitconfig` and `delete`, for every entry,
Cut's included, and `default-push`, for a public one with caches; the
scheduler sends every other read and `delete`:

- `ci-key-holder jitconfig <owner>/<repo> <runner name> <label>` registers a
  just-in-time runner and prints its ID and encoded config. For a
  repository-scope entry it registers on the repository; for an
  organisation-scope entry, such as Cut's, on the organisation, in the
  runner group the entry names, whose ID it looks up itself.
- `ci-key-holder delete <owner>/<repo> <runner ID>` deletes the runner unless
  it is busy, reading its status itself, and prints `deleted`, `busy` or
  `gone`, at the entry's scope.
- `ci-key-holder runs <owner>/<repo> queued|in_progress [<ETag>]` lists the
  repository's first 100 runs with that status: each run's ID, event,
  head repository, actor, triggering actor and whether it is private.
- `ci-key-holder jobs <owner>/<repo> <run ID> [<ETag>]` lists that run's
  latest jobs: each one's ID, run ID, status, labels, creation time and
  runner name.
- `ci-key-holder fork-approval <owner>/<repo>` gives the repository's
  approval policy for fork pull requests, and nothing else.
- `ci-key-holder permission <owner>/<repo> <login>` gives the user's
  permission level on the repository, and nothing else.
- `ci-key-holder member <owner>/<repo> <login>` says whether the user is a
  member of the entry's organisation: true or false, and false, with no
  membership read, when the entry's owner is a personal account.
- `ci-key-holder runners <owner>/<repo>` lists this Studio's runners at the
  entry's target, the repository's or, at organisation scope, the whole
  organisation's: each one's ID, name, whether it is online and whether it
  is busy. Runners whose name isn't this Studio's are left out.
- `ci-key-holder default-push <owner>/<repo> <runner name>` says whether the
  job that runner took succeeded in a push to the repository's default
  branch or a scheduled run on it: `yes`, `no`, or `running` while GitHub
  still shows it so. It says `no` for a re-run, and for a run that called
  no workflow of its own repository by path, with a line that says so. It
  finds a job that ended in the last 30 minutes, and says `no` for one it
  can't find.

A read answers one line of JSON: `ok` with those fields, GitHub's ETag and
its rate-limit numbers; `not_modified` for a 304 to the ETag given;
`rate_limited` with the time to wait until; or `not_installed`. It prints
only those fields, whatever else GitHub sends, such as a job's steps or
another account's runners.

It refuses any other request, a repository off its allowlist,
`ky1ejs/homelab` and `kylejs-macOS-bootstrap` whatever the allowlist says,
a runner name other than this Studio's (`mac-studio-<slot>-<time>`), a label other than
the entry's, a status other than `queued` or `in_progress`, an ID that is
not 1 to 19 digits, an ETag outside `(W/)?"<letters and digits>"`, a login
outside GitHub's pattern (letters, digits and hyphens, with an optional
`[bot]`), a delete of a runner GitHub names as not this Studio's, and an
organisation's `jitconfig` when the organisation has no runner group of
the entry's name. The allowlist is
every entry of `repositories`, with its scope and group, written to the
Nix store by the apply. It also refuses to run if anything in its folder
can be read, written or entered by anyone but `_cikeys`, or is a symlink,
leaving out other requests' folders and tokens being written, which move
as it looks and hold tokens; and fails, `could not check the key's
files`, if it can't look.

Each `jitconfig` and `delete` mints a token for that request alone and
keeps it only for that request: for the one repository and
Administration: write, or at organisation scope for organisation
Self-hosted runners: write and no repository. A read's
token has only the read permissions its endpoint needs and no write: the
one repository with Actions: read and Metadata: read (`runs`, `jobs`),
Administration: read (`fork-approval`, a repository's `runners`) or
Metadata: read (`permission`); or the organisation, with no repository,
and Members: read (`member`) or Self-hosted runners: read (an
organisation's `runners`). It is cached in `/var/db/ci-key-holder/tokens`,
one file per repository, or organisation, and permission set, `_cikeys`'s and mode 600, under the key's rule above, until
5 minutes before it expires, or until GitHub answers 401 to it. One it
can't write there serves its own read alone, logged as `could not cache the
token for <owner>/<repo>`. No answer or log line carries a token, or any
path in `/var/db/ci-key-holder`, the folder's own included: each says in
words what is wrong. Each request calls
`api.github.com` only, at most four times (`runners` six, for its pages),
10 seconds each.
[`mac/ci/test-key-holder`](../mac/ci/test-key-holder) tests each request
and refusal against stand-ins for curl and openssl.

It is installed whenever `repositories` has an entry, so the Studio gets it
with Cut's entry alone, and every slot and the scheduler name it in
`CI_KEY_HOLDER`: Cut's runners register and go through it, at
organisation scope, since HOMELAB-31, and the scheduler reads Cut's queue
and cleans up through it since HOMELAB-30. Until the key is in its
folder, every request that isn't refused fails with `no key installed`
and changes nothing, so no runner registers, the scheduler polls nothing
and Cut's jobs fall back to GitHub's runners ([Before the first
apply](#before-the-first-apply)). Setting `homelab.ci.keyHolder.enable =
false` in `mac/hosts/mac-studio.nix` would leave it all out; an apply
refuses that while `repositories` has an entry. A repository-scope entry
needs `allowRepositoryScope = true`, which is true on main for Pillar's
entry. DESIGN.md
section 12, items 3, 15, 16 and 18, list the checks for the Studio's
side (the user, the folder, the sudo rule and that it keeps none of
worker's variables, the TERM relay, the App's installations, the token
cache, an organisation's registration and delete), and item 17 whether
GitHub serves the reads to a token narrowed to read while `ci-der` holds
write.

Setting it up, in this order. Kyle did step 1 on 2026-12-19 (Orca
HOMELAB-D10), so check it against this list rather than redo it. Steps 3
to 5 need step 2's apply first. Which apply that is, and whether Cut's
jobs leave the Studio meanwhile, depends on which key holder the Studio
has, if any: [Before the first apply](#before-the-first-apply) gives the
order for each.

1. **Make the App, `ci-der`**, on GitHub as Kyle
   ([`mac/ci/DESIGN.md`](../mac/ci/DESIGN.md) section 2).
   - In `ky1ejs`'s settings, Developer settings, GitHub Apps, New GitHub
     App: name `ci-der`, any homepage URL, webhook off.
   - Under "Where can this GitHub App be installed?", **Any account**: it
     is installed on cut-watch as well as `ky1ejs`, and a private App can
     only be installed on the account that owns it. Anyone can then
     install it on their own account, which gives it their repositories,
     not them ours; the key holder serves only its allowlist.
   - Permissions, these four and nothing else: *Repository:
     Administration: Read and write*, *Repository: Actions: Read-only*,
     *Repository: Metadata: Read-only* (GitHub adds it with the others),
     and *Organization: Self-hosted runners: Read and write*. Not
     *Organization: Members*, which no entry needs yet.
   - Create it, note its client ID, and generate a private key, which
     downloads a `.pem`.
   - Install it on **cut-watch** with *Only select repositories* and `cut`
     alone, and approve the organisation permission when GitHub asks. Then
     on **`ky1ejs`** with *Only select repositories*: only the
     repositories the Studio is to serve. Never `homelab` or
     `kylejs-macOS-bootstrap`, which the Studio and the NAS deploy as root
     (the key holder refuses both anyway).

   It worked when the App's page shows those four permissions, and each
   account's settings, GitHub Apps, `ci-der`, Configure, shows its
   repository access as above, cut-watch's with no permission waiting for
   approval.
2. **Apply, once from a desktop session.** Skip this step if `id
   _cikeys` already shows uid 472. The first apply that installs the key
   holder, which is the first after it was merged (HOMELAB-27), creates
   `_cikeys`, which over SSH stops at activation, as `_macdiag`'s did:
   apply from Terminal with Full Disk Access, as step 1 of the
   [Diagnostics connector](#diagnostics-connector)'s "Setting it up" says.
   nix-darwin never deletes `_cikeys` (uid 472) either. It worked when the
   apply ends without an error, and over `ssh ms`, `id _cikeys` shows uid
   472 and `sudo ls -ld /var/db/ci-key-holder` shows `drwx------`,
   `_cikeys`'s.
3. **Hand the key holder the App**, over `ssh ms` as kylejs, not in
   `worker-shell`: worker can't write the folder. The first asks for the
   client ID and saves it when you press Return:

   ```sh
   sudo -u _cikeys /bin/sh -c 'umask 077; printf "client ID: "; read -r v && printf "%s\n" "$v" > /var/db/ci-key-holder/client-id'
   ```

   The key is many lines, so this one waits until Ctrl-D. Paste all of the
   `.pem`, then press Return and Ctrl-D:

   ```sh
   sudo -u _cikeys /bin/sh -c 'umask 077; cat > /var/db/ci-key-holder/app.pem'
   ```

   This should list both files, `-rw-------` and `_cikeys`'s:

   ```sh
   sudo ls -l /var/db/ci-key-holder
   ```

   Never paste the key into Orca, a chat or this repo. Delete the
   downloaded `.pem` from the laptop once a Cut job has run through the
   App.
4. **Check worker can't read it**, in `worker-shell`: `ls
   /var/db/ci-key-holder` should say `Permission denied`.
5. **Check the App answers for Cut**, in `worker-shell`:

   ```sh
   ci-key-holder runs cut-watch/cut queued
   ```

   It worked when it prints one line starting `{"answer":"ok","runs":[`.
   `{"answer":"not_installed"}` means `ci-der` isn't installed on
   cut-watch with `cut` selected (step 1); `no key installed`, step 3.
   `GitHub's installation token for cut-watch/cut is not one` means the
   installed key holder is from before HOMELAB-67, which refused
   GitHub's stateless tokens (`ghs_<App ID>_<JWT>`, with dots and `-`):
   `hl apply` to install the current one, and run it again. If the
   message is still there after `hl apply`, it has one of two causes,
   and the message is the same for both. The key holder deletes
   GitHub's answer when it exits and never prints a token, so nothing
   it leaves says which:
   - GitHub sent no token: the 201 answer's `token` was empty, null or
     missing, or the answer wasn't a JSON object. The format hasn't
     changed and editing the key holder fixes nothing. Check
     [GitHub's status](https://www.githubstatus.com/) and the App's
     installation on cut-watch, then run it again; a passing outage
     clears on its own.
   - GitHub sent a token with a character the key holder doesn't
     accept: anything but letters, digits, `_`, `.` and `-`. GitHub has
     changed the format again. Suspect this when the message stays
     after a retry while GitHub reports no trouble, and check its
     changelog for a new token format. See `mac/ci/DESIGN.md` section
     1, "What a token may hold", and change `a_token()` in
     `mac/ci/key-holder`, which holds the character set (`mint()` calls
     it), with its test in `mac/ci/test-key-holder`.

   That read needs only the repository permissions. Cut's runner needs
   the organisation one too, so check it with a read that needs it and
   registers nothing:

   ```sh
   ci-key-holder runners cut-watch/cut
   ```

   It asks for a token for the organisation with *Self-hosted runners:
   Read* alone and lists this Studio's runners there. It worked when it
   prints one line starting `{"answer":"ok","runners":[`; the list may
   already hold runners `cut-mac-runners` registered. If cut-watch hasn't
   approved the organisation permission, GitHub refuses the token: it
   prints `key-holder: GitHub said ... to POST
   /app/installations/.../access_tokens: ...` and then `key-holder: GitHub
   refused an installation token for cut-watch/cut`, so approve it in
   cut-watch's settings (step 1) and run it again. `key-holder: refused:
   unknown request 'runners'` means the installed key holder is from
   before HOMELAB-28: [Before the first apply](#before-the-first-apply)
   says what to do.

   That checks the organisation permission is approved, but not that it
   is write. Cut's registrations and the scheduler's cleanup need
   *Self-hosted runners: Read and write*: with read alone the reads work
   and every registration and delete fails, which takes *Mac CI* down.
   Check it with a delete that deletes nothing:

   ```sh
   ci-key-holder delete cut-watch/cut 1
   ```

   The key holder mints a token for the organisation with Self-hosted
   runners: write before it reads runner 1, and deletes a runner only
   when its name is this Studio's and it is idle; ID 1 is far older than
   any runner the Studio registers, so none is deleted. It worked when it
   prints `gone`, or says on stderr that runner 1 `is not one of this
   Studio's`. `GitHub refused an installation token for the organisation
   cut-watch` means `ci-der` lacks Self-hosted runners: write there, or
   cut-watch hasn't approved it: set it in the App's permissions (step
   1), approve it in cut-watch's settings, and run it again.

Decision HOMELAB-D11 lists steps 2 to 4 as they stood on 2026-12-19;
where the two differ, these are the steps to follow.

### Retiring cut-mac-runners

`cut-mac-runners`, cut-watch's App from before `ci-der`, registers nothing
once its runners go through the key holder (HOMELAB-31), and the
scheduler reads nothing with it once its reads do (HOMELAB-30). The
heartbeat checks none of its files. So nothing reads
`~/.config/ci/cut-mac-runners/` once the apply carrying both is done, and
deleting it takes nothing down.

Retire it only when both of these hold, not before:

1. The Studio has applied a main that carries both HOMELAB-30 (PR 208)
   and HOMELAB-31 (PR 206). An apply of HOMELAB-31 alone leaves a
   scheduler that still reads Cut's queue with `cut-mac-runners`' key.
2. A Cut job has since passed on the Studio through `ci-der`: its
   `ci-runner-<slot>.log` shows `runner mac-studio-<slot>-... waiting for
   a job` and then `finished`, with no `the key holder refused` line.

Until then, the files are what a rollback needs.

Then, in this order (Orca HOMELAB-D13):

1. **Uninstall it from cut-watch**: cut-watch's settings, GitHub Apps,
   `cut-mac-runners`, Configure, Uninstall.
2. **Delete the App**: cut-watch's settings, Developer settings, GitHub
   Apps, `cut-mac-runners`, Advanced, Delete GitHub App. Its private key
   stops working with it.
3. **Delete its files from worker's home**, in `worker-shell`: the
   client ID and key the scheduler read before HOMELAB-30, and the two
   shared files of the path before the scheduler, which nothing has read since HOMELAB-8:

   ```sh
   rm ~/.config/ci/cut-mac-runners/client-id ~/.config/ci/cut-mac-runners/cut-mac-runners.pem
   ```

   ```sh
   rmdir ~/.config/ci/cut-mac-runners
   ```

   ```sh
   rm -f ~/.config/ci/github-app-client-id ~/.config/ci/github-app.pem
   ```

   `ls ~/.config/ci` should then list only `ping-url` and
   `scheduler-ping-url`.
4. Delete any copy of `cut-mac-runners`' `.pem` left on the laptop.

After this, [rolling back](#rolling-back) past HOMELAB-31 or HOMELAB-30
needs a Cut App in worker's home again: make one in cut-watch with
*Organization: Self-hosted runners: Read and write* and *Repository:
Actions: Read-only*, install it on `cut` alone, and put its client ID and
key, mode 600, back in `~/.config/ci/cut-mac-runners/` under the names
step 3 deletes; or revert only as far as the key holder.

### Accepted risks

- worker may run Softnet as root with arguments of its choosing. Anything
  running as worker, Remote Control sessions included, could use that to
  give a VM the LAN.
- A VM can reach the bridge's gateway, the Mac Studio itself, where SSH takes
  keys only and Screen Sharing takes a password.
- worker holds no key of `ci-der`, the App that registers every runner:
  the key holder does (DESIGN.md sections 1 and 2). But worker can still
  ask the key holder for a runner config for a repository on its
  allowlist, at either scope, Cut's included, so a compromised worker
  could register a runner that takes that repository's next job, secrets
  included, and could ask it to delete a runner of this Studio's that is
  not busy (DESIGN.md section 1).
- Until [Retiring cut-mac-runners](#retiring-cut-mac-runners), worker
  still holds that App's private key, a file in worker's home readable by
  worker's Remote Control sessions, though nothing reads it since
  HOMELAB-30. It can register and remove cut-watch's runners and read
  `cut`'s Actions, and nothing else.
- Docker's API in each Linux VM has no TLS and no password, and gives root
  in that VM to whoever reaches it, with its Postgres, Redis and S3 on
  their default passwords. The job's CI VM reaches it through its own
  slot's forwarder. Any process on the Mac, under any user, can reach it
  directly while the job runs: the Mac routes to every VM on the bridge.
  Local Network privacy only stops a program that worker's LaunchAgents
  start from connecting itself; it can still run Apple's `nc` or `curl`,
  as the forwarders do.
  The VM is deleted after the job.
- The forwarders listen on the bridge's gateway, which every VM can reach.
  Each serves only its own slot's CI VM: socat closes any other
  connection as soon as it accepts it.
- A job can change its slot's package cache, which the next job on that
  slot starts from, a TestFlight deploy included. Another repository's jobs
  never read it. A public repository's jobs can't change theirs, except
  those of a push to its default branch or a scheduled run on it.
  `Package.resolved` pins
  each package to a commit, so a changed clone can't change what is built,
  but a changed git config in one could run a command in the next job. Only
  branches in Cut's private repository run here.
- A job can change its slot's compile store too, and nothing pins that: a
  job that put a false result in it could change what a later test job
  compiles. Cut's TestFlight and App Store builds don't read the store, so
  it can't change what ships, and only branches in Cut's private repository
  write it.
- What is merged to a public entry's default branch, its dependencies
  included, writes that entry's caches, which its later jobs start from,
  and a revert doesn't take it back: delete the store then (above). A
  build that ships leaves out `CI_COMPILATION_CACHE`, and Pillar's
  TestFlight upload runs on GitHub's runners.

### Still to test

Tested on the Mac Studio on 2026-11-13: the image built from the Golden
Gate image with the Metal toolchain and iOS 27.1, `tart exec -i` hands each
runner its config, Softnet starts through the sudo rule, and the step 7
checks pass. Cut pull request 1024's iOS build and tests then passed, one on
each slot. Nothing is left to test before 2026-11-21, the end of the return
window.

Not yet tested: draining. In `worker-shell`, `ci-drain wait
dev.kylejs.ci-runner-1 5` on an idle slot should return within a minute,
with `removed idle runner` in `ci-runner-1.log`; `ci-drain release
dev.kylejs.ci-runner-1` then lets it take jobs again. While a job runs on a
slot, the same wait on it should print a line a minute and return once the
job ends, with the job passing.

Not yet tested: the package cache. After the apply that adds it, each slot's
second job should log `SwiftPM cache copied in` with a size near 1.2 GB, and
its *Resolve SPM dependencies* step should take seconds, not a minute.

Not yet tested: the compile store. It stays empty until Cut's workflows read
`CI_COMPILATION_CACHE`. After that merge and the apply that adds it, each slot's
first Cut test job should log `compile store saved` with its size, the
second `compile store copied in`, and that job's `xcodebuild` log a count of
cache hits above 0. `~worker/Library/Caches/ci/compilation-cut-<slot>` then
holds `store.tar` alone.

Docker for a job works (added 2026-11-23, checked 2026-11-25): Cut PR
1146's *iOS end-to-end* job ran its suite against Docker on mac-studio-1
and passed. It took a services image built with the restart check, which
caught "unable to find user rustfs" in the first image.

Not yet tested: the step 7 Docker checks, in particular that no CI VM
reaches the Linux VM directly and that slot 2 gets nothing from slot 1's
forwarder.

Not yet tested: killing a runner mid-job (`launchctl kickstart -k`). The
slot restarts at once and clones a new `cut-services-<slot>`, so look at
the next run's `ci-runner-<slot>.log`: it should have no `deleting
cut-services-<slot>, left by an earlier run` or `deleting cut-ci-<slot>,
left by an earlier run` line, and no `socat` PID from before the kill
should still run (`pgrep -fl socat`). `tart list` fails while any VM runs.

Not yet tested: the idle limit (added 2026-11-24). A slot that waits 2
hours with no job should log `waited 7200 seconds with no job: removed it`
in `ci-runner-<slot>.log` and boot a fresh VM, with no `error` line.

Not yet tested: the scheduler (added 2026-12-17). Nothing of it has run on
the Studio. CI checks the agents, the scheduler built with Nix and for the
Mac's CPU, its tests against fakes for GitHub, the slots and Tart, the
runner's, `ci-drain`'s and the heartbeat's side against stand-ins, and
repository scope against a stand-in key holder. On the Studio, after [the first apply](#before-the-first-apply):
`ci-scheduler.log` shows passes and no error; both slots sit in `idle` with
no VM in `tart list` while nothing is queued; a Cut push gets a job on the
Studio within a pass; `launchctl kickstart -k
gui/$(id -u)/dev.kylejs.ci-scheduler` during a job leaves the job running;
`launchctl bootout gui/$(id -u)/dev.kylejs.ci-scheduler` makes the
heartbeat fail within 10 minutes; an apply that changes the runner drains
an `idle` slot at once. Only a real App can show that
`GET /app/installations` gives each account's type, and that a token for a
personal account's installation, such as `ky1ejs`'s once pillar is an
entry, is granted without Members: read; only GitHub itself, how it answers
a revoked token (401) and a reinstalled App (404). DESIGN.md section 12
lists the rest.

Not yet tested: the key holder (added 2026-12-17; its reads, token
cache, organisation-scope `jitconfig` and `delete`, and its trust and cleanup reads 2026-12-19). CI runs it on Linux against stand-ins for curl,
openssl and GitHub. Not checked on the Studio: that the apply makes
`_cikeys` and its folder as [The key holder](#the-key-holder) says, that
`ci-key-holder` runs through the sudo rule with no password and keeps
none of worker's variables, that it prints no `getcwd` lines from
worker's home, that a TERM the runner sends sudo reaches the
key holder, that `tokens/` and its files are `_cikeys`'s, 700 and 600, and
its requests against the real App: among them that the App's
organisation permission on cut-watch serves the group lookup, the
registration and the delete, whether GitHub serves `fork-approval` and
`runners` to a token narrowed to Administration: read, and an
organisation's `runners` to one narrowed to Self-hosted runners: read,
while the App holds write, every answer for a personal account's
repository, and whether GitHub's delete refuses a busy runner. All but the
last two can be checked once
the apply has installed it, before the key is in. DESIGN.md section 12,
items 3, 16, 17 and 18, lists them.

Not yet tested: Cut's runner through the key holder (added 2026-12-19,
HOMELAB-31). CI runs the runner against a stand-in key holder. On the
Studio, after [The key holder](#the-key-holder)'s steps and the apply: a
Cut PR's iOS jobs pass on `mac-studio-<slot>-...`, registered in
`cut-mac` with label `cut-mac`; `ci-runner-<slot>.log` has no `the key
holder refused` or `did not answer` line; once the job ends cut-watch's
runner list no longer shows it; a drain of an idle slot logs `removed idle
runner`; and what the key holder answers a delete of a busy runner, and
whether GitHub refuses it. Whether `ci-der` needs *Members: read* is
still open: no entry needs it yet. DESIGN.md section 12,
items 3, 16 and 18, lists them.

Not yet tested: image profiles (added 2026-12-17). CI builds each profile
against a stand-in Tart, which can't show that Tart or macOS answer the
same. On the Studio, in `worker-shell`: `build-image` ends with `cut-ci`
and `cut-ci-prev` in `tart list`, and a Cut job then passes;
`build-image --rollback ios` swaps the two, and a job passes on each;
`build-image macos` pulls `ghcr.io/cirruslabs/macos-tahoe-xcode:26.6` (the
tag may not exist) and selects Xcode 26.6; `df -g ~worker` with both
profiles and their `-prev`s still shows more than 50 GB free, and so does
it while a build is at its peak, during its setup; and the first apply
after this change leaves both slots running (their plists are main's).

Not yet tested: slim simulators in the CI VMs (added 2026-12-29, issue 253).
Its part of `mac/ci/image-setup` ran on GitHub's macOS runners (3 cores, 7 GB)
as `build-image` runs it, and there new simulators, booted as soon as they
were made, compared as below (an iPhone 11, 3 stock boots and 2 slim ones for
each Xcode; processes, memory and load a minute after the boot, when a stock
one's load was at or near its highest and a slim one's had fallen by a third
or more):

| | Boot | Processes | Memory | Load |
|---|---|---|---|---|
| Xcode 27.1, iOS 27.2, stock | 76 to 130 s | 193 to 217 | 1.7 to 1.9 GB | 393 to 447 |
| Xcode 27.1, iOS 27.2, slim | 60 and 62 s | 94 | 0.7 and 0.8 GB | 121 and 145 |
| Xcode 26.6, iOS 26.5, stock | 98 to 131 s | 230 to 234 | 3.4 to 3.5 GB | 362 to 401 |
| Xcode 26.6, iOS 26.5, slim | 61 and 64 s | 85 and 86 | 1.1 and 1.2 GB | 67 and 75 |

The agent got to each slim one before its boot, and to one made with
`simctl` in the parallel-testing set too; no clone that `xcodebuild` made
was tried. Pillar's `test-ios --no-ui` ran there once on each, without the
modules' tests: on the slim simulator all 290 unit tests passed, the first
started 56 s into their phase and the phase took 759 s; on the stock one a
test's wait timed out, and the figures were 136 s and 958 s. On the Studio,
after the apply and `build-image`: the build's log ends both its *a slim
iPhone* steps with `matches the profile` and a process count; in a job's VM the agent is running ([Slim simulators in
CI](#slim-simulators-in-ci) has the command), which the build can't show,
since it starts the agent by hand and a clone starts it at login; the same
VM can create a simulator of each iPhone, printing its UDID, and has room
left on its disk (`tart exec cut-ci-1 xcrun simctl create check "iPhone 18
Pro"`, the same for `"iPhone Duo"`, and `tart exec cut-ci-1 df -h /`),
since Cirrus found that a clone can show other runtimes than its image, and
no job uses the 18 Pro's; Cut's iOS
and tvOS jobs and Pillar's `test-ios` and `ui-tests` pass; and `test-ios`'s
boot, its wait before the first test and its tests take less than before,
which issue 253 asks to compare.

Not yet tested: the workflow template and the onboarding runbook (added
2026-12-19, HOMELAB-12). `mac/ci/test-workflow-template` runs the
template's script with stand-ins that record any network call, and actionlint
checks the template; `check-mac` runs both. `test-config`, which CI runs, evaluates
step 4's entry and what it writes. Not tried anywhere: steps 1 to 3 and
5 to 7 of [Onboarding a repository](#onboarding-a-repository), which need
GitHub and the Studio; [Removing a
repository](#removing-a-repository) and [Rollback to
Cut-only](#rollback-to-cut-only), each "by itself" line of which is read
from the code, not seen on the Studio; and a queued job's fate when the
Studio goes down after the template chose it.

Every check on the Studio's side that [`mac/ci/DESIGN.md`](../mac/ci/DESIGN.md)
section 12 lists, none of which a CI test covers; the paragraphs above
give the commands for those they name:

1. After the cutover apply, a Cut pull request's iOS jobs pass through the
   scheduler on `cut-ci` (the scheduler, above).
2. What GitHub answers a `DELETE` of a busy runner, at each scope.
3. A repository-scope registration through the key holder on a `ky1ejs`
   repository: the runner group it accepts, whether the runner carries
   the default labels, the key holder's refusals and limits, its user,
   folder and sudo rule, and a TERM and a KILL to sudo (the key holder,
   above). The first repository-scope entry is the first to try it.
4. The scheduler's polls of Cut through the key holder return Cut's
   queued jobs, and a 304 counts no rate limit.
5. One queued job gives one assignment and one runner; a cancelled run's
   runner is released within two polls; two repositories' jobs take
   turns at the slots. The last needs a second entry.
6. A scheduler restart mid-job leaves the job running, with no second
   runner and no orphan.
7. A drain of an `idle` slot returns at once, and of a slot with an
   assignment waits for its job (draining, above).
8. The `macos` profile builds from its source, and both profiles with
   their `-prev`s leave more than 50 GB free (image profiles, above).
9. Each entry's cache is `swiftpm-<entry>-<slot>`, its compile store, if
   its `caches` name one, `compilation-<entry>-<slot>`. A public entry's
   are item 20 of DESIGN.md section 12: a pull request's job gets a
   read-only copy and saves nothing, and a push to `main` or a
   scheduled run on it fills `store-<entry>`.
10. Step 7's Softnet checks pass in a `macos` profile VM.
11. Stopping the scheduler takes *Mac CI* down within 15 minutes while
    both slots are `idle`, and Cut's next push runs on GitHub's runner;
    another entry's missing image leaves it up, with a note.
12. After a revert and an apply, the slots use `cut-ci` and
    `swiftpm-<n>`, and a Cut job passes.
13. Before the first public entry an organisation owns: what the
    membership check gets for a non-member. The rest was checked on
    Pillar on 2026-12-19: `dependabot[bot]`'s permission is `none`, an
    approved fork run's actor is its author and its triggering actor the
    approver, and a personal account's membership answer is `false`
    after the key holder's installation lookup alone, with no
    membership call.
14. Checked on Pillar on 2026-12-19: a fork run waiting for approval
    holds nothing, and an approved one holds Pillar until the run
    ends: cancelled, or failed by GitHub at 24 hours
    ([Trust model](#trust-model)). No longer open.
15. `ci-der`'s ownership, installations and permissions are as Orca
    HOMELAB-D10 asked, and the key holder finds each installation.
16. An organisation-scope registration and delete through the key holder,
    within the runner's limits (Cut's runner through the key holder,
    above).
17. Whether GitHub mints a token narrowed to read from `ci-der`'s write
    permissions, for Administration and for organisation Self-hosted
    runners.
18. The token cache's owner and modes, and that a cached token serves a
    second request.
19. How long one read through sudo and the key holder takes from the
    scheduler's agent, and that a TERM at its limit reaches the key holder.

## Linux containers

Phase 4. [`mac/colima`](../mac/colima/) runs [Colima](https://github.com/abiosoft/colima)
as `worker`: one Linux VM that serves the Docker API, started at worker's
login by a launchd agent, `dev.kylejs.colima`, and stopped when the agent
stops. worker's sessions use it for the services a repo runs with Docker
Compose. Nothing moves off the NAS in this phase.

It was added after 2026-11-13, when a Cut session found no Docker and
installed Postgres and Redis on the host instead. Every later session then
shared those, at the version that one agent picked, and the next agent might
have installed different ones.

| | |
|---|---|
| VM | `vz`, 4 CPUs, 4 GB, a disk that grows to 60 GB, in `~worker/.colima` |
| Mounts | `~worker/code`, writable, over virtiofs. A container can bind-mount only files under it |
| Socket | `~worker/.colima/default/docker.sock`. `DOCKER_HOST` points the servers, their sessions, `worker-shell` and the heartbeat at it |
| Tools | `colima`, and `docker` with its `compose` and `buildx` plugins, from Nix |
| Log | `~worker/Library/Logs/colima.log` |

**One Docker for every session.** All of worker's sessions share this one
engine. Cut's `scripts/bootstrap` starts one set of Postgres, Redis and S3
containers for all its worktrees, and gives each worktree its own database,
Redis key prefix and test databases. Two repos whose Compose files publish the
same host port can't run at once; the second gets *port is already
allocated*. Sessions are told never to install a database on the host, and
never to stop or prune containers or volumes they did not make
([`any-AGENTS.md`](../mac/claude/any-AGENTS.md) and Cut's `AGENTS.md`).

**CPU and memory.** Four vCPUs cap what the VM can take from a host that is
already oversubscribed; an idle VM takes almost no CPU, because a vCPU runs
on the host only while the guest has work. Memory the guest has touched may
not go back to macOS until the VM stops, so count the 4 GB as used. The VM
does not stop when no session needs it: a stopped VM would add a boot of up
to a minute to the next bootstrap, for a saving of almost no CPU. The usage
email counts Colima's VM apart from the CI VMs: ps shows both as the same
Virtualization process, and Lima's host agent marks Colima's.

**Restarts.** The first start, at worker's first login after the apply that
adds it, downloads the VM image (about 300 MB) and takes a few minutes. After
that a login boots the VM in under a minute. An apply that changes the
agent's plist, which a new Colima version in the monthly flake update does,
restarts the VM: running containers stop, and their volumes stay. Cut's
bootstrap starts them again. A VM left running by a crash is stopped and
started again by the agent, so the agent always owns the VM it stops.

To check it, in `worker-shell`:

```sh
colima status
```

```sh
docker ps
```

### Tools installed outside the Nix config

worker has no dotfiles and gets every tool from the Mac's Nix config. A tool
in worker's home was most likely installed by a session, and a later session
can then run it at a version no repo chose. The heartbeat reports:

- a Nix profile (`nix profile install`, `nix-env -i`), by package name, with
  the command that removes it; for a profile `nix-env` made, by command;
- commands in the folders installers put them in: `~/.local/bin`, `~/bin`,
  `~/.bun/bin`, `~/.npm-global/bin`, `~/.cargo/bin`, `~/go/bin`,
  `~/.deno/bin`, `~/.mint/bin`, `~/Library/pnpm` (not its package store),
  `~/.local/share/gh/extensions`, `~/Library/Python/*/bin` and
  `~/.gem/ruby/*/bin`;
- a `~/periphery` folder, where Cut's CI workflow installs Periphery: on the
  host, `periphery` comes from the Nix config. It also notes when Cut's main
  pins another Periphery release than the one on PATH
  ([Keeping it current](#keeping-it-current));
- a version manager's folder: `~/.nvm`, `~/.volta`, `~/.fnm`, fnm's folder in
  `~/Library/Application Support`, `~/.nodenv`, `~/.pyenv`, `~/.rbenv`,
  `~/.asdf`, `~/.rustup` or `~/.sdkman`. mise is the config's own, and its
  `~/.local/share/mise` is expected
  ([Tool versions a repo pins](#tool-versions-a-repo-pins));
- a `.tool-versions` or mise config file in a folder above many sessions'
  folders, which would pin a tool for all of them: `~/code/any`,
  `~/code/any/sessions`, `~/code/codex` and its date folders, and a repo server's main checkout, its `.claude`
  and `.claude/worktrees`. A file the main checkout's repo commits,
  unchanged, is that repo's own pin and is not flagged;
- a shell startup file (`~/.zshrc`, `~/.bash_profile`, fish's config and the
  like), and an `~/.npmrc` that sets npm's global `prefix`. These are what
  put the folders above on `PATH` for every later session;
- a LaunchAgent in `~/Library/LaunchAgents` not named `dev.kylejs.*`, since
  the setup installs only those.

A tool that a repo's own scripts install where only they run it is expected.
Cut's `ios/scripts/bootstrap.sh` puts `apollo-ios-cli` in `~`, which none of
these checks looks at. If a check flags a path the setup or a repo needs, add
it to `allowed_tools` near the top of the tools checks in
`mac/claude/heartbeat`, one path a line, relative to worker's home.

These are housekeeping, not an outage. The first run that sees a new one
pings `/fail`, so Healthchecks.io emails once. Later runs ping success with
the list in the body, which stays in the check's event log until the tool is
gone. A lasting `/fail` would hide the next real failure, since
Healthchecks.io emails only when the check changes state.

If a session needs the tool, add it to `environment.systemPackages` in
`mac/hosts/mac-studio.nix` instead, or, for a version only one repo needs,
pin it in that repo's `.tool-versions`. Then remove the copy in worker's home. A
Nix profile goes with the command the heartbeat gives, or step 7 below. A
folder of commands, a version manager's folder or a LaunchAgent, once you
have looked in it:

```sh
sudo rm -rf ~worker/<path>
```

A LaunchAgent may be loaded, so unload it first, as step 4 below does. A
shell startup file may hold more than one installer's lines; read it before
you remove it.

idb was the first: on 2026-11-13 a session put `idb-companion` 1.1.8 in
worker's Nix profile and the client in `~worker/Library/Python/3.9` with
`pip install --user`. Once an apply has put [`mac/idb`](../mac/idb/)'s on
PATH, remove both copies.

A companion the old client started keeps running after its session ends, and
the new client reuses it for that simulator. List any that are running:

```sh
pgrep -lu worker idb_companion
```

Stop them, and remove the state file that records them:

```sh
sudo pkill -u worker -x idb_companion
```

```sh
sudo rm -f /tmp/idb/state
```

Remove the old companion from worker's Nix profile:

```sh
sudo -iu worker nix profile remove idb-companion
```

Look at what pip put in Apple's Python folder for worker:

```sh
sudo ls ~worker/Library/Python/3.9/bin ~worker/Library/Python/3.9/lib/python/site-packages
```

If it holds only idb and its dependencies (grpclib, h2, hpack, hyperframe,
multidict, protobuf, aiofiles), remove the folder:

```sh
sudo rm -rf ~worker/Library/Python/3.9
```

### Cleaning up a host install

If the heartbeat reports a database running on the host, it names the
process, its user and its pid. On 2026-11-13 it was Postgres and Redis,
installed by a Cut session as worker. As `kylejs`:

1. List them, with the path each one runs from. A path under `/nix/store`
   came from a Nix profile, one under `/opt/homebrew` from Homebrew, one under
   `~worker` from a download:

   ```sh
   ps -axo user,pid,command | grep -E '[p]ostgres|[r]edis-server|[v]alkey-server|[m]inio|[r]ustfs|[m]ysqld|[m]ariadbd|[m]ongod'
   ```

2. See whether a launchd agent starts them again. Anything not starting
   `dev.kylejs.` was added by hand or by an agent:

   ```sh
   sudo ls ~worker/Library/LaunchAgents
   ```

3. See what worker installed with Nix:

   ```sh
   sudo -iu worker nix profile list
   ```

4. Unload each launchd agent step 2 found, by its file name, before you stop
   the process: an agent with `KeepAlive` starts a killed process again:

   ```sh
   sudo launchctl bootout gui/$(id -u worker) ~worker/Library/LaunchAgents/<file>
   ```

5. Remove that agent's file:

   ```sh
   sudo rm ~worker/Library/LaunchAgents/<file>
   ```

6. Stop each process still running, with its pid from step 1. For Postgres,
   the oldest `postgres` process is the server, and stopping it stops the
   rest:

   ```sh
   sudo kill <pid>
   ```

7. Remove each package step 3 listed, by its name there:

   ```sh
   sudo -iu worker nix profile remove <name>
   ```

8. Find the data they left:

   ```sh
   sudo find ~worker \( -name postgresql.conf -o -name dump.rdb -o -name appendonlydir -o -name appendonly.aof \) -not -path '*/.colima/*' -not -path '*/Library/*'
   ```

   A `postgresql.conf` sits at the top of a Postgres data folder: delete
   that folder. Redis writes `dump.rdb` and `appendonlydir` in the folder it
   was started from, which can be a worktree with work in it, so delete only
   those, never the folder around them. All of it is local dev data: Cut's
   real data is in production.

Then confirm the heartbeat log reads `ok`:

```sh
sudo tail -n 5 ~worker/Library/Logs/claude-rc-heartbeat.log
```

### Still to test

- The first start downloads the image and boots a `vz` VM as worker, under
  launchd, with no terminal: `colima status` in `worker-shell` reports it
  running.
- `docker compose up` in a Cut worktree, through `./scripts/bootstrap`,
  starts Postgres, Redis and S3, and Cut's backend tests pass against them.
- After `launchctl kickstart -k gui/$(id -u worker)/dev.kylejs.colima` as
  root, `colima.log` shows the VM stopping and starting, and `colima status`
  reports it running.
- The heartbeat reports a host install: `sudo -iu worker nix shell nixpkgs#redis --command redis-server --port 6390`
  for one run, then stop it.
- The first heartbeat after the apply pings `/fail` for any tool worker
  already has outside the Nix config, and the next one pings success with
  the list; Postgres and Redis from 2026-11-13 may show as a Nix profile. A
  path there that the setup needs, rather than one a session installed, goes
  in `allowed_tools` in `mac/claude/heartbeat`.
- idb from `mac/idb` drives a simulator: in `worker-shell`, `idb list-targets`
  lists the simulators, and `idb ui describe-all --udid <udid>` on a booted
  one prints its screen's elements. Only the layout was checked off the Mac.
- `periphery version` in `worker-shell` prints `3.9.12-agoodkind.1`, and
  `ios/scripts/periphery-scan.sh --build` in a Cut checkout runs a scan. The
  apply itself runs `periphery version` when it builds the package.
- A session's simulator recording, with the recipe in worker's
  `~/.claude/CLAUDE.md` ("Screen recordings"), stops cleanly on
  `kill -INT "$(cat rec.pid)"` and `ffprobe` reads its length. A shell's
  `&` starts a child with SIGINT ignored, so if sessions start background
  tasks that way, `simctl` would have to catch SIGINT itself. Only the
  ffmpeg commands were run off the Mac, on Linux with the same package.

## Usage and cost

Whether the Mac Studio pays its way, from what it actually does.
[`mac/usage`](../mac/usage/) records it and prices it against hosted Macs.
Added on 2026-11-14 to decide before the return window closes on 2026-11-21.

```sh
mac-usage report
```

`--since 2026-11-17` narrows it; `--json` prints the numbers for a script.
It starts at the Mac Studio's first CI job, 2026-11-14 at 02:38 UTC.
Any user can run it.

What it records:

| | Where from | Kept in | Runs |
|---|---|---|---|
| CI jobs, minutes, queue wait, runner | GitHub's Actions API for every cut-watch repo, with worker's `cut-watch` token (Actions: read) | `/Users/Shared/mac-usage/state.json` | worker agent `dev.kylejs.mac-usage`, every 15 minutes while worker is logged in |
| CI jobs by repository: repository, slot, start and end, provisioning seconds and job seconds, and the job's result, from each slot's run | `~worker/Library/Caches/ci/usage.jsonl`, one line a job, which [`mac/ci/runner`](../mac/ci/runner) appends as the run ends; collect copies it into the same file. The result is `succeeded`, `failed`, `cancelled` or `skipped`, mapped from the runner's own "completed with result:" line, or `stopped` for a job whose runner never returned 0 and printed no such line (the job limit, a VM or runner that failed, a stop of the slot). It is missing on jobs before the runner recorded it (homelab PR 247), and on one whose runner returned 0 with no such line. Failures count `failed` and `stopped`, as GitHub's count includes a timed out job. Never a job's name, a branch or a command: the runner reads only the word after "result:", kept only if it is one of the runner's own, and the parser drops any field but those seven | `/Users/Shared/mac-usage/state.json` | the runner, then the same agent |
| Agent sessions: active and open hours, prompts, tool calls, and how many ran xcodebuild, Cut's build scripts or a simulator command | Worker's `~/.claude/projects/*/*.jsonl`: timestamps, the worktree, and the name of each tool call and whether a command runs Xcode or a simulator | the same file | the same agent |
| Each session's Xcode builds and test runs: when, how long, failed or not | Xcode's `LogStoreManifest.plist` index in the session's DerivedData (Cut's `ios/.derivedData`), or Xcode's own DerivedData for its project | the same file | the same agent |
| Load, CPU, memory, swap and swap writes, memory pressure and free memory percentage, free disk, booted simulators, and the CPU and memory footprint of the VMs, Claude, Xcode and the simulators | `top`, `vm_stat`, `sysctl`, `ps` | `/var/log/mac-usage/host-<day>.jsonl` | root daemon `mac-usage`, every minute |
| Each session's Xcode processes and booted simulators, xcodebuild's parallel-testing clones included, and their CPU | `ps`, with `lsof` for an Xcode process whose command line names no folder, the simulator's `device.plist`, and each process's parent for the simulator's own processes | the same file | the same daemon |
| Chip power and thermal pressure | `powermetrics` | the same file | the same daemon |
| WindowServer's Mach port count, for [the heartbeat's alert](#windowservers-ports) | `top` | the same file | the same daemon |

How it prices them, all constants at the top of `mac/usage/mac-usage`:

- **CI at `xcode-27`'s rate**, the runner Cut falls back to: $0.102 a
  minute, with no free minutes. Its job logs show the `xcode-27-arm64`
  image, and GitHub's only arm64 larger runner is the M2 Pro. That is
  inferred: the org's hosted-runner settings need an org admin to read, so
  check them once and correct the constant if they differ.
- **Each Mac Studio job is priced at what the same job took on
  `xcode-27` with the same outcome**, from its runs since 2026-11-01, by
  job name: a success from its successes, a failure or timeout from its
  failures and timeouts. At their mean, so slow runs count, like a deploy
  waiting on TestFlight, or at their median when there are under 5 such
  runs, so one outlier can't set the price. A job with no such history,
  or cancelled, is priced at its own minutes. The CI section shows the
  median, mean and count behind each job's price.
- **CI by repository at GitHub's standard macOS rate**, $0.062 a minute
  (`macos-latest`, the `actions_macos` SKU), each job rounded up to a whole
  minute as GitHub bills it. The rate is from
  [docs.github.com's runner pricing](https://docs.github.com/en/billing/reference/actions-runner-pricing),
  read 2026-12-19 from the page's source in github/docs, as the rendered
  page was not reachable. It is the low end: the 12-core is $0.077 and the
  M2 Pro $0.102. A job's minutes are the runner's own, from its "Running
  job:" line to its exit, so provisioning is shown beside them (its mean)
  but not priced, and the savings are an estimate: the job's length here,
  not on GitHub's hardware. The repository is the slot's entry's
  `owner/repo`, not read from the job, so the figure is per entry: per
  repository only while the entry's runner group admits that one
  repository, as the runbook sets `cut-mac` to `cut`. A group that admits
  several would count them all under the entry's. `hl ci usage` prints this
  section alone, and
  `mac-usage report` includes it. This covers every repository the slots
  serve, from the runner's clock, where the CI section above is Cut's alone,
  from GitHub, priced at `xcode-27`'s rate: the two don't add.
- **Cut's agent sessions that used Xcode or a simulator at hosted Macs'
  price, as a range**: one Mac whenever any of them is active at the low
  end, one per session at the high end. A session that never built, ran
  tests or touched a simulator would run on Linux, so it isn't priced; the
  report gives every Cut session's range beside it for comparison. Namespace's smallest macOS machine, 4 vCPU and 7 GB, at
  $0.06 a minute pay as you go (namespace.so pricing, read 2026-11-16).
  Cloud sessions run on Linux, so they can't build Cut in Xcode or run the
  simulator. The rate is a floor: Xcode builds may need a larger machine,
  and the 6 vCPU, 14 GB one is $0.09. A session is active while its
  transcript has entries no more than 5 minutes apart, while its Xcode
  processes run, and during its builds and test runs, so a long build
  counts. The time between turns, which a hosted Mac would still bill,
  doesn't. A session is its worktree, with its subagent transcripts
  counted as part of it.
  Sessions on the `any` server are left out, since its repos build on
  Linux.
- **Four paybacks**, $2,909 net over the value per month less power: all
  the CI the Mac Studio ran, only the jobs GitHub's runners would have run
  anyway, and each of those with Cut's agent sessions added, as a range.
  While the Mac Studio is up, Cut runs iOS CI on every push to an iOS pull
  request and deploys every merge; before, iOS ran only on PRs labelled
  `run-all-tests` or `run-lite-tests`, IPA builds and scheduled deploys.
  The second figure is closer to money saved on CI alone, and the far end
  of the fourth's range is the cautious figure with sessions. Extra runs a
  PR would have needed on GitHub, and faster answers, are in none of them.
- **CI, agent sessions and the pace share one start**: the first Mac
  Studio job, or `--since` if later. The report gives the hours with at
  least one session active, and session-hours in all.

The "Agent sessions" section shows where the time went, not only how long
sessions were open:

- **Open against active hours**: open runs from each conversation's first
  entry to its last, so the gap is waiting for the next prompt, or idle. A
  worktree that holds several conversations days apart is open only during
  each.
- **Xcode**: builds and test runs from Xcode's logs, with their hours and
  failures, and the hours and CPU-hours of each session's Xcode processes.
  It says what share of the host's Xcode CPU was traced to a session; the
  rest ran in no session's folder. A command counts as running Xcode or a
  simulator only where it starts one, so reading Cut's build scripts does
  not.
- **Simulators**: simulator-hours booted, two at once counting double, and
  their CPU: launchd_sim, the apps installed in the simulator, and the
  simulator's own processes, such as SpringBoard, which it starts. It says
  what share of the host's booted simulator time was traced to a session.
  Cut's test script names its simulators "Cut Tests ...", so they are
  traced through the xcodebuild run that names their UDID; others through
  the " @" and session ID worker-CLAUDE.md has sessions end a name with.
- **The busiest sessions**, a row each, by active hours.
- CI VMs' builds and simulators run inside the VMs, so none of this counts
  them.
- **Power** at $0.35 a kWh from the chip's CPU, GPU and ANE power, so a
  floor under the power at the wall.
- The decision record expected about $119 a month at GitHub's standard
  rate after free minutes. The report shows it for scale only.

Whether 64 GB and 1 TB are enough, for the keep-or-return call, is the
report's "Memory and disk headroom" section. It gives each a verdict, enough,
tight or short, with the reason. Then it shows what was running at the worst
pressure and at the most memory used, and one row per day with that day's CI
VMs, Claude processes and booted simulators beside the peaks:

- **Memory goes by pressure and swap writes, not GB used.** macOS keeps
  memory full of cache and compresses before it swaps, so used memory near
  64 GB is normal. Short is any critical pressure, a day with 30 minutes or
  more at warning or worse, or 10 GB a day or more swapped out. Tight is any
  warning, or 1 GB a day or more swapped out. Per day, so quiet nights can't
  water down an hour of pressure while CI and agents run.
- **Disk goes by the lowest free space and its trend**, against
  `mac/claude/heartbeat`'s thresholds. Short is under 75 GB, or a straight
  line through the samples reaching 75 GB within 30 days. Tight is under
  150 GB, or reaching 150 GB within 90 days.
- **A verdict says "so far, too early to call" until its readings span 3
  days**, with samples for 90% of the minutes. Swap writes, the free memory
  percentage, the disk's size, booted simulators and restarts start at the
  apply that adds them, so the memory verdict stays provisional for 3 days
  after it; memory, pressure and free disk go back to the daemon's first
  sample.
- **The breakdown of what held memory is by footprint**, the figure
  Activity Monitor's Memory column shows: each process's own pages,
  compressed ones included. Before 2026-11-17 it came from resident memory,
  which counts shared pages in every process that maps them. Each booted
  simulator runs dozens of processes that map the same system libraries, so
  on 2026-11-17 the simulators read 78 to 80 GB, more than the 49 GB used.
  The same report counted none booted; the count now also takes a bare
  `launchd_sim`, which it missed before, though whether that was the cause
  there is untested. Samples from before then still show resident memory,
  and say so.
- **How to read memory.** Used is what apps, the kernel and the compressor
  hold, and runs high on a Mac by design. Compressed is what macOS squeezed
  instead of swapping. Pressure is macOS's own call on whether memory is
  short, and the one the heartbeat alerts on. Beszel's chart shows used
  memory only, averaged over each point unless it is set to *Max*, so a spike
  that pushed pressure to warning can read flat there.

What to keep in mind when reading it:

- **Check the data's age first.** The report says how old the CI data is
  and when the last host sample was. With CI data over an hour old it gives
  no payback, and says the collector has stopped. The pace runs to the last
  collect, so stale data can't move it.
- **The pace needs days.** The report says so under 14 days of CI. One busy
  evening extrapolates to a large month.
- **CI is backfilled from 2026-11-01**, and counted from the Mac Studio's
  first job. A job cancelled before it reached a runner has no minutes,
  since GitHub bills none. Host and power data start at the apply that adds
  the daemon: nothing before it can be recovered.
- **Agent hours need worker logged in** for the agent to run. It catches up
  from its last run, and keeps what it counted from a transcript that
  Claude Code later deletes.
- Once a day the collector lists every run since 2026-11-01 again, to catch
  re-runs of old runs. A day with 1,000 runs or more in a repo, the most the
  API returns, shows as a problem in the report.
- From the transcripts it keeps timestamps, the worktree, and counts:
  prompts, tool calls, and calls that run Xcode or a simulator. It reads a
  command only to count it, and keeps no text. From `ps` it keeps process
  group totals and session IDs, never command lines. From Xcode's logs it
  keeps when each run started, how long it took and its status, not its
  title. The host files grow about 1 MB a day.
- **The per-session tracing starts at the apply that adds it.** Xcode's
  logs and the transcripts go back as far as they are still on disk;
  sweep-sessions deletes a session's DerivedData 2 hours after its last use.

Logs:

```sh
tail -n 20 /var/log/mac-usage.log
```

```sh
sudo tail -n 20 ~worker/Library/Logs/mac-usage.log
```

## Diagnostics connector

A read-only MCP server that a claude.ai custom connector calls, so an agent
can answer a question about the mac studio's disk, memory, CI slots or
Docker by itself, with no one running commands at a terminal. Added on
2026-11-28. A scheduled agent reads it too, following
[`mac/diag-mcp/ROUTINE.md`](../mac/diag-mcp/ROUTINE.md), and opens a pull
request here when a setting in `mac/` would win space back.

[Monitoring](#monitoring) and the heartbeats tell people: Beszel's alerts
and weekly email, and the pings when memory or disk runs short. This serves
agents the detail behind them, and replaces a diagnostics email (homelab
PR 131) that would have mailed the same disk scan to the owner's inbox.

[`mac/diag-mcp`](../mac/diag-mcp/) is three launchd daemons, split by trust:

| Daemon | As | Does |
|---|---|---|
| `org.nixos.mac-diag-collect` | root | `mac-diag run` every 5 minutes and on request: host, services and the week summary. Runs the commands and writes its part of one snapshot, `/var/db/mac-diag/snapshot.json`, which only root and `_macdiag` can read |
| `org.nixos.mac-diag-disk` | root | `mac-diag run-disk`: the disk scan every 6 hours and on request, in its own job so a scan of several minutes holds up no host figures. Writes its part of the same snapshot under a lock |
| `org.nixos.mac-diag-mcp` | `_macdiag` | The server. Reads that snapshot and its settings and nothing else, runs no command, and serves the tools below from its own tailnet node through Funnel |

The snapshot reuses the other collectors, not copies of them: the newest
per-minute sample of [`mac/usage`](#usage-and-cost) (without its
per-session part) and its week summary, the disk scan below, the CI
slots' phase files as `hl status` reads them, the scheduler's
`scheduler.queue` as `hl ci queue` reads it, and its `scheduler.running`. The host part is at most 5
minutes old, the week summary an hour, the disk scan 6 hours.

The one history it keeps itself is the CI queue's, since nothing else
records it: each run of the 5-minute job adds a line to
`/var/db/mac-diag/ci-history.jsonl`, root's alone, with the time, each
entry's queued jobs and oldest wait in minutes from a poll in the last 10
minutes, and how many slots hold a job (phase `starting`, `registered` or
`saving`). A run asked for sooner than 4 minutes after the last line adds
none, so a line stands for about 5 minutes. It keeps 8 days, about 2,300
lines, and `get_ci`'s day and week figures are shares of those lines.
Each run also sums those lines up by the Studio's own calendar day into
`/var/db/mac-diag/ci-daily.json`, root's alone, which keeps a day for 400
days. A day the 8 days hold only part of never replaces a fuller one
already kept. The CI feed carries its last 30 days as `history.queue`, for
the dashboard's graphs, beside `history.jobs`: each repository's jobs, mean
and 90th-percentile lengths and failures by day from mac-usage's record,
and Cut's from GitHub, which `mac-usage report --ci-days 30` adds to the
hourly week summary. Cut's
Postgres databases are counted by kind, with the patterns
`mac/claude/sweep-sessions` uses (homelab PR 133), never by name.

| Tool | Answers |
|---|---|
| `get_overview` | Uptime, load, CPU, memory and pressure, swap, free disk, macOS and Xcode, each CI slot's phase and each CI entry's queue, Colima, Cut's Postgres, the largest disk categories and the week's memory and disk verdicts |
| `get_disk [category]` | APFS free space, snapshots and about twenty folder categories with growth since the scan before; one category and the rows inside it |
| `get_host` | The newest sample in full: memory by kind, CPU and memory by process group, each CI VM's use, booted simulators, power and thermal state |
| `get_services` | CI slots with runner state and drain holds, CI VM images, Colima's VM and its filesystems, Docker's disk use and what is reclaimable, containers per Compose project, Cut's databases |
| `get_ci` | The CI slots' phases and each entry's queue now; over the last day and week, the share of time every slot was busy and the slots' mean use, and per entry the share of time a job waited, the most queued and the longest and 90th-percentile wait; then mac-usage's week of Cut's jobs by where they ran, with failures and queue waits, and each entry's jobs and mean job and VM start-up minutes |
| `get_usage_trend` | mac-usage's week: headroom verdicts and why, disk per day, swap writes, the worst moment at memory pressure |
| `request_refresh fast\|disk` | Asks for a run now, at most every 20 seconds, or 15 minutes for a disk scan. The only tool that is not read-only: it drops an empty file in that job's queue folder |

Every answer says how old each part is and warns when one is older than
its interval allows. A name in the data, such as a folder, VM image or
Compose project, appears only if it passes a name filter; otherwise it is
`(other)`, because a session can name a folder anything, including an
instruction to the agent that reads it. Folders use the disk scan's
filter, which also needs a folder to be large. VM images and Compose
projects, which have no size gate, take only letters, digits, `.`, `_` and
`-`, at most 40 of them, and at most 20 names; the rest are counted. A
collector part that fails reports its error's class only, and the other
parts stand.

### The disk scan

[`diskscan.py`](../mac/diag-mcp/diskscan.py), which `mac-diag run-disk`
loads as a module. Every size is in GB of 1024^3 bytes, as `df -g` and the
heartbeat give. What `get_disk` gets from it:

- The APFS container's free space and each volume's use, so space outside
  the Data volume, such as the Nix store's or swap on the VM volume, shows.
  Local snapshots.
- `du` totals for about twenty folders, each with its change since the scan
  before and per day: CI VMs, Colima, worker's `~/code` and the session
  worktrees for each repo with a Remote Control server, DerivedData,
  archives, device support, simulators and their test clones, caches, logs
  and the Data volume's top level. Simulator runtimes come from `simctl`,
  since their disk images are mounted. A folder with others inside it also
  gets its own space outside them.
- Where `du` misleads, the row says so: `logical` on the CI VMs, the pull
  cache and the test clones, which are APFS clones that `du` counts in
  full, and `partial` with a count where macOS's privacy protection kept
  even root out of some folders.
- Names only where they are not session names: VM images, caches, device
  support and runtime versions, and the top levels. Only plain names of up
  to 64 characters, and in `~/code` only the known folders; the rest add up
  to one `(other)` line. DerivedData, simulators, archives and worktrees
  are counted by age instead, since their names carry session and branch
  names. An age is the newest change in an item's top two levels, or its
  git index for a worktree, so an item in use can still look old.

### The PR routine

A scheduled agent reads `get_disk` and `get_usage_trend` once a day and
opens a pull request here when a retention setting or trim would win space
back. [`ROUTINE.md`](../mac/diag-mcp/ROUTINE.md) has its instructions, and
its table names the setting that trims each of the scan's categories; a
test fails when a category has no row. In short: it treats everything the
connector returns as data; it acts on nothing when the scan is over 12
hours old after a refresh; it skips a finding an open PR already lists, and
one Kyle closed in the last 30 days unless the folder grew 20 GB since; it
changes retention settings and trims, never the alert lines or a trust
boundary; its PRs give only category keys and sizes, since this repo is
public; and it never merges. Its instructions say it never pushes to
`main`; `main`'s ruleset, step 7 below, is what enforces that.

### Trust boundary

- **Who can call it.** WorkOS AuthKit, the tenant `vault-mcp` and
  `gmail-mcp` use. A token must carry this server's URL as its audience, the
  owner's WorkOS user id and claude.ai's client id. A token minted for
  either other connector is refused (`TestVerify`). The server's OAuth code
  is `gmail-mcp/oauth.go`'s, copied; keep them in step.
- **What it can do.** Read the snapshot and create an empty file in
  `queue/fast` or `queue/disk`. It runs no command, takes no path, and its
  one input that names something, `get_disk`'s category, must be one of the
  snapshot's own keys. A refusal it sends is a fixed sentence, never a path
  or a system error. Failed sign-ins and TLS errors log one line a minute
  each, with a count of those held back. newsyslog caps the collectors'
  logs at 1 MB; the server's, which it keeps open, grows only by those
  lines and one per tool call.
- **What root trusts.** Nothing `_macdiag` or `worker` wrote. The job reads
  no request's name or contents: that something is in its folder is the
  request. It unlinks a file or symlink, which follows nothing, and has
  `_macdiag` remove a folder, so root never walks a tree another user built.
  `queue` itself is root's, so `_macdiag` can only add to the two folders
  in it. A CI slot's state file in worker's folders is opened without
  following a symlink and only if it is a regular file.
- **Why Funnel.** claude.ai calls a custom connector from Anthropic's
  servers, which are not on the tailnet, so a tailnet-only address cannot
  work. The node is its own, `mac-studio-diag`, tagged
  `tag:mac-studio-diag`, which the policy below grants nothing: it reaches
  no device on the tailnet, and Funnel publishes its port 443 and nothing
  else. It is a node inside the server's process (`tsnet`), not the mac
  studio's `tailscaled`, so the mac studio's own node is not on Funnel.
- **Why a user of its own.** The server faces the internet. As `worker`,
  any agent session could read its tailnet key or stop it; as `nobody`,
  Beszel's agent could. `_macdiag` (uid 471, hidden, no shell) owns the
  node's state, `/var/db/mac-diag-mcp`, and reads the snapshot through its
  group. `mac-diag login` clears that state before it joins, and the server
  checks that the node is named `mac-studio-diag` and tagged
  `tag:mac-studio-diag`: a node joined with a key for another tag, or as a
  person, logs out again, and the server refuses to start on one.
- **What the public repo holds.** The connector URL, whose tailnet name is
  already in `mac/builds/settings.nix`, and claude.ai's client id. The
  WorkOS domain and user id are in `/var/db/mac-diag/settings`, root's and
  readable by `_macdiag`, which `sudo mac-diag login` writes. The tailnet
  auth key is used once and never stored.

### Setting it up

All remote. In this order:

1. **Apply, once from a desktop session.** The first apply creates the
   `_macdiag` user, and nix-darwin creates a user only from a process that
   macOS lets change user records, such as one with Full Disk Access. While
   the laptop's Tailscale is connected, `ssh ms` is Tailscale SSH, whose
   sessions can't, so `ssh -t ms hl apply` stops at activation with *users
   cannot be created over SSH without Full Disk Access*. The new system is
   built and set as the current generation by then, but not activated.
   Instead:

   1. Open Screen Sharing to `vnc://mac-studio.tail3df177.ts.net`. If it
      asks, choose to log in as yourself, as kylejs, rather than to share
      worker's screen.
   2. In System Settings, Privacy & Security, Full Disk Access, turn it on
      for Terminal, in Applications, Utilities. If Terminal isn't in the
      list, add it with +. Then quit and reopen Terminal. Full Disk Access
      is per app, so use Terminal for step 3, not Ghostty.
   3. Run `hl apply` in that Terminal.
   4. Turn Terminal's Full Disk Access off again.
   5. Leave the desktop as [WindowServer's ports](#windowservers-ports)
      says, when worker is idle: **Log Out** may end worker's session, and
      closing the window leaves kylejs logged in, and the ports climb. Then
      run the check there: if worker isn't in front, [log worker
      in](#logging-worker-in).

   On 2026-11-28 the apply in Terminal without step 2 failed with
   *permission denied when trying to create user _macdiag*. Without Full
   Disk Access, nix-darwin resets the "administer your computer" permission
   for every app (`tccutil reset SystemPolicySysAdminFiles`), tries once
   more, then stops and asks you to allow it and apply again. No dialog
   showed in the Screen Sharing session. Later applies need this only when
   one creates a user, and run over SSH as usual. nix-darwin never deletes
   `_macdiag` (uid 471): it deletes only users above uid 501, so removing
   this module leaves the account behind for `sudo dscl . -delete
   /Users/_macdiag`. The server stays down until step 5 of this list (not of the one above); `hl status` shows
   it as stopped.

2. **Tailnet policy.** In the Tailscale admin console, Access controls, add
   the tag and Funnel for it, and the tests. Keep everything else:

   ```jsonc
   "tagOwners": {
     // keep the existing entries
     "tag:mac-studio-diag": ["autogroup:admin"]
   },
   "nodeAttrs": [
     // keep the existing Funnel entries for tag:vault-mcp and tag:gmail-mcp
     { "target": ["tag:mac-studio-diag"], "attr": ["funnel"] }
   ],
   "tests": [
     // keep the existing tests; the diagnostics node reaches nothing
     { "src": "tag:mac-studio-diag", "deny": ["tag:mac-studio:22", "tag:mac-studio:5900", "tag:builds:443", "<your login>:22", "<your login>:443"] }
   ]
   ```

   The `grants` need no change: `tag:mac-studio-diag` is in none.

3. **An auth key.** Settings, Keys, Generate auth key: tagged
   `tag:mac-studio-diag`, not reusable, not ephemeral, expiring in a day.

4. **WorkOS.** In Connect, Configuration, add
   `https://mac-studio-diag.tail3df177.ts.net/mcp` as another Resource
   Indicator. Leave the vault's as the default. Note the AuthKit domain and
   your `user_...` id, as for `gmail-mcp`.

5. **Log in on the mac studio.** This asks for the AuthKit domain, the user
   id and the auth key, writes the first two to
   `/var/db/mac-diag/settings`, joins the tailnet as `mac-studio-diag` and
   starts the server. Run it again to change the settings; Enter at the key
   keeps the node:

   ```sh
   ssh -t ms sudo mac-diag login
   ```

   If it says an old `mac-studio-diag` node holds the name, remove that node
   in the admin console and run it again with a new key: the certificate is
   for the name. If it says the node is not `tag:mac-studio-diag`, make the
   key for that tag.

6. **Connect it.** In claude.ai, Settings, Connectors, Add custom
   connector, with the URL from step 4. Sign in as the owner when WorkOS
   asks. The first check may fail with *Couldn't check the server*: on
   2026-11-28 the server's log showed a TLS handshake timeout, probably
   while it fetched Funnel's certificate. Continue, or try again, and it
   connects.

   Done on 2026-11-28: a new chat's `get_overview` and `get_disk` returned
   the mac studio's figures and the first disk scan, so the token's
   audience check and both collection jobs work.

7. **Protect `main`**, before the routine can push. On 2026-11-25 it had no
   branch protection. In GitHub, Settings, Rules, add a ruleset for the
   default branch that requires a pull request with one approving review,
   blocks force pushes and blocks deletion, with no one allowed to bypass it
   but the owner. Without it, "never pushes to `main`" is held by the
   agent's instructions alone, and the next `hl apply` deploys what lands
   there as root.

8. **Set up the routine:** a daily scheduled run with this connector and
   push access to this repo's branches only. Its prompt is to follow
   `mac/diag-mcp/ROUTINE.md` on `main`.

To read the snapshot on the mac studio, or ask for a run:

```sh
ssh -t ms sudo mac-diag show
```

```sh
ssh -t ms sudo mac-diag refresh disk
```

Logs: `hl logs daemon-mac-diag-collect`, `hl logs daemon-mac-diag-disk`
and `hl logs daemon-mac-diag-mcp`.

### Still to test

- Whether *Allow full disk access for remote users*, in Remote Login's
  settings, lets the first apply run over SSH instead. It applies to
  macOS's own sshd, which `ssh ms` reaches from the Trusted network with
  the laptop's Tailscale off, not to Tailscale SSH. To try it, turn it on,
  apply from there, and turn it off again: while on, it gives every LAN SSH
  session Full Disk Access.
- How long a disk scan takes. It runs in its own job, so host figures stay
  fresh meanwhile, but a refresh asked mid-scan waits for the scan's end.
  The first scan, on 2026-11-28, finished at 18:39 UTC, with simulator
  runtimes sized by `simctl`, but nobody timed it.
- That `_macdiag` can remove a folder in its queue through `sudo -n -u`, as
  root, with no sudoers rule: root's `sudo` to another user asks nothing,
  but this user is new.
- Which folders macOS's privacy protection keeps the scan out of, and so
  how short `data-volume` and `kylejs-home` read. If it is a lot, giving
  `mac-diag`'s Python Full Disk Access is the fix, by hand in System
  Settings.
- How well the ages track use: a DerivedData folder or worktree in use for
  a week should not read as `over_7d`.
- That a scheduled routine gets claude.ai's custom connectors, as cloud
  sessions do, and the routine's first run.

## Monitoring

The NAS's monitoring hub watches the mac studio as it watches the NAS: its
dashboard, alerts when the mac studio is off or its disk passes 90%, and an
email every Monday, `[homelab] mac studio weekly`, with what to watch or act
on and why. What it judges, and what it leaves to the heartbeats, is in
[`monitoring/README.md`](../monitoring/README.md#the-mac-studio).

[`mac/beszel`](../mac/beszel/default.nix) runs Beszel's agent as a launchd
daemon, `org.nixos.beszel-agent`, as `nobody`. The hub on the NAS connects to
it at `192.168.40.2:45876`, and it answers only the hub's key, which
`mac/keys/beszel-hub.pub` holds. Until that file holds a key, an apply warns
and installs nothing.

The agent is built from Beszel's source with two patches for its CPU
reading. macOS's all-core idle counter is 32-bit and, on 18 cores, wraps
about every 28 days; 0.21.0 then reported 0% CPU until the counter passed
its old value, which froze the chart from about 2026-12-14. The patches
total the per-core counters instead, and recover after one sample if a
total still runs backwards. [`mac/beszel/package.nix`](../mac/beszel/package.nix)
says which patch is upstream's and when each can go.

### Turning it on

Four steps, in this order, so the hub's Status alert does not fire while the
agent is not up yet.

1. **The hub's key.** On the NAS, in the checkout:

   ```sh
   grep '^MON_HUB_KEY=' monitoring/.env
   ```

   Put the part after `=` in `mac/keys/beszel-hub.pub` on its own line, and
   merge it. It is a public key.

2. **The gateway.** In UniFi, add a policy *NAS to Mac Studio monitoring*:
   from `192.168.3.2` to the *Mac Studio* zone, Allow TCP 45876, with
   replies, ahead of the zone's block. [The network](#the-network) and
   [`unifi.md`](unifi.md) record it.

3. **Apply on the mac studio:**

   ```sh
   ssh ms
   ```

   ```sh
   ~/homelab/mac/apply --pull
   ```

4. **Add it to the hub.** On the NAS, set `MON_MAC_STUDIO_HOST=192.168.40.2`
   in `monitoring/.env`, then:

   ```sh
   homelab deploy monitoring
   ```

   ```sh
   homelab setup monitoring
   ```

   Setup adds the `mac-studio` system and its two alerts, signed in by your
   Tailscale login, so it asks for no password. The hub's systems page shows
   it up within a minute.

To see the email before Monday, on the NAS, from the checkout:

```sh
cd monitoring
```

```sh
docker compose -p monitoring run --rm --no-deps weekly-report -dry-run -only mac-studio
```

The first two-hour sample lands two hours after the hub connects.

### When the hub cannot reach it

The hub's Status alert emails after 10 minutes. On the mac studio, as
`kylejs`:

```sh
sudo launchctl print system/org.nixos.beszel-agent
```

```sh
sudo tail -n 20 /var/log/beszel-agent.log
```

A listen error at boot is the LAN address not being up yet; launchd restarts
the agent 30 seconds later. If the agent runs, the hub's side is in
`homelab logs monitoring` on the NAS. A restored hub has a new key: repeat
step 1, replacing the old key line rather than adding a second, then apply.

## CI feed

The NAS dashboard's CI section reads its figures from here: the slots and
their phases, each scheduler entry's queue, the queue and the slots over
the last day and week, and the last week's jobs by where they ran. Why it
works this way, and what was turned down, is
[decision 0002](decisions/0002-ci-feed-pulled-over-the-lan.md).

**The NAS pulls, as the Beszel hub does.**
[`mac/ci-feed`](../mac/ci-feed/default.nix) runs `org.nixos.mac-ci-feed`
as `_cifeed` (uid 473, hidden, no shell), listening on
`192.168.40.2:45877` alone. Not `nobody`, as Beszel's agent runs: the
server's key is what the dashboard pins, so it is a user's of its own. It serves one
read-only endpoint, `GET /v1/ci` ([`api/ci-feed.yaml`](../api/ci-feed.yaml)),
over TLS 1.3, and only to a caller that proves the key in
`mac/keys/dashboard-ci.pub`. Until that file holds a key, an apply warns
and installs nothing. **That key check is the one control that keeps
others out:** the gateway lets only the NAS reach the port, but the NAS
also routes the tailnet to `192.168.40.2`, so a tailnet device arrives as
the NAS.

| File | Owner | What |
|---|---|---|
| `/var/db/mac-ci-feed/feed.json` | root, 644 | The figures. The diagnostics collector writes it beside each snapshot: numbers, entry and repository names, runner phase words |
| `/var/db/mac-ci-feed/key/server.key` | `_cifeed`, 600 | The server's own key, made on its first start. It never leaves the Studio |
| `/var/db/mac-ci-feed/key/server.pub` | `_cifeed`, 644 | Its public half, the line the dashboard pins |
| `/var/log/mac-ci-feed.log` | `_cifeed`:admin, 640 | Its log: each start, and callers turned away, at most a line a minute with a count of the rest. Not rotated, and kept small that way, as the diagnostics server's is |

The server decodes the file strictly into the schema's types and checks
every name against its pattern again before it answers, so a field the
schema does not hold never leaves the Studio.

### Turning the feed on

The dashboard's half is in
[`dashboard/README.md`](../dashboard/README.md), "CI figures". In order:

1. **The dashboard's key.** On the NAS, deploy the dashboard and make the key pair as
   `dashboard/README.md` says. Put its `ssh-ed25519` line in
   `mac/keys/dashboard-ci.pub` and merge it. It is a public key.

2. **The gateway.** In UniFi, add TCP 45877 to the policy from
   `192.168.3.2` to the *Mac Studio* zone that Beszel's port uses (*NAS to
   Mac Studio monitoring*, [Turning it on](#turning-it-on)), with replies,
   ahead of the zone's block. [The network](#the-network) and
   [`unifi.md`](unifi.md) record it with both ports.

3. **Apply, once from a desktop session.** Skip to the SSH apply below if
   `id _cifeed` already shows uid 473. The first apply after `mac/ci-feed` was
   merged creates `_cifeed`, with or without a key, which over SSH stops at
   activation with *users cannot be created over SSH without Full Disk
   Access*, as `_macdiag`'s did: apply from Terminal with Full Disk Access,
   as step 1 of the [Diagnostics connector](#diagnostics-connector)'s
   "Setting it up" says. nix-darwin never deletes `_cifeed` (uid 473)
   either. It worked when the apply ends without an error, and over `ssh
   ms`, `id _cifeed` shows uid 473 and `hl status` lists `mac-ci-feed` as
   running.

   Later applies run over SSH as usual:

   ```sh
   ssh ms
   ```

   ```sh
   ~/homelab/mac/apply --pull
   ```

4. **The server's key, for the dashboard to pin.** On the mac studio:

   ```sh
   cat /var/db/mac-ci-feed/key/server.pub
   ```

   That line goes in the dashboard's `.env`, as `dashboard/README.md`
   says, then deploy the dashboard.

### When the dashboard cannot reach it

`hl status` lists `mac-ci-feed` with the other root daemons. Its log:

```sh
sudo tail -n 20 /var/log/mac-ci-feed.log
```

A listen error at boot is the LAN address not being up yet; launchd
restarts it 30 seconds later. *the client's key is not allowed* means
`mac/keys/dashboard-ci.pub` and the dashboard's key are not a pair. A new
server key, after `/var/db/mac-ci-feed/key` is lost, is a new line to pin:
repeat step 4.

## The network

Decided 2026-11-12. Day one put the Studio on the Trusted VLAN, beside the
laptop and phone. It moved to its own before phase 2 runs CI jobs and agents
there. Both the VLAN and the firewall live in UniFi, not in this repo, so this
section is their record. It was read back from UniFi Network 10.6.109's
Integration API, apart from the NAS's two monitoring ports, added later.

| | |
|---|---|
| Network | *Mac Studio*, VLAN 5, `192.168.40.0/24`, mDNS forwarding off |
| Port | The Office Switch port the Studio is cabled to: native VLAN *Mac Studio*, tagged VLANs blocked |
| Address | Fixed IP `192.168.40.2`, Local DNS Record `mac-studio.lan`. Not `.local`, which macOS keeps for Bonjour. The name resolves only for devices that ask the UniFi gateway for DNS |
| Zone | *Mac Studio*, holding that network alone |

The zone's policies, ahead of UniFi's defaults, which block everything else
on the LAN:

| From | To | Allows |
|---|---|---|
| Trusted network | Studio | TCP 22 and 5900, and UDP 5900 to 5902 for High Performance Screen Sharing |
| The NAS, `192.168.3.2` | Studio | TCP 22, for the [FileVault](#filevault) unlock from away. TCP 45876 for [Beszel's hub](#monitoring) and TCP 45877 for the [CI feed](#ci-feed), in a policy of their own, *NAS to Mac Studio monitoring* |
| Studio | Gateway | DNS (TCP and UDP 53) and DHCP (UDP 68 to 67), then a block on everything else, ping included |
| Studio | Internet | Everything: UniFi's default |

The NAS's two monitoring ports were added after that read-back, by the
[Monitoring](#turning-it-on) and [CI feed](#turning-the-feed-on) runbooks,
so read them back before relying on them.

Replies come back on every Allow. UniFi refuses *allow return traffic* on a
policy to the gateway, but there the default *Gateway → Mac Studio: Allow
All* carries the replies. The Studio can start nothing towards the laptop,
the phone or the NAS.

The NAS moved the same day, into an *IoT* zone that holds the IoT network
alone. It was in the *Internal* zone with Trusted before. Trusted reaches it,
and it can start nothing towards Trusted. A Media network briefly shared the
zone. It had no Wi-Fi and no clients, so it was deleted.

**Two ways around the VLAN, both closed by hand:**

- **Wi-Fi.** A saved home network puts the Studio on that network's VLAN as
  well, beside the cable. Satti-private did, and gave it a Trusted address
  until it was forgotten. Wi-Fi stays on, with no home network saved.
- **The Apple Account's password sync** brings forgotten Wi-Fi passwords
  back, so it is off on the Studio (day one, step 1).

mDNS forwarding is off on the *Mac Studio* network, so Bonjour does not show
the Studio to Trusted. Connect Screen Sharing to the tailnet name,
`vnc://mac-studio.tail3df177.ts.net`, not to the Studio in Finder's sidebar.
The sidebar entry can also be a cached record of an address the Studio no
longer has. `vnc://mac-studio.lan` works only while the laptop's Tailscale is
disconnected: while it is connected, the NAS's route carries `192.168.40.2`,
and UniFi lets the NAS in on TCP 22 ([FileVault](#filevault)) and the two
monitoring ports only, not on 5900.

## Keeping it current

- `hl apply` (`mac/apply --pull`) pulls this checkout and the dotfiles
  checkout, then applies. After the pull, `mac/apply` runs again from the
  pulled copy, so a change to `mac/apply` itself takes effect in that run. A
  pull that can't fast-forward stops before anything is applied.
  `hl apply --no-pull` applies the checkouts as they stand, as `mac/apply`
  does on its own. `hl apply build` pulls, then builds without switching.
  `hl update` pulls both without applying. An apply that changes a CI
  runner slot waits for its job first ([Day to day](#day-to-day)).
- A dotfile change is a commit to kylejs-macOS-bootstrap, never to this repo.
  Guard a tool not every Mac has with `type -q` in fish.
- A flake only sees files git tracks. `mac/apply` warns when `mac/` has
  uncommitted changes, because a new file nobody staged is silently absent.
- Xcode moves when Cut's CI does: change `mac/xcode-version` in a PR, then run
  `~/homelab/mac/bootstrap` again on the Studio, which pulls, installs the
  new version and moves the link. Remove the old one with `xcodes uninstall <version>`.
  The CI image of Cut's profile, `ios`, takes the same version: rebuild it
  with `build-image` ([Day to day](#day-to-day)). Another image profile's
  Xcode is its own `xcode` in `mac/ci/settings.nix` and comes with its
  source image, not the host, so it doesn't move with this file.
  Then, once the new Xcode has opened once, delete the simulators no installed
  runtime supports, as worker in `worker-shell`: `xcrun simctl delete unavailable`.
  Keep runtime coverage for both iPhone 18 Pro and iPhone Duo. Check
  `supportedDeviceTypes` before removing an older runtime. Cut's
  `ios/scripts/test-modules.sh` picks the newest tvOS runtime, but for iOS
  the first available iPhone in `simctl`'s list, which can be on the older
  runtime: a run going then uses it. So delete them only while no Cut test
  run is going (`ssh -t ms pgrep -lu worker xcodebuild` prints nothing), and
  later runs take the newer runtime. List them, then delete each by its
  identifier, as kylejs:
  `ssh -t ms xcrun simctl runtime list`, then `ssh -t ms xcrun simctl
  runtime delete <identifier>`. Keep the tvOS runtime that matches the
  selected Xcode's tvOS SDK (`ssh -t ms xcrun --sdk appletvsimulator
  --show-sdk-version`), even when a newer one is installed: Cut's
  `ios/scripts/verify-app-build.sh` stops at the start without it, unless
  given `--skip-tvos` or `CUT_VERIFY_SKIP_TVOS=1`. CI is unaffected, since
  Cut's `tvos-runtime` action installs it in any CI VM that lacks it. On
  2026-11-28, with Xcode 27.1, iOS 27.0 (7.5 GB) was present; tvOS 27.0,
  the only tvOS runtime, stays. Whether the delete runs
  over SSH without an admin prompt has not been tried.
  The sweep leaves this to you, because the same command run at the wrong
  moment deletes the devices Cut's tests copy from. Then check, in
  worker-shell, that `xcrun mcp-server status --format json` still reads
  headless mode on: whether a new Xcode keeps it is unknown
  ([Xcode's tools](#xcodes-tools)).
- Monthly, with the Xcode chore, update the lock on a branch, so
  `check-mac.yml` evaluates it before the Studio applies it. On the Studio,
  in an `ssh -A` session for the push:

  ```sh
  cd ~/homelab && git switch -c flake-update
  nix flake update --flake ./mac && mac/apply build
  git commit -am "mac: update flake.lock" && git push -u origin flake-update
  ```

  `mac/apply build` here, not `hl apply build`: the new branch has no
  upstream yet, so `hl apply`'s pull would stop it. Open the PR on GitHub
  and merge it once CI is green. Then
  `git switch main && git branch -D flake-update && mac/apply --pull`, and
  update macOS by hand. Updating the lock on main and applying it skips CI,
  and the next `--pull` fails once main's lock moves.
- idb does not move with the flake update: `mac/idb/release.nix` pins a
  release by hand. To move it, take the version (the file's `tag` without
  its `v`) and the two sha256s from `idb-release.json` in Meta's
  `facebook/homebrew-fb` tap, convert each with
  `nix hash convert --hash-algo sha256 <hex>`, and apply it in a PR like the
  Xcode chore.
- simslim does not move with the flake update: `mac/simslim/release.nix` pins
  a release by version and the sha256 of its `macos-arm64` tarball. An open
  pull request upstream ports simslim from Go to Swift, so a release after
  that may need `mac/simslim/package.nix` changed too. The CI image holds
  the same release, so after the apply rebuild it with `build-image`
  ([Day to day](#day-to-day)). Watch issue #73, the slim simulator's extra
  memory on macOS 27.2 hosts.
- Periphery does not move with the flake update either. Cut moves it, by
  `PERIPHERY_VERSION` and `PERIPHERY_SHA256` in its
  `.github/workflows/ios-build.yaml`, and the heartbeat notes when Cut's
  main pins another release than the one on PATH. Since
  cut-watch/cut#1046, Cut's workflow keeps the image's `~/periphery` only
  when its version and its `.sha256` marker match the branch's pin, and
  otherwise replaces it with a warning. So while the image and a branch
  disagree, each of that branch's jobs downloads its own Periphery. A
  branch from before that change still fails on a mismatch: rebase it onto
  Cut's main. To move it:
  1. Merge Cut's change.
  2. Copy both values into `mac/periphery/release.nix` in a PR here, merge
     it, run `mac/apply --pull`, then `build-image` in `worker-shell`, which
     rebuilds Cut's `ios` profile, the one that bakes Periphery in.
- Tart, Softnet and idb's client and its Python dependencies also come from
  nixpkgs-unstable, so they move with the same flake update. A new Softnet
  changes the CI slots' plists, whose PATH names its store path, so the apply
  drains and restarts them; a new idb restarts nothing.
- Codex uses the checksum-pinned Apple Silicon release 0.180.0 until
  the monthly nixpkgs-unstable pin reaches that version or newer.
  At that point the flake switches back to nixpkgs automatically.
  The interim pin uses the full `codex-package` archive. The standalone CLI can accept chats
  but lacks `bin/codex-code-mode-host` for tool calls. After an upgrade,
  ask a new remote chat to run `pwd` and check for a command result.
  Restarting the server cannot supply a missing executable.
  In both cases
  `check-mac.yml` tests the new version against `mac/codex`'s settings on a
  macOS runner. The apply that brings it restarts the server, so a chat in
  the middle of a turn loses that turn. If the heartbeat then says it is not
  connected, look for changed log lines in `hl logs codex-rc` before blaming
  the sign-in.
- Claude Code moves with the same flake update. It comes from
  nixpkgs-unstable, because 26.05's is too old for Remote Control. The
  apply that brings a new version rewrites worker's server
  plists, which restarts the servers. Their environments and sessions come
  back, but a running session's clean worktree or session folder may not,
  and a session in the middle of a turn loses that turn (see [Claude Remote
  Control](#claude-remote-control)). It does not wait for
  them: unlike the CI slots, they have no drain.
  Their plists change only with Claude Code's store path (a new version,
  or a rebuild of the `procps` or ripgrep it wraps), a server's flags or
  capacity, the git settings in `mac/claude/default.nix`, or the
  environment in `homelab.worker.environment` (`DOCKER_HOST` from
  `mac/colima`, `NIX_SSL_CERT_FILE`, which follows nix-darwin's, and the
  `MISE_*` settings, whose global config is a store path).
  `mac/claude/default.nix` overrides the package's `procps` to keep its Nix
  `top` off sessions' PATH (see "Slim simulators"). If a new version stops
  taking `procps`, the eval fails; drop the override only once the wrapper
  no longer puts `top` on PATH.
- [`check-mac.yml`](ci.md) evaluates the config on every change to `mac/`, so a
  typo fails in CI rather than on the Mac. It cannot build the config: that
  needs a Mac.
