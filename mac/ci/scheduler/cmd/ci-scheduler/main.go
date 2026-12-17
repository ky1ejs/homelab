// Command ci-scheduler hands the Mac Studio's CI slots their jobs
// (mac/ci/DESIGN.md section 7). launchd runs it in worker's session as the
// agent dev.kylejs.ci-scheduler, which mac/ci/default.nix installs only
// when the switch, `scheduler` in mac/ci/settings.nix, is on.
//
// It reads, all from the environment its plist sets:
//   - CI_REPOSITORIES, the slots' JSON file mac/ci/repositories.nix writes
//     from mac/ci/settings.nix, which config.go reads key for key;
//   - CI_STATE, ~/Library/Caches/ci, where the slots' files are and where
//     it keeps scheduler.json;
//   - CI_CONFIG_DIR, ~/.config/ci, each App's client ID and key, the same
//     files mac/ci/runner reads for a named entry;
//   - TART_HOME, for the start's cleanup of VMs no slot owns.
//
// A file that says the switch is off makes it exit 0 at once: launchd
// restarts it only after a failure, so it stays down.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ky1ejs/homelab/mac/ci/scheduler"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("ci-scheduler stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	env := map[string]string{}
	for _, k := range []string{"CI_REPOSITORIES", "CI_STATE", "CI_CONFIG_DIR", "TART_HOME"} {
		env[k] = os.Getenv(k)
		if env[k] == "" {
			return fmt.Errorf("%s is not set", k)
		}
	}
	cfg, err := scheduler.LoadConfig(env["CI_REPOSITORIES"])
	if err != nil {
		return err
	}
	if !cfg.Scheduler {
		log.Info("the switch is off in the repositories file: nothing to do", "file", env["CI_REPOSITORIES"])
		return nil
	}
	if err := os.MkdirAll(env["CI_STATE"], 0o700); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	client := scheduler.NewClient(cfg, env["CI_CONFIG_DIR"], time.Now)
	deps := scheduler.Deps{
		GitHub:  client,
		Remover: client,
		Slots:   scheduler.FileSlots{Dir: env["CI_STATE"], Now: time.Now},
		Store:   scheduler.FileStore{Path: filepath.Join(env["CI_STATE"], "scheduler.json")},
		Now:     time.Now,
		Log:     log,
	}
	log.Info("ci-scheduler starting", "entries", len(cfg.Entries), "slots", cfg.Slots)
	return scheduler.Serve(ctx, cfg, deps, scheduler.TartVMs{Home: env["TART_HOME"]}, scheduler.Sleep)
}
