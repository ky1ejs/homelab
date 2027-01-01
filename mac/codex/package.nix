# Keep the other unstable packages on their monthly schedule. Desktop's
# projectless chat path needs fs/createUniqueDirectory, missing in 0.167.1.
# Keep the CLI and its helper binaries at the same release until upstream
# passes test-codex with the phone's legacy workspace request.
{ pkgs, unstable }:
let
  version = "0.180.0";
  commit = "cc8ab2ea5654c15673ca3095fee461c88429a0c3";
  source = builtins.fetchTarball {
    url = "https://codeload.github.com/openai/codex/tar.gz/refs/tags/rust-v${version}";
    sha256 = "sha256-IrqQhxqJkGYSq58Ve0Tm8qFMx3lUIv/nmCOewzOuFM4=";
  };

  # Build just the CLI (including app-server). The release below supplies
  # the matching exec server, V8 host and voice runtime.
  cli = unstable.rustPlatform.buildRustPackage {
    pname = "codex-worker";
    inherit version;
    src = source;
    sourceRoot = "source/codex-rs";
    patches = [ ./worker-workspace.patch ];
    cargoLock = {
      lockFile = "${source}/codex-rs/Cargo.lock";
      allowBuiltinFetchGit = true;
    };
    cargoBuildFlags = [ "--package" "codex-cli" "--bin" "codex" ];
    nativeBuildInputs = with unstable; [ clang cmake gitMinimal pkg-config ];
    buildInputs = with unstable; [ aws-lc libclang oniguruma openssl sqlite zstd ];
    env = {
      CODEX_BUILD_COMMIT = commit;
      STABLE_GIT_COMMIT = commit;
      LIBCLANG_PATH = "${unstable.lib.getLib unstable.libclang}/lib";
      # As in nixpkgs, use lld for long ARM64 branches.
      NIX_CFLAGS_LINK = "-fuse-ld=${unstable.lib.getExe' unstable.lld "ld64.lld"}";
      NIX_CFLAGS_COMPILE = "-Wno-error=character-conversion";
      CARGO_PROFILE_RELEASE_LTO = "false";
      CARGO_PROFILE_RELEASE_DEBUG = "0";
    };
    doCheck = false; # check-mac.yml tests the assembled package.
  };
in
  pkgs.stdenvNoCC.mkDerivation {
    pname = "codex";
    inherit version;
    src = pkgs.fetchurl {
      url = "https://github.com/openai/codex/releases/download/rust-v${version}/codex-package-aarch64-apple-darwin.tar.gz";
      sha256 = "5f97f7d00c22de7823bfd2da5561a0f76c444749b7b0917fd6ffaa33831934b1";
    };
    sourceRoot = ".";
    # Preserve the signatures of the upstream helpers.
    dontFixup = true;
    installPhase = ''
      # The standalone CLI archive omits the host needed for tool calls.
      # Keep the manifest and the executables at their upstream paths.
      mkdir -p "$out"
      cp -R bin codex-package.json codex-path "$out/"
      install -m755 ${cli}/bin/codex "$out/bin/codex"
      if [ -d codex-resources ]; then cp -R codex-resources "$out/"; fi
    '';
    meta.platforms = [ "aarch64-darwin" ];
  }
