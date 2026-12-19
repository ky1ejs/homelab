# The CI scheduler, ./cmd/ci-scheduler. Its own file so CI can build it on
# Linux (mac/flake.nix's packages.x86_64-linux), which checks vendorHash and
# the build without a Mac; ../default.nix builds the same file for the mac
# studio, as mac/diag-mcp/package.nix does for its server.
#
# vendorHash covers go.sum's modules: only deadcode's, a tool that is
# never linked in (go.mod). After a change to go.mod, set it to
# lib.fakeHash, build, and copy the hash the error gives.
{ lib, buildGo127Module }:

buildGo127Module {
  pname = "ci-scheduler";
  version = "0.1.0";

  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.unions [
      ./go.mod
      ./go.sum
      (lib.fileset.fileFilter (f: f.hasExt "go") ./.)
    ];
  };

  vendorHash = "sha256-UH98vmtI94rG59HmFPo39dX2uOtW4w/YQYswpjMde1U=";

  subPackages = [ "cmd/ci-scheduler" ];
  env.CGO_ENABLED = "0";
  ldflags = [ "-s" "-w" ];
  # CI runs the tests (check-mac.yml), with the race detector and in three
  # time zones.
  doCheck = false;

  meta.mainProgram = "ci-scheduler";
}
