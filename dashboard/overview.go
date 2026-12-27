// The overview: one line for the CI card and one for each stack, so the
// page's first screen says what needs a look, and the navigation's flags.
// Everything here returns text for html/template to escape.
package main

import (
	"fmt"
	"strings"
)

// ciQueueAlertMinutes and ciQueueAlertJobs are the queue alert's
// thresholds (mac/ci/heartbeat, docs/mac-studio.md): an entry over either
// gets the navigation's flag.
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
	}
	for _, e := range v.Feed.Queue.Entries {
		if e.Queued >= ciQueueAlertJobs || (e.Queued > 0 && intOr(e.OldestWaitMinutes, 0) > ciQueueAlertMinutes) {
			return e.Name + "'s queue is long"
		}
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
	running, unhealthy := 0, 0
	for _, c := range s.Containers {
		if c.State == "running" {
			running++
		}
		if c.Health == "unhealthy" {
			unhealthy++
		}
	}
	l := stackLine{State: fmt.Sprintf("%d up", running), Class: "ok"}
	if running < len(s.Containers) {
		l.State = fmt.Sprintf("%d of %d up", running, len(s.Containers))
	}
	var why []string
	if n := len(s.Containers) - running; n > 0 {
		l.Class = "bad"
		why = append(why, fmt.Sprintf("%d not running", n))
	}
	if unhealthy > 0 {
		l.Class = "bad"
		why = append(why, fmt.Sprintf("%d unhealthy", unhealthy))
	}
	if len(s.Containers) == 0 {
		l.State, l.Class = "no containers", "muted"
	}
	// The same two checks as the stack's card badges.
	if !s.EnvPresent {
		why = append(why, "no .env")
	} else if s.EnvMode != "600" {
		why = append(why, ".env is 0"+s.EnvMode)
	}
	l.Why = strings.Join(why, ", ")
	return l
}

// stacksNeedingLook counts the stacks whose line has a Why.
func stacksNeedingLook(stacks []Stack) int {
	n := 0
	for _, s := range stacks {
		if stackSummary(s).Why != "" {
			n++
		}
	}
	return n
}
