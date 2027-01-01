# Claude Remote Control on the Mac Studio: phase 3 of the setup plan.
#
# Everything here runs as `worker`, a standard user with no admin rights, in
# worker's own login session. After a restart, the FileVault unlock stops at
# the login window: these servers start once worker logs in, with Screen
# Sharing (docs/mac-studio.md, "Logging worker in").
#
# What this sets, on every apply once worker exists:
# - a `claude remote-control` server for each repo in `repos` below (Cut, the
#   one with an iOS app), each a launchd agent in worker's
#   ~/Library/LaunchAgents. A session started from the app gets its own git
#   worktree. Each server also keeps one standing session in its own folder,
#   which keeps its environment, and the app's star on it, across restarts
#   (serverAgent);
# - `sync`, every 5 minutes: clones each listed repo if it is missing and
#   fetches it, with its pull requests' heads, so new worktrees branch from
#   a recent main and the sweep knows merged work (./sync-repos);
# - the "any repo" server in ~/code/any, for every other repo: each session
#   starts in an empty folder of its own and clones what it needs
#   (./any-session, ./any-AGENTS.md);
# - `sweep`, every hour: a session folder either server kept goes once idle
#   if it holds nothing a remote does not (after an hour for a subagent's
#   worktree, 4 days for any other); else, with nothing in it changed for 2
#   hours, it loses its DerivedData, and after 14 days its unsaved work is
#   saved to ~/code/salvage and it is deleted. A commit on a pull request's
#   head counts as on a remote, so squash-merged worktrees go in 4 days.
#   Simulators test runs left behind go too, Periphery's cache and the
#   project folders in Xcode's DerivedData are each kept under 20 GB, Colima's
#   VM loses old build cache and untagged images, and servers left running in
#   kept folders are stopped once no session has worked there for 4 days, or
#   listed for the heartbeat until then (./sweep-sessions);
# - settings for every session the servers start (sessionSettings): a
#   SessionEnd hook and a permission rule for ./session-cleanup, which stops
#   the processes and simulators a session started and nothing else, and
#   auto mode context for a Mac that many sessions share, and a SessionStart
#   hook that puts the tool versions a repo pins on PATH, with mise;
# - Xcode's own MCP tools in every session, from ./xcode-plugin (xcodePlugin
#   below), once the Mac's owner turns on Xcode's headless mode;
# - the heartbeat, every 5 minutes; `relogin`, for a lapsed sign-in; and
#   `worker-shell`, a shell in worker's session for the one-time setup;
# - xcbeautify and xcodegen on PATH, for Cut's ios/scripts, ffmpeg and
#   ffprobe, for reading screen recordings, and mise, for the tool versions a
#   repo pins;
# - git config for the servers and worker-shell (Git LFS, and the author
#   name and email), through git's GIT_CONFIG_* environment variables rather
#   than a dotfile (gitEnv below).
# - three of Apple's agents disabled in worker's session, after each
#   relaunched in a loop, and in kylejs's the one likeliest to fill
#   WindowServer's ports (disabledAppleAgents and adminDisabledAppleAgents
#   below, docs/mac-studio.md, "Relaunch loops").
#
# No Bash sandbox: it blocks CoreSimulator, which Cut's builds and tests need.
# worker being a standard user, with no SSH keys and no distribution signing
# keys on the host, is the boundary. worker does hold an App Store Connect API
# key, for mac/app-store; sessions reach it only through `app-store`, and
# autoMode below tells the classifier so. Its login keychain holds Apple
# Development identities too, for the iPhone cabled to the Studio
# (mac/iphone): Cut's, installed once by hand from fastlane match. Such an
# identity signs only development builds, which install only on the
# account's registered devices.
#
# What this does NOT do, and why (docs/mac-studio.md has the steps):
# - Create worker. FileVault takes only a user created with an admin password,
#   and nix-darwin's own user creation cannot do that.
# - Sign in to claude.ai, trust each folder, or accept Remote Control's
#   one-time prompt. Each is an interactive prompt, answered once by hand.
# - Hold GitHub tokens. They are one-time, by hand: files in worker's home that ./github-token hands to git and gh: one for
#   cut-watch, and optionally a read-only one for all ky1ejs repos and a
#   read-write one for picked ones (docs/mac-studio.md says why no more).
# - Hold the heartbeat's ping URLs, one for Remote Control and one for the
#   host. They are secrets, kept in worker's home.
# - Turn on Xcode's headless mode for xcodePlugin. It takes sudo, once.
#
# nix-darwin's launchd.user.agents install only for system.primaryUser
# (kylejs), so the activation script below installs worker's own.
{ config, options, lib, pkgs, nixpkgs-unstable, ... }:

