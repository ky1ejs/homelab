# Codex Remote Control on the Mac Studio: OpenAI's Codex, driven from the
# ChatGPT app on a phone, beside Claude's Remote Control (mac/claude).
#
# Like Claude's servers it runs headless as `worker`, in worker's own login
# session, from launchd, at the version mac/flake.lock pins. No desktop app
# is installed (docs/decisions/0003-codex-remote-control-from-the-cli.md).
#
# What this sets, on every apply once worker exists:
# - `codex` on PATH, for the one-time sign-in and pairing in worker-shell;
# - the server, one launchd agent for every chat. It dials out to OpenAI's
#   relay, and listens only on a socket file in worker's home. The
#   agent goes through homelab.worker.agents, so mac/claude's activation
#   script installs and restarts it;
# - /etc/codex: the settings (./config.toml), what no chat can change
#   (./requirements.toml: the sandbox, and the reviewer's policy) and the
#   command rules (./homelab.rules). Codex reads them for every user, so
#   they are for worker's Codex whatever it writes in ~/.codex;
# - ~/.codex/AGENTS.md, the guidance every chat reads: ./chat-AGENTS.md, then
#   the shared mac/claude/worker-CLAUDE.md.
#
# A chat with no project gets a folder of its own. requirements.toml asks for
# ~/code/codex/DATE/NAME, because Colima's VM mounts only ~/code and macOS
# guards ~/Documents with a prompt nobody is there to answer. The first chat
# from a phone, before that, got ~/Documents/Codex/DATE/NAME, and no document
# of OpenAI's says that phones follow the setting, so the scripts below know
# both. A link from one to the other would not do: Codex 0.167.1 starts no
# chat on macOS in a folder reached through a link.
#
# Elsewhere, extended rather than copied: mac/claude/heartbeat checks the
# server under the Remote Control check, mac/claude/sweep-sessions clears old
# chats' folders, and mac/claude/session-cleanup works in them.
#
# What this does NOT do (docs/mac-studio.md, "Codex Remote Control"):
# - Sign in to ChatGPT or pair a phone. Both are by hand, once, and both are
#   kept in worker's ~/.codex. The sign-in is a file there, auth.json, which
#   the sandbox cannot read.
# - Limit how many chats run at once. Codex has no setting for it; the
#   heartbeat's memory and swap checks cover the load.
{ config, lib, pkgs, nixpkgs-unstable, ... }:

let
  user = "worker";
  home = "/Users/${user}";

  # The pin mac/claude takes claude-code from, as 26.05's codex is older
  # than its `remote-control` commands. The monthly flake update moves it.
  codex = nixpkgs-unstable.legacyPackages.${pkgs.stdenv.hostPlatform.system}.codex;

  # A folder holding the file itself: Codex skips a rules file that is a
  # link, without a word, and /etc's entries are links to the store.
  rules = pkgs.runCommand "codex-rules" { } ''
    install -Dm644 ${./homelab.rules} $out/homelab.rules
  '';

  guidance = pkgs.writeText "codex-AGENTS.md"
    (builtins.readFile ./chat-AGENTS.md + builtins.readFile ../claude/worker-CLAUDE.md);

  # `hl logs codex-rc` finds it by the label.
  log = "${home}/Library/Logs/codex-rc.log";

  # The sandbox may write $TMPDIR, so Codex gets one of its own: in worker's
  # usual one a chat could read app-store's live token, or change what
  # another session is about to sign. mac/claude/sweep-sessions clears it.
  tmpDir = "${home}/Library/Caches/codex-tmp";

  serverAgent = {
    Label = "dev.kylejs.codex-rc";
    # In the foreground, for launchd, and on Codex's default control socket, a
    # file in ~/.codex that only worker can open, so that `codex
    # remote-control pair` in worker-shell reaches this server. `codex
    # remote-control start` would leave a daemon that updates itself, and
    # `codex remote-control --no-daemon` uses a socket `pair` cannot find.
    ProgramArguments = [ "${codex}/bin/codex" "app-server" "--remote-control" "--listen" "unix://" ];
    # The folder of a chat that names none, which its sandbox may read and
    # write whole. So not ~, which would open worker's secrets to it, nor
    # one where another chat could leave it an AGENTS.md.
    WorkingDirectory = "${pkgs.emptyDirectory}";
    # What Claude's sessions get: worker's git config, PATH, Docker's socket,
    # the CA bundle and mise's limits. Codex passes it on to each command.
    EnvironmentVariables = config.homelab.worker.sessionEnvironment // {
      # Errors, and the state of the connection to OpenAI's relay, which the
      # heartbeat reads. At this level its lines hold no token and nothing
      # of a chat.
      RUST_LOG = "error,codex_app_server_transport::transport::remote_control=info";
      NO_COLOR = "1";
      TMPDIR = tmpDir;
      # Where zsh, worker's shell, writes each here-document: not in $TMPDIR
      # by itself but in /tmp, which the sandbox may not write.
      TMPPREFIX = "${tmpDir}/zsh";
    };
    StandardOutPath = log;
    StandardErrorPath = log;
    RunAtLoad = true;
    # As for Claude's servers: again whenever it exits, no more than once
    # every 30 seconds. It exits at once while another Codex server holds
    # its socket, such as one left running in worker-shell.
    KeepAlive = true;
    ThrottleInterval = 30;
    ProcessType = "Interactive";
    LimitLoadToSessionType = "Aqua";
  };
in
{
  environment.systemPackages = [ codex ];

  homelab.worker.agents = [ serverAgent ];

  environment.etc = {
    "codex/config.toml".source = ./config.toml;
    "codex/requirements.toml".source = ./requirements.toml;
    "codex/rules".source = rules;
  };

  # mkBefore: in place before mac/claude's script starts the server.
  system.activationScripts.postActivation.text = lib.mkBefore ''
    # worker's Codex guidance, and its chats' folder (mac/codex).
    if id -u ${user} >/dev/null 2>&1; then
      sudo --user=${user} -- mkdir -p ${home}/.codex ${home}/code/codex
      sudo --user=${user} -- mkdir -p -m 700 ${tmpDir}
      if ! cmp -s ${guidance} ${home}/.codex/AGENTS.md; then
        echo "installing ${home}/.codex/AGENTS.md for ${user}" >&2
        sudo --user=${user} -- install -m 644 ${guidance} ${home}/.codex/AGENTS.md
      fi
    fi
  '';
}
