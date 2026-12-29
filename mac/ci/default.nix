# iOS CI for Cut on the Mac Studio: phase 2 of the setup plan.
#
# The repositories the slots serve are a set, `repositories` in
# ./settings.nix, in the shape mac/ci/DESIGN.md section 8 gives: each entry
# names its repository, App, scope, runner group, label, image profile,
# priority, slot cap, caches and services. ./repositories.nix checks it with
# assertions (no more than 2 slots, no repository or label twice, known
# profiles, service ports under 10000, never ky1ejs/homelab or
# kylejs-macOS-bootstrap, and the rest) and writes it to a JSON file in the
# Nix store, which the agents name in CI_REPOSITORIES. The entries are Cut's
# and Pillar's.
#
# A third agent runs the scheduler (./scheduler, DESIGN.md section 7), which
# polls each entry's queue and hands each slot the entry it serves next;
# each slot waits in phase `idle`, with no VM, for that (./runner). It is
# the only way a slot gets a job: there is no switch (DESIGN.md section 11
# records why, and that rolling back is reverting the change). The
# scheduler writes scheduler.health after each pass, and the heartbeat
# takes the Mac CI check down when it is missing, old, says Cut's queue has
# not been read for 10 minutes, or says Cut has wanted a runner for 10
# minutes while a slot sat idle, so Cut's jobs go to GitHub's runners
# whenever the Studio cannot serve them. ./test-config compares the agents
# with testdata/agents.json and tests each assertion. docs/mac-studio.md,
# "Before the first apply" and "Rolling back", has the steps around it.
#
# Each job runs in a fresh Tart VM that is deleted afterwards. worker runs two
# runner slots, the most macOS VMs Apple's licence allows at once, each a
# launchd agent that loops: clone the image, boot it on Softnet, take one job
# as a just-in-time runner for the entry assigned, Cut's in cut-watch's
# `cut-mac` runner group, which the key holder registers and removes
# (./key-holder.nix), delete the VM (./runner). A heartbeat pings
# Healthchecks.io's "Mac CI" check, which Cut's workflows read to send iOS
# jobs here or to GitHub's runners (./heartbeat).
#
# The VMs run as worker, in worker's login session: Apple's Virtualization
# framework does not run in a launchd daemon. After a restart they start once
# worker logs in (docs/mac-studio.md, "Logging worker in"); until then the
# heartbeat is silent and Cut's jobs go to GitHub.
#
# Beside each job's macOS VM, the slot boots a Linux VM from the entry's
# `<entry>-services` image, Cut's `cut-services`, which serves Docker for Cut's backend services
# (Postgres, Redis, S3), and deletes it with the job. macOS guests can't run
# a Linux VM themselves: Apple's Virtualization framework has no nested
# virtualization for them. The CI VM reaches the Linux VM through forwarders
# on the host's bridge address, the one private address Softnet lets it
# reach, and sees Docker and the services on its own localhost (./runner).
#
# An apply that changes a slot's plist drains the slot before restarting it,
# so the restart kills no job (./drain). `mac/apply --no-wait` skips that.
#
# What this does NOT do, and why (docs/mac-studio.md, "Shared CI", has the steps):
# - Make the GitHub App, ci-der, its key, or the runner group. They are
#   GitHub settings, made once by hand. The key is never in worker's home:
#   ./key-holder.nix gives it a user and folder of its own, and the key
#   goes in by hand (docs/mac-studio.md, "The key holder"). The slots
#   register and the scheduler reads GitHub only through it, so until that
#   key is there no runner registers, the scheduler polls nothing and the
#   heartbeat sends Cut's jobs to GitHub's runners.
# - Build the VM images. `build-image [<profile>]`, run by hand in
#   worker-shell, pulls about 60 GB; an apply should not. The same goes for
#   the Linux image, `build-services-image [<repository>]`.
# - Hold the heartbeat's two ping URLs, Mac CI's and the scheduler check's.
#   They are secrets, kept in worker's home.
{ config, lib, pkgs, nixpkgs-unstable, ... }:

