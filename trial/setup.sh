#!/bin/bash
# The simslim part of image-setup, run as build-image runs it: from stdin.
set -euo pipefail
sw_vers; sysctl -n hw.ncpu hw.memsize; id -un
xc="$(dirname "$(dirname "$(xcode-select -p)")")"; echo "selected $xc"
xcodebuild -version
v="$(basename "$(readlink -f "$xc")" .app)"; v="${v#Xcode_}"; echo "version $v"
[ -d "/Applications/Xcode_$v.app" ] || ls -d /Applications/Xcode*
sed '/^# The Docker CLI, without a daemon/,$d' mac/ci/image-setup >/tmp/part
echo 'echo "part done"' >>/tmp/part
get() { sed -n "s/^ *$1 = \"\\([^\"]*\\)\";\$/\\1/p" mac/simslim/release.nix; }
time env XCODE_VERSION="$v" CI_TOOLS="ios-simulator simslim" SIMSLIM_VERSION="$(get version)" SIMSLIM_SHA256="$(get sha256)" SIMSLIM_EXCEPT=pim,photos SIMSLIM_INTERVAL_SECONDS=3 /bin/bash -s </tmp/part
ls -la ~/Library/LaunchAgents ~/Library/Logs/simslim* 2>&1 | tail -5
xcrun simctl list devices | grep -c "simslim check" || true
