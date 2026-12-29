#!/bin/bash
# Which step loses iOS 27.1 once iOS 27.0 is added. $1: restart, norestart, plain
set -uo pipefail
kind="$1"
state() {
  echo "--- state: $1 $(date -u +%T)"
  xcrun simctl runtime list -j | jq -c '.[] | [.version, .build, .state, .mountPath, .runtimeBundlePath, .path, .unusableErrorMessage]'
  xcrun simctl list runtimes -j | jq -c '.runtimes[] | [.version, .buildversion, .isAvailable, .bundlePath, .runtimeRoot]'
  mount | grep -i coresim; ls /Library/Developer/CoreSimulator/Volumes /Library/Developer/CoreSimulator/Cryptex/Images 2>&1
}
try() { # model name, device type, runtime
  local u
  if u="$(xcrun simctl create t "com.apple.CoreSimulator.SimDeviceType.$1" "com.apple.CoreSimulator.SimRuntime.iOS-$2" 2>&1)"; then
    echo "CREATE $1 on $2: ok ($3)"; xcrun simctl delete "$u"
  else echo "CREATE $1 on $2: FAILED ($3): $u"; fi
}
restart() { sudo killall -9 com.apple.CoreSimulator.CoreSimulatorService simdiskimaged; sleep 10; }
sudo xcrun simctl runtime delete all; sleep 30
xcodebuild -downloadPlatform iOS -buildVersion 24A94425 -exportPath /tmp/r271 | grep -v Downloading
sudo xcrun simctl runtime delete all; sleep 30
state "all deleted"
for r in /tmp/r271/*; do sudo xcodebuild -importPlatform "$r"; done
rm -rf /tmp/r271
state "27.1 imported"; try iPhone-Duo 27-1 "just imported"
if [ "$kind" != norestart ]; then restart; state "services restarted"; try iPhone-Duo 27-1 "restarted"; fi
if [ "$kind" = plain ]; then
  xcodebuild -downloadPlatform iOS -buildVersion 27.0 | grep -v Downloading
else
  sed '/^# The Docker CLI, without a daemon/,$d' mac/ci/image-setup >/tmp/part
  env XCODE_VERSION=27.1 CI_TOOLS=ios-simulator /bin/bash -s </tmp/part 2>&1 | grep -v Downloading
fi
state "27.0 added"; try iPhone-Duo 27-1 "27.0 added"; try iPhone-18-Pro 27-0 "27.0 added"
u="$(xcrun simctl create b com.apple.CoreSimulator.SimDeviceType.iPhone-18-Pro com.apple.CoreSimulator.SimRuntime.iOS-27-0)"
time xcrun simctl bootstatus "$u" -b | tail -2
state "18 Pro booted"; try iPhone-Duo 27-1 "18 Pro booted"
xcrun simctl shutdown "$u"; restart
state "services restarted at the end"; try iPhone-Duo 27-1 "end"; try iPhone-18-Pro 27-0 "end"
