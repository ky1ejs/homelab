{
  # The Mac Studio, as code. One host, `mac-studio`, applied on the Mac with
  # `mac/apply` (or `sudo darwin-rebuild switch --flake ~/homelab/mac#mac-studio`).
  # docs/mac-studio.md is the runbook: day one, what this config does not do, and
  # the decisions still open.
  #
  # The base host is phase 1 of the setup plan in the decision record, mac/ci
  # is phase 2, Cut's iOS CI, mac/claude is phase 3, Claude Remote
  # Control, and mac/colima is phase 4, Linux containers. The model server is
  # phase 5.
  description = "nix-darwin config for the homelab Mac Studio";

  # Inputs are fetched by plain git and from the NixOS channel server, not by
  # `github:` references. `github:` goes through api.github.com, which rate-limits
  # anonymous callers, and CI fetches this flake on every run.
  inputs = {
    nixpkgs.url = "https://channels.nixos.org/nixpkgs-26.05-darwin/nixexprs.tar.xz";

    # Only for claude-code (mac/claude), Tart and Softnet (mac/ci), and idb's
    # client and its Python (mac/idb): 26.05's are older than they need.
    # Everything else stays on the release.
    nixpkgs-unstable.url = "https://channels.nixos.org/nixpkgs-unstable/nixexprs.tar.xz";

    nix-darwin = {
      url = "git+https://github.com/nix-darwin/nix-darwin?ref=nix-darwin-26.05&shallow=1";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  # Dotfiles (fish, starship, git) are not here. They live in
  # kylejs-macOS-bootstrap, which the Studio checks out and links with its
  # link.sh, the same files the laptop links (docs/mac-studio.md, day one).
  outputs = { self, nixpkgs, nixpkgs-unstable, nix-darwin }: {
    # The locked darwin-rebuild, for the first switch, before one is installed:
    # `sudo nix run ~/homelab/mac#darwin-rebuild -- switch --flake ~/homelab/mac#mac-studio`.
    # mac/apply does this when it finds no darwin-rebuild.
    packages.aarch64-darwin.darwin-rebuild = nix-darwin.packages.aarch64-darwin.darwin-rebuild;

    # One package for the launch agent, worker's shell and the macOS test.
    packages.aarch64-darwin.codex = import ./codex/package.nix {
      pkgs = nixpkgs.legacyPackages.aarch64-darwin;
      unstable = nixpkgs-unstable.legacyPackages.aarch64-darwin;
    };

    # The diagnostics connector's server (mac/diag-mcp), built on Linux so
    # check-mac.yml can check its vendorHash and build without a Mac. The
    # mac studio builds the same package.nix for itself.
    packages.x86_64-linux.mac-diag-mcp =
      nixpkgs.legacyPackages.x86_64-linux.callPackage ./diag-mcp/package.nix { };

    # The CI scheduler (mac/ci/scheduler), for the same check. The mac
    # studio builds the same package.nix for its dev.kylejs.ci-scheduler
    # agent, which every apply installs (mac/ci/default.nix).
    packages.x86_64-linux.ci-scheduler =
      nixpkgs.legacyPackages.x86_64-linux.callPackage ./ci/scheduler/package.nix { };

    # The CI feed's server (mac/ci-feed), for the same check. The mac
    # studio builds the same package.nix for its mac-ci-feed daemon.
    packages.x86_64-linux.mac-ci-feed =
      nixpkgs.legacyPackages.x86_64-linux.callPackage ./ci-feed/package.nix { };

    # The Beszel agent (mac/beszel), for the same check: both of its hashes,
    # that its patches apply and that its CPU tests pass. The mac studio
    # builds the same package.nix for its beszel-agent daemon.
    packages.x86_64-linux.beszel-agent =
      nixpkgs.legacyPackages.x86_64-linux.callPackage ./beszel/package.nix {
        release = import ./beszel/release.nix;
      };

    darwinConfigurations.mac-studio = nix-darwin.lib.darwinSystem {
      specialArgs = {
        inherit nixpkgs-unstable;
        studioCodex = self.packages.aarch64-darwin.codex;
      };
      modules = [
        ./hosts/mac-studio.nix
        {
          # nix-darwin records the flake's revision, so `darwin-version` says
          # which commit is applied. A dirty tree reports `<rev>-dirty`.
          system.configurationRevision = self.rev or self.dirtyRev or null;
        }
      ];
    };
  };
}
