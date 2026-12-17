package scheduler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// FileSlots is the slots' file protocol (DESIGN.md section 7), in the
// folder mac/ci/runner keeps its files in, ~/Library/Caches/ci. The package
// counts slots from 0; the runner's, its launchd labels and its file names
// count from 1, so slot i here is runner i+1 there.
//
// The files, by slot n:
//   - runner-n.phase, "<phase> <epoch>", which the runner writes and Read
//     reads: an assignment goes only to `idle`;
//   - drain-n and drain-n.<holder>, each the epoch until which mac/ci/drain
//     asks the slot to take nothing; a live one is a drain request;
//   - assign-n.json, an assignment the runner has not taken. Written to a
//     temporary name and renamed, so the runner never reads half of one;
//   - assigned-n.json, the same file once the runner has taken it by
//     renaming it. The rename decides between a runner taking it and
//     Withdraw renaming it away: both cannot win. The runner adds the
//     runner's name to it, also by a rename, before it registers;
//   - release-n, the ID of an assignment whose runner should go once
//     GitHub says it is not busy;
//   - hold-<owner>--<repo>, while the repository is on hold (section 6).
//
// The runner deletes assigned-n.json and release-n when its run ends.
type FileSlots struct {
	Dir string
	Now func() time.Time
}

func (f FileSlots) path(format string, n int) string {
	return filepath.Join(f.Dir, fmt.Sprintf(format, n))
}

// Read reads assign-n.json before assigned-n.json. The runner renames the
// one to the other, so a take that lands between the two reads is seen as
// taken, never as no file.
func (f FileSlots) Read(slot int) (SlotView, error) {
	n := slot + 1
	var v SlotView
	b, err := os.ReadFile(f.path("runner-%d.phase", n))
	switch {
	case err == nil:
		if fields := strings.Fields(string(b)); len(fields) > 0 {
			v.Phase = fields[0]
		}
	case !errors.Is(err, fs.ErrNotExist):
		return SlotView{}, err
	}
	if v.Drain, err = f.draining(n); err != nil {
		return SlotView{}, err
	}
	a, err := readAssignment(f.path("assign-%d.json", n))
	if err != nil {
		return SlotView{}, err
	}
	taken, err := readAssignment(f.path("assigned-%d.json", n))
	if err != nil {
		return SlotView{}, err
	}
	if taken != nil {
		v.Assignment, v.Taken = taken, true
	} else {
		v.Assignment = a
	}
	return v, nil
}

// draining is mac/ci/runner's drain_requested: any request file whose
// deadline is still ahead. A file that holds no number is no request.
func (f FileSlots) draining(n int) (bool, error) {
	names, err := filepath.Glob(filepath.Join(f.Dir, fmt.Sprintf("drain-%d.*", n)))
	if err != nil {
		return false, err
	}
	names = append(names, f.path("drain-%d", n))
	now := f.Now().Unix()
	for _, name := range names {
		b, err := os.ReadFile(name)
		if err != nil {
			continue
		}
		deadline, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		if err == nil && now < deadline {
			return true, nil
		}
	}
	return false, nil
}

// readAssignment returns nil when the file is not there. A file that is
// not an assignment is an error: the runner moves one it cannot read out
// of the way, so it does not stay.
func readAssignment(path string) (*Assignment, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var a Assignment
	if err := json.Unmarshal(b, &a); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if a.ID == "" {
		return nil, fmt.Errorf("%s: no assignment ID", path)
	}
	return &a, nil
}

// Assign deletes the slot's release- file, then writes assign-n.json.
func (f FileSlots) Assign(slot int, a Assignment) error {
	n := slot + 1
	if err := os.Remove(f.path("release-%d", n)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return writeFile(f.Dir, f.path("assign-%d.json", n), append(b, '\n'))
}

// Withdraw renames an untaken assign-n.json away, then deletes it. It
// returns false when there is none naming id: the runner took it first, or
// it was never there.
func (f FileSlots) Withdraw(slot int, id string) (bool, error) {
	n := slot + 1
	src := f.path("assign-%d.json", n)
	a, err := readAssignment(src)
	if err != nil {
		return false, err
	}
	if a == nil || a.ID != id {
		return false, nil
	}
	dst := f.path(".withdrawn-%d.json", n)
	if err := os.Rename(src, dst); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if err := os.Remove(dst); err != nil {
		return true, err
	}
	return true, nil
}

// Release writes release-n naming the assignment.
func (f FileSlots) Release(slot int, id string) error {
	return writeFile(f.Dir, f.path("release-%d", slot+1), []byte(id+"\n"))
}

const holdPrefix = "hold-"

// A GitHub owner never holds two hyphens in a row, so the first "--" in a
// hold file's name ends the owner.
func holdName(r Repo) string { return holdPrefix + r.Owner + "--" + r.Name }

// SetHold writes or removes hold-<owner>--<repo>, named as the entry spells
// its owner and repository, as mac/ci/runner looks for it.
func (f FileSlots) SetHold(r Repo, on bool) error {
	path := filepath.Join(f.Dir, holdName(r))
	if on {
		return writeFile(f.Dir, path, nil)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Holds lists the repositories with a hold- file.
func (f FileSlots) Holds() ([]Repo, error) {
	entries, err := os.ReadDir(f.Dir)
	if err != nil {
		return nil, err
	}
	var out []Repo
	for _, e := range entries {
		rest, ok := strings.CutPrefix(e.Name(), holdPrefix)
		if !ok {
			continue
		}
		if owner, repo, ok := strings.Cut(rest, "--"); ok && owner != "" && repo != "" {
			out = append(out, Repo{Owner: owner, Name: repo})
		}
	}
	return out, nil
}

// writeFile writes to a temporary name starting with a dot, which the
// runner never reads, syncs it, and renames it over path, so a reader sees
// the whole file or none.
func writeFile(dir, path string, b []byte) error {
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	if _, err := tmp.Write(b); err != nil {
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
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
