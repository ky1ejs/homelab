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
      url = "https://github.com/openai/codex/releases/download/rust-v${version}/codex-aarch64-apple-darwin.tar.gz";
      sha256 = "831d567bcae971710c6f8ea876dc25c386d25b1f4c9149fad421e506ab5ade8a";
    };
    sourceRoot = ".";
    # Preserve the upstream Mach-O signature.
    dontFixup = true;
    installPhase = ''
      install -Dm755 codex-aarch64-apple-darwin "$out/bin/codex"
    '';
    meta.platforms = [ "aarch64-darwin" ];
  }
