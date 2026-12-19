# The Beszel agent release the mac studio runs. It must be the hub's own
# version: monitoring/docker-compose.yml pins the hub and the NAS's agent at
# the same tag, and check-mac.yml fails when this version differs from it.
# Upgrade all three in one change.
#
# ./package.nix builds the agent from this tag's source with ./patches
# applied. `hash` is the source tree's, as fetchFromGitHub unpacks it, and
# `vendorHash` covers its Go modules. After a version change, set both to
# "" (Nix reads an empty hash as a fake one and warns), build
# (`nix build ./mac#packages.x86_64-linux.beszel-agent` does it on Linux),
# and copy each hash the errors give, one at a time.
{
  version = "0.21.0";
  hash = "sha256-/9vY7dY+pwPKj3cT3zXUJEu+FVFMYdT5xmlTTWjTsQ8=";
  vendorHash = "sha256-xQToxS84d3xF+3ebpj6+010dqrRaNkRkGLh+tJpyttA=";
}
