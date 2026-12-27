# Checks mac/ci/settings.nix against the rules in mac/ci/DESIGN.md section 8,
# and turns its repositories into what ./default.nix and scripts read.
#
#   import ./repositories.nix { inherit lib; } settings
#
# gives:
#   assertions  nix-darwin assertions, each failing with its own message
#   entries     each repository with its defaults filled in and its `name`
#   cut         Cut's entry, which the heartbeat's health rules and the
#               build wrappers' defaults read (DESIGN.md section 7, "Health,
#               and Cut's fallback")
#   profiles    each image profile with its defaults filled in
#   file        the slots' JSON file in the Nix store: the slot count,
#               allowRepositoryScope, the image of each profile an entry
#               uses, and every entry. The
#               slots', heartbeat's and scheduler's agents name it in
#               CI_REPOSITORIES, so a change to it changes their plists and
#               the apply drains and restarts both slots. So it holds only
#               what a slot reads: never a profile's xcode, source or tools,
#               nor a profile no entry uses, which change with every Xcode
#               bump and touch no slot. ./test-config checks that edits to
#               those leave it as it is
#   buildFile   the builders' JSON file: every profile in full and every
#               entry. ./build-image reads a profile from it, and
#               ./build-services-image an entry's services, through
#               CI_BUILD_CONFIG. Only their wrappers name it
#   keyHolder   the key holder's allowlist (DESIGN.md section 1): the slot
#               count, and every entry, organisation scope included, with
#               what a request checks: its owner, repo, label, scope and
#               group (null at repository scope). Never ky1ejs/homelab or
#               kylejs-macOS-bootstrap even if an assertion is bypassed.
#               keyHolderFile is it as JSON in the Nix store, root's and
#               read-only, whose path ./key-holder.nix writes into
#               ./key-holder. Nothing a request says can add to it
#
# No file holds a secret, nor names an App: there is one, ci-der, whose key
# only the key holder holds (Orca HOMELAB-D9, DESIGN.md section 2).
#
# Every check reads an entry through `or` and null tests, so a malformed
# entry fails with its assertion's message, not with Nix's error about a
# missing attribute. ./test-config holds a test for each assertion.
{ lib }:

ci:

