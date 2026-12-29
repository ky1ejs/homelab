# mac/ci's settings: the slots and the repositories they serve, in the shape
# mac/ci/DESIGN.md section 8 gives. Plain data, so ./test-config can evaluate
# ./repositories.nix's checks against variants of it without nix-darwin.
# ./default.nix reads it, and ./repositories.nix checks it and writes two
# JSON files in the Nix store: the slots' (CI_REPOSITORIES), with only what
# a slot reads, and the image builders' (CI_BUILD_CONFIG), with every
# profile in full, so an edit to a profile restarts no slot.
#
# Nothing here is a secret, and no entry names an App: there is one,
# ci-der, whose client ID and key only the key holder holds (Orca
# HOMELAB-D9, docs/mac-studio.md, "The key holder").
{
  # Apple's licence allows two macOS VMs at once. ./repositories.nix refuses
  # more.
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
  # For every entry that sets no maxJobSeconds of its own.
  maxJobSeconds = 2 * 60 * 60;
  # How long a runner waits for a job before the slot checks it with GitHub
  # and, if it has none, starts again with a fresh VM. Catches a slot whose
  # VM hung or lost its network while it waited.
  maxIdleSeconds = 2 * 60 * 60;

  # D1 (DESIGN.md): repository-level registration only through the key
  # holder (./key-holder), which registers, reads for the scheduler and
  # deletes at either scope, so the scheduler's cleanup removes a
  # repository-scope runner left registered (DESIGN.md section 1, Orca
  # HOMELAB-D9). ./repositories.nix refuses `scope = "repository"` without
  # it, and an entry for ky1ejs/homelab or kylejs-macOS-bootstrap whatever
  # it says. True onboards nothing: a repository-scope entry is Kyle's to
  # add. The slots' file carries it, so flipping it restarts both slots.
  # Kyle's line, set for Pillar's entry below: his go-ahead is Orca
  # HOMELAB-D18 option B.
  allowRepositoryScope = true;

  # The images the slots clone (DESIGN.md section 9). An entry names one by
  # its key; `build-image <key>` builds it. Each takes:
  #   image    the Tart image it builds and the slots clone. A build keeps
  #            the one it replaces as <image>-prev for `build-image
  #            --rollback <key>`
  #   xcode    the Xcode version selected in it, which its source must hold
  #            at /Applications/Xcode_<xcode>.app. Each profile has its own
  #   source   the OCI image it starts from, or null for Cirrus Labs' Xcode
  #            image for the host's macOS and `xcode`. A guest's macOS must
  #            not be newer than the host's
  #   tools    what ./image-setup bakes in beyond the common macOS tooling
  #            (Xcode, the Docker CLI, the runner): any of "metal",
  #            "ios-simulator", "xcodegen", "apollo-ios-cli", "periphery",
  #            "simslim". "simslim" slims every simulator a job of any entry
  #            on the profile makes, as mac/simslim does the sessions', and
  #            needs "ios-simulator"
  profiles = {
    # Cut's. `cut-ci`, the image from before the scheduler, so the change
    # to it renamed nothing. Its Xcode is the host's (mac/xcode-version), and
    # its tools are everything Cut's jobs would otherwise download, and
    # simslim, for Cut's and Pillar's simulators alike.
    ios = {
      image = "cut-ci";
      xcode = builtins.replaceStrings [ "\n" ] [ "" ] (builtins.readFile ../xcode-version);
      source = null;
      tools = [ "metal" "ios-simulator" "xcodegen" "apollo-ios-cli" "periphery" "simslim" ];
    };
    # For a macOS app: no simulator runtime and no consumer's tools, which
    # its workflows install. No entry uses it yet. Whether Cirrus Labs
    # publishes this tag is unverified (DESIGN.md section 9); a Tahoe guest
    # runs on a Golden Gate host.
    macos = {
      image = "ci-macos";
      xcode = "26.6";
      source = "ghcr.io/cirruslabs/macos-tahoe-xcode:26.6";
      tools = [ ];
    };
  };

  # One entry per repository served. Each takes:
  #   owner, repo        the GitHub repository, on which ci-der is
  #                      installed (DESIGN.md section 2). An entry names no
  #                      App: ./repositories.nix refuses `app`
  #   scope              "organization" or "repository"
  #   group              the runner group; organisation scope only, and
  #                      required there
  #   label              the label its workflows name; unique across entries
  #   profile            a key of `profiles`
  #   priority           breaks ties between entries that waited as long
  #   maxSlots           the most slots it takes while another entry has
  #                      demand; default slots - 1 (DESIGN.md section 7)
  #   public             whether the repository is public; default false. A
  #                      public entry's caches are read-only to its jobs and
  #                      saved only from a push to its default branch or a
  #                      scheduled run on it, whose workflow calls
  #                      another of its own by path
  #                      (DESIGN.md section 10)
  #   allowPublicRepositories
  #                      Kyle's per-entry permission for a public repository
  #                      (D2); default false, and must equal `public`
  #   maxJobSeconds      optional: how long one of its jobs may run before the
  #                      slot stops its VM; default the slots' maxJobSeconds
  #   caches             kinds of cache kept between its jobs: "swiftpm",
  #                      the package clones, and "compilation", Xcode's
  #                      compilation cache, for builds that read
  #                      CI_COMPILATION_CACHE (./runner). A private entry
  #                      has one of each per slot, which every job saves; a
  #                      public one's are shared by both slots, and see
  #                      `public`. default [ ], none
  #   services           { ports; composeFile; } for a Linux VM with Docker
  #                      beside each job, or null for no VM and no Docker
  #                      (./runner, for a named entry). Its image is
  #                      <entry>-services, which `build-services-image
  #                      <entry>` builds from the Compose file on main in
  #                      worker's ~/code/<repo>. Cut's alone for now: a
  #                      second entry's Docker is a decision (DESIGN.md
  #                      section 8)
  repositories = {
    cut = {
      owner = "cut-watch";
      repo = "cut";
      scope = "organization";
      group = "cut-mac";
      # Cut's workflows run iOS jobs on { group: cut-mac, labels: cut-mac }.
      label = "cut-mac";
      profile = "ios";
      priority = 10;
      maxSlots = 1;
      public = false;
      allowPublicRepositories = false;
      caches = [ "swiftpm" "compilation" ];
      services = {
        # Docker's API, then the ports backend/docker-compose.yaml in Cut
        # publishes: Postgres, Redis, the S3 API. The job sees each on its
        # own localhost at the same number. On the host's bridge address,
        # slot N's copy of port P listens on N * 10000 + P, so each must be
        # under 10000.
        ports = [ 2375 5432 6379 9000 ];
        # Where build-services-image reads the images to preload: main's
        # copy, from worker's clone of Cut at ~/code/cut (mac/claude).
        composeFile = "backend/docker-compose.yaml";
      };
    };
    # ky1ejs/pillar: public, on a personal account, so repository scope.
    # Orca HOMELAB-D18 option B put the entry in before DESIGN.md section
    # 12 items 13 and 14, which were checked on Pillar itself on
    # 2026-12-19 (section 6, "Checked on Pillar"). No Pillar
    # workflow names pillar-mac yet, and its MAC_CI_RUNNER variable,
    # `github`, keeps its own runs on GitHub's runners once its workflows
    # get the template's `runner` job. Neither stops a fork's run,
    # whose edited runs-on never reads the variable: the scheduler's trust
    # test, the hold and Pillar's fork-approval setting do (section 6).
    # A fork run waiting for approval holds nothing; an approved one holds
    # Pillar until the run ends: cancelled, or failed by GitHub when its
    # queued job reaches 24 hours.
    pillar = {
      owner = "ky1ejs";
      repo = "pillar";
      scope = "repository";
      label = "pillar-mac";
      # .xcode-version 27.1, mac/xcode-version's.
      profile = "ios";
      priority = 5;
      maxSlots = 1;
      public = true;
      # Kyle's line: his go-ahead is Orca HOMELAB-D18 option B.
      allowPublicRepositories = true;
      # Over ci.yml's test-ios, at 45 minutes. dead-code.yml's
      # dead-code-ios sets no timeout, so GitHub's six hours would apply
      # and this hour is its limit here. testflight.yml's upload (60
      # minutes) signs a build and stays on GitHub's runners.
      maxJobSeconds = 60 * 60;
      # Filled only by pushes to Pillar's main and scheduled runs on it
      # (DESIGN.md D13).
      caches = [ "swiftpm" "compilation" ];
      services = null;
    };
  };
}
