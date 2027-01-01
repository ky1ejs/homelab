# The development iPhone cabled to the mac studio, shared by worker's
# sessions through `iphone` (./iphone).
#
# An iPhone 15 Pro stays plugged in to the mac studio for sessions to install,
# launch and test apps on. It is paired with worker over the cable (CoreDevice's
# wired tunnel), so `xcrun devicectl` and `xcodebuild -destination id=...`
# reach it with no network path to it: the mac studio's VLAN can start nothing
# towards the phone's Wi-Fi (docs/mac-studio.md, "The network").
#
# What this sets: `iphone` on PATH, with the phone's UDID, jq and flock filled
# in. Two sessions installing or testing at once break each other's runs, so
# `iphone run` holds an flock in worker's home while a session's command uses
# the phone, and others wait. worker's CLAUDE.md (mac/claude/worker-CLAUDE.md,
# "The iPhone") tells sessions to use it.
#
# What this does NOT do (docs/mac-studio.md, "The iPhone", has the steps):
# - Pair the phone, turn on Developer Mode or set it never to lock. Each is a
#   prompt on the phone or the Mac, answered once by hand.
# - Register it in the developer account: `app-store register-device`, run
#   once by the owner, since it uses one of the account's yearly slots.
# - Put a signing identity in worker's keychain. A repo that signs manually,
#   such as Cut with fastlane match, installs its development certificate
#   and profile there itself, once, by hand.
{ pkgs, ... }:

let
  # The phone, by its hardware UDID: `xcrun devicectl list devices` shows it,
  # and xcodebuild's `-destination id=` takes it. `iphone` uses no other
  # device, so a second phone plugged in for a moment is never picked up.
  udid = "00008130-0011494936B9401C";

  iphone = pkgs.runCommand "iphone" { } ''
    install -Dm755 ${./iphone} $out/bin/iphone
    substituteInPlace $out/bin/iphone \
      --replace-fail '@udid@' '${udid}' \
      --replace-fail '@jq@' '${pkgs.jq}/bin/jq' \
      --replace-fail '@flock@' '${pkgs.flock}/bin/flock'
  '';
in
{
  environment.systemPackages = [ iphone ];
}
