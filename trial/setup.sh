#!/bin/bash
# The simslim part of image-setup, run as build-image runs it: from stdin.
set -euo pipefail
sw_vers; sysctl -n hw.ncpu hw.memsize; id -un
xc="$(dirname "$(dirname "$(xcode-select -p)")")"; echo "selected $xc"
xcodebuild -version
v="$(basename "$(readlink -f "$xc")" .app)"; v="${v#Xcode_}"; echo "version $v"
[ -d "/Applications/Xcode_$v.app" ] || ls -d /Applications/Xcode*
# The Studio's image: one iOS runtime, 27.1, imported. So the 18 Pro's has to be added.
df -h /
xcrun simctl runtime list -j | jq -c '.[] | [.platformIdentifier, .version, .build, .state, .path]'
sudo xcrun simctl runtime delete all; sleep 30
time xcodebuild -downloadPlatform iOS -buildVersion 24A94425 -exportPath /tmp/r271 || [ $? -eq 70 ]
ls -la /tmp/r271; du -sh /tmp/r271; df -h /
sudo xcrun simctl runtime delete all || true; sleep 30
for r in /tmp/r271/*; do if [ -d "$r" ]; then sudo xcodebuild -importPlatform "$r"; else xcodebuild -importPlatform "$r"; fi; done
rm -rf /tmp/r271
xcrun simctl runtime list -j | jq -c '.[] | [.platformIdentifier, .version, .build, .state, .path]'; df -h /
sed '/^# The Docker CLI, without a daemon/,$d' mac/ci/image-setup >/tmp/part
echo 'echo "part done"' >>/tmp/part
get() { sed -n "s/^ *$1 = \"\\([^\"]*\\)\";\$/\\1/p" mac/simslim/release.nix; }
time env XCODE_VERSION="$v" CI_TOOLS="ios-simulator simslim" SIMSLIM_VERSION="$(get version)" SIMSLIM_SHA256="$(get sha256)" SIMSLIM_EXCEPT=pim,photos SIMSLIM_INTERVAL_SECONDS=3 /bin/bash -s </tmp/part
ls -la ~/Library/LaunchAgents
xcrun simctl list devices | grep -c "simslim check" || true
xcrun simctl runtime list -j | jq -c '.[] | [.platformIdentifier, .version, .build, .state, .path]'; df -h /
# As in a job's VM, which starts with both runtimes in place: do they stay usable?
sudo killall -9 com.apple.CoreSimulator.CoreSimulatorService simdiskimaged; sleep 10
for n in 1 2 3 4 5 6; do
  for m in "iPhone-Duo iOS-27-1" "iPhone-18-Pro iOS-27-0"; do
    read -r d r <<<"$m"
    if u="$(xcrun simctl create t "com.apple.CoreSimulator.SimDeviceType.$d" "com.apple.CoreSimulator.SimRuntime.$r" 2>&1)"; then echo "CREATE $n $d: ok"; xcrun simctl delete "$u"; else echo "CREATE $n $d: FAILED $u"; fi
  done
  xcrun simctl runtime list -j | jq -c '.[] | [.version, .state, .mountPath]'
  sleep 40
done
