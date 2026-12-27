// Command ci-scheduler hands the Mac Studio's CI slots their jobs
// (mac/ci/DESIGN.md section 7). launchd runs it in worker's session as the
// agent dev.kylejs.ci-scheduler, which mac/ci/default.nix installs. It is
// the only way a slot gets a job.
//
// It reads, all from the environment its plist sets:
//   - CI_REPOSITORIES, the slots' JSON file mac/ci/repositories.nix writes
//     from mac/ci/settings.nix, which config.go reads key for key;
//   - CI_STATE, ~/Library/Caches/ci, where the slots' files are and where
//     it keeps scheduler.json and writes scheduler.health, which
//     mac/ci/heartbeat reads, and scheduler.queue, which hl ci queue reads;
//   - CI_KEY_HOLDER, worker's command for the key holder
//     (mac/ci/key-holder.nix), which it asks for every read of GitHub and
//     every runner deletion: it holds no App key and no token itself;
//   - TART_HOME, for the start's cleanup of VMs no slot owns.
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
	for _, k := range []string{"CI_REPOSITORIES", "CI_STATE", "CI_KEY_HOLDER", "TART_HOME"} {
		env[k] = os.Getenv(k)
		if env[k] == "" {
			return fmt.Errorf("%s is not set", k)
		}
	}
	cfg, err := scheduler.LoadConfig(env["CI_REPOSITORIES"])
	if err != nil {
		return err
	}
	if err := os.MkdirAll(env["CI_STATE"], 0o700); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	keyHolder, err := scheduler.NewKeyHolder(env["CI_KEY_HOLDER"], cfg, log)
	if err != nil {
		return err
	}
	deps := scheduler.Deps{
		GitHub:  keyHolder,
		Remover: keyHolder,
		Slots:   scheduler.FileSlots{Dir: env["CI_STATE"], Now: time.Now},
		Store:   scheduler.FileStore{Path: filepath.Join(env["CI_STATE"], "scheduler.json")},
		Now:     time.Now,
		Log:     log,
		Health:  scheduler.HealthFile{Path: filepath.Join(env["CI_STATE"], "scheduler.health")},
		Queue:   scheduler.QueueFile{Path: filepath.Join(env["CI_STATE"], "scheduler.queue")},
		Running: scheduler.RunningFile{Path: filepath.Join(env["CI_STATE"], "scheduler.running")},
	}
	log.Info("ci-scheduler starting", "entries", len(cfg.Entries), "slots", cfg.Slots)
	return scheduler.Serve(ctx, cfg, deps, scheduler.TartVMs{Home: env["TART_HOME"]}, scheduler.Sleep)
}