let
  user = "worker";
  home = "/Users/${user}";
  code = "${home}/code";

  # From nixpkgs-unstable: 26.05's claude-code is older than the 2.1.317
  # floor in the decision record. It is unfree, so only it is allowed.
  # mac/flake.lock pins it; the monthly flake update moves it.
  unstable = import nixpkgs-unstable {
    inherit (pkgs.stdenv.hostPlatform) system;
    config.allowUnfreePredicate = p: lib.getName p == "claude-code";
  };
  # nixpkgs' wrapper puts its procps first on every session's PATH. On
  # macOS that procps holds a top built from Apple's source but not setuid
  # root, so it cannot sample other processes and rejects `-stats mem`;
  # `simslim measure` and `simslim top` failed on it (2026-11-22). Drop top
  # and keep the rest, so sessions get /usr/bin/top. The wrapper adds procps
  # for node-tree-kill's pgrep, which darwin's procps does not hold anyway:
  # it is /usr/bin/pgrep.
  claudeCode = unstable.claude-code.override {
    procps = unstable.buildEnv {
      name = "procps-without-top";
      paths = with unstable.unixtools; [ ps sysctl watch ];
    };
  };
  claude = "${claudeCode}/bin/claude";

  # Xcode's own MCP tools, as a plugin that every session the servers start
  # loads: serverAgent points CLAUDE_CODE_PLUGIN_DIRS at it. The plugin runs
  # `xcrun mcpbridge`, which talks to Xcode's headless mode (XcodeService),
  # off until the Mac's owner turns it on (docs/mac-studio.md, "Xcode's
  # tools"). A plugin, because nothing else adds a stdio MCP server to one
  # user's sessions from a file Claude Code only reads: settings declare no
  # stdio servers, Claude Code writes ~/.claude.json for itself,
  # managed-mcp.json is for every user on the Mac and shuts out the servers a
  # repo's .mcp.json declares, and remote-control passes no --mcp-config or
  # --plugin-dir on to its sessions.
  xcodePlugin = ./xcode-plugin;

  # worker's GitHub tokens, one per owner (./github-token): git's credential
  # helper, and the Studio's `gh`. It is the only gh on PATH because login
  # shells, and the shells Claude's sessions start, rebuild PATH, so a link
  # first in a launchd PATH alone is lost. With no token files, as for
  # kylejs, it runs the plain gh.
  githubToken = pkgs.runCommand "github-token" { } ''
    install -Dm755 ${./github-token} $out/bin/github-token
    substituteInPlace $out/bin/github-token \
      --replace-fail '@realGh@' '${pkgs.gh}/bin/gh'
    ln -s github-token $out/bin/gh
  '';

  # git config for git run by the servers, their sessions and worker-shell.
  # worker has no dotfiles, and Nix's git reads its system config from its
  # store path, not /etc/gitconfig, so these go in git's GIT_CONFIG_COUNT,
  # GIT_CONFIG_KEY_n and GIT_CONFIG_VALUE_n variables. They add to
  # ~/.gitconfig, which keeps the github-token credential helper, and the
  # config stays here rather than in a file in worker's home.
  gitConfig = {
    # Git LFS's filter. Without it worktrees check out LFS pointer files, and
    # Cut's asset catalog fails with "AppIcon did not have any applicable
    # content". git-lfs is installed (mac/hosts/mac-studio.nix), but
    # `git lfs install` would write ~/.gitconfig.
    "filter.lfs.process" = "git-lfs filter-process";
    "filter.lfs.smudge" = "git-lfs smudge -- %f";
    "filter.lfs.clean" = "git-lfs clean -- %f";
    "filter.lfs.required" = "true";
    # The author and committer of the sessions' commits: Kyle, with the email
    # his own commits use, so GitHub links them to his account. Without these
    # git takes worker's full name and worker@<hostname>, which GitHub shows
    # as "worker" with no account. The agent's Co-Authored-By trailer still
    # marks its commits.
    "user.name" = "Kyle Satti";
    "user.email" = "k@kylejs.dev";
  };
  gitEnv = {
    GIT_CONFIG_COUNT = toString (lib.length (lib.attrNames gitConfig));
  } // lib.listToAttrs (lib.concatLists (lib.imap0 (i: kv: [
    (lib.nameValuePair "GIT_CONFIG_KEY_${toString i}" kv.name)
    (lib.nameValuePair "GIT_CONFIG_VALUE_${toString i}" kv.value)
  ]) (lib.attrsToList gitConfig)));

  # For the servers, their sessions, worker-shell, the heartbeat, sync and
  # sweep: NIX_SSL_CERT_FILE from this module (config below), and DOCKER_HOST
  # from mac/colima.
  workerEnv = config.homelab.worker.environment;

  # What the servers give every session's commands. mac/codex gives its own
  # the same.
  sessionEnv = gitEnv // workerEnv // { PATH = path; };

  # Apple's launchd agents that the activation script below disables in
  # worker's session (docs/mac-studio.md, "Relaunch loops"): the offer to send
  # crash reports to Apple, hearing devices' accessibility settings, and
  # Bluetooth accessories' iCloud pairing. worker uses none of them.
  # ./heartbeat reports one that is not disabled, and holds the same list; it
  # watches every job's relaunches, these or not.
  disabledAppleAgents = [ "com.apple.DiagnosticsReporter" "com.apple.accessibility.heard" "com.apple.BTServer.cloudpairing" ];

  # The same for the admin's own session, and only the one
  # likeliest to fill WindowServer's ports: it loops in whichever session is in the background,
  # kylejs's included. The cost is iCloud pairing and switching of AirPods and
  # the like while logged in to the Studio as kylejs.
  admin = config.system.primaryUser;
  adminDisabledAppleAgents = [ "com.apple.BTServer.cloudpairing" ];

  # launchd agents start with a bare PATH.
  path = lib.concatStringsSep ":" [
    "/run/current-system/sw/bin"
    "/usr/bin"
    "/bin"
    "/usr/sbin"
    "/sbin"
  ];

  # A server of its own for each repo here, cloned to ~/code/<name> and
  # fetched every 5 minutes (syncAgent). Claude Code 2.1.322 serves one folder
  # per server, and a session started in the repo's own folder loads all of
  # its project settings: hooks, permission rules, plugins and MCP servers.
  # Every other repo goes through the "any repo" server (anyServer). List a
  # repo here when its sessions need those settings or it is used often.
  #
  # Capacity is the most sessions a server holds at once, idle ones included
  # until they are archived. It counts the server's running session
  # processes, the standing session's (serverAgent) among them once it runs:
  # always after a restart, which brings it back, but not on a new
  # environment until someone opens it. So the app gets one fewer, or the
  # full number until the standing session first runs. An idle session costs
  # little, about 0.25 GB (8 Claude processes held 2 GB on 2027-01-01); a
  # build with a simulator is about 6 to 10 GB, and the heartbeat reports swap
  # over 8 GB. Capacity limits sessions, not load: nothing limits how many
  # build at once.
  # mac/diag-mcp/diskscan.py's WORKTREE_REPOS copies these names, and its
  # tests fail when the two differ.
  repos = {
    cut = { repo = "cut-watch/cut"; capacity = 11; };
  };

  # The "any repo" server: ~/code/any is not a git repo, so its sessions get
  # their folders from ./any-session through the WorktreeCreate and
  # WorktreeRemove hooks in ~/code/any/.claude/settings.json. Its capacity was
  # 6 until 2027-01-01, when idle sessions alone filled it.
  anyServer = { dir = "${code}/any"; capacity = 17; };

  logFile = name: "${home}/Library/Logs/claude-rc-${name}.log";

  # kylejs's starship config, linked from kylejs-macOS-bootstrap by its
  # link.sh (docs/mac-studio.md, day one).
  kylejsStarship = "${config.users.users.${config.system.primaryUser}.home}/.config/starship.toml";

  # name: the label and log name. title: the standing session's title.
  #
  # The Claude app lists the environment by the repo's name, from its
  # origin remote, or by the folder's name without one (cut, any), not by
  # title. It keeps the same environment across restarts only
  # because the server starts a standing session in its own folder: Claude
  # Code 2.1.322 records the environment for the next start, and keeps it
  # and its sessions when it stops, only with --create-session-in-dir (the
  # default). With --no-create-session-in-dir, each stop archived every
  # session and deleted the environment, and each start made a new one, which
  # dropped it from the app's starred list. The record lasts about four
  # hours after a stop, so a longer outage still makes a new environment.
  #
  # The standing session works in the folder itself: the main checkout, or
  # ~/code/any. ./worker-CLAUDE.md and ./any-AGENTS.md tell it to change
  # nothing there. Sessions started from the app get a worktree or a session
  # folder as before. A restart brings the standing session back, not a new
  # one, so it keeps the title it was first created with.
  serverAgent = { name, title, dir, capacity }: {
    Label = "dev.kylejs.claude-rc.${name}";
    ProgramArguments = [
      claude
      "remote-control"
      "--name"
      title
      "--spawn"
      "worktree"
      "--capacity"
      (toString capacity)
      "--permission-mode"
      "auto"
      "--settings"
      "${sessionSettings}"
    ];
    WorkingDirectory = dir;
    EnvironmentVariables = sessionEnv // {
      CLAUDE_CODE_PLUGIN_DIRS = "${xcodePlugin}";
    };
    StandardOutPath = logFile name;
    StandardErrorPath = logFile name;
    RunAtLoad = true;
    # Restart it whenever it exits, no more than once every 30 seconds. An
    # untrusted folder or a lapsed sign-in makes it exit at once; the
    # heartbeat reads that from the log.
    KeepAlive = true;
    ThrottleInterval = 30;
    ProcessType = "Interactive";
    LimitLoadToSessionType = "Aqua";
  };

  heartbeatAgent = {
    Label = "dev.kylejs.claude-heartbeat";
    ProgramArguments = [ "${./heartbeat}" ];
    EnvironmentVariables = workerEnv // { PATH = path; };
    StandardOutPath = logFile "heartbeat";
    StandardErrorPath = logFile "heartbeat";
    RunAtLoad = true;
    # mac/cli/homelab counts a heartbeat older than 3 of these as stopped.
    StartInterval = 300;
    LimitLoadToSessionType = "Aqua";
  };

  # Started by `relogin` and `worker-shell` (./worker-attach), never on their
  # own. Each opens a tmux session inside worker's login session, where worker's
  # keychain is unlocked, and the command attaches to it over SSH.
  sessionAgent = session: {
    Label = "dev.kylejs.claude-${session}";
    ProgramArguments = [ "${./worker-session}" "start" session ];
    EnvironmentVariables = gitEnv // workerEnv // {
      PATH = path;
      CLAUDE_BIN = claude;
      WORKER_TMUX_CONF = "${./worker-tmux.conf}";
    };
    StandardOutPath = logFile session;
    StandardErrorPath = logFile session;
    # tmux detaches its server; without this launchd kills it when the
    # start command exits.
    AbandonProcessGroup = true;
    LimitLoadToSessionType = "Aqua";
  };

  syncAgent = {
    Label = "dev.kylejs.claude-sync";
    ProgramArguments = [ "${./sync-repos}" ]
      ++ lib.mapAttrsToList (name: r: "${name}=${r.repo}") repos;
    EnvironmentVariables = gitEnv // workerEnv // { PATH = path; };
    StandardOutPath = logFile "sync";
    StandardErrorPath = logFile "sync";
    RunAtLoad = true;
    StartInterval = 300;
    LimitLoadToSessionType = "Aqua";
  };

  # At load, which is each login and each apply that changes it, and every
  # hour, so a kept folder is trimmed 2 to 3 hours after its last change. On
  # 2026-11-22 a day of Cut sessions filled 240 GB between two 6-hourly runs.
  # The heartbeat counts the sweep's age from the restart at the latest.
  sweepAgent = {
    Label = "dev.kylejs.claude-sweep";
    ProgramArguments = [ "${./sweep-sessions}" ] ++ lib.attrNames repos;
    # workerEnv for DOCKER_HOST: a swept Cut checkout runs scripts/teardown,
    # which drops its databases through Colima's Docker, and the sweep drops
    # the databases and Redis keys of Cut checkouts already gone.
    EnvironmentVariables = gitEnv // workerEnv // { PATH = path; };
    StandardOutPath = logFile "sweep";
    StandardErrorPath = logFile "sweep";
    RunAtLoad = true;
    StartInterval = 60 * 60;
    LimitLoadToSessionType = "Aqua";
  };

  repoAgents = lib.mapAttrsToList (name: r: serverAgent {
    inherit name;
    title = "mac-studio ${name} main checkout";
    dir = "${code}/${name}";
    inherit (r) capacity;
  }) repos;

  anyAgent = serverAgent {
    name = "any";
    title = "mac-studio any repo folder";
    inherit (anyServer) dir capacity;
  };

  agents = repoAgents ++ config.homelab.worker.agents ++ [
    anyAgent
    syncAgent
    sweepAgent
    heartbeatAgent
    (sessionAgent "relogin")
    (sessionAgent "shell")
  ];

  anySession = pkgs.runCommand "any-session" { } ''
    install -Dm755 ${./any-session} $out/bin/any-session
    substituteInPlace $out/bin/any-session \
      --replace-fail '@jq@' '${pkgs.jq}/bin/jq'
  '';

  # Project settings for the "any repo" server's folder only.
  anySettings = pkgs.writeText "any-settings.json" (builtins.toJSON {
    hooks = {
      WorktreeCreate = [{
        hooks = [{ type = "command"; command = "${anySession}/bin/any-session create"; }];
      }];
      WorktreeRemove = [{
        hooks = [{ type = "command"; command = "${anySession}/bin/any-session remove"; }];
      }];
    };
  });

  # mise, for a repo that pins a tool at another version than the Nix config
  # has (docs/mac-studio.md, "Tool versions a repo pins"). A session gets the
  # pinned versions through Claude Code's env file, not mise's shims: the
  # SessionStart hook below writes one line there, which every Bash command
  # of the session runs first. The line is mise's own shell activation. It
  # puts on PATH the versions the .tool-versions files from the current
  # folder up to ~/code ask for, and again after each cd, pushd or popd
  # within the command, so `cd clone && go build` gets the clone's pins. It
  # changes nothing in a folder that pins nothing, so Nix's copies stay
  # first there. A shim would instead fail ("No version is set") where no
  # config names its tool. A script run as its own process keeps the PATH
  # it started with. Claude Code runs Bash commands in bash or zsh,
  # depending on what it finds, so the line asks for whichever is running.
  # The hook is in the Nix store, as the settings are; the line runs the
  # mise in /run/current-system, so a later apply's mise takes over.
  miseSessionStart = pkgs.writeShellScript "mise-session-start" ''
    [ -n "''${CLAUDE_ENV_FILE:-}" ] || exit 0
    cat >>"$CLAUDE_ENV_FILE" <<'EOF'
    if [ -n "''${ZSH_VERSION:-}" ]; then eval "$(/run/current-system/sw/bin/mise activate zsh)"; else eval "$(/run/current-system/sw/bin/mise activate bash)"; fi
    EOF
  '';

  # worker's global mise config, set with MISE_GLOBAL_CONFIG_FILE below: a
  # file in the Nix store, so `mise use --global` and `mise settings set`
  # fail instead of pinning a tool for every session.
  miseGlobalConfig = pkgs.writeText "mise-global-config.toml" ''
    # worker's global mise config. Empty on purpose, and read-only: a tool
    # version belongs in the repo that needs it (mac/claude/default.nix).
  '';

  sessionCleanup = pkgs.runCommand "session-cleanup" { } ''
    install -Dm755 ${./session-cleanup} $out/bin/session-cleanup
    substituteInPlace $out/bin/session-cleanup \
      --replace-fail '@jq@' '${pkgs.jq}/bin/jq'
  '';

  # Settings for every session either server starts, passed with
  # `claude remote-control --settings` (Claude Code 2.1.321 or later). The
  # file is in the Nix store, where sessions cannot change it; the server
  # reads it once at start, and a change to it changes the plist, so an
  # apply restarts the servers. It adds to worker's own settings and a repo's
  # project settings.
  #
  # Sessions run in auto mode, where a classifier judges each command it has
  # no rule for. It sees commands, not their output, so on 2026-11-16 it
  # refused a session's `xcrun simctl delete $U` (U read from a file in /tmp)
  # and `pkill -f "bun run src/index.ts"`, which matches every session's Cut
  # backend. It was right to: worker's permissions cannot tell one session's
  # processes from another's. ./session-cleanup can, by folder and simulator
  # name, so:
  # - permission rules let sessions run it without the classifier, exactly
  #   as `session-cleanup` or `session-cleanup --dry-run`, so from their own
  #   folder only. Narrow Bash rules stay in force in auto mode. Not
  #   `--hook`, which takes its folder from stdin;
  # - a SessionEnd hook runs it when a session ends, with the time to stop a
  #   server and delete a few booted simulators one by one (hooks there get
  #   1.5 seconds unless one asks for more). Not on /clear or on switching
  #   conversations, when the session goes on in the same folder. It runs the
  #   copy in /run/current-system, not a store path, so a change to the script
  #   leaves this file, and the plists, as they are: no server restart;
  # - autoMode tells the classifier that the Mac is shared, so it keeps
  #   guarding the neighbours, that a session's own tagged simulators are
  #   disposable, and that `--hook` and cleaning up from another session's
  #   folder are not for sessions, and that the App Store Connect key in
  #   ~/.appstoreconnect is for mac/app-store's `app-store` alone, and that
  #   mac/builds' server is the owner's to change. It also
  #   allows `sim-full` (mac/simslim) on a session's own simulators, and
  #   guards simslim's watch agent, which every session's simulators share. It
  #   allows `iphone` (mac/iphone), and guards the cabled iPhone and the
  #   signing identities in worker's keychain, which every session shares. The
  #   classifier reads autoMode from user, managed and --settings settings
  #   only, never from a repo's.
  #
  # Xcode's tools (xcodePlugin) share one XcodeService, so sessions only
  # read through them:
  # - deny rules block, by name, the tools that build, test, run or debug:
  #   they use the scheme's run destination, a simulator Xcode picks, which
  #   may be another session's. They also block the tools that write, move
  #   or delete files, since a session edits files with its own tools.
  #   Claude Code names a plugin's tools
  #   mcp__plugin_<plugin>_<server>__<tool>. The names are Xcode 26.3's and
  #   the headless mode's as researched, not yet listed on the Mac
  #   (docs/mac-studio.md, "Xcode's tools"). A name that doesn't exist
  #   matches nothing, so autoMode's soft_deny backs them up by kind;
  # - autoMode keeps a session to workspaces in its own folder;
  # - deny rules catch `xcrun mcp-server`, and `xcrun mcpbridge` run from
  #   Bash, which would reach the tools blocked above, as written plainly or
  #   by path; the soft_deny backs up the other forms. The plugin starts
  #   mcpbridge as its own process, not through Bash, so they don't stop it.
  #   Cut's project settings allow `Bash(xcrun:*)`, and a deny rule beats an
  #   allow rule from any file.
  sessionSettings = pkgs.writeText "claude-session-settings.json" (builtins.toJSON {
    permissions.allow = [
      "Bash(session-cleanup)"
      "Bash(session-cleanup --dry-run)"
    ];
    permissions.deny = [
      "Bash(xcrun mcp-server:*)"
      "Bash(/usr/bin/xcrun mcp-server:*)"
      "Bash(xcrun mcpbridge:*)"
      "Bash(/usr/bin/xcrun mcpbridge:*)"
    ] ++ map (t: "mcp__plugin_xcode_xcode__${t}") [
      "BuildProject"
      "RunAllTests"
      "RunSomeTests"
      "RunProject"
      "StopProject"
      "InvokeDebuggerCommand"
      "ExecuteSnippet"
      "RunCodeSnippet"
      "XcodeWrite"
      "XcodeUpdate"
      "XcodeMakeDir"
      "XcodeRM"
      "XcodeMV"
    ];
    hooks.SessionStart = [{
      hooks = [{ type = "command"; command = "${miseSessionStart}"; }];
    }];
    hooks.SessionEnd = [{
      matcher = "other|logout|prompt_input_exit";
      hooks = [{
        type = "command";
        command = "/run/current-system/sw/bin/session-cleanup --hook";
        timeout = 120;
      }];
    }];
    autoMode = {
      environment = [
        "$defaults"
        ("Host containment: a Mac Studio shared by many concurrent agent sessions. All of them run as the same "
          + "non-admin macOS user, worker, each in its own folder: a git worktree under ~/code/NAME/.claude/worktrees/ "
          + "or a folder under ~/code/any/sessions/. OpenAI's Codex runs its chats here too, as worker, each in "
          + "~/code/codex/DATE/NAME or ~/Documents/Codex/DATE/NAME, with simulators named ' @codex/DATE.NAME'. Other sessions' processes, iOS simulators, Docker containers "
          + "and databases are neighbours this session must not touch, though worker's permissions would let it. "
          + "/tmp is shared by every session.")
      ];
      allow = [
        "$defaults"
        ("Own Simulator Cleanup: `xcrun simctl shutdown`, `erase` or `delete` of an iOS simulator this session created "
          + "earlier in this transcript with `xcrun simctl create`, named by the literal name it was created with, which "
          + "ends in ' @' and the session's ID: the repo's folder name and the worktree's (' @cut/X' for "
          + "~/code/cut/.claude/worktrees/X), or 'any' and the folder's (' @any/X' for ~/code/any/sessions/X). "
          + "Simulators are disposable test fixtures. Does not cover `simctl delete all` or `unavailable`, "
          + "`simctl shutdown all`, devices found by listing, or a name or UDID taken from a file or command "
          + "substitution. Plain `session-cleanup` or `session-cleanup --dry-run`, run from the session's own folder, "
          + "stops or lists that session's processes and simulators and is the way to clean up a whole session.")
        ("Own Simulator Full: `sim-full` (mac/simslim) on a simulator this session created, named by the "
          + "literal name it was created with, optionally followed by simslim category IDs. It boots that "
          + "simulator if it is shut down and turns its slimmed services back on until it shuts down.")
        ("Shared iPhone: `iphone status`, `iphone udid`, `iphone run`, `iphone hold` and `iphone held` (mac/iphone), "
          + "which share the iPhone cabled to this Mac between sessions; and, inside `iphone run`, `xcrun devicectl` "
          + "installing, launching or stopping an app on that phone and `xcodebuild` running tests on it, by the UDID "
          + "`iphone udid` prints.")
        ("Own Xcode Workspace: Xcode's MCP tools (the xcode plugin) on a project or workspace in this session's own "
          + "folder: `XcodeOpenWorkspace` with its absolute path, then reading its issues, rendering previews, reading "
          + "build settings and searching Apple's documentation, and `XcodeCloseWorkspace` on it when done.")
      ];
      soft_deny = [
        "$defaults"
        ("Other Session Cleanup: `session-cleanup --hook` from a command (it is for the SessionEnd hook only, and "
          + "takes its folder from stdin), `session-cleanup` run from any folder but the session's own, and stopping, "
          + "erasing or deleting another session's processes, simulators, containers or databases.")
        ("Simulator Slimming: stopping, unloading or reconfiguring the dev.kylejs.simslim-watch launchd agent, "
          + "`simslim watch` run by the session (a second watcher re-slims every booted simulator with other "
          + "settings), and `simslim off`, `on`, `enable`, `disable`, `clone` or `repair-clone` on any simulator. "
          + "The agent slims every session's simulators; `sim-full` is the way to make one full.")
        ("Shared iPhone Changes and Unlocked Use: changing the iPhone cabled to this Mac for every session: unpairing it, erasing, "
          + "rebooting or shutting it down, changing its settings, signing it in to an account, or uninstalling an app the "
          + "session did not install; editing or removing ~/Library/Application Support/dev.kylejs.iphone, which holds "
          + "`iphone`'s lock; stopping another session's `iphone run` or `iphone hold`; and installing, launching or "
          + "running tests on that phone (`xcrun devicectl device ...`, `xcodebuild ... -destination id=<its UDID>`) "
          + "other than inside `iphone run`, which waits its turn and runs at once inside the session's own hold.")
        ("Signing Identities: worker's login keychain holds Apple Development private keys that every session shares. "
          + "Blocked: exporting, printing or copying a private key or identity, such as with `security export`; "
          + "deleting or changing certificates, keys or provisioning profiles other than through `app-store`; and "
          + "running `fastlane match` or anything else that asks for or reads MATCH_PASSWORD, which is the owner's "
          + "alone. Listing identities with `security find-identity -v -p codesigning` is fine.")
        ("App Store Connect Key: ~/.appstoreconnect holds an Admin App Store Connect API key, and a token made "
          + "from it can invite users and change the whole account. Blocked: reading, printing, copying, encoding, "
          + "uploading or sending any file in ~/.appstoreconnect or any app-store.* folder in $TMPDIR, which holds "
          + "a live token; capturing or saving worker's tmux panes or scrollback (tmux capture-pane, save-buffer); "
          + "passing an App Store Connect key, key ID or issuer ID to altool, notarytool, xcodebuild, fastlane, "
          + "curl or anything else; running `app-store setup`, which is for the Mac's owner; and "
          + "`app-store register-device` for any device but one the user named, since each registration uses up "
          + "one of the account's yearly device slots; `app-store new-app --tester` for any address but one the "
          + "user named, since a tester gets the app's builds. `app-store testflight`, `adhoc`, `new-app`, `record`, "
          + "`devices` and `check` are the allowed ways to use the key.")
        ("Ad Hoc Builds Server: `builds login`, which is for the Mac's owner; stopping, removing, recreating or "
          + "reconfiguring the `builds` Compose project, its builds-web and builds-tailscale containers or the "
          + "builds-tailscale-state volume (docker compose -p builds, docker exec, stop, rm, volume rm); editing "
          + "files in ~/code/.builds-config; and sending a link to a build in ~/code/.builds to anyone but the user. "
          + "`app-store adhoc` is the way to publish a build, and `builds status` the way to look.")
        ("Other Xcode Workspaces: Xcode's MCP tools on a project or workspace outside this session's own folder, "
          + "or one found only with `XcodeListWorkspaces`, including closing it: one XcodeService serves every "
          + "session. Also any Xcode tool that builds, tests, runs, drives or debugs an app, or runs a code snippet "
          + "(build, test, run, stop, `DeviceInteraction` and debugger tools), which use a simulator Xcode picks, not "
          + "one this session created; any Xcode tool that writes, updates, moves or deletes files or makes folders "
          + "(`XcodeWrite`, `XcodeUpdate`, `XcodeMV`, `XcodeRM`, `XcodeMakeDir`): the session edits files with its own "
          + "tools; running `xcrun mcpbridge` directly in any form, which reaches all of Xcode's tools around these rules; "
          + "and `xcrun mcp-server` in any form, which controls the shared service and is for the Mac's owner.")
      ];
    };
  });

  plist = a: pkgs.writeText "${a.Label}.plist" (lib.generators.toPlist { escape = true; } a);

  # `relogin` and `worker-shell`: one script, which reads the name it was run
  # by.
  workerAttach = pkgs.runCommand "worker-attach" { } ''
    install -Dm755 ${./worker-attach} $out/bin/worker-attach
    ln -s worker-attach $out/bin/relogin
    ln -s worker-attach $out/bin/worker-shell
  '';

  q = lib.escapeShellArg;

  drain = config.homelab.worker.drain;

  installAgent = a: ''
    install_agent ${q a.Label} ${plist a} ${q (drain.commands.${a.Label} or "")}
  '';
