# The key holder (./key-holder): the one thing on the mac studio that holds
# the CI GitHub App's key, and answers worker's requests for it: runner
# configs and deletes, and the scheduler's reads (mac/ci/DESIGN.md section
# 1, decisions D1 B, HOMELAB-D8 and HOMELAB-D9; docs/mac-studio.md, "The
# key holder").
#
# Why a user of its own: that App has repository Administration: write,
# owner-level control of every repository it is installed on, and worker's
# sessions run other people's code and could read anything worker can. So
# the key is _cikeys's, in a folder only _cikeys can enter, and worker can
# only run ./key-holder as _cikeys, through one sudo rule naming its store
# path, with the arguments it checks. _cikeys has no login shell and no
# home; nothing runs as it but that.
#
# Why sudo, not a launchd daemon listening on a socket: the runner already
# runs the key holder as a command (CI_KEY_HOLDER), each request is one
# short process with a fixed grammar, sudo's rule can keep none of the
# caller's environment (below), sudo has the mac studio's precedent
# (Softnet's rule in ./default.nix), and a socket server would be a second
# program to write, bound and test for the same short requests.
#
# What this sets:
# - the _cikeys user and group, hidden, uid and gid 472;
# - /var/db/ci-key-holder, _cikeys's, mode 700, made on each apply. Root
#   makes the folder only and never follows a path inside it; the key
#   holder makes its token cache, tokens/, inside it;
# - ./key-holder in the store, with the allowlist's store path and the
#   folder written in, and `ci-key-holder`, worker's command, on PATH,
#   which moves to / and runs it through sudo, so it prints nothing of its
#   own from a folder _cikeys can't read;
# - the sudo rule: worker may run that store path as _cikeys, nothing else,
#   keeping none of worker's environment.
#
# What it does NOT do: make the App or put its key in the folder. Both are
# by hand, once (docs/mac-studio.md, "The key holder"). Until the key is
# there, every request that is not refused fails, "no key", and changes
# nothing. The slots register through it (HOMELAB-31) and the scheduler
# asks it for every read from its first pass (HOMELAB-30), so until then
# no runner registers, the scheduler polls nothing and the heartbeat
# sends Cut's jobs to GitHub's runners.
#
# The allowlist is ./repositories.nix's keyHolderFile, from
# ./settings.nix: every entry, organisation scope included (DESIGN.md
# section 1, Orca HOMELAB-D9: the key holder answers every entry's reads).
# Everything above is set whenever the config has an entry
# (homelab.ci.keyHolder.enable's default), which on the mac studio is
# always, since ./repositories.nix requires Cut's: so the first apply
# after this lands creates _cikeys and its folder, and over SSH that
# apply stops at activation as mac/diag-mcp's did. It must come from a
# desktop session (docs/mac-studio.md, "The key holder"). Setting
# homelab.ci.keyHolder.enable = false leaves it all out; an assertion
# refuses that while the config has an entry, since every entry's runner
# registers through it (HOMELAB-31) and the scheduler reads GitHub and
# deletes runners through it (HOMELAB-30). CI_KEY_HOLDER is in every
# slot's environment and the scheduler's (./default.nix). ./test-config
# evaluates the mac studio's config and finds all of it.
{ config, lib, pkgs, ... }:

