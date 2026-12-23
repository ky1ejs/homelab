# The mac studio's CI feed: the CI figures the NAS dashboard shows (the
# slots, each entry's queue, the last day and week, the week's jobs), over
# one read-only endpoint (api/ci-feed.yaml), docs/decisions/0002.
#
# The NAS pulls; the mac studio starts nothing, as with mac/beszel. The
# dashboard connects to 192.168.40.2:45877 over TLS and the server answers
# only the dashboard's key, mac/keys/dashboard-ci.pub. That key check is
# what keeps others out. The rest narrows who can try:
# - it listens on the LAN address alone, so the mac studio's own tailnet
#   address and Tart's bridge get no listener;
# - the gateway lets only the NAS reach that port (docs/mac-studio.md, "CI
#   feed"). The NAS also routes the tailnet to 192.168.40.2, so a tailnet
#   device arrives as the NAS and reaches the port too, and gets nothing
#   without the key;
# - the CI VMs are kept off the LAN by Softnet;
# - it runs as `nobody`, reads one file and runs no command.
#
# What it serves comes from mac/diag-mcp's collector, which writes
# feedDir/feed.json beside each snapshot: numbers, entry and repository
# names and runner phase words, which the server checks against the
# schema again before it answers.
{ config, lib, pkgs, ... }:

let
  settings = import ./settings.nix;
  server = pkgs.callPackage ./package.nix { };

  keyFile = ../keys/dashboard-ci.pub;
  keyLines = builtins.filter
    (l: l != "" && !(lib.hasPrefix "#" l))
    (map lib.trim (lib.splitString "\n" (builtins.readFile keyFile)));

  logFile = "/var/log/mac-ci-feed.log";
in
{
  assertions = [{
    assertion = lib.all (l: builtins.match "ssh-ed25519 [A-Za-z0-9+/]+=*( .*)?" l != null) keyLines;
    message = "mac/keys/dashboard-ci.pub must hold only the dashboard's ssh-ed25519 key and comment lines.";
  }];

  warnings = lib.optional (keyLines == [ ]) ''
    mac/keys/dashboard-ci.pub has no key, so the CI feed's server is not
    installed and the NAS dashboard shows no CI figures. Put the line
    `homelab-dash -ci-feed-keygen` prints in it (docs/mac-studio.md, "CI
    feed").
  '';

  launchd.daemons = lib.mkIf (keyLines != [ ]) {
    mac-ci-feed.serviceConfig = {
      ProgramArguments = [
        "${server}/bin/mac-ci-feed"
        "-listen" "${settings.lanAddress}:${toString settings.port}"
        "-client-keys" "${keyFile}"
        "-feed" "${settings.feedDir}/feed.json"
        "-key-dir" settings.keyDir
      ];
      UserName = "nobody";
      GroupName = "nobody";
      RunAtLoad = true;
      # Restarted when it exits, including when the LAN address is not up yet
      # at boot and the listen fails.
      KeepAlive = true;
      ThrottleInterval = 30;
      Nice = 10;
      StandardOutPath = logFile;
      StandardErrorPath = logFile;
    };
  };

  # Before launchd loads the daemon. The feed's folder is root's, so only
  # the collector writes in it; the key's is nobody's, readable by anyone
  # for server.pub, with server.key 600 in it. The folder is made whether or
  # not the key is here, so the collector's feed is ready when it is.
  system.activationScripts.preActivation.text = ''
    # The CI feed (mac/ci-feed): its folders and log.
    install -d -m 755 -o root -g wheel ${settings.feedDir}
    install -d -m 755 -o nobody -g nobody ${settings.keyDir}
    touch ${logFile}
    chown nobody:admin ${logFile}
    chmod 640 ${logFile}
  '';
}
