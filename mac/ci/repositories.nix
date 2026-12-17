# Checks mac/ci/settings.nix against the rules in mac/ci/DESIGN.md section 8,
# and turns its repositories into what ./default.nix and scripts read.
#
#   import ./repositories.nix { inherit lib; } settings
#
# gives:
#   assertions  nix-darwin assertions, each failing with its own message
#   entries     each repository with its defaults filled in and its `name`
#   only        the entry whose values feed the runner's CI_* variables while
#               the scheduler is off, when exactly one entry exists
#   file        a JSON file in the Nix store: the switch, the slot count, the
#               profiles and every entry. Scripts find it through
#               CI_REPOSITORIES. It holds no secret: an entry names its App,
#               never its key, whose files stay in worker's home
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
    app = null;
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
  required = [ "owner" "repo" "app" "scope" "label" "profile" "priority" ];

  scopes = [ "organization" "repository" ];
  cacheKinds = [ "swiftpm" ];

  # Deployed as root by the Studio and the NAS: an App that can register
  # runners on them is never installed there (DESIGN.md section 1). GitHub's
  # names are case-insensitive, so every comparison is lower case.
  refused = [ "ky1ejs/homelab" "ky1ejs/kylejs-macos-bootstrap" ];
  # The one services image is built from Cut's Compose file (section 8).
  servicesRepository = "cut-watch/cut";

  entries = lib.mapAttrsToList (name: e: defaults // e // { inherit name; }) ci.repositories;

  fullName = e: lib.toLower "${toString e.owner}/${toString e.repo}";

  unknownKeys = lib.concatLists (lib.mapAttrsToList (name: e:
    map (k: "${name}.${k}") (lib.subtractLists (lib.attrNames defaults) (lib.attrNames e))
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

  isInt = builtins.isInt;
  portOk = p: isInt p && p > 0 && p < 10000;
in
{
  inherit entries;

  only = if entries == [ ] then defaults // { name = ""; } else lib.head entries;

  file = builtins.toFile "ci-repositories.json" (builtins.toJSON {
    inherit (ci) scheduler slots profiles;
    repositories = lib.listToAttrs (map (e:
      lib.nameValuePair e.name (removeAttrs e [ "name" ])
    ) entries);
  });

  assertions = [
    {
      assertion = isInt ci.slots && ci.slots >= 1 && ci.slots <= 2;
      message = "mac/ci: slots must be 1 or 2: Apple's licence allows two macOS VMs at once";
    }
    {
      assertion = ci.scheduler == false;
      message = "mac/ci: scheduler must be false until HOMELAB-8 builds the scheduler (DESIGN.md section 11)";
    }
    {
      assertion = ci.scheduler || lib.length entries == 1;
      message = "mac/ci: with the scheduler off, repositories must hold exactly one entry, whose values feed the runner's CI_* variables";
    }
    {
      assertion = ci.allowRepositoryScope == false;
      message = "mac/ci: allowRepositoryScope must be false until HOMELAB-18 builds the key holder (DESIGN.md D1)";
    }
    {
      assertion = unknownKeys == [ ];
      message = "mac/ci: unknown repository attributes: ${lib.concatStringsSep ", " unknownKeys}";
    }
    (each (e: lib.any (k: e.${k} == null || e.${k} == "") required)
      "each entry needs owner, repo, app, scope, label, profile and priority, none empty")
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
    (each (e: e.scope == "repository" && !ci.allowRepositoryScope)
      ''scope = "repository" needs allowRepositoryScope (DESIGN.md D1)'')
    (each (e: !(builtins.isString e.profile && ci.profiles ? ${e.profile}))
      "unknown image profile: each entry's profile must be a key of profiles")
    (each (e: e.public != e.allowPublicRepositories)
      "public must equal allowPublicRepositories, which only Kyle sets (DESIGN.md D2)")
    (each (e: !(isInt e.priority))
      "priority must be an integer")
    (each (e: !(isInt e.maxSlots && e.maxSlots >= 1 && e.maxSlots <= ci.slots))
      "maxSlots must be between 1 and slots")
    (each (e: !(builtins.isList e.caches) || lib.subtractLists cacheKinds e.caches != [ ])
      ''caches may hold only "swiftpm"'')
    (each (e: e.services != null && fullName e != servicesRepository)
      "only Cut's entry may set services: the one services image is built from Cut's Compose file (DESIGN.md section 8)")
    # ./runner exits on an empty CI_SERVICES_PORTS, build-services-image on
    # an empty Compose file, so a typo here would stop both slots.
    (each (e: e.services != null && !(builtins.isAttrs e.services
        && lib.attrNames e.services == [ "composeFile" "ports" ]
        && e.services.ports != [ ] && builtins.isString e.services.composeFile
        && e.services.composeFile != ""))
      "services must be { ports; composeFile; }, with at least one port and a Compose file")
    (each (e: e.services != null && !(lib.all portOk (e.services.ports or [ ])))
      "each of services.ports must be under 10000, so slot N's copy fits at N * 10000 + port")
    (each (e: !ci.scheduler && e.services == null)
      "with the scheduler off, the entry needs services: ./runner always boots the services VM")
  ];
}
