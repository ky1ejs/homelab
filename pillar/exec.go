package main

// The two programs the agent runs: gh, to verify an attestation, and docker,
// to pull, tag and restart. Each runs with an environment built here from
// nothing, not the container's own:
//
//   - gh gets GH_TOKEN and nothing about Docker;
//   - docker gets nothing but PATH, HOME and DOCKER_HOST. This matters for
//     compose in particular: it reads this stack's .env for interpolation,
//     and a variable in its own environment would override the file. With a
//     clean environment, what compose starts is exactly what .env says.

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const execPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// runner runs a program and returns its combined output. A variable so the
// tests can check the argv without running anything.
type runner func(ctx context.Context, env []string, name string, args ...string) (string, error)

func runCmd(ctx context.Context, env []string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// On a stop the agent cancels ctx and the command is killed; this bounds
	// the wait for anything it left holding the output pipe, so the agent
	// records the stop and exits within the container's stop_grace_period.
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

// --- gh ------------------------------------------------------------------

type gh struct {
	run   runner
	token string
	home  string // writable: gh keeps its Sigstore trust root cache here
}

// Verify is the brief's command, flag for flag. --bundle-from-oci reads the
// attestation from the registry beside the image, so no GitHub API call is
// needed. gh still refuses to start without a token, which is why it has a
// read-only one (README.md#the-github-token).
func (g gh) Verify(ctx context.Context, digest string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	env := []string{
		"PATH=" + execPath,
		"HOME=" + g.home,
		"XDG_CACHE_HOME=" + g.home + "/.cache",
		"XDG_CONFIG_HOME=" + g.home + "/.config",
		"GH_TOKEN=" + g.token,
		"GH_PROMPT_DISABLED=1",
		"GH_NO_UPDATE_NOTIFIER=1",
		"NO_COLOR=1",
	}
	return g.run(ctx, env, "gh", verifyArgs(digest)...)
}

func verifyArgs(digest string) []string {
	return []string{
		"attestation", "verify", "oci://" + ref(digest),
		"--repo", sourceRepo,
		"--signer-workflow", signerWorkflow,
		"--source-ref", sourceRef,
		"--deny-self-hosted-runners",
		"--bundle-from-oci",
	}
}

// --- docker --------------------------------------------------------------

type docker struct {
	run  runner
	host string // DOCKER_HOST
	home string
	// The checkout's pillar/ folder, at the same path as on the host. compose
	// is a client of the host's daemon, so the relative paths in
	// docker-compose.yml must resolve to host paths: see the volume comment
	// on pillar-deploy in docker-compose.yml.
	stackDir string
}

func (d docker) env() []string {
	return []string{"PATH=" + execPath, "HOME=" + d.home, "DOCKER_HOST=" + d.host}
}

func (d docker) do(ctx context.Context, timeout time.Duration, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := d.run(ctx, d.env(), "docker", args...)
	if err != nil {
		return fmt.Errorf("docker %s: %v: %s", args[0], err, clip(strings.TrimSpace(out), 2000))
	}
	return nil
}

// compose builds the same invocation bin/homelab uses, so the agent and a
// person at the NAS act on one project.
func (d docker) compose(args ...string) []string {
	return append([]string{"compose", "-p", "pillar",
		"--project-directory", d.stackDir,
		"-f", d.stackDir + "/docker-compose.yml"}, args...)
}

func (d docker) Pull(ctx context.Context, r string) error {
	return d.do(ctx, 15*time.Minute, "pull", "--quiet", r)
}

func (d docker) Present(ctx context.Context, r string) bool {
	return d.do(ctx, time.Minute, "image", "inspect", "--format", "{{.Id}}", r) == nil
}

func (d docker) Tag(ctx context.Context, r, tag string) error {
	return d.do(ctx, time.Minute, "tag", r, tag)
}

// Up recreates the pillar service only: --no-deps keeps compose off the
// sidecar and this agent, and the service's pull_policy: never keeps it from
// fetching anything the agent did not verify.
func (d docker) Up(ctx context.Context) error {
	return d.do(ctx, 5*time.Minute, d.compose("up", "-d", "--no-deps", "--force-recreate", "pillar")...)
}

func (d docker) Stop(ctx context.Context) error {
	return d.do(ctx, 2*time.Minute, d.compose("stop", "pillar")...)
}

// Retire stops and removes the pillar container, then removes the local tag
// (and with it the image, when nothing else names it; a pull by digest
// brings it back).
func (d docker) Retire(ctx context.Context) error {
	if err := d.do(ctx, 2*time.Minute, d.compose("rm", "--stop", "--force", "pillar")...); err != nil {
		return err
	}
	return d.do(ctx, time.Minute, "image", "rm", localTag)
}
