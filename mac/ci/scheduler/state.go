package scheduler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// What the scheduler keeps on disk, in scheduler.json (DESIGN.md section 7,
// "State"). The record calls it a cache: on start the slots' own files are
// the truth for what each slot holds. It still has two jobs the slots cannot
// do. It carries what only the scheduler knows across a restart: when each
// entry was last served (fairness), its backoffs, each installation's
// rate-limit wait, and the assignment
// counter, so no ID is used twice. And it records an assignment before the
// scheduler acts on it, so a restart that finds the record knows exactly
// what may have been in flight and can check the slot for it, rather than
// guessing from the slot alone.
//
// The order, every time: save the intent, write the slot's file, save
// again without the intent. A stop between the first save and the file
// leaves an intent whose slot has no file: dropped, and the job counted
// again. A stop after the file leaves an intent whose slot has it: handled
// as the record says for any file found on start (New). Either way the job
// ends with one assignment.

const stateVersion = 1

// State is scheduler.json.
type State struct {
	Version int                   `json:"version"`
	Seq     int64                 `json:"seq"`
	Entries map[string]EntryState `json:"entries"`
	// Intents are assignments saved before their file is written, by slot.
	Intents map[int]Intent `json:"intents,omitempty"`
	// RateLimits are the installations GitHub has told to wait, and until
	// when (section 7, "Backoff"). Kept so a restart inside the wait, a
	// crash loop included, sends that installation nothing before its reset.
	RateLimits []RateLimit `json:"rateLimits,omitempty"`
}

// RateLimit is one installation's wait.
type RateLimit struct {
	App   string    `json:"app"`
	Owner string    `json:"owner"`
	Until time.Time `json:"until"`
}

// EntryState is what one entry carries across a restart.
type EntryState struct {
	LastServed time.Time `json:"lastServed"`
	// ServedSeq is the Seq of the entry's last assignment, 0 if never.
	// Fairness orders by it, not by LastServed: two slots handed out in
	// one pass share a time but not an order.
	ServedSeq int64 `json:"servedSeq,omitempty"`
	// PollFailures and PollRetryAt are the poll backoff (section 7,
	// "Backoff"): 30 seconds doubling to 15 minutes.
	PollFailures int       `json:"pollFailures,omitempty"`
	PollRetryAt  time.Time `json:"pollRetryAt"`
	// RegFailures and RegRetryAt are the registration backoff: 2 minutes
	// doubling to 30, after a slot fails a registration.
	RegFailures int       `json:"regFailures,omitempty"`
	RegRetryAt  time.Time `json:"regRetryAt"`
}

// Intent is an assignment about to be written, with the entry's state
// before it, so a dropped intent gives the entry its turn back.
type Intent struct {
	Assignment Assignment `json:"assignment"`
	Prev       EntryState `json:"prev"`
}

// Store reads and writes State. FileStore is the real one; the restart
// tests wrap it to stop the scheduler between a save and the action after.
type Store interface {
	Load() (State, error)
	Save(State) error
}

// FileStore keeps State in one file, replaced whole by a rename, so a read
// sees one save or the one before and never half of one.
type FileStore struct {
	Path string
}

// Load returns an empty State when the file does not exist yet.
func (f FileStore) Load() (State, error) {
	b, err := os.ReadFile(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return State{Version: stateVersion}, nil
	}
	if err != nil {
		return State{}, err
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return State{}, fmt.Errorf("%s: %w", f.Path, err)
	}
	if st.Version != stateVersion {
		return State{}, fmt.Errorf("%s: version %d is not this scheduler's %d", f.Path, st.Version, stateVersion)
	}
	return st, nil
}

// Save writes to a temporary file in the same folder, syncs it, renames it
// over the old one and syncs the folder, so the save survives a power cut
// once Save returns. The action it records comes after.
func (f FileStore) Save(st State) error {
	st.Version = stateVersion
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(f.Path)
	tmp, err := os.CreateTemp(dir, ".scheduler-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), f.Path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
