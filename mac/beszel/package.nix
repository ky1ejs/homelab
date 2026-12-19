# The Beszel agent, built from the release's source with ./patches applied.
# nixpkgs-unstable has a newer agent than the hub, and 26.05 an older one;
# the hub's protocol moves with its version, so this follows the hub's pin
# instead (./release.nix).
#
# Built from source, not the release's prebuilt binary, for the patches.
# Both fix the CPU reading on macOS, which 0.21.0 froze at 0% for weeks:
# the all-core idle counter macOS keeps is 32-bit, and on the mac studio's
# 18 cores it wraps about every 28 days.
# - cpu-baseline-reset.patch is upstream's own fix (henrygd/beszel commit
#   d8b4191, in 0.21.1): a sample whose total runs backwards becomes the
#   next sample's baseline, so a wrap costs one 0% sample, not the weeks
#   until the counter passes its old value. Drop it when the hub moves to
#   0.21.1 or later.
# - darwin-per-core-cpu-times.patch is not upstream: on macOS it totals the
#   per-core counters, which last about 497 days, so the wrap costs no sample
#   at all. Drop it if upstream takes it; otherwise check it still applies at
#   each upgrade.
#
# Its own file so CI can build it on Linux (mac/flake.nix's
# packages.x86_64-linux.beszel-agent), which checks both hashes, that the
# patches apply and that the CPU tests pass, without a Mac. ./default.nix
# builds the same file for the mac studio, where the tests run on macOS.
{ lib, buildGo127Module, fetchFromGitHub, release }:

buildGo127Module {
  pname = "beszel-agent";
  inherit (release) version vendorHash;

  src = fetchFromGitHub {
    owner = "henrygd";
    repo = "beszel";
    tag = "v${release.version}";
    inherit (release) hash;
  };

  patches = [
    ./patches/cpu-baseline-reset.patch
    ./patches/darwin-per-core-cpu-times.patch
  ];

  # Upstream's release build (.goreleaser.yml): no cgo, stripped.
  subPackages = [ "internal/cmd/agent" ];
  env.CGO_ENABLED = "0";
  ldflags = [ "-s" "-w" ];

  # The CPU tests, patched ones included; one takes the macOS path on any
  # host, so CI's Linux build checks it too. Upstream's tests need its
  # `testing` build tag, and the rest of the package's open sockets and
  # write files that a build sandbox refuses.
  checkPhase = ''
    runHook preCheck
    go test -tags testing \
      -run '^(TestGetAllBusy|TestCpuMetrics.*|TestSumCpuTimes|TestHostCpuTimes.*)$' \
      ./agent
    runHook postCheck
  '';

  # Upstream names the program after its folder; the launchd job and the
  # version check expect upstream's release name.
  postInstall = ''
    mv $out/bin/agent $out/bin/beszel-agent
  '';

  # The binary runs and reports this release.
  doInstallCheck = true;
  installCheckPhase = ''
    runHook preInstallCheck
    reported="$($out/bin/beszel-agent --version)"
    if [ "$reported" != ${lib.escapeShellArg "beszel-agent ${release.version}"} ]; then
      echo "beszel-agent reports '$reported', expected ${release.version}" >&2
      exit 1
    fi
    runHook postInstallCheck
  '';

  meta = {
    description = "Beszel's agent: host metrics for the hub on the NAS";
    homepage = "https://github.com/henrygd/beszel";
    license = lib.licenses.mit;
    platforms = [ "aarch64-darwin" "x86_64-linux" ];
    mainProgram = "beszel-agent";
  };
}
