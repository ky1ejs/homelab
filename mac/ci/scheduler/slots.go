package scheduler

import "time"

// The slots, as the scheduler sees them. DESIGN.md section 7 hands a job to
// a slot through files in ~/Library/Caches/ci: `assign-<slot>.json`, which
// the runner takes by renaming it to `assigned-<slot>.json`, `release-<slot>`
// and `hold-<owner>--<repo>`. Those files and the runner's `idle` phase are
// HOMELAB-8's; this package reaches them only through Slots, so its tests
// run against a fake and the protocol's owner can change how they are
// written without changing a decision here.

// PhaseIdle is the one phase a slot takes an assignment in: no VM, no
// runner (section 7, step 1). Every other phase, `parked` and `failed`
// included, gets none.
const (
	PhaseIdle   = "idle"
	PhaseFailed = "failed"
)

// Assignment is what `assign-<slot>.json` carries (section 7, step 2).
// RunnerName is empty until the runner, having taken it, names its runner,
// which it does before calling generate-jitconfig (step 3).
type Assignment struct {
	ID      string    `json:"id"`
	Entry   string    `json:"entry"`
	Owner   string    `json:"owner"`
	Repo    string    `json:"repo"`
	Scope   Scope     `json:"scope"`
	Group   string    `json:"group,omitempty"`
	Labels  []string  `json:"labels"`
	Profile string    `json:"profile"`
	Docker  bool      `json:"docker"`
	Written time.Time `json:"written"`

	RunnerName string `json:"runnerName,omitempty"`
}

// SlotView is one slot as its files say it is now.
type SlotView struct {
	Phase string
	// Drain is a drain request (`ci-drain`) on the slot, whatever its phase.
	Drain bool
	// Assignment is the slot's assign- or assigned- file, or nil.
	Assignment *Assignment
	// Taken is true when the file is assigned-: the runner has it.
	Taken bool
}

// Slots is the scheduler's side of the file protocol.
type Slots interface {
	Read(slot int) (SlotView, error)
	// Assign deletes the slot's release- file, then writes assign-<slot>.json.
	Assign(slot int, a Assignment) error
	// Withdraw renames an untaken assign- file away. It returns false when
	// the runner took it first: the rename decides, so both cannot win.
	Withdraw(slot int, id string) (bool, error)
	// Release writes release-<slot> naming the assignment; the runner obeys
	// only a release that matches its assigned- file (step 4).
	Release(slot int, id string) error
	// SetHold writes or removes hold-<owner>--<repo> (section 6). Removing
	// one that is not there is not an error.
	SetHold(repo Repo, on bool) error
	// Holds lists the repositories with a hold- file, so a start can remove
	// those of entries no longer configured.
	Holds() ([]Repo, error)
}
