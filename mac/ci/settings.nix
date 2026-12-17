# mac/ci's settings: the slots and the repositories they serve, in the shape
# mac/ci/DESIGN.md section 8 gives. Plain data, so ./test-config can evaluate
# ./repositories.nix's checks against variants of it without nix-darwin.
# ./default.nix reads it, and ./repositories.nix checks it and writes the
# repositories to a JSON file in the Nix store for scripts to read.
#
# Nothing here is a secret. Each App's client ID and key stay files in
# worker's home (docs/mac-studio.md, "iOS CI", step 4); an entry names its
# App, never a path to its key.
{
  # DESIGN.md section 11's switch: off runs today's path, one entry whose
  # values feed the runner's CI_* variables. ./repositories.nix refuses true
  # until HOMELAB-8 builds the scheduler.
  scheduler = false;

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
  # For every slot: DESIGN.md gives no per-entry limit.
  maxJobSeconds = 2 * 60 * 60;
  # How long a runner waits for a job before the slot checks it with GitHub
  # and, if it has none, starts again with a fresh VM. Catches a slot whose
  # VM hung or lost its network while it waited.
  maxIdleSeconds = 2 * 60 * 60;

  # D1 (DESIGN.md): repository-level registration only through the key
  # holder, HOMELAB-18, which is not built. ./repositories.nix refuses true
  # until it is, and refuses `scope = "repository"` without it.
  allowRepositoryScope = false;

  # The images the slots clone (DESIGN.md section 9). An entry names one by
  # its key. `ios` is `cut-ci`, today's image, in both modes, so turning the
  # scheduler on never renames it. HOMELAB-9 adds `macos`.
  profiles = {
    ios = { image = "cut-ci"; };
  };

  # One entry per repository served. Each takes:
  #   owner, repo        the GitHub repository
  #   app                the GitHub App that registers its runners (DESIGN.md
  #                      section 2), whose key the runner picks by this name
  #   scope              "organization" or "repository"
  #   group              the runner group; organisation scope only, and
  #                      required there
  #   label              the label its workflows name; unique across entries
  #   profile            a key of `profiles`
  #   priority           breaks ties between entries that waited as long
  #   maxSlots           the most slots it takes while another entry has
  #                      demand; default slots - 1 (DESIGN.md section 7)
  #   public             whether the repository is public; default false
  #   allowPublicRepositories
  #                      Kyle's per-entry permission for a public repository
  #                      (D2); default false, and must equal `public`
  #   caches             kinds of cache kept between its jobs: "swiftpm"
  #   services           { ports; composeFile; } for a Linux VM with Docker
  #                      beside each job, or null for none. Cut's alone: the
  #                      one services image is built from Cut's Compose file
  repositories = {
    cut = {
      owner = "cut-watch";
      repo = "cut";
      app = "cut-mac-runners";
      scope = "organization";
      group = "cut-mac";
      # Cut's workflows run iOS jobs on { group: cut-mac, labels: cut-mac }.
      label = "cut-mac";
      profile = "ios";
      priority = 10;
      maxSlots = 1;
      public = false;
      allowPublicRepositories = false;
      caches = [ "swiftpm" ];
      services = {
        # Docker's API, then the ports backend/docker-compose.yaml in Cut
        # publishes: Postgres, Redis, the S3 API. The job sees each on its
        # own localhost at the same number. On the host's bridge address,
        # slot N's copy of port P listens on N * 10000 + P, so each must be
        # under 10000.
        ports = [ 2375 5432 6379 9000 ];
        # Where build-services-image reads the images to preload: main's
        # copy, from worker's clone of Cut (mac/claude).
        composeFile = "backend/docker-compose.yaml";
      };
    };
  };
}
