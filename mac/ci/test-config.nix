# The cases ./test-config evaluates: each changes ./settings.nix and names a
# piece of the message the assertion in ./repositories.nix that refuses the
# change must fail with. `expect = null` means every assertion passes.
# `fileCases`, at the end, check which of the two JSON files an edit moves.
#
# The cases start from ./settings.nix with Cut as its only entry and
# allowRepositoryScope false, whatever entries it holds, so onboarding a
# repository (docs/mac-studio.md, "Onboarding a repository") changes no
# case here: only the testdata files ./test-config compares the live
# config with.
{ lib, live, check }:

let
  settings = live // { allowRepositoryScope = false; repositories = { inherit (live.repositories) cut; }; };
  cut = settings.repositories.cut;

  # A valid second entry, at organisation scope, with no services.
  other = {
    owner = "ky1ejs-ci";
    repo = "pr-bar";
    scope = "organization";
    group = "pr-bar-mac";
    label = "pr-bar-mac";
    profile = "ios";
    priority = 5;
  };

  withCut = change: s: s // { repositories = s.repositories // { cut = change s.repositories.cut; }; };
  withEntry = name: entry: s: s // { repositories = s.repositories // { ${name} = entry; }; };
  withProfile = name: profile: s: s // { profiles = s.profiles // { ${name} = profile; }; };
  allowRepositoryScope = s: s // { allowRepositoryScope = true; };
  # A made-up repository-scope entry, for allowRepositoryScope's cases.
  repoEntry = removeAttrs other [ "group" ] // { owner = "ky1ejs"; repo = "pr-bar"; scope = "repository"; };
  # The worked example in docs/mac-studio.md's "Onboarding a repository",
  # as its step 4 writes it: a made-up public repository on a personal
  # account, of ky1ejs/pillar's shape, at repository scope, on Cut's
  # profile, with both caches and no Docker. Its label is the one
  # ./workflow-template.yml names. The runbook and these must match.
  example = {
    owner = "ky1ejs";
    repo = "example-app";
    scope = "repository";
    label = "example-mac";
    profile = "ios";
    priority = 5;
    maxSlots = 1;
    public = true;
    allowPublicRepositories = true;
    maxJobSeconds = 60 * 60;
    caches = [ "swiftpm" "compilation" ];
    services = null;
  };
  onboarded = s: withEntry "example" example (allowRepositoryScope s);

  cases = {
    "Cut alone passes" = { change = s: s; expect = null; };

    # The task's five.
    "more than 2 slots" = {
      change = s: s // { slots = 3; };
      expect = "slots must be 1 or 2";
    };
    "a repository listed twice, in another case" = {
      change = withEntry "cut2" (other // { owner = "Cut-Watch"; repo = "CUT"; });
      expect = "a repository is listed twice: cut-watch/cut";
    };
    "an unknown image profile" = {
      change = withCut (e: e // { profile = "android"; });
      expect = "unknown image profile";
    };
    "a services port of 10000" = {
      change = withCut (e: e // { services = e.services // { ports = e.services.ports ++ [ 10000 ]; }; });
      expect = "each of services.ports must be under 10000";
    };
    "an entry for ky1ejs/homelab" = {
      change = withEntry "homelab" (other // { owner = "ky1ejs"; repo = "homelab"; label = "homelab"; });
      expect = "no entry may serve ky1ejs/homelab or ky1ejs/kylejs-macOS-bootstrap, which the Studio and the NAS deploy as root (homelab)";
    };
    "an entry for kylejs-macOS-bootstrap" = {
      change = withEntry "bootstrap" (other // { owner = "ky1ejs"; repo = "kylejs-macOS-bootstrap"; label = "bootstrap"; });
      expect = "which the Studio and the NAS deploy as root (bootstrap)";
    };

    # The rest of DESIGN.md section 8's, and the shape's own.
    # The scheduler serves several entries (HOMELAB-8); repository scope
    # only with allowRepositoryScope. Cut's entry must be there: the
    # heartbeat reports its health.
    "a second entry passes" = {
      change = withEntry "pr-bar" other;
      expect = null;
    };
    "an entry's own job limit passes" = {
      change = withCut (e: e // { maxJobSeconds = 3600; });
      expect = null;
    };
    "Cut with no services passes" = {
      change = withCut (e: e // { services = null; });
      expect = null;
    };
    "a second entry at repository scope" = {
      change = withEntry "pr-bar" (removeAttrs other [ "group" ] // { scope = "repository"; });
      expect = ''scope = "repository" needs allowRepositoryScope'';
    };
    "no entry" = {
      change = s: s // { repositories = { }; };
      expect = "repositories must hold cut, the entry for cut-watch/cut";
    };
    "no cut entry, another in its place" = {
      change = s: s // { repositories = { pr-bar = other; }; };
      expect = "repositories must hold cut, the entry for cut-watch/cut";
    };
    "a cut entry for another repository" = {
      change = withCut (e: e // { repo = "cut-two"; services = null; });
      expect = "repositories must hold cut, the entry for cut-watch/cut";
    };
    "a scheduler setting, which no longer exists" = {
      change = s: s // { scheduler = false; };
      expect = "unknown settings: scheduler";
    };
    # Accepted since the key holder answers the scheduler's reads and its
    # cleanup (Orca HOMELAB-D9; HOMELAB-28, HOMELAB-30, HOMELAB-32).
    "allowRepositoryScope on, with Cut alone, passes" = {
      change = allowRepositoryScope;
      expect = null;
    };
    "a repository-scope entry with allowRepositoryScope passes" = {
      change = s: withEntry "prbar" repoEntry (allowRepositoryScope s);
      expect = null;
    };
    "an allowRepositoryScope that is not a boolean" = {
      change = s: s // { allowRepositoryScope = "yes"; };
      expect = "allowRepositoryScope must be true or false";
    };
    "a repository-scope entry with allowRepositoryScope a string" = {
      change = s: withEntry "prbar" repoEntry (s // { allowRepositoryScope = "true"; });
      expect = ''scope = "repository" needs allowRepositoryScope (DESIGN.md D1) (prbar)'';
    };
    # The runbook's walk (docs/mac-studio.md, "Onboarding a repository"):
    # its step 4 entry passes with allowRepositoryScope and fails without
    # it, and each public-repository rule it states refuses a slip.
    "the runbook's example entry, with allowRepositoryScope, passes" = {
      change = onboarded;
      expect = null;
    };
    "the runbook's example entry, without allowRepositoryScope" = {
      change = withEntry "example" example;
      expect = ''scope = "repository" needs allowRepositoryScope (DESIGN.md D1) (example)'';
    };
    "the runbook's example entry, public without Kyle's flag" = {
      change = s: withEntry "example" (example // { allowPublicRepositories = false; }) (allowRepositoryScope s);
      expect = "public must equal allowPublicRepositories";
    };
    "the runbook's example entry, with a cache of another kind" = {
      change = s: withEntry "example" (example // { caches = [ "swiftpm" "derived-data" ]; }) (allowRepositoryScope s);
      expect = ''caches may hold only "swiftpm" and "compilation" (example)'';
    };
    # A public entry's caches are its own setting, as a private one's are:
    # the runner is what keeps its jobs from changing them (./runner).
    "the runbook's example entry, with one cache" = {
      change = s: withEntry "example" (example // { caches = [ "swiftpm" ]; }) (allowRepositoryScope s);
      expect = null;
    };
    "the runbook's example entry, with no caches" = {
      change = s: withEntry "example" (example // { caches = [ ]; }) (allowRepositoryScope s);
      expect = null;
    };
    "the runbook's example entry, with Docker" = {
      change = s: withEntry "example" (example // { services = cut.services; }) (allowRepositoryScope s);
      expect = "only Cut's entry may set services";
    };
    "the runbook's example entry, on Cut's label" = {
      change = s: withEntry "example" (example // { label = "cut-mac"; }) (allowRepositoryScope s);
      expect = "each entry's label must be unique: cut-mac";
    };
    "the runbook's example entry, with a runner group" = {
      change = s: withEntry "example" (example // { group = "example"; }) (allowRepositoryScope s);
      expect = "group is set exactly when the scope is organization";
    };
    "the runbook's example entry, on a profile no one defined" = {
      change = s: withEntry "example" (example // { profile = "linux"; }) (allowRepositoryScope s);
      expect = "unknown image profile";
    };
    # The key holder never serves the two deployed repositories (HOMELAB-18),
    # at repository scope too, whatever allowRepositoryScope says.
    "a repository-scope entry for ky1ejs/homelab" = {
      change = withEntry "homelab" (repoEntry // { repo = "homelab"; label = "homelab"; });
      expect = "no entry may serve ky1ejs/homelab or ky1ejs/kylejs-macOS-bootstrap, which the Studio and the NAS deploy as root (homelab)";
    };
    "a repository-scope entry for kylejs-macOS-bootstrap, in another case" = {
      change = withEntry "bootstrap" (repoEntry // { owner = "Ky1ejs"; repo = "KYLEJS-macos-bootstrap"; label = "bootstrap"; });
      expect = "which the Studio and the NAS deploy as root (bootstrap)";
    };
    "a repository-scope entry for ky1ejs/homelab, with allowRepositoryScope" = {
      change = s: withEntry "homelab" (repoEntry // { repo = "homelab"; label = "homelab"; }) (allowRepositoryScope s);
      expect = "no entry may serve ky1ejs/homelab or ky1ejs/kylejs-macOS-bootstrap, which the Studio and the NAS deploy as root (homelab)";
    };
    "a repository-scope entry for kylejs-macOS-bootstrap, in another case, with allowRepositoryScope" = {
      change = s: withEntry "bootstrap" (repoEntry // { owner = "KY1EJS"; repo = "kylejs-macOS-Bootstrap"; label = "bootstrap"; })
        (allowRepositoryScope s);
      expect = "which the Studio and the NAS deploy as root (bootstrap)";
    };
    # One App, ci-der, whose key only the key holder holds: no entry names
    # one (Orca HOMELAB-D9).
    "an entry that still names an App" = {
      change = withCut (e: e // { app = "ci-der"; });
      expect = "an entry names no App: there is one, ci-der, whose key only the key holder holds (Orca HOMELAB-D9); remove app (cut)";
    };
    "a second entry that names an App" = {
      change = withEntry "pr-bar" (other // { app = "pr-bar-runners"; });
      expect = "(Orca HOMELAB-D9); remove app (pr-bar)";
    };
    "repository scope" = {
      change = withCut (e: removeAttrs e [ "group" ] // { scope = "repository"; });
      expect = ''scope = "repository" needs allowRepositoryScope'';
    };
    "an unknown scope" = {
      change = withCut (e: e // { scope = "enterprise"; });
      expect = ''scope must be "organization" or "repository" (cut)'';
    };
    "organisation scope with no group" = {
      change = withCut (e: removeAttrs e [ "group" ]);
      expect = "group is set exactly when the scope is organization";
    };
    "a label twice, in another case" = {
      change = withEntry "pr-bar" (other // { label = "CUT-MAC"; });
      expect = "each entry's label must be unique: cut-mac";
    };
    "public without allowPublicRepositories" = {
      change = withCut (e: e // { public = true; });
      expect = "public must equal allowPublicRepositories";
    };
    "allowPublicRepositories on a private repository" = {
      change = withCut (e: e // { allowPublicRepositories = true; });
      expect = "public must equal allowPublicRepositories";
    };
    "an empty label" = { change = withCut (e: e // { label = ""; }); expect = "none empty (cut)"; };
    "a misspelt services key" = {
      change = withCut (e: e // { services = { port = [ 2375 ]; inherit (e.services) composeFile; }; });
      expect = "services must be { ports; composeFile; }";
    };
    "no services ports" = { change = withCut (e: e // { services = e.services // { ports = [ ]; }; }); expect = "at least one port"; };
    "no Compose file" = { change = withCut (e: e // { services = removeAttrs e.services [ "composeFile" ]; }); expect = "and a Compose file"; };
    # An entry's name is in its cache folders, <kind>-<entry>-<slot>.
    "an entry named .." = { change = withEntry ".." other; expect = "starting with '-' (..)"; };
    "an entry named with a slash" = { change = withEntry "a/b" other; expect = "starting with '-' (a/b)"; };
    "an entry named starting with -" = { change = withEntry "-x" other; expect = "starting with '-' (-x)"; };
    "an entry with an empty name" = { change = withEntry "" other; expect = "starting with '-' ()"; };
    "an entry named pr-bar.2_x passes" = { change = withEntry "pr-bar.2_x" other; expect = null; };
    "an owner of .." = { change = withCut (e: e // { owner = ".."; }); expect = "not starting with '-' (cut)"; };
    "a repo of ." = { change = withCut (e: e // { repo = "."; }); expect = "not starting with '-' (cut)"; };
    "an owner with a slash" = { change = withCut (e: e // { owner = "cut-watch/x"; }); expect = "not starting with '-' (cut)"; };
    "a repo with dots, a leading one too, passes" = { change = withEntry "pr-bar" (other // { repo = ".pr.bar_x-2"; }); expect = null; };
    "an empty Compose file" = { change = withCut (e: e // { services = e.services // { composeFile = ""; }; }); expect = "and a Compose file"; };
    "services that are not a set" = { change = withCut (e: e // { services = "yes"; }); expect = "services must be"; };
    "a required attribute missing" = {
      change = withCut (e: removeAttrs e [ "label" ]);
      expect = "each entry needs owner, repo, scope, label, profile and priority, none empty (cut)";
    };
    "an attribute the shape does not have" = {
      change = withCut (e: e // { enabled = true; });
      expect = "unknown repository attributes: cut.enabled";
    };
    "a priority that is not an integer" = {
      change = withCut (e: e // { priority = "high"; });
      expect = "priority must be an integer";
    };
    "maxSlots over slots" = {
      change = withCut (e: e // { maxSlots = 3; });
      expect = "maxSlots must be between 1 and slots";
    };
    # The entry's own job limit, for ./runner (HOMELAB-5).
    "a job limit of 0" = {
      change = withCut (e: e // { maxJobSeconds = 0; });
      expect = "maxJobSeconds must be a whole number of seconds over 0 (cut)";
    };
    "a job limit that is not a number" = {
      change = withCut (e: e // { maxJobSeconds = "2h"; });
      expect = "maxJobSeconds must be a whole number of seconds over 0";
    };
    "an unknown cache" = {
      change = withCut (e: e // { caches = [ "swiftpm" "npm" ]; });
      expect = ''caches may hold only "swiftpm" and "compilation"'';
    };
    "services on another entry" = {
      change = withEntry "pr-bar" (other // { services = cut.services; });
      expect = "only Cut's entry may set services";
    };
    # Image profiles (DESIGN.md section 9). Each names its own Xcode.
    "a third profile on another Xcode" = {
      change = withProfile "tvos" { image = "ci-tvos"; xcode = "26.4"; tools = [ "metal" ]; };
      expect = null;
    };
    "a profile with no xcode" = {
      change = withProfile "macos" (removeAttrs settings.profiles.macos [ "xcode" ]);
      expect = "each profile needs its xcode version, such as \"27.1\" (macos)";
    };
    "an xcode that is not a version" = {
      change = withProfile "macos" (settings.profiles.macos // { xcode = "latest"; });
      expect = "each profile needs its xcode version";
    };
    "a profile with no image" = {
      change = withProfile "macos" (removeAttrs settings.profiles.macos [ "image" ]);
      expect = "each profile's image must be a Tart name";
    };
    "an image ending in -prev" = {
      change = withProfile "macos" (settings.profiles.macos // { image = "cut-ci-prev"; });
      expect = "not ending in -new, -prev, -rollback or -<number>";
    };
    "an image ending in a slot number" = {
      change = withProfile "macos" (settings.profiles.macos // { image = "ci-macos-2"; });
      expect = "not ending in -new, -prev, -rollback or -<number>";
    };
    "two profiles with one image" = {
      change = withProfile "macos" (settings.profiles.macos // { image = "cut-ci"; });
      expect = "each profile's image must be its own: cut-ci";
    };
    "an unknown tool" = {
      change = withProfile "macos" (settings.profiles.macos // { tools = [ "fastlane" ]; });
      expect = "a profile's tools may hold only";
    };
    "simslim without a simulator runtime" = {
      change = withProfile "macos" (settings.profiles.macos // { tools = [ "simslim" ]; });
      expect = ''a profile with the "simslim" tool needs "ios-simulator" (macos)'';
    };
    "simslim on a second profile passes" = {
      change = withProfile "macos" (settings.profiles.macos // { tools = [ "simslim" "ios-simulator" ]; });
      expect = null;
    };
    "an empty source" = {
      change = withProfile "macos" (settings.profiles.macos // { source = ""; });
      expect = "a profile's source is an OCI image or null";
    };
    "a profile attribute the shape does not have" = {
      change = withProfile "ios" (settings.profiles.ios // { runtime = "iOS"; });
      expect = "unknown profile attributes: ios.runtime";
    };
    "a profile that is not a set" = {
      change = withProfile "macos" "ci-macos";
      expect = "each profile must be a set";
    };
  };

  # The slots' file (CI_REPOSITORIES) is named in every CI agent's plist, so
  # a change to it drains and restarts both slots on the next apply. Each of
  # these build-only edits must leave it as it is, and change the builders'
  # file instead; `slots` says what the edit must do to the slots' file.
  ios = settings.profiles.ios;
  macos = settings.profiles.macos;
  fileCases = {
    "an Xcode bump leaves the slots' file" = { change = withProfile "ios" (ios // { xcode = "27.2"; }); slots = "same"; };
    "a source for ios leaves the slots' file" = { change = withProfile "ios" (ios // { source = "ghcr.io/x/y:1"; }); slots = "same"; };
    "ios's tools leave the slots' file" = { change = withProfile "ios" (ios // { tools = [ "metal" ]; }); slots = "same"; };
    "an unused profile's edit leaves the slots' file" = { change = withProfile "macos" (macos // { xcode = "26.4"; image = "ci-mac"; }); slots = "same"; };
    "a new unused profile leaves the slots' file" = { change = withProfile "tvos" { image = "ci-tvos"; xcode = "26.4"; }; slots = "same"; };
    "removing an unused profile leaves the slots' file" = { change = s: s // { profiles = removeAttrs s.profiles [ "macos" ]; }; slots = "same"; };
    # What a slot reads does change it, so the cases above can tell.
    "the image of Cut's profile changes the slots' file" = { change = withProfile "ios" (ios // { image = "cut-ci2"; }); slots = "changed"; };
  };
  before = check settings;

  # The key holder's allowlist (./repositories.nix's keyHolder), which it
  # reads from the store: every entry, organisation scope included, with
  # its scope and group, and never the two deployed repositories, whatever
  # the assertions say. `want` is the allowlist the change must give.
  cutAllowed = { owner = "cut-watch"; repo = "cut"; label = "cut-mac"; scope = "organization"; group = "cut-mac"; };
  prBarAllowed = { owner = "ky1ejs"; repo = "pr-bar"; label = "pr-bar-mac"; scope = "repository"; group = null; };
  allowlistCases = {
    "the key holder's allowlist holds Cut's entry, at organisation scope, with Cut alone" = {
      change = s: s;
      want = { slots = 2; repositories = [ cutAllowed ]; };
    };
    "the key holder's allowlist holds a repository-scope entry and an organisation one" = {
      change = withEntry "prbar" repoEntry;
      want = { slots = 2; repositories = [ cutAllowed prBarAllowed ]; };
    };
    "the key holder's allowlist holds a repository-scope entry, with allowRepositoryScope" = {
      change = s: withEntry "prbar" repoEntry (allowRepositoryScope s);
      want = { slots = 2; repositories = [ cutAllowed prBarAllowed ]; };
    };
    "the key holder's allowlist leaves out both deployed repositories, with allowRepositoryScope" = {
      change = s: withEntry "homelab" (repoEntry // { repo = "homelab"; label = "homelab"; })
        (withEntry "bootstrap" (repoEntry // { repo = "kylejs-macOS-bootstrap"; label = "bootstrap"; }) (allowRepositoryScope s));
      want = { slots = 2; repositories = [ cutAllowed ]; };
    };
    "the key holder's allowlist leaves out ky1ejs/homelab and kylejs-macOS-bootstrap" = {
      change = s: withEntry "prbar" repoEntry (withEntry "homelab" (repoEntry // { repo = "homelab"; label = "homelab"; })
        (withEntry "bootstrap" (repoEntry // { owner = "KY1EJS"; repo = "kylejs-macOS-bootstrap"; label = "bootstrap"; }) s));
      want = { slots = 2; repositories = [ cutAllowed prBarAllowed ]; };
    };
    "the key holder's allowlist holds the runbook's example entry, once onboarded" = {
      change = onboarded;
      want = { slots = 2; repositories = [ cutAllowed { owner = "ky1ejs"; repo = "example-app"; label = "example-mac"; scope = "repository"; group = null; } ]; };
    };
    "the key holder's allowlist leaves out ky1ejs/homelab at organisation scope too" = {
      change = withEntry "homelab" (other // { owner = "ky1ejs"; repo = "homelab"; label = "homelab"; });
      want = { slots = 2; repositories = [ cutAllowed ]; };
    };
  };

  # What the slots' file says, as the scheduler and ./runner read it: its
  # allowRepositoryScope, which the scheduler checks a repository-scope
  # entry against, and each entry's scope. No entry carries `app`.
  slotsFileCases = {
    "the slots' file says allowRepositoryScope false, and holds Cut with no app" = {
      change = s: s;
      want = f: (f.allowRepositoryScope or null) == false && lib.attrNames f.repositories == [ "cut" ]
        && !(f.repositories.cut ? app);
    };
    "the slots' file holds a repository-scope entry, with allowRepositoryScope" = {
      change = s: withEntry "prbar" repoEntry (allowRepositoryScope s);
      want = f: (f.allowRepositoryScope or null) == true && f.repositories.prbar.scope == "repository"
        && f.repositories.prbar.group == null && !(f.repositories.prbar ? app);
    };
    # What the runbook's step 5 then reads back: a repository-scope,
    # public entry with its caches and no Docker, and Cut as it was.
    "the slots' file holds the runbook's example entry as written, and Cut unchanged" = {
      change = onboarded;
      want = f: (f.allowRepositoryScope or null) == true
        && f.repositories.example == example // { group = null; }
        && f.repositories.cut == (builtins.fromJSON (builtins.readFile before.file)).repositories.cut
        && lib.attrNames f.profiles == [ "ios" ];
    };
  };
in
lib.mapAttrs (name: c:
  let
    failed = map (a: a.message) (lib.filter (a: !a.assertion) (check (c.change settings)).assertions);
  in {
    inherit failed;
    inherit (c) expect;
    ok = if c.expect == null then failed == [ ] else lib.any (lib.hasInfix c.expect) failed;
  }
) cases
// lib.mapAttrs (name: c:
  let
    after = check (c.change settings);
    slotsSame = after.file == before.file;
    buildsSame = after.buildFile == before.buildFile;
    ok = !buildsSame && (if c.slots == "same" then slotsSame else !slotsSame);
  in {
    inherit ok;
    expect = null;
    failed = lib.optional (!ok) "the slots' file ${if slotsSame then "stayed" else "changed"} and the builders' file ${if buildsSame then "stayed" else "changed"}; expected the slots' ${c.slots} and the builders' changed";
  }
) fileCases
// lib.mapAttrs (name: c:
  let
    got = (check (c.change settings)).keyHolder;
    ok = got == c.want && builtins.fromJSON (builtins.readFile (check (c.change settings)).keyHolderFile) == c.want;
  in {
    inherit ok;
    expect = null;
    failed = lib.optional (!ok) "the allowlist is ${builtins.toJSON got}";
  }
) allowlistCases
// lib.mapAttrs (name: c:
  let
    after = check (c.change settings);
    failed = map (a: a.message) (lib.filter (a: !a.assertion) after.assertions);
    got = builtins.fromJSON (builtins.readFile after.file);
    ok = failed == [ ] && c.want got;
  in {
    inherit ok;
    expect = null;
    failed = failed ++ lib.optional (!ok) "the slots' file is ${builtins.toJSON got}";
  }
) slotsFileCases
