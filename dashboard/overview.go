// The overview: one line for the CI card and one for each stack, so the
// page's first screen says what needs a look, and the navigation's flags.
// Everything here returns text for html/template to escape.
package main

import (
	"fmt"
	"strings"
)

// ciQueueAlertMinutes and ciQueueAlertJobs copy the queue alert's
// thresholds, mac/ci/heartbeat's max_queue_wait_seconds and
// max_queued_jobs: an entry's oldest job waiting over the first, or the
// entries' queued jobs adding up to the second, flags CI in the
// navigation. A change there is a change here (AGENTS.md lists the copies).
const (
	ciQueueAlertMinutes = 30
	ciQueueAlertJobs    = 8
)

// ciLookWhy says why the CI card needs a look, "" when it doesn't.
func ciLookWhy(v *ciView) string {
	switch {
	case v == nil:
		return ""
	case v.ConfigErr != "":
		return "the CI feed is not set up"
	case v.Feed == nil:
		return "no CI figures"
	case v.Stale:
		return "the CI figures are stale"
	case v.QueueNote != "":
		return v.QueueNote
	case v.TrendNote != "":
		return v.TrendNote
	}
	for _, s := range v.Slots {
		if s.RunnerDown {
			return "slot " + s.Slot + "'s runner is down"
		}
	}
	// As the heartbeat does: an entry whose count is old is a note of its
	// own and is left out of the total.
	total := 0
	for _, q := range v.Queue {
		if q.Stale {
			return q.Name + "'s queue count is " + q.PollAge + " old"
		}
		total += q.Queued
		if q.Queued > 0 && q.OldestMinutes > ciQueueAlertMinutes {
			return fmt.Sprintf("%s's oldest queued job has waited over %d minutes", q.Name, ciQueueAlertMinutes)
		}
	}
	switch {
	case total >= ciQueueAlertJobs:
		return fmt.Sprintf("%d jobs queued", total)
	case v.WeekStale:
		return "last week's figures are stale"
	case v.History != nil && v.History.Stale:
		return "the graphs' days are stale"
	}
	return ""
}

func ciNeedsLook(v *ciView) bool { return ciLookWhy(v) != "" }

// ciQueueText is the queue in a line: each entry with jobs waiting, the
// longest first, or why there are no figures.
func ciQueueText(v *ciView) string {
	if v == nil || v.Feed == nil {
		return ""
	}
	if v.QueueNote != "" {
		return v.QueueNote
	}
	var parts []string
	for _, q := range v.Queue {
		if q.Queued == 0 {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s %d queued, oldest %s", q.Name, q.Queued, q.Oldest))
	}
	if len(parts) == 0 {
		return "nothing queued"
	}
	return strings.Join(parts, "; ")
}

// stackLine is a stack's line in the overview.
type stackLine struct {
	State, Class string
	// Why is what needs a look, "" when nothing does.
	Why string
}

func stackSummary(s Stack) stackLine {
	l, why := containersLine(s.Containers)
	// The same two checks as the stack's card badges.
	if !s.EnvPresent {
		why = append(why, "no .env")
	} else if s.EnvMode != "600" {
		why = append(why, ".env is 0"+s.EnvMode)
	}
	l.Why = strings.Join(why, ", ")
	return l
}

// unmanagedSummary is the line for the containers not in this repo: what
// runs, and what needs a look, as for a stack.
func unmanagedSummary(cs []Container) stackLine {
	l, why := containersLine(cs)
	l.Why = strings.Join(why, ", ")
	return l
}

func containersLine(cs []Container) (stackLine, []string) {
	running, unhealthy := 0, 0
	for _, c := range cs {
		if c.State == "running" {
			running++
		}
		if c.Health == "unhealthy" {
			unhealthy++
		}
	}
	l := stackLine{State: fmt.Sprintf("%d up", running), Class: "ok"}
	if running < len(cs) {
		l.State = fmt.Sprintf("%d of %d up", running, len(cs))
	}
	var why []string
	if n := len(cs) - running; n > 0 {
		l.Class = "bad"
		why = append(why, fmt.Sprintf("%d not running", n))
	}
	if unhealthy > 0 {
		l.Class = "bad"
		why = append(why, fmt.Sprintf("%d unhealthy", unhealthy))
	}
	if len(cs) == 0 {
		l.State, l.Class = "no containers", "muted"
	}
	return l, why
}

// stacksNeedingLook counts the stacks whose line has a Why, and the
// containers not in this repo as one more when theirs has.
func stacksNeedingLook(stacks []Stack, unmanaged []Container) int {
	n := 0
	for _, s := range stacks {
		if stackSummary(s).Why != "" {
			n++
		}
	}
	if unmanagedSummary(unmanaged).Why != "" {
		n++
	}
	return n
}