let
  # A null default marks a required attribute.
  defaults = {
    owner = null;
    repo = null;
    scope = null;
    label = null;
    profile = null;
    priority = null;
    group = null;
    maxSlots = lib.max 1 (ci.slots - 1);
    public = false;
    allowPublicRepositories = false;
    caches = [ ];
    services = null;
  };
  required = [ "owner" "repo" "scope" "label" "profile" "priority" ];
  # Attributes an entry once had, each refused with its own message rather
  # than as an unknown one. `app` named the GitHub App that registered its
  # runners, whose key the runner picked by it, until HOMELAB-30 and
  # HOMELAB-31 moved every read and registration to the key holder.
  removed = [ "app" ];
  # Attributes an entry may set that get no default, so an entry without one
  # writes the same JSON as before they existed.
  # maxJobSeconds: the entry's job limit, which ./runner reads in place of
  # the slots' maxJobSeconds.
  # bootSimulator: true has ./runner boot the image's simulator before the
  # entry's runner registers (Orca PILLAR-D49).
  optional = [ "maxJobSeconds" "bootSimulator" ];

  scopes = [ "organization" "repository" ];
  cacheKinds = [ "swiftpm" ];

  # A profile's shape (DESIGN.md section 9). image and xcode are required.
  profileDefaults = {
    image = null;
    xcode = null;
    source = null;
    tools = [ ];
  };
  # The steps ./image-setup has beyond the common macOS tooling. A tool
  # added there is added here.
  profileTools = [ "metal" "ios-simulator" "xcodegen" "apollo-ios-cli" "periphery" ];
  profiles = lib.mapAttrs (name: p: profileDefaults // p // { inherit name; })
    (lib.filterAttrs (_: builtins.isAttrs) ci.profiles);
  profileList = lib.attrValues profiles;
  unknownProfileKeys = lib.concatLists (lib.mapAttrsToList (name: p:
    map (k: "${name}.${k}") (lib.subtractLists (lib.attrNames profileDefaults) (lib.attrNames p))
  ) (lib.filterAttrs (_: builtins.isAttrs) ci.profiles));
  # Tart names: what the scripts add -new, -prev, -rollback and -<slot> to.
  # A name that already ends in one of those would collide with another's.
  imageOk = i: builtins.isString i && builtins.match "[a-z0-9][a-z0-9.-]*" i != null
    && builtins.match ".*-(new|prev|rollback|[0-9]+)" i == null;
  # Cirrus Labs' tags and /Applications/Xcode_<version>.app: digits and dots.
  xcodeOk = x: builtins.isString x && builtins.match "[0-9]+(\\.[0-9]+)*" x != null;
  sharedImages =
    let images = map (p: p.image) profileList;
    in lib.unique (lib.filter (i: lib.count (x: x == i) images > 1) images);
  eachProfile = bad: message:
    let failing = lib.filter bad profileList;
    in {
      assertion = failing == [ ];
      message = "mac/ci: ${message} (${lib.concatMapStringsSep ", " (p: p.name) failing})";
    };

  # Deployed as root by the Studio and the NAS: an App that can register
  # runners on them is never installed there (DESIGN.md section 1). GitHub's
  # names are case-insensitive, so every comparison is lower case. An
  # assertion below refuses an entry for either, keyHolder leaves both out,
  # and ./key-holder refuses both again whatever its allowlist says.
  refused = [ "ky1ejs/homelab" "ky1ejs/kylejs-macos-bootstrap" ];
  # Each entry with services gets its own image, <entry>-services, built
  # from its own Compose file, but only Cut has one: a second entry's Docker
  # (its disk, its rebuild) waits on a decision in section 8.
  servicesRepository = "cut-watch/cut";

  entries = lib.mapAttrsToList (name: e: defaults // e // { inherit name; }) ci.repositories;
  # Cut's entry; the defaults only when its assertion fails.
  cut = lib.findFirst (e: e.name == "cut") (defaults // { name = "cut"; }) entries;

  fullName = e: lib.toLower "${toString e.owner}/${toString e.repo}";

  # The settings' own keys. `scheduler`, the switch, is gone (DESIGN.md
  # section 11): one left in would read as a way back to Cut alone, which
  # is a revert, so it is refused like any other unknown key.
  settingKeys = [ "slots" "cpu" "memoryMB" "minFreeGB" "maxJobSeconds" "maxIdleSeconds"
    "allowRepositoryScope" "profiles" "repositories" ];
  unknownSettings = lib.subtractLists settingKeys (lib.attrNames ci);

  unknownKeys = lib.concatLists (lib.mapAttrsToList (name: e:
    map (k: "${name}.${k}") (lib.subtractLists (lib.attrNames defaults ++ optional ++ removed) (lib.attrNames e))
  ) ci.repositories);

  # Values more than one entry has, by the key f gives.
  shared = f:
    let keys = map f entries;
    in lib.unique (lib.filter (k: lib.count (x: x == k) keys > 1) keys);

  # An assertion that fails for the entries `bad` picks, naming them.
  each = bad: message:
    let failing = lib.filter bad entries;
    in {
      assertion = failing == [ ];
      message = "mac/ci: ${message} (${lib.concatMapStringsSep ", " (e: e.name) failing})";
    };

  entriesByName = lib.listToAttrs (map (e: lib.nameValuePair e.name (removeAttrs e [ "name" ])) entries);

  isInt = builtins.isInt;
  plainName = v: builtins.isString v && v != "." && v != ".."
    && builtins.match "[A-Za-z0-9._][A-Za-z0-9._-]*" v != null;
  portOk = p: isInt p && p > 0 && p < 10000;

  # Built from the entries whatever the assertions say, so the refused pair
  # is filtered here too, not only refused by an assertion.
  keyHolder = {
    inherit (ci) slots;
    repositories = map (e: { inherit (e) owner repo label scope group; })
      (lib.filter (e: !(lib.elem (fullName e) refused)) entries);
  };
in
{
  inherit entries keyHolder;

  keyHolderFile = builtins.toFile "ci-key-holder.json" (builtins.toJSON keyHolder);

  profiles = lib.mapAttrs (_: p: removeAttrs p [ "name" ]) profiles;

  inherit cut;

  # allowRepositoryScope is here for the scheduler, whose own check refuses
  # a repository-scope entry unless the file allows it.
  file = builtins.toFile "ci-repositories.json" (builtins.toJSON {
    inherit (ci) slots allowRepositoryScope;
    profiles = lib.mapAttrs (_: p: { inherit (p) image; })
      (lib.filterAttrs (name: _: lib.elem name (map (e: e.profile) entries)) profiles);
    repositories = entriesByName;
  });

  buildFile = builtins.toFile "ci-builds.json" (builtins.toJSON {
    profiles = lib.mapAttrs (_: p: removeAttrs p [ "name" ]) profiles;
    repositories = entriesByName;
  });

  assertions = [
    {
      assertion = isInt ci.slots && ci.slots >= 1 && ci.slots <= 2;
      message = "mac/ci: slots must be 1 or 2: Apple's licence allows two macOS VMs at once";
    }
    # The scheduler is the only way a slot gets a job, and the heartbeat
    # takes the Mac CI check down by Cut's poll and image, so
    # Cut's jobs go to GitHub's runners whenever the Studio cannot serve
    # them (DESIGN.md section 7, "Health, and Cut's fallback").
    {
      assertion = ci.repositories ? cut && fullName cut == "cut-watch/cut";
      message = "mac/ci: repositories must hold cut, the entry for cut-watch/cut, whose health the heartbeat reports";
    }
    # true lets an entry take scope = "repository" (D1). Its runners
    # register through the key holder, and a runner left registered, by a
    # busy or failed delete at exit or a config request killed at its
    # limit, is removed by the scheduler's cleanup through the key holder
    # (DESIGN.md section 1; Orca HOMELAB-D9, built by HOMELAB-28 and
    # HOMELAB-30). The scheduler reads it from the slots' file as a JSON
    # boolean.
    {
      assertion = builtins.isBool ci.allowRepositoryScope;
      message = "mac/ci: allowRepositoryScope must be true or false";
    }
    {
      assertion = unknownSettings == [ ];
      message = "mac/ci: unknown settings: ${lib.concatStringsSep ", " unknownSettings} (there is no scheduler switch: rolling back to Cut alone is reverting the change, DESIGN.md section 11)";
    }
    {
      assertion = unknownKeys == [ ];
      message = "mac/ci: unknown repository attributes: ${lib.concatStringsSep ", " unknownKeys}";
    }
    (each (e: lib.any (k: e.${k} == null || e.${k} == "") required)
      "each entry needs owner, repo, scope, label, profile and priority, none empty")
    (each (e: e ? app)
      "an entry names no App: there is one, ci-der, whose key only the key holder holds (Orca HOMELAB-D9); remove app")
    # They go into GitHub URLs and the key holder's requests, so "." and
    # ".." would name another path and a leading "-" an option. GitHub
    # allows none of them as a name. ./runner refuses the same (plain_name).
    (each (e: lib.any (k: !plainName e.${k}) [ "owner" "repo" ])
      "owner and repo must be names of letters, digits, '.', '_' and '-', not '.' or '..' and not starting with '-'")
    # An entry's name is in the slot's cache folder, swiftpm-<entry>-<slot>,
    # in the services image's name and in every file of its runs, so "/",
    # "..", an empty name or a leading "-" must never get that far.
    # ./runner refuses the same (plain_name), whichever reads a name first.
    (each (e: !plainName e.name)
      "an entry's name must be letters, digits, '.', '_' and '-', not '.' or '..' and not starting with '-'")
    {
      assertion = shared fullName == [ ];
      message = "mac/ci: a repository is listed twice: ${lib.concatStringsSep ", " (shared fullName)}";
    }
    {
      assertion = shared (e: lib.toLower (toString e.label)) == [ ];
      message = "mac/ci: each entry's label must be unique: ${lib.concatStringsSep ", " (shared (e: lib.toLower (toString e.label)))}";
    }
    (each (e: lib.elem (fullName e) refused)
      "no entry may serve ky1ejs/homelab or ky1ejs/kylejs-macOS-bootstrap, which the Studio and the NAS deploy as root")
    (each (e: !(lib.elem e.scope scopes))
      ''scope must be "organization" or "repository"'')
    (each (e: (e.scope == "organization") != (e.group != null))
      "group is set exactly when the scope is organization: a personal account has no runner groups")
    (each (e: e.scope == "repository" && ci.allowRepositoryScope != true)
      ''scope = "repository" needs allowRepositoryScope (DESIGN.md D1)'')
    (each (e: !(builtins.isString e.profile && ci.profiles ? ${e.profile}))
      "unknown image profile: each entry's profile must be a key of profiles")
    {
      assertion = lib.all builtins.isAttrs (lib.attrValues ci.profiles);
      message = "mac/ci: each profile must be a set: { image; xcode; source; tools; }";
    }
    {
      assertion = unknownProfileKeys == [ ];
      message = "mac/ci: unknown profile attributes: ${lib.concatStringsSep ", " unknownProfileKeys}";
    }
    (eachProfile (p: !(imageOk p.image))
      "each profile's image must be a Tart name of lower case letters, digits, dots and hyphens, not ending in -new, -prev, -rollback or -<number>, which build-image and the slots add")
    {
      assertion = sharedImages == [ ];
      message = "mac/ci: each profile's image must be its own: ${lib.concatStringsSep ", " sharedImages}";
    }
    (eachProfile (p: !(xcodeOk p.xcode))
      "each profile needs its xcode version, such as \"27.1\"")
    (eachProfile (p: !(p.source == null || (builtins.isString p.source && p.source != "")))
      "a profile's source is an OCI image or null")
    (eachProfile (p: !(builtins.isList p.tools) || lib.subtractLists profileTools p.tools != [ ])
      "a profile's tools may hold only ${lib.concatMapStringsSep ", " (t: "\"${t}\"") profileTools}")
    (each (e: e.public != e.allowPublicRepositories)
      "public must equal allowPublicRepositories, which only Kyle sets (DESIGN.md D2)")
    (each (e: e.public == true && e.caches != [ ])
      "a public entry keeps no cache, since its jobs may be anyone's and the runner gives it none (DESIGN.md section 10); set caches = [ ]")
    (each (e: !(isInt e.priority))
      "priority must be an integer")
    (each (e: !(isInt e.maxSlots && e.maxSlots >= 1 && e.maxSlots <= ci.slots))
      "maxSlots must be between 1 and slots")
    (each (e: e ? maxJobSeconds && !(isInt e.maxJobSeconds && e.maxJobSeconds > 0))
      "maxJobSeconds must be a whole number of seconds over 0")
    (each (e: e ? bootSimulator && !(builtins.isBool e.bootSimulator))
      "bootSimulator must be true or false")
    # ./image-setup makes the simulator only in the ios-simulator step, so
    # on another profile's image the runner's boot would fail every job.
    (each (e: (e.bootSimulator or false) == true
        && !(lib.elem "ios-simulator" ((ci.profiles.${toString e.profile} or { }).tools or [ ])))
      ''bootSimulator needs a profile whose tools include "ios-simulator", which makes the simulator'')
    (each (e: !(builtins.isList e.caches) || lib.subtractLists cacheKinds e.caches != [ ])
      ''caches may hold only "swiftpm"'')
    (each (e: e.services != null && fullName e != servicesRepository)
      "only Cut's entry may set services: Docker for a second entry, its own <entry>-services image, is a decision for DESIGN.md section 8")
    # ./runner fails on services with no ports, build-services-image on
    # an empty Compose file, so a typo here would stop both slots.
    (each (e: e.services != null && !(builtins.isAttrs e.services
        && lib.attrNames e.services == [ "composeFile" "ports" ]
        && e.services.ports != [ ] && builtins.isString e.services.composeFile
        && e.services.composeFile != ""))
      "services must be { ports; composeFile; }, with at least one port and a Compose file")
    (each (e: e.services != null && !(lib.all portOk (e.services.ports or [ ])))
      "each of services.ports must be under 10000, so slot N's copy fits at N * 10000 + port")
  ];
}
