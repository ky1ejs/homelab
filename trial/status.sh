#!/bin/bash
# How bootstatus ends for first boots of new simulators, stock or slim.
set -uo pipefail
kind=$1 label=dev.kylejs.simslim-watch gui="gui/$(id -u)" agent="$HOME/Library/LaunchAgents/dev.kylejs.simslim-watch.plist"
rts="$(xcrun simctl list runtimes available -j)"
jq -r '.runtimes[]|select(.platform=="iOS")|"\(.identifier) \(.version) \([.supportedDeviceTypes[]|select(.productFamily=="iPhone").name]|"\(length): \(first) .. \(last)")"' <<<"$rts"
[ "$kind" = stock ] || launchctl bootstrap "$gui" "$agent"
sleep 5
for i in 1 2 3 4; do
  for want in 'iOS-27-1:iPhone Duo' 'iOS-27-2:iPhone 18 Pro'; do
    rid="com.apple.CoreSimulator.SimRuntime.${want%%:*}" name="${want#*:}"
    dt="$(jq -r --arg r "$rid" --arg n "$name" '.runtimes[]|select(.identifier==$r)|[.supportedDeviceTypes[]|select(.productFamily=="iPhone" and ($n=="" or .name==$n))]|last|.identifier' <<<"$rts")"
    u="$(xcrun simctl create "s $i" "$dt" "$rid")"
    t0=$(date +%s); xcrun simctl boot "$u"; xcrun simctl bootstatus "$u" >/tmp/bs 2>&1; rc=$?
    last="$(grep -A1 isTerminal=YES /tmp/bs | tail -1 | xargs)"
    echo "STATUS $kind ${want%%:*} $dt #$i: '$last' rc=$rc $(($(date +%s) - t0)) s"
    if [ "$last" != Finished ]; then
      tail -12 /tmp/bs
      sleep 5; echo "launch: $(xcrun simctl launch "$u" com.apple.Preferences 2>&1 | head -2)"
      xcrun simctl spawn "$u" log show --last 4m --style compact --predicate 'subsystem == "com.apple.migration"' 2>/dev/null | grep -v 'compose failure' >/tmp/mig
      grep -iE 'fail|error|crash|exit|timed? ?out|interrupt|invalid|unable|could not' /tmp/mig | tail -25 | cut -c1-400
      echo "-- last lines"; tail -8 /tmp/mig | cut -c1-300
      ls -t ~/Library/Logs/DiagnosticReports 2>/dev/null | head -5
      xcrun simctl shutdown "$u"; xcrun simctl boot "$u"; xcrun simctl bootstatus "$u" 2>&1 | grep -A1 isTerminal=YES | tail -1 | sed 's/^/second boot:/'
    fi
    xcrun simctl shutdown "$u"; xcrun simctl delete "$u"; sleep 8
  done
done