let
  user = "worker";
  home = "/Users/${user}";

  # From nixpkgs-unstable: 26.05's Softnet is 0.7.1, which predates its
  # default of letting a VM reach only globally routable addresses, so a job
  # could reach the LAN and the tailnet. Tart comes from the same set, to
  # match. Both are source-available (FSL), which nixpkgs counts as unfree.
  unstable = import nixpkgs-unstable {
    inherit (pkgs.stdenv.hostPlatform) system;
    config.allowUnfreePredicate = p: builtins.elem (lib.getName p) [ "tart" "softnet" ];
  };
  inherit (unstable) tart softnet;

  # ./settings.nix, through an internal option only so ./test-config can
  # evaluate the agents with another entry. The settings live in that file.
  ci = config.homelab.ci.settings;
  checked = import ./repositories.nix { inherit lib; } ci;
  # Cut's entry, by name, never another's: ci-drain's check of a runner
  # from before draining and build-image's default profile read its image.
  # A slot reads its entry from its assignment, and the heartbeat Cut's from
  # CI_REPOSITORIES. The `or`s and toStrings keep a malformed entry from
  # stopping the evaluation before its assertion can say what is wrong.
  cut = checked.cut;
  image = (ci.profiles.${toString cut.profile} or { image = ""; }).image;

  # The Linux VM each slot boots beside its job's macOS VM, for Docker. Two of
  # them add 4 GB to the CI VMs' 16 while jobs run; Cut's Postgres, Redis and
  # RustFS use well under 1 GB. Apple's two-VM limit counts macOS VMs only.
  # Its image, <entry>-services, ports and Compose file are the entry's.
  services = {
    # Cirrus Labs' Ubuntu image, which runs Tart's guest agent.
    source = "ghcr.io/cirruslabs/ubuntu:latest";
    cpu = 2;
    memoryMB = 2 * 1024;
  };
  # Where build-services-image finds an entry's clone, ~/code/<repo>: for
  # Cut, worker's clone from mac/claude.
  code = "${home}/code";

  # The versions Cut's .github/actions/ios-setup and workflows use, baked into
  # an image whose profile lists the tool (./settings.nix, `tools`), so jobs
  # skip those downloads. Xcode's is each profile's own `xcode`. A job still works when XcodeGen's
  # or the Apollo CLI's drift: ios-setup then downloads its own. So does
  # Periphery's once Cut's ios-build.yaml checks the .sha256 marker
  # image-setup writes (cut-watch/cut#1046); before that change a branch
  # fails on a mismatch. docs/mac-studio.md, "Keeping it current", has the
  # order for moving it.
  xcodegenVersion = "2.44.1";
  apolloCliVersion = "2.5.0";
  # Shared with the host's copy (mac/periphery), and copied from Cut's
  # ios-build.yaml.
  periphery = import ../periphery/release.nix;
  # The host's simslim release and what its watch agent leaves on
  # (mac/simslim), so CI's simulators are slimmed as the sessions' are.
  simslim = import ../simslim/release.nix // import ../simslim/settings.nix;

  # Softnet's store path comes first so Tart runs that file, the one the
  # sudo rule below names. Found through /run/current-system/sw/bin it is a
  # symlink, and sudo does not match a symlink to the file it points at.
  path = lib.concatStringsSep ":" [
    "${softnet}/bin"
    "/run/current-system/sw/bin"
    "/usr/bin"
    "/bin"
    "/usr/sbin"
    "/sbin"
  ];

  logFile = name: "${home}/Library/Logs/ci-${name}.log";

  # worker's command for the key holder (./key-holder.nix), which the
  # scheduler asks for every read and deletion, and every slot for its
  # runner's registration and removal.
  keyHolderCommand = "/run/current-system/sw/bin/ci-key-holder";

  # What every slot shares. No entry's own values: each slot waits in
  # phase `idle` for the scheduler's assignment and reads the entry it names
  # from CI_REPOSITORIES (./runner, DESIGN.md section 7), so no one entry
  # decides what a slot can start with.
  slotEnv = {
    PATH = path;
    CI_CPU = toString ci.cpu;
    CI_MEMORY_MB = toString ci.memoryMB;
    CI_MIN_FREE_GB = toString ci.minFreeGB;
    # For every entry that sets no maxJobSeconds of its own.
    CI_MAX_JOB_SECONDS = toString ci.maxJobSeconds;
    CI_MAX_IDLE_SECONDS = toString ci.maxIdleSeconds;
    CI_SERVICES_CPU = toString services.cpu;
    CI_SERVICES_MEMORY_MB = toString services.memoryMB;
    # Every entry (./repositories.nix).
    CI_REPOSITORIES = "${checked.file}";
    # worker's command for the key holder (./key-holder.nix), which
    # registers and removes every entry's runners at the entry's scope: the
    # slots hold no App key and read nothing in ~/.config/ci.
    CI_KEY_HOLDER = keyHolderCommand;
  };

  runnerAgent = slot: {
    Label = "dev.kylejs.ci-runner-${toString slot}";
    ProgramArguments = [ "${./runner}" (toString slot) ];
    EnvironmentVariables = slotEnv;
    StandardOutPath = logFile "runner-${toString slot}";
    StandardErrorPath = logFile "runner-${toString slot}";
    RunAtLoad = true;
    # One job per run: launchd starts the next as soon as it exits.
    KeepAlive = true;
    ThrottleInterval = 10;
    # Stopping a slot stops its VM; give it time to delete the VM and the
    # runner registration. ./runner's remove_runner adds up the cleanup it
    # must fit, at either scope, the key holder's exit-path limit included.
    ExitTimeOut = 60;
    ProcessType = "Interactive";
    LimitLoadToSessionType = "Aqua";
  };

  heartbeatAgent = {
    Label = "dev.kylejs.ci-heartbeat";
    ProgramArguments = [ "${./heartbeat}" ];
    # Cut's image and App, and every other entry's, come from
    # CI_REPOSITORIES; the scheduler's health from its file in CI_STATE.
    EnvironmentVariables = {
      PATH = path;
      CI_SLOTS = toString ci.slots;
      CI_MIN_FREE_GB = toString ci.minFreeGB;
      CI_REPOSITORIES = "${checked.file}";
      CI_STATE = "${home}/Library/Caches/ci";
      TART_HOME = "${home}/.tart";
    };
    StandardOutPath = logFile "heartbeat";
    StandardErrorPath = logFile "heartbeat";
    RunAtLoad = true;
    # mac/cli/homelab counts a heartbeat older than 3 of these as stopped.
    StartInterval = 300;
    LimitLoadToSessionType = "Aqua";
  };

  # The scheduler (./scheduler, DESIGN.md section 7), built from the same
  # package.nix CI builds on Linux.
  scheduler = pkgs.callPackage ./scheduler/package.nix { };

  # One agent in worker's session. It reads the slots' JSON file, the one
  # ./repositories.nix writes from ./settings.nix, and asks the key holder,
  # through CI_KEY_HOLDER, for every read of GitHub and every runner
  # deletion (DESIGN.md sections 1 and 7): it holds no App key and no
  # token, and reads nothing in ~/.config/ci. It boots no VM and registers
  # no runner. It has no drain
  # command: an apply that restarts it kills no job, since a start keeps
  # every assignment a runner has taken and withdraws only untaken ones.
  # Kept alive whatever its exit: while it is down no slot gets a job, and
  # its health file ages until the heartbeat takes the check down.
  schedulerAgent = {
    Label = "dev.kylejs.ci-scheduler";
    ProgramArguments = [ "${scheduler}/bin/ci-scheduler" ];
    EnvironmentVariables = {
      PATH = path;
      CI_REPOSITORIES = "${checked.file}";
      CI_STATE = "${home}/Library/Caches/ci";
      CI_KEY_HOLDER = keyHolderCommand;
      TART_HOME = "${home}/.tart";
    };
    StandardOutPath = logFile "scheduler";
    StandardErrorPath = logFile "scheduler";
    RunAtLoad = true;
    KeepAlive = true;
    ThrottleInterval = 30;
    LimitLoadToSessionType = "Aqua";
  };

  # The activation script runs it as worker, through sudo, which resets the
  # environment, so it carries its own.
  drain = pkgs.writeShellScriptBin "ci-drain" ''
    export PATH=${lib.escapeShellArg path}
    export CI_STATE=${lib.escapeShellArg "${home}/Library/Caches/ci"}
    export CI_IMAGE=${lib.escapeShellArg image}
    export TART_HOME=${lib.escapeShellArg "${home}/.tart"}
    exec ${./drain} "$@"
  '';

  # The builders read their own file, CI_BUILD_CONFIG, not the slots'
  # CI_REPOSITORIES: it holds every profile's Xcode, source and tools, so a
  # change to one changes only these wrappers, never a slot's plist, and
  # the apply restarts no slot (./repositories.nix). jq, which both read it
  # with, is on worker's PATH from the host's packages.
  buildImage = pkgs.writeShellScriptBin "build-image" ''
    export CI_BUILD_CONFIG=${lib.escapeShellArg "${checked.buildFile}"}
    export CI_DEFAULT_PROFILE=${lib.escapeShellArg (toString cut.profile)}
    export CI_IMAGE=${lib.escapeShellArg image}
    export CI_STATE=${lib.escapeShellArg "${home}/Library/Caches/ci"}
    export CI_CPU=${toString ci.cpu}
    export CI_MEMORY_MB=${toString ci.memoryMB}
    export XCODEGEN_VERSION=${lib.escapeShellArg xcodegenVersion}
    export APOLLO_CLI_VERSION=${lib.escapeShellArg apolloCliVersion}
    export PERIPHERY_VERSION=${lib.escapeShellArg periphery.version}
    export PERIPHERY_SHA256=${lib.escapeShellArg periphery.sha256}
    export SIMSLIM_VERSION=${lib.escapeShellArg simslim.version}
    export SIMSLIM_SHA256=${lib.escapeShellArg simslim.sha256}
    export SIMSLIM_EXCEPT=${lib.escapeShellArg (lib.concatStringsSep "," simslim.except)}
    export SIMSLIM_INTERVAL_SECONDS=${toString simslim.intervalSeconds}
    export CI_IMAGE_SETUP=${./image-setup}
    export CI_SLOTS=${toString ci.slots}
    export CI_DRAIN=${drain}/bin/ci-drain
    exec ${./build-image} "$@"
  '';

  buildServicesImage = pkgs.writeShellScriptBin "build-services-image" ''
    export PATH=${lib.escapeShellArg path}
    export CI_BUILD_CONFIG=${lib.escapeShellArg "${checked.buildFile}"}
    export CI_CODE=${lib.escapeShellArg code}
    export CI_SERVICES_SOURCE=${lib.escapeShellArg services.source}
    export CI_SERVICES_CPU=${toString services.cpu}
    export CI_SERVICES_MEMORY_MB=${toString services.memoryMB}
    export CI_SERVICES_SETUP=${./services-image-setup}
    exec ${./build-services-image} "$@"
  '';