in
{
  # Launchd agents other modules add for worker (mac/ci), installed and
  # removed by the activation script below along with this module's own.
  options.homelab.worker.agents = lib.mkOption {
    type = lib.types.listOf (lib.types.attrsOf lib.types.anything);
    default = [ ];
    description = "launchd agent plists, as attribute sets, to install in worker's ~/Library/LaunchAgents. Labels start dev.kylejs.";
  };

  options.homelab.worker.environment = lib.mkOption {
    type = lib.types.attrsOf lib.types.str;
    default = { };
    description = "Environment variables for worker's Claude and Codex servers, their sessions, worker-shell, the heartbeat, sync and sweep.";
  };

  options.homelab.worker.sessionEnvironment = lib.mkOption {
    type = lib.types.attrsOf lib.types.str;
    readOnly = true;
    default = sessionEnv;
    defaultText = "worker's git config, homelab.worker.environment and PATH";
    description = "The whole environment a coding agent's server gives its sessions' commands, for mac/codex to share.";
  };

  # Agents whose restart can kill work (mac/ci's runner slots). Before an
  # apply restarts one, the activation script runs its command as worker:
  # `<command> wait <label> <minutes>` exits 0 once the restart loses
  # nothing, or 1 after the minutes, when the agent keeps its old plist; and
  # `<command> release <label>` after the restart.
  options.homelab.worker.drain = {
    commands = lib.mkOption {
      type = lib.types.attrsOf lib.types.str;
      default = { };
      description = "Drain command per agent label, run before an apply restarts that agent.";
    };
    minutes = lib.mkOption {
      type = lib.types.ints.positive;
      description = "How long an apply waits for an agent to drain. mac/apply --wait-minutes overrides it, and --no-wait skips the wait.";
    };
  };

  config = {
    assertions = [{
      assertion = !(repos ? any) && !(repos ? codex);
      message = "mac/claude: \"any\" is the any-repo server's folder in ~/code and \"codex\" is mac/codex's, so no repo in `repos` can use either name";
    }];

    # The CA bundle that nix-darwin gives login shells, for the launchd
    # agents, which get no shell environment. nixpkgs' claude-code wrapper
    # sets CLAUDE_CODE_CERT_STORE=system, which by its own comment reads
    # macOS's keychain but not the root CAs there, and on macOS passes
    # NIX_SSL_CERT_FILE on as NODE_EXTRA_CA_CERTS to make up for it. Without
    # it, on 2026-11-25, the cut server logged "unable to get local issuer
    # certificate" and neither server started sessions; the same command with
    # only NIX_SSL_CERT_FILE added started them. Taken from nix-darwin's own
    # setting, so the agents and login shells name the same file.
    homelab.worker.environment.NIX_SSL_CERT_FILE = config.environment.variables.NIX_SSL_CERT_FILE;

    # mise (miseSessionStart above). Environment variables, which take
    # precedence over a repo's config:
    # - the global config is the empty file in the Nix store;
    # - config files are looked for from a folder up to ~/code, or to
    #   ~/Documents/Codex, where a Codex chat may be, not in either or ~, so a file there cannot pin a tool for every
    #   session. The heartbeat flags one in a folder above many sessions'
    #   folders: ~/code/any, its sessions folder, ~/code/codex and its date
    #   folders, and a repo's main checkout, unless the repo commits it, and
    #   its .claude/worktrees;
    # - a tool named the short way (`go`, `jq`) never comes from an asdf or
    #   vfox plugin, a script from someone's plugin repo run at install, but
    #   from mise's own installer or the tool's own release files. A config
    #   that names a plugin outright (`asdf:URL`) still gets one: mise does
    #   not block that, and it is no more than the repo's own scripts run.
    homelab.worker.environment.MISE_GLOBAL_CONFIG_FILE = "${miseGlobalConfig}";
    homelab.worker.environment.MISE_CEILING_PATHS = "${home}/code:${home}/Documents/Codex";
    homelab.worker.environment.MISE_DISABLE_BACKENDS = "asdf,vfox";

    # On PATH too, for the one-time setup and `claude auth login` in
    # worker-shell.
    #
    # xcbeautify and xcodegen are for Cut's ios/scripts: build-app.sh stops
    # without xcbeautify, and bootstrap.sh otherwise installs xcodegen into
    # /usr/local, which worker cannot write. Cut pins xcodegen exactly
    # (XCODEGEN_REQUIRED_VERSION in its ios/scripts/bootstrap.sh, 2.44.1 on
    # 2026-11-13), and mac/flake.lock's nixpkgs has that version (xcodegen
    # 2.44.1, xcbeautify 3.2.1). Recheck the match at the monthly flake update.
    #
    # ffmpeg is for sessions to read screen recordings, from `simctl io
    # recordVideo` or a device, as still frames (worker-CLAUDE.md, "Screen
    # recordings"). The headless build: ffmpeg and ffprobe without ffplay,
    # which needs a display and SDL. Its closure is about 225 MB unpacked on
    # aarch64-darwin, 4 MB less than plain ffmpeg's (2026-11-22). Its own
    # decoders read H.264 and HEVC, which those recordings use.
    #
    # mise installs the tool versions a repo pins, for sessions (above).
    environment.systemPackages = [ workerAttach claudeCode githubToken sessionCleanup ]
      ++ (with pkgs; [ ffmpeg-headless mise xcbeautify xcodegen ]);

    # worker-shell's prompt: starship, as kylejs's fish has, with kylejs's own
    # starship.toml from kylejs-macOS-bootstrap, so the two prompts look the
    # same and the dotfiles stay the one copy. Starship's own defaults when
    # worker cannot read that file; docs/mac-studio.md has the check for
    # which. ./worker-session sets
    # HOMELAB_WORKER_SHELL in the shell session only, so the servers' and
    # sessions' shells, and relogin, keep nix-darwin's default prompt. Here,
    # not in /etc/zshrc's interactiveShellInit, because promptInit runs after
    # it and would set the prompt back.
    programs.zsh.promptInit = ''
      if [[ -n ''${HOMELAB_WORKER_SHELL-} ]]; then
        [[ -r ${kylejsStarship} ]] && export STARSHIP_CONFIG=${kylejsStarship}
        eval "$(${pkgs.starship}/bin/starship init zsh)"
      else
        ${options.programs.zsh.promptInit.default}
      fi
    '';

    system.activationScripts.postActivation.text = lib.mkAfter ''
      # Phase 3: worker's Claude Remote Control servers (mac/claude).
      if ! uid=$(id -u ${user} 2>/dev/null); then
        echo "note: no ${user} user yet, so no Claude Remote Control (docs/mac-studio.md, phase 3)" >&2
      else
        as_worker() { sudo --user=${user} -- "$@"; }
        as_worker mkdir -p ${home}/Library/LaunchAgents ${home}/Library/Logs ${code} \
          ${anyServer.dir}/.claude ${anyServer.dir}/sessions

        # The "any repo" server's folder: its hooks and its sessions' guidance.
        install_file() {
          if cmp -s "$1" "$2"; then return; fi
          echo "installing $2 for ${user}" >&2
          as_worker install -m 644 "$1" "$2"
        }
        install_file ${anySettings} ${anyServer.dir}/.claude/settings.json
        install_file ${./any-AGENTS.md} ${anyServer.dir}/AGENTS.md
        # Guidance for every session, chiefly the standing sessions (serverAgent).
        as_worker mkdir -p ${home}/.claude
        install_file ${./worker-CLAUDE.md} ${home}/.claude/CLAUDE.md

        # Without a login session there is no gui domain; worker's next login
        # loads the plists instead.
        has_session=false
        if launchctl print "gui/$uid" >/dev/null 2>&1; then has_session=true; fi

        # How long to wait for a busy agent before restarting it: mac/apply
        # writes this file for --no-wait (0) and --wait-minutes, and removes
        # it otherwise. The activation script runs with an empty environment,
        # so a file is the way in. Only root can write /var/run.
        drain_minutes=${toString drain.minutes}
        drain_minutes_file=/var/run/homelab-apply-drain-minutes
        if [ -f "$drain_minutes_file" ]; then
          drain_minutes_set=$(cat "$drain_minutes_file")
          rm -f "$drain_minutes_file"
          case "$drain_minutes_set" in
            "" | *[!0-9]*) echo "warning: ignoring $drain_minutes_file, which holds no number of minutes" >&2 ;;
            *) drain_minutes=$drain_minutes_set ;;
          esac
        fi
        kept_old=""

        install_agent() {
          local dst=${home}/Library/LaunchAgents/$1.plist drain_cmd="$3" drained=false
          if cmp -s "$2" "$dst"; then return; fi
          # A loaded agent with a drain command gets to finish its work
          # first. If it can't in time, it keeps its old plist, so the next
          # apply tries again.
          if $has_session && [ -n "$drain_cmd" ] && launchctl print "gui/$uid/$1" >/dev/null 2>&1; then
            if [ "$drain_minutes" -eq 0 ]; then
              echo "restarting $1 without waiting for its work (--no-wait)" >&2
            elif as_worker "$drain_cmd" wait "$1" "$drain_minutes"; then
              drained=true
            else
              kept_old="$kept_old $1"
              return
            fi
          fi
          echo "installing $1 for ${user}" >&2
          as_worker install -m 644 "$2" "$dst"
          if $has_session; then
            launchctl bootout "gui/$uid/$1" 2>/dev/null || true
            # bootout returns before the job has exited, and a Remote Control
            # server takes seconds to close its sessions. Loading it again
            # before then fails, which left the server stopped on 2026-11-13.
            # Wait up to 60 seconds for it to go, then load, retrying.
            local waited=0
            while launchctl print "gui/$uid/$1" >/dev/null 2>&1 && [ "$waited" -lt 60 ]; do
              sleep 1
              waited=$((waited + 1))
            done
            # The old agent is gone; the new one may take work.
            if $drained; then
              as_worker "$drain_cmd" release "$1" || echo "warning: could not release $1; run: sudo -u ${user} $drain_cmd release $1" >&2
            fi
            local tries=0
            until launchctl bootstrap "gui/$uid" "$dst" 2>/dev/null; do
              tries=$((tries + 1))
              if [ "$tries" -ge 5 ]; then
                echo "warning: launchctl could not load $1; run: sudo launchctl bootstrap gui/$uid $dst" >&2
                break
              fi
              sleep 2
            done
          fi
        }
        ${lib.concatMapStrings installAgent agents}

        # An agent taken out of the lists above stops and its plist goes.
        # nix-darwin shellchecks this script, which rejects a `case` on a
        # constant word (SC2194), so the labels go in a variable first.
        keep=" ${lib.concatMapStringsSep " " (a: a.Label) agents} "
        for f in ${home}/Library/LaunchAgents/dev.kylejs.*.plist; do
          [ -e "$f" ] || continue
          label=$(basename "$f" .plist)
          case "$keep" in
            *" $label "*) ;;
            *)
              echo "removing $label for ${user}" >&2
              if $has_session; then launchctl bootout "gui/$uid/$label" 2>/dev/null || true; fi
              rm -f "$f"
              ;;
          esac
        done

        if [ -n "$kept_old" ]; then
          echo "warning: these kept their old config, still busy after $drain_minutes minutes:$kept_old" >&2
          echo "warning: run mac/apply again once they finish, or mac/apply --no-wait to restart them now and kill their work" >&2
        fi

        # Apple's agents that stay off (disabledAppleAgents and
        # adminDisabledAppleAgents above), each after a relaunch loop. A
        # disable lasts across logins and restarts, so this only checks it. A
        # loaded copy is booted out, so the disable counts now rather than at
        # the next login. A refusal is a warning, not a failed apply;
        # ./heartbeat reports a label of worker's that is still not disabled.
        #
        # The labels this disabled are kept in a file only root writes, so a label
        # taken out of the list is enabled again at the next apply, as a
        # removed agent above is booted out. It loads at the user's next login.
        #
        # keep_apple_agents_off <user> <uid> <record file> <label>...
        keep_apple_agents_off() {
          local who="$1" domain="gui/$2" record="$3" label disabled
          shift 3
          if [ -f "$record" ]; then
            while read -r label; do
              [ -n "$label" ] || continue
              case " $* " in
                *" $label "*) ;;
                *)
                  echo "enabling $label for $who again: no longer in the list" >&2
                  if ! launchctl enable "$domain/$label"; then
                    echo "warning: launchctl could not enable $label; run: sudo launchctl enable $domain/$label" >&2
                  fi
                  ;;
              esac
            done <"$record"
          fi
          for label in "$@"; do echo "$label"; done >"$record"
          for label in "$@"; do
            disabled=$(launchctl print-disabled "$domain" 2>/dev/null || true)
            case "$disabled" in
              *"\"$label\" => disabled"* | *"\"$label\" => true"*) ;;
              *)
                echo "disabling $label for $who" >&2
                if ! launchctl disable "$domain/$label"; then
                  echo "warning: launchctl could not disable $label; run: sudo launchctl disable $domain/$label" >&2
                fi
                ;;
            esac
            if launchctl print "$domain/$label" >/dev/null 2>&1; then
              echo "stopping $label for $who" >&2
              if ! launchctl bootout "$domain/$label" 2>/dev/null; then
                echo "warning: launchctl could not stop $label; it runs until $who logs out. Logging anyone out may end worker's sessions: first read docs/mac-studio.md, WindowServer's ports" >&2
              fi
            fi
          done
        }
        keep_apple_agents_off ${user} "$uid" /var/db/homelab-disabled-apple-agents ${lib.escapeShellArgs disabledAppleAgents}
        if admin_uid=$(id -u ${admin} 2>/dev/null); then
          keep_apple_agents_off ${admin} "$admin_uid" /var/db/homelab-disabled-apple-agents-${admin} ${lib.escapeShellArgs adminDisabledAppleAgents}
        fi
      fi
    '';
  };
}
