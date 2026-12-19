package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func runCmd(t *testing.T, e map[string]string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(context.Background(), args, env(e), &out, &errb)
	return code, out.String(), errb.String()
}

func writeIdentity(t *testing.T, mode os.FileMode) (string, string) {
	t.Helper()
	id, _, _ := newKey(t)
	p := filepath.Join(t.TempDir(), "identity")
	if err := os.WriteFile(p, []byte("# test key\n"+id.String()+"\n"), mode); err != nil {
		t.Fatal(err)
	}
	os.Chmod(p, mode)
	return p, id.Recipient().String()
}

func TestRunUsageAndVersion(t *testing.T) {
	if code, out, _ := runCmd(t, nil, "version"); code != 0 || !strings.HasPrefix(out, "agent-runs ") {
		t.Errorf("version: %d %q", code, out)
	}
	if code, _, _ := runCmd(t, nil); code != exitUsage {
		t.Errorf("no command: %d", code)
	}
	if code, _, _ := runCmd(t, nil, "nope"); code != exitUsage {
		t.Errorf("unknown command: %d", code)
	}
	if code, _, _ := runCmd(t, nil, "backfill"); code != exitUsage {
		t.Errorf("backfill without -in: %d", code)
	}
	for _, iv := range []string{"10s", "soon"} {
		if code, _, _ := runCmd(t, map[string]string{"AGENT_RUNS_INTERVAL": iv}, "derive"); code != exitConfig {
			t.Errorf("interval %s: %d", iv, code)
		}
	}
	if code, _, _ := runCmd(t, map[string]string{"AGENT_RUNS_ENDPOINT": "http://x"}, "pull"); code != exitConfig {
		t.Errorf("pull with a bad endpoint: %d", code)
	}
}

func TestIdentityThatOthersCanReadIsRefused(t *testing.T) {
	p, _ := writeIdentity(t, 0o644)
	code, _, errs := runCmd(t, map[string]string{"AGENT_RUNS_DATA": t.TempDir(), "AGENT_RUNS_IDENTITY": p}, "derive")
	if code != exitConfig || !strings.Contains(errs, "chmod 400") {
		t.Errorf("%d %s", code, errs)
	}
	// On the NAS the container's group is everyone.
	p, _ = writeIdentity(t, 0o440)
	if code, _, errs := runCmd(t, map[string]string{"AGENT_RUNS_DATA": t.TempDir(), "AGENT_RUNS_IDENTITY": p}, "derive"); code != exitConfig {
		t.Errorf("a group-readable identity: %d %s", code, errs)
	}
	p, _ = writeIdentity(t, 0o600)
	if code, _, errs := runCmd(t, map[string]string{"AGENT_RUNS_DATA": t.TempDir(), "AGENT_RUNS_IDENTITY": p}, "derive"); code != 0 {
		t.Errorf("an owner-only identity: %d %s", code, errs)
	}
}

func TestBackfillCommand(t *testing.T) {
	p, recipient := writeIdentity(t, 0o400)
	in := filepath.Join(t.TempDir(), "copy")
	writeFolder(t, in, map[string]string{"p/" + sessA + ".jsonl": lines(t, msg("m", "2026-11-22T10:00:00Z", "x", 1))})
	e := map[string]string{"AGENT_RUNS_DATA": t.TempDir(), "AGENT_RUNS_IDENTITY": p}
	if code, _, errs := runCmd(t, e, "backfill", "-in", in); code != exitConfig || !strings.Contains(errs, "AGENT_RUNS_RECIPIENT") {
		t.Errorf("no recipient: %d %s", code, errs)
	}
	e["AGENT_RUNS_RECIPIENT"] = recipient
	code, out, errs := runCmd(t, e, "backfill", "-in", in, "-source", "mac-studio")
	if code != 0 || !strings.Contains(out, "1 archives written") {
		t.Errorf("%d %q %s", code, out, errs)
	}
	code, out, _ = runCmd(t, e, "derive")
	if code != 0 || !strings.Contains(out, "1 sessions") {
		t.Errorf("derive: %d %q", code, out)
	}
}

func TestPassAndHealthcheck(t *testing.T) {
	data := t.TempDir()
	_, ids, rs := newKey(t)
	c := config{data: data, interval: time.Hour}
	st := newFakeStore()
	st.objects["v1/2026-12-18/a.tar.age"] = makeArchive(t,
		Meta{Format: 1, SessionID: "s", ExportedAt: "2026-12-18T10:00:00Z", Transcript: true},
		[]file{{"transcript.jsonl", lines(t, msg("m", "2026-12-18T10:00:00Z", "x", 1))}}, rs)
	lg, _ := newLogger()

	var errb bytes.Buffer
	if healthcheck(c, time.Now(), &errb) == 0 {
		t.Error("healthy before any pass")
	}
	if !pass(context.Background(), c, st, ids, lg) {
		t.Fatal("pass failed")
	}
	if n := len(readTable[sessionRow](t, data, "sessions")); n != 1 {
		t.Errorf("%d sessions", n)
	}
	if code := healthcheck(c, time.Now(), &errb); code != 0 {
		t.Errorf("healthcheck after a pass: %d %s", code, errb.String())
	}
	if code := healthcheck(c, time.Now().Add(4*time.Hour), &errb); code == 0 {
		t.Error("healthy four intervals later")
	}

	// A failed copy still derives from what is here, but is not a good pass.
	os.Remove(okPath(data))
	st.objects["v1/2026-12-19/b.tar.age"] = []byte("x")
	st.getErr["v1/2026-12-19/b.tar.age"] = errors.New("network")
	if pass(context.Background(), c, st, ids, lg) {
		t.Error("a pass with a failed copy counted as good")
	}
	if _, err := os.Stat(okPath(data)); !os.IsNotExist(err) {
		t.Error("last-ok written after a failed pass")
	}
	if n := len(readTable[sessionRow](t, data, "sessions")); n != 1 {
		t.Errorf("tables lost after a failed copy: %d sessions", n)
	}
}

func TestLoopStopsWithTheContext(t *testing.T) {
	_, ids, _ := newKey(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	lg, _ := newLogger()
	if code := loop(ctx, config{data: t.TempDir(), interval: time.Hour}, newFakeStore(), ids, lg); code != 0 {
		t.Errorf("loop: %d", code)
	}
}

func TestMinFreeSetting(t *testing.T) {
	for v, want := range map[string]uint64{"": 20 << 30, "0": 0, "5": 5 << 30} {
		c, err := loadConfig(env(map[string]string{"AGENT_RUNS_MIN_FREE_GB": v}))
		if err != nil || c.minFree != want {
			t.Errorf("%q: %d %v", v, c.minFree, err)
		}
	}
	for _, v := range []string{"-1", "1.5", "lots"} {
		if _, err := loadConfig(env(map[string]string{"AGENT_RUNS_MIN_FREE_GB": v})); err == nil {
			t.Errorf("%q was accepted", v)
		}
	}
}
