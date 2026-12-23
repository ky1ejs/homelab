package scheduler

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// The start's cleanup of VMs (HOMELAB-8). mac/ci/runner names a slot's VMs
// <image>-<slot> and <entry>-services-<slot>, and deletes its own VM when
// its run ends and its slot's VMs of the entry it serves when it starts.
// With the scheduler a slot serves one entry and then another, so a run
// cut off before its cleanup (a crash, a kill) can leave a VM of an image
// the slot's next run never names, and a slot count lowered leaves the
// VMs of the slot that went. Those are what this deletes, and nothing a
// live slot may be using:
//   - a slot past the configured count is no live slot;
//   - a slot whose phase is `idle` with no assignment file holds no VM
//     (DESIGN.md section 7, step 1), and once New has withdrawn the
//     assignments left from before the start, it cannot boot one until
//     the scheduler writes it an assignment. So the start, before the
//     first pass, is the one moment its VMs are surely nobody's.
//
// A slot in any other phase, or with an assignment, owns its VMs: its
// runner deletes them. Only names built from the configured images and
// entries are touched, never an image itself (no slot suffix), its -new,
// -prev or -rollback, or anything else in Tart's home.

// VMs is Tart, as the start's cleanup sees it.
type VMs interface {
	List() ([]string, error)
	Delete(name string) error
}

// TartVMs lists the VMs in Tart's home and deletes them with tart.
type TartVMs struct {
	Home string // TART_HOME
}

// List reads the folders of Tart's home, as mac/ci/runner's vm_exists
// does: `tart list` reads each disk's size and fails while any VM runs.
func (t TartVMs) List() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(t.Home, "vms"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if _, err := os.Stat(filepath.Join(t.Home, "vms", e.Name(), "config.json")); err == nil {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// Delete stops the VM, in case a runner that died left it running, then
// deletes it.
func (t TartVMs) Delete(name string) error {
	stop := exec.Command("tart", "stop", "--timeout", "2", name)
	stop.Env = append(os.Environ(), "TART_HOME="+t.Home)
	_ = stop.Run() // a VM that is not running fails to stop: not an error here
	del := exec.Command("tart", "delete", name)
	del.Env = stop.Env
	if out, err := del.CombinedOutput(); err != nil {
		return fmt.Errorf("tart delete %s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// CleanVMs deletes the VMs no live slot owns, as the header says. Run it
// after New and before the first Pass. It returns the names it deleted; a
// failed deletion is logged and the rest go on.
func CleanVMs(cfg Config, slots Slots, vms VMs, log *slog.Logger) ([]string, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	var bases []string
	for _, image := range cfg.Images {
		bases = append(bases, image)
	}
	for _, e := range cfg.Entries {
		if e.Docker {
			bases = append(bases, e.Name+"-services")
		}
	}
	idle := map[int]bool{}
	for i := range cfg.Slots {
		v, err := slots.Read(i)
		if err != nil {
			return nil, fmt.Errorf("slot %d: %w", i+1, err)
		}
		idle[i+1] = v.Phase == PhaseIdle && v.Assignment == nil
	}
	names, err := vms.List()
	if err != nil {
		return nil, fmt.Errorf("listing the VMs: %w", err)
	}
	slices.Sort(names)
	var deleted []string
	for _, name := range names {
		n, ok := slotOf(name, bases)
		if !ok || (n <= cfg.Slots && !idle[n]) {
			continue
		}
		if err := vms.Delete(name); err != nil {
			log.Warn("could not delete a VM no slot owns", "vm", name, "err", err)
			continue
		}
		log.Info("deleted a VM no slot owns", "vm", name)
		deleted = append(deleted, name)
	}
	return deleted, nil
}

// slotOf reads the slot from <base>-<slot> for one of the bases.
func slotOf(name string, bases []string) (int, bool) {
	for _, b := range bases {
		rest, ok := strings.CutPrefix(name, b+"-")
		if !ok || rest == "" || strings.Trim(rest, "0123456789") != "" {
			continue
		}
		n, err := strconv.Atoi(rest)
		if err == nil && n >= 1 {
			return n, true
		}
	}
	return 0, false
}
