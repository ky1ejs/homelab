# Slim simulators on the mac studio, with simslim
# (https://github.com/MobAI-App/simslim).
#
# A stock iOS 27 simulator runs about 290 processes. On the mac studio
# (macOS 27.2.1, Xcode 27.1) one took 12.97 GB of memory by phys_footprint;
# slimmed, 75 processes and 2.34 GB (measured 2026-11-20). simslim writes
# launchd disable overrides into the simulator's own store, so it changes
# nothing on the host. Upstream issue #73: on macOS 27.2 hosts a slim
# simulator still takes about 2.5 GB, against 620 MB on macOS 27.0, with no
# fix yet.
#
# What this sets, on every apply once worker exists:
# - `simslim` on PATH;
# - a launchd agent in worker's session running `simslim watch`, which slims
#   every simulator worker has (iOS, tvOS, watchOS and visionOS): a
#   shut-down one before it boots, and each one again as it boots, Xcode's
#   parallel-testing clones included;
# - `sim-full` (./sim-full), which turns the services back on in one
#   simulator until it shuts down.
#
# A slim simulator has no push registration or StoreKit (category store),
# Sign in with Apple or iCloud (icloud), universal links (web), Spotlight
# (search), widgets, Siri, HealthKit or DeviceCheck, among others; `simslim
# profiles` lists every category. Contacts and Photos stay on
# (`except` in ./settings.nix): Cut's friend finder reads Contacts and its
# image picker uses Photos. mac/claude/worker-CLAUDE.md tells sessions when
# to run sim-full.
#
# On the Mac itself only worker runs the agent: kylejs's simulators, in Xcode
# on the screen, stay stock. The CI VMs of a profile with the "simslim" tool
# run one of their own, from the same ./release.nix and ./settings.nix, which
# mac/ci/image-setup puts in their image.
{ lib, pkgs, ... }:

let
  user = "worker";
  home = "/Users/${user}";

  release = import ./release.nix;
  simslim = pkgs.callPackage ./package.nix { inherit release; };

  # The categories the agent leaves on and how often it scans, which the CI
  # VMs' agent shares.
  inherit (import ./settings.nix) except intervalSeconds;

  # sim-full reads the agent's events from here, and gives the agent two
  # scans plus a margin to start a pass on a simulator that just booted.
  eventsFile = "${home}/Library/Logs/simslim-watch.jsonl";
  freshWaitSeconds = 2 * intervalSeconds + 4;

  simFull = pkgs.runCommand "sim-full" { } ''
    install -Dm755 ${./sim-full} $out/bin/sim-full
    substituteInPlace $out/bin/sim-full \
      --replace-fail '@simslim@' '${simslim}/bin/simslim' \
      --replace-fail '@jq@' '${pkgs.jq}/bin/jq' \
      --replace-fail '@fresh_wait_seconds@' '${toString freshWaitSeconds}'
  '';

  # xcrun, for simctl.
  path = lib.concatStringsSep ":" [
    "/run/current-system/sw/bin"
    "/usr/bin"
    "/bin"
    "/usr/sbin"
    "/sbin"
  ];
in
{
  environment.systemPackages = [ simslim simFull ];

  homelab.worker.agents = [{
    Label = "dev.kylejs.simslim-watch";
    ProgramArguments = [
      "${simslim}/bin/simslim"
      "watch"
      # One JSON object per event on stdout: slimming, slimmed, failed,
      # stopped, slimmed_before_boot. A few per boot, so the file grows
      # slowly; nothing rotates it. With --json, stderr gets errors only.
      "--json"
      "--except" (lib.concatStringsSep "," except)
      "--interval" "${toString intervalSeconds}s"
    ];
    EnvironmentVariables = { PATH = path; HOME = home; };
    StandardOutPath = eventsFile;
    StandardErrorPath = "${home}/Library/Logs/simslim-watch.log";
    RunAtLoad = true;
    KeepAlive = true;
    ThrottleInterval = 30;
    # CoreSimulator runs in worker's login session.
    LimitLoadToSessionType = "Aqua";
  }];
}
