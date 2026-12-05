# iOS CI for Cut on the Mac Studio: phase 2 of the setup plan.
#
# Each job runs in a fresh Tart VM that is deleted afterwards. worker runs two
# runner slots, the most macOS VMs Apple's licence allows at once, each a
# launchd agent that loops: clone the image, boot it on Softnet, take one job
# as a just-in-time runner in cut-watch's `cut-mac` runner group, delete the
# VM (./runner). A heartbeat pings Healthchecks.io's "Mac CI" check, which
# Cut's workflows read to send iOS jobs here or to GitHub's runners
# (./heartbeat).
#
# The VMs run as worker, in worker's login session: Apple's Virtualization
# framework does not run in a launchd daemon. After a restart they start once
# worker logs in (docs/mac-studio.md, "Logging worker in"); until then the
# heartbeat is silent and Cut's jobs go to GitHub.
#
# Beside each job's macOS VM, the slot boots a Linux VM from the
# `cut-services` image, which serves Docker for Cut's backend services
# (Postgres, Redis, S3), and deletes it with the job. macOS guests can't run
# a Linux VM themselves: Apple's Virtualization framework has no nested
# virtualization for them. The CI VM reaches the Linux VM through forwarders
# on the host's bridge address, the one private address Softnet lets it
# reach, and sees Docker and the services on its own localhost (./runner).
#
# An apply that changes a slot's plist drains the slot before restarting it,
# so the restart kills no job (./drain). `mac/apply --no-wait` skips that.
#
# What this does NOT do, and why (docs/mac-studio.md, "iOS CI", has the steps):
# - Make the GitHub App, its key, or the runner group. They are GitHub
#   settings, made once by hand. The key is a file in worker's home.
# - Build the VM image. `build-image`, run by hand in worker-shell, pulls about
#   60 GB; an apply should not. The same goes for the Linux image,
#   `build-services-image`.
# - Hold the heartbeat's ping URL. It is a secret, kept in worker's home.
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

  ci = {
    org = "cut-watch";
    group = "cut-mac";
    # Cut's workflows run iOS jobs on { group: cut-mac, labels: cut-mac }.
    label = "cut-mac";
    image = "cut-ci";
    slots = 2;
    # Per VM. Two of them fit the memory budget in the decision record: 16 GB
    # for CI out of 64.
    cpu = 6;
    memoryMB = 8 * 1024;
    # Below this the runners stop taking jobs and the heartbeat fails, which
    # sends Cut's jobs to GitHub. A job writes about 20 GB to its clone.
    # mac/cli/homelab's status_host() copies it.
    minFreeGB = 50;
    # Longer than any of Cut's iOS workflow timeouts (40 minutes for a deploy).
    maxJobSeconds = 2 * 60 * 60;
    # How long a runner waits for a job before the slot checks it with GitHub
    # and, if it has none, starts again with a fresh VM. Catches a slot whose
    # VM hung or lost its network while it waited.
    maxIdleSeconds = 2 * 60 * 60;
  };

  # The Linux VM each slot boots beside its job's macOS VM, for Docker. Two of
  # them add 4 GB to the CI VMs' 16 while jobs run; Cut's Postgres, Redis and
  # RustFS use well under 1 GB. Apple's two-VM limit counts macOS VMs only.
  services = {
    image = "cut-services";
    # Cirrus Labs' Ubuntu image, which runs Tart's guest agent.
    source = "ghcr.io/cirruslabs/ubuntu:latest";
    cpu = 2;
    memoryMB = 2 * 1024;
    # Docker's API, then the ports backend/docker-compose.yaml in Cut
    # publishes: Postgres, Redis, the S3 API. The job sees each on its own
    # localhost at the same number. On the host's bridge address, slot N's
    # copy of port P listens on N * 10000 + P, so each must be under 10000.
    ports = [ 2375 5432 6379 9000 ];
    # Where build-services-image reads the images to preload: main's copy,
    # from worker's clone of Cut (mac/claude).
    composeFile = "backend/docker-compose.yaml";
    repo = "${home}/code/mac-studio-cut";
  };

  # The versions Cut's .github/actions/ios-setup and workflows use, baked into
  # the image so jobs skip those downloads. A job still works when XcodeGen's
  # or the Apollo CLI's drift: ios-setup then downloads its own. So does
  # Periphery's once Cut's ios-build.yaml checks the .sha256 marker
  # image-setup writes (cut-watch/cut#1046); before that change a branch
  # fails on a mismatch. docs/mac-studio.md, "Keeping it current", has the
  # order for moving it.
  xcodeVersion = lib.fileContents ../xcode-version;
  xcodegenVersion = "2.44.1";
  apolloCliVersion = "2.5.0";
  # Shared with the host's copy (mac/periphery), and copied from Cut's
  # ios-build.yaml.
  periphery = import ../periphery/release.nix;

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

  ciEnv = {
    PATH = path;
    CI_ORG = ci.org;
    CI_GROUP = ci.group;
    CI_LABEL = ci.label;
    CI_IMAGE = ci.image;
    CI_SLOTS = toString ci.slots;
    CI_CPU = toString ci.cpu;
    CI_MEMORY_MB = toString ci.memoryMB;
    CI_MIN_FREE_GB = toString ci.minFreeGB;
    CI_MAX_JOB_SECONDS = toString ci.maxJobSeconds;
    CI_MAX_IDLE_SECONDS = toString ci.maxIdleSeconds;
    CI_SERVICES_IMAGE = services.image;
    CI_SERVICES_CPU = toString services.cpu;
    CI_SERVICES_MEMORY_MB = toString services.memoryMB;
    CI_SERVICES_PORTS = lib.concatMapStringsSep " " toString services.ports;
  };

  runnerAgent = slot: {
    Label = "dev.kylejs.ci-runner-${toString slot}";
    ProgramArguments = [ "${./runner}" (toString slot) ];
    EnvironmentVariables = ciEnv;
    StandardOutPath = logFile "runner-${toString slot}";
    StandardErrorPath = logFile "runner-${toString slot}";
    RunAtLoad = true;
    # One job per run: launchd starts the next as soon as it exits.
    KeepAlive = true;
    ThrottleInterval = 10;
    # Stopping a slot stops its VM; give it time to delete the VM and the
    # runner registration.
    ExitTimeOut = 60;
    ProcessType = "Interactive";
    LimitLoadToSessionType = "Aqua";
  };

  heartbeatAgent = {
    Label = "dev.kylejs.ci-heartbeat";
    ProgramArguments = [ "${./heartbeat}" ];
    EnvironmentVariables = ciEnv;
    StandardOutPath = logFile "heartbeat";
    StandardErrorPath = logFile "heartbeat";
    RunAtLoad = true;
    # mac/cli/homelab counts a heartbeat older than 3 of these as stopped.
    StartInterval = 300;
    LimitLoadToSessionType = "Aqua";
  };

  # The activation script runs it as worker, through sudo, which resets the
  # environment, so it carries its own.
  drain = pkgs.writeShellScriptBin "ci-drain" ''
    export PATH=${lib.escapeShellArg path}
    export CI_STATE=${lib.escapeShellArg "${home}/Library/Caches/ci"}
    export CI_IMAGE=${lib.escapeShellArg ci.image}
    export TART_HOME=${lib.escapeShellArg "${home}/.tart"}
    exec ${./drain} "$@"
  '';

  buildImage = pkgs.writeShellScriptBin "build-image" ''
    export CI_IMAGE=${lib.escapeShellArg ci.image}
    export CI_CPU=${toString ci.cpu}
    export CI_MEMORY_MB=${toString ci.memoryMB}
    export XCODE_VERSION=${lib.escapeShellArg xcodeVersion}
    export XCODEGEN_VERSION=${lib.escapeShellArg xcodegenVersion}
    export APOLLO_CLI_VERSION=${lib.escapeShellArg apolloCliVersion}
    export PERIPHERY_VERSION=${lib.escapeShellArg periphery.version}
    export PERIPHERY_SHA256=${lib.escapeShellArg periphery.sha256}
    export CI_IMAGE_SETUP=${./image-setup}
    export CI_SLOTS=${toString ci.slots}
    export CI_DRAIN=${drain}/bin/ci-drain
    exec ${./build-image} "$@"
  '';

  buildServicesImage = pkgs.writeShellScriptBin "build-services-image" ''
    export PATH=${lib.escapeShellArg path}
    export CI_SERVICES_IMAGE=${lib.escapeShellArg services.image}
    export CI_SERVICES_SOURCE=${lib.escapeShellArg services.source}
    export CI_SERVICES_CPU=${toString services.cpu}
    export CI_SERVICES_MEMORY_MB=${toString services.memoryMB}
    export CI_SERVICES_REPO=${lib.escapeShellArg services.repo}
    export CI_SERVICES_COMPOSE_FILE=${lib.escapeShellArg services.composeFile}
    export CI_SERVICES_SETUP=${./services-image-setup}
    exec ${./build-services-image} "$@"
  '';
in
{
  homelab.worker.agents = (map runnerAgent (lib.range 1 ci.slots)) ++ [ heartbeatAgent ];

  homelab.worker.drain = {
    commands = lib.listToAttrs (map (slot:
      lib.nameValuePair (runnerAgent slot).Label "${drain}/bin/ci-drain"
    ) (lib.range 1 ci.slots));
    # How long an apply waits for a slot's job before leaving the slot on its
    # old config: a 40-minute deploy that started just before the apply, plus
    # its VM's boot and cache copies.
    minutes = 45;
  };

  assertions = [{
    assertion = lib.all (p: p > 0 && p < 10000) services.ports;
    message = "mac/ci: each of services.ports must be under 10000, so slot N's copy fits at N * 10000 + port";
  }];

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
}
