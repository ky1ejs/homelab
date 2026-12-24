# Keep the other unstable packages on their monthly schedule. Desktop's
# projectless chat path needs fs/createUniqueDirectory, missing in 0.167.1.
# Use nixpkgs again automatically once the locked package catches up.
{ pkgs, unstable }:
let
  version = "0.180.0";
in
if pkgs.lib.versionAtLeast unstable.codex.version version then
  unstable.codex
else
  pkgs.stdenvNoCC.mkDerivation {
    pname = "codex";
    inherit version;
    src = pkgs.fetchurl {
      url = "https://github.com/openai/codex/releases/download/rust-v${version}/codex-package-aarch64-apple-darwin.tar.gz";
      sha256 = "5f97f7d00c22de7823bfd2da5561a0f76c444749b7b0917fd6ffaa33831934b1";
    };
    sourceRoot = ".";
    # Preserve the upstream Mach-O signature.
    dontFixup = true;
    installPhase = ''
      # The standalone CLI archive omits the host needed for tool calls.
      # Keep the manifest and the executables at their upstream paths.
      mkdir -p "$out"
      cp -R bin codex-package.json codex-path "$out/"
      if [ -d codex-resources ]; then cp -R codex-resources "$out/"; fi
    '';
    meta.platforms = [ "aarch64-darwin" ];
  }
