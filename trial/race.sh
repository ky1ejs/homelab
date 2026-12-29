#!/bin/bash
# New simulators booted at once: in the default set, and in xcodebuild's set
# for clones ("testing"), whose folder is missing in a fresh VM.
set -euo pipefail
label=dev.kylejs.simslim-watch gui="gui/$(id -u)" agent="$HOME/Library/LaunchAgents/dev.kylejs.simslim-watch.plist"
events="$HOME/Library/Logs/simslim-watch.jsonl"
rt="$(xcrun simctl list runtimes available -j | jq -c '[.runtimes[]|select(.platform=="iOS")]|last')"
rid="$(jq -r .identifier <<<"$rt")"; dt="$(jq -r '[.supportedDeviceTypes[]|select(.productFamily=="iPhone")]|last|.identifier' <<<"$rt")"
sets="$HOME/Library/Developer/XCTestDevices"
ls -la "$sets" || true
one() { # name, simctl set args...
  local name=$1 u; shift
  u="$(xcrun simctl "$@" create race "$dt" "$rid")"
  xcrun simctl "$@" boot "$u"
  xcrun simctl "$@" bootstatus "$u" >/dev/null
  sleep 25
  echo "RACE $name: $(grep "$u" "$events" | jq -r .event | tr '\n' ' ')"
  xcrun simctl "$@" shutdown "$u"; xcrun simctl "$@" delete "$u"
}
for dir in there missing; do
  launchctl bootout "$gui/$label" 2>/dev/null || true
  rm -rf "$sets"; [ "$dir" = missing ] || mkdir -p "$sets"
  sleep 2; launchctl bootstrap "$gui" "$agent"; sleep 5
  one "testing set, folder $dir" --set testing
done
one "default set"
