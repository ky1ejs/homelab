package scheduler

import (
	"context"
	"log/slog"
	"maps"
	"time"
)

// errorWait is how long the loop waits after a pass that ended on an
// error, or a rebuild that failed, before it tries again.
const errorWait = 30 * time.Second

// Serve is the scheduler's loop: New, the start's VM cleanup, then a pass
// every interval until ctx ends. sleep waits, or returns ctx's error when
// ctx ends first; the tests pass one that only moves a fake clock.
//
// A pass that ends on an error (a slot it cannot read, a save that
// failed) may leave memory and disk disagreeing, so after one the loop
// throws the scheduler away and builds it again with New, which reads the
// state file and the slots' files back and reconciles them as a start
// does (DESIGN.md section 7, "State"). Nothing a pass left in memory, an
// intent or a charged turn, outlives the error. What is lost with it is
// only cached: ETags, and which holds and releases are already written.
//
// After every pass, one that ended on an error included, it writes
// d.Health (health.go): the pass's time and interval, each entry's last
// successful poll since the start, since when each entry has had queued
// jobs no runner of its waits for, and the pass's last error. A rebuild
// that keeps failing writes nothing, so the file ages and the heartbeat
// takes the Mac CI check down.
//
// It then writes d.Queue (queue.go): each entry's queued jobs at its last
// successful poll, for `hl ci queue`. A pass that ends on an error writes
// it too, with the polls that pass made.
//
// Serve returns New's error at the start, so launchd's restart shows it;
// later failures are logged and retried.
func Serve(ctx context.Context, cfg Config, d Deps, vms VMs, sleep func(context.Context, time.Duration) error) error {
	s, err := New(cfg, d)
	if err != nil {
		return err
	}
	log := s.d.Log
	if _, err := CleanVMs(cfg, d.Slots, vms, log); err != nil {
		log.Warn("the start's VM cleanup failed", "err", err)
	}
	polls, wants := map[string]time.Time{}, map[string]time.Time{}
	queues := Queues{}
	runningSlots := RunningSlots{}
	for {
		res, err := s.Pass(ctx)
		for _, e := range res.Errors {
			log.Warn("pass", "err", e)
		}
		writeHealth(s.d, log, res, err, polls, wants)
		writeQueues(s.d, log, res, queues)
		writeRunning(s.d, log, res, runningSlots)
		if err == nil {
			if sleep(ctx, res.Interval) != nil {
				return nil
			}
			continue
		}
		log.Error("the pass ended on an error: building the scheduler again from its files", "err", err)
		for {
			if sleep(ctx, errorWait) != nil {
				return nil
			}
			next, err := New(cfg, d)
			if err == nil {
				s = next
				break
			}
			log.Error("building the scheduler again failed", "err", err)
		}
	}
}

// Sleep waits d, or until ctx ends.
func Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// writeHealth records one pass in d.Health, if set. A failed write is
// logged: the file then ages, which takes the check down, the safe way.
//
// polls and wants are Serve's, kept across its rebuilds with New, so a
// rebuild neither forgets a poll nor restarts an entry's stretch of
// unmet demand.
func writeHealth(d Deps, log *slog.Logger, res Result, err error, polls, wants map[string]time.Time) {
	if d.Health == nil {
		return
	}
	now := d.Now()
	wanting := map[string]bool{}
	for _, name := range res.Wanting {
		wanting[name] = true
	}
	for _, name := range res.Polled {
		polls[name] = now
		if !wanting[name] {
			delete(wants, name)
		} else if _, ok := wants[name]; !ok {
			wants[name] = now
		}
	}
	h := Health{Pass: now, Interval: res.Interval, Polls: polls, Wants: wants}
	if err != nil {
		h.Interval, h.Err = errorWait, err.Error()
	} else if n := len(res.Errors); n > 0 {
		h.Err = res.Errors[n-1].Error()
	}
	if werr := d.Health.Write(h); werr != nil {
		log.Warn("writing the health file failed", "err", werr)
	}
}

// writeQueues records the pass's polls in d.Queue, if set. queues is
// Serve's, kept across its rebuilds with New, so an entry whose poll
// failed keeps the line of its last successful one. A failed write is
// logged: the file is for a person to read, and nothing waits on it.
func writeQueues(d Deps, log *slog.Logger, res Result, queues Queues) {
	if d.Queue == nil {
		return
	}
	maps.Copy(queues, res.Queues)
	if err := d.Queue.Write(queues); err != nil {
		log.Warn("writing the queue file failed", "err", err)
	}
}