let
  q = lib.escapeShellArg;
  # ./settings.nix, through ./default.nix's internal option, as the slots
  # read it, so ./test-config's other entries reach the allowlist too.
  checked = import ./repositories.nix { inherit lib; } config.homelab.ci.settings;

  worker = "worker";
  user = "_cikeys";
  # Unused on macOS (which takes system accounts below 500), beside
  # mac/diag-mcp's 471, and checked before the apply creates it, in
  # preActivation below.
  id = 472;
  keyDir = "/var/db/ci-key-holder";

  keyHolder = pkgs.runCommand "ci-key-holder" { } ''
    install -Dm755 ${./key-holder} $out/bin/key-holder
    substituteInPlace $out/bin/key-holder \
      --replace-fail '"@jq@"' '"${pkgs.jq}/bin/jq"' \
      --replace-fail '"@openssl@"' '"${pkgs.openssl}/bin/openssl"' \
      --replace-fail '"@keyDir@"' ${q ''"${keyDir}"''} \
      --replace-fail '"@allowlist@"' '"${checked.keyHolderFile}"'
    if grep -n '"@[a-zA-Z]*@"' $out/bin/key-holder; then
      echo "mac/ci: a placeholder in key-holder is left unfilled" >&2
      exit 1
    fi
  '';
  program = "${keyHolder}/bin/key-holder";

  # worker's command. sudo -n fails rather than asking for a password.
  # It moves to / first: sudo starts the key holder in the caller's folder,
  # and from one _cikeys can't read (worker's home) the key holder's bash
  # prints two getcwd lines, shell-init and chdir, before its own `cd /`
  # (HOMELAB-74). If that cd fails it stops, asking nothing.
  # ./test-key-holder runs these lines from a folder that is gone.
  request = pkgs.writeShellScriptBin "ci-key-holder" ''
    cd / || exit 1
    exec /usr/bin/sudo -n -u ${user} -- ${program} "$@"
  '';
in
{
  options.homelab.ci.keyHolder.enable = lib.mkOption {
    type = lib.types.bool;
    default = checked.keyHolder.repositories != [ ];
    description = "Whether to install the CI key holder, its user, folder, sudo rule and command. On by default whenever the config has an entry, which the mac studio's always has (Cut's); false leaves them out, and is refused while the config has an entry, since every slot registers and the scheduler reads GitHub through it.";
  };

  config = lib.mkMerge [ {
    assertions = [ {
      assertion = config.homelab.ci.keyHolder.enable || checked.entries == [ ];
      message = "mac/ci: homelab.ci.keyHolder.enable = false, but the config has an entry, and every entry's runner registers through the key holder, and the scheduler reads GitHub through it (DESIGN.md sections 1 and 7, Orca HOMELAB-D9)";
    } ];
  } (lib.mkIf config.homelab.ci.keyHolder.enable {
    environment.systemPackages = [ request ];

    users.knownUsers = [ user ];
    users.knownGroups = [ user ];
    users.users.${user} = {
      uid = id;
      gid = id;
      description = "mac studio CI key holder";
      home = "/var/empty";
      createHome = false;
      shell = "/usr/bin/false";
      isHidden = true;
    };
    users.groups.${user} = {
      gid = id;
      description = "mac studio CI key holder";
    };

    # As mac/diag-mcp's: nix-darwin skips a known user whose name has another
    # uid, but not a uid another name already has, so this stops the apply
    # before anything changes.
    system.activationScripts.preActivation.text = ''
      for kind in Users Groups; do
        if [ "$kind" = Users ]; then key=UniqueID; else key=PrimaryGroupID; fi
        owner="$(dscl . -search "/$kind" "$key" ${toString id} 2>/dev/null | awk 'NR==1 {print $1}')"
        if [ -n "$owner" ] && [ "$owner" != ${q user} ]; then
          echo "error: mac/ci: ${toString id} is $owner's $key, not ${user}'s; pick another id for the key holder" >&2
          exit 1
        fi
      done
    '';

    # After the users exist. The folder only: what is in it is _cikeys's, and
    # root never reads, moves or follows anything there.
    system.activationScripts.users.text = lib.mkAfter ''
      install -d -m 700 -o ${user} -g ${user} ${keyDir}
    '';

    # The one rule: worker runs this store path as _cikeys, with no password.
    # sudo passes the runner's TERM on. Its Defaults, for this command only:
    # env_reset and !env_keep keep none of the caller's variables, where
    # macOS's stock sudoers keeps HOME, LANG, LC_* and TZ for every
    # command, and !setenv refuses a variable on sudo's command line.
    # ./key-holder starts from its own environment anyway (its header):
    # this narrows what reaches bash before its first line. On sudo 1.9.15
    # on Linux, with a global env_keep of HOME, these gave the command the
    # target's HOME, not the caller's; macOS's sudo is unchecked.
    # !use_pty keeps the answer off a terminal when someone runs it by hand.
    security.sudo.extraConfig = ''
      Defaults!${program} !use_pty, env_reset, !env_keep, !setenv
      ${worker} ALL = (${user}) NOPASSWD: ${program}
    '';
  }) ];
}
