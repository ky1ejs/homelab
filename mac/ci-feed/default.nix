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
# - it runs as _cifeed, a hidden user of its own, reads one file and runs
#   no command.
#
# Why a user of its own and not `nobody`, as mac/beszel's agent runs: the
# server's key is what the dashboard pins, so whoever can read it, or stop
# the server and take its port, can answer the dashboard as the Studio.
# Sharing `nobody` would hand both to Beszel's agent and to anything else
# that runs as nobody. _cifeed owns that key and nothing else.
#
# What it serves comes from mac/diag-mcp's collector, which writes
# feedDir/feed.json beside each snapshot: numbers, entry and repository
# names and runner phase words, which the server checks against the
# schema again before it answers.
{ config, lib, pkgs, ... }:

let
  q = lib.escapeShellArg;
  settings = import ./settings.nix;
  server = pkgs.callPackage ./package.nix { };

  user = "_cifeed";
  # Unused on macOS (which takes system accounts below 500), after
  # mac/diag-mcp's 471 and mac/ci's 472, and checked before the apply
  # creates it, in preActivation below.
  id = 473;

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
      UserName = user;
      GroupName = user;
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

  users.knownUsers = [ user ];
  users.knownGroups = [ user ];
  users.users.${user} = {
    uid = id;
    gid = id;
    description = "mac studio CI feed";
    home = "/var/empty";
    createHome = false;
    shell = "/usr/bin/false";
    isHidden = true;
  };
  users.groups.${user} = {
    gid = id;
    description = "mac studio CI feed";
  };

  # nix-darwin skips a known user whose name has another uid, but not a uid
  # another name already has: sysadminctl would fail halfway through the
  # apply. This stops it first, before anything changes.
  system.activationScripts.preActivation.text = ''
    for kind in Users Groups; do
      if [ "$kind" = Users ]; then key=UniqueID; else key=PrimaryGroupID; fi
      owner="$(dscl . -search "/$kind" "$key" ${toString id} 2>/dev/null | awk 'NR==1 {print $1}')"
      if [ -n "$owner" ] && [ "$owner" != ${q user} ]; then
        echo "error: mac/ci-feed: ${toString id} is $owner's $key, not ${user}'s; pick another id" >&2
        exit 1
      fi
    done
  '';

  # After the user exists and before launchd loads the daemon. The feed's
  # folder is root's, so only the collector writes in it; the key's is
  # _cifeed's, readable by anyone for server.pub, with server.key 600 in it.
  # The folders are made whether or not the key is here, so the
  # collector's feed is ready when it is.
  system.activationScripts.users.text = lib.mkAfter ''
    # The CI feed (mac/ci-feed): its folders and log.
    install -d -m 755 -o root -g wheel ${settings.feedDir}
    install -d -m 755 -o ${user} -g ${user} ${settings.keyDir}
    touch ${logFile}
    chown ${user}:admin ${logFile}
    chmod 640 ${logFile}
  '';
}