in
{
  # The repository-scope App's key, held by its own user (D1 B).
  imports = [ ./key-holder.nix ];

  options.homelab.ci.settings = lib.mkOption {
    type = lib.types.attrsOf lib.types.anything;
    default = import ./settings.nix;
    internal = true;
    description = "mac/ci/settings.nix. Edit that file; ./test-config alone sets this, to evaluate the agents with another entry.";
  };

  config = {
    homelab.worker.agents = (map runnerAgent (lib.range 1 ci.slots)) ++ [ heartbeatAgent schedulerAgent ];

    homelab.worker.drain = {
      commands = lib.listToAttrs (map (slot:
        lib.nameValuePair (runnerAgent slot).Label "${drain}/bin/ci-drain"
      ) (lib.range 1 ci.slots));
      # How long an apply waits for a slot's job before leaving the slot on its
      # old config: a 40-minute deploy that started just before the apply, plus
      # its VM's boot and cache copies.
      minutes = 45;
    };

    # ./repositories.nix's checks of ./settings.nix (DESIGN.md section 8).
    inherit (checked) assertions;

    # socat runs the runner's forwarders between a job's two VMs.
    environment.systemPackages = [ tart softnet buildImage buildServicesImage drain pkgs.socat ];

    # Softnet needs root to make its vmnet interface, then drops to worker. Tart
    # checks for it with `sudo --non-interactive softnet --help`, and Softnet
    # re-runs itself under sudo. The Nix store cannot hold the setuid bit Tart
    # would otherwise set, so worker may run this one binary as root, with no
    # password and no other environment than the two variables it passes on.
    # The rule names the store path, which the runner's PATH puts first.
    security.sudo.extraConfig = ''
      Defaults!${softnet}/bin/softnet env_keep += "SENTRY_DSN CIRRUS_SENTRY_TAGS"
      ${user} ALL = (root) NOPASSWD: ${softnet}/bin/softnet
    '';
  };
}
