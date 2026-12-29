#!/bin/bash
# Stock and slim boots of a new simulator, in turn, after one to warm up.
set -euo pipefail
label=dev.kylejs.simslim-watch gui="gui/$(id -u)" agent="$HOME/Library/LaunchAgents/dev.kylejs.simslim-watch.plist"
events="$HOME/Library/Logs/simslim-watch.jsonl"
rt="$(xcrun simctl list runtimes available -j | jq -c '[.runtimes[]|select(.platform=="iOS")]|last')"
rid="$(jq -r .identifier <<<"$rt")"; dt="$(jq -r '[.supportedDeviceTypes[]|select(.productFamily=="iPhone")]|last|.identifier' <<<"$rt")"
echo "runtime $rid device $dt"
load() { sysctl -n vm.loadavg | awk '{print $2}'; }
one() {
  local kind=$1 u t0 t1 i cpu0 cpu1
  if [ "$kind" = slim ]; then
    launchctl bootstrap "$gui" "$agent"; sleep 6
  fi
  t0=$(date +%s)
  u="$(xcrun simctl create "m $kind" "$dt" "$rid")"
  xcrun simctl boot "$u"          # at once, as Cut's script does
  xcrun simctl bootstatus "$u" -b >/dev/null
  t1=$(date +%s)
  local loads=""
  for i in 1 2 3 4 5 6; do sleep 10; loads="$loads $(load)"; done
  echo "RESULT $kind: boot $((t1 - t0)) s; load each 10 s after:$loads; processes $(pgrep -f 'RuntimeRoot|/Devices/'"$u" | wc -l | tr -d ' '); $(~/simslim/simslim measure "$u" 2>&1 | tail -1); swap $(sysctl -n vm.swapusage)"
  top -l 2 -n 6 -o cpu -stats command,cpu | tail -6
  if [ "$kind" = slim ]; then
    grep "$u" "$events"; ~/simslim/simslim verify "$u" --except pim,photos
    launchctl bootout "$gui/$label" || true
  fi
  xcrun simctl shutdown "$u"; xcrun simctl delete "$u"; sleep 15
}
for k in stock stock slim stock slim; do one $k; done
