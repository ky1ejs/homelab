package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPullCopiesNewArchivesOnce(t *testing.T) {
	data := t.TempDir()
	st := newFakeStore()
	st.objects["v1/2026-12-18/a.tar.age"] = []byte("one")
	st.objects["v1/2026-12-18/b.tar.age"] = []byte("two")
	st.objects["v1/2026-12-18/notes.txt"] = []byte("x")
	st.objects["v1/../../etc/x.tar.age"] = []byte("x")
	lg, _ := newLogger()

	r, err := pull(context.Background(), st, data, 0, lg)
	if err != nil {
		t.Fatal(err)
	}
	if r != (pullResult{Copied: 2, Skipped: 2}) {
		t.Errorf("first pull %+v", r)
	}
	b, err := os.ReadFile(filepath.Join(data, "raw", "v1", "2026-12-18", "a.tar.age"))
	if err != nil || string(b) != "one" {
		t.Errorf("a.tar.age: %q %v", b, err)
	}

	st.gets = nil
	r, err = pull(context.Background(), st, data, 0, lg)
	if err != nil {
		t.Fatal(err)
	}
	if r != (pullResult{Present: 2, Skipped: 2}) || len(st.gets) != 0 {
		t.Errorf("second pull %+v, gets %v", r, st.gets)
	}
}

func TestPullChecksSizeAndMD5(t *testing.T) {
	data := t.TempDir()
	st := newFakeStore()
	st.objects["v1/2026-12-18/short.tar.age"] = []byte("abc")
	st.sizes["v1/2026-12-18/short.tar.age"] = 4
	st.objects["v1/2026-12-18/bad-md5.tar.age"] = []byte("abc")
	st.etags["v1/2026-12-18/bad-md5.tar.age"] = "00000000000000000000000000000000"
	st.objects["v1/2026-12-18/multipart.tar.age"] = []byte("abc")
	st.etags["v1/2026-12-18/multipart.tar.age"] = "abc-2"
	st.objects["v1/2026-12-18/fails.tar.age"] = []byte("abc")
	st.getErr["v1/2026-12-18/fails.tar.age"] = errors.New("network")
	lg, tl := newLogger()

	r, err := pull(context.Background(), st, data, 0, lg)
	if err == nil || !strings.Contains(err.Error(), "3 of 4") {
		t.Errorf("error %v", err)
	}
	if r.Copied != 1 {
		t.Errorf("result %+v", r)
	}
	dir := filepath.Join(data, "raw", "v1", "2026-12-18")
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "multipart.tar.age" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("files left: %v (no partial or temporary file should stay)", names)
	}
	for _, want := range []string{"listing said 4", "MD5", "network"} {
		if !strings.Contains(tl.String(), want) {
			t.Errorf("log lacks %q: %s", want, tl.String())
		}
	}
}

func TestPullLeavesAChangedCopyAlone(t *testing.T) {
	data := t.TempDir()
	st := newFakeStore()
	st.objects["v1/2026-12-18/a.tar.age"] = []byte("bucket copy")
	putArchive(t, data, "v1/2026-12-18/a.tar.age", []byte("local"))
	lg, tl := newLogger()
	r, err := pull(context.Background(), st, data, 0, lg)
	if err != nil || r.Present != 1 || len(st.gets) != 0 {
		t.Errorf("%+v %v gets %v", r, err, st.gets)
	}
	if !strings.Contains(tl.String(), "left alone") {
		t.Errorf("log: %s", tl.String())
	}
	b, _ := os.ReadFile(filepath.Join(data, "raw", "v1", "2026-12-18", "a.tar.age"))
	if string(b) != "local" {
		t.Errorf("local copy changed to %q", b)
	}
}

func TestPullSkipsEmptyAndHugeObjects(t *testing.T) {
	data := t.TempDir()
	st := newFakeStore()
	st.objects["v1/2026-12-18/empty.tar.age"] = nil
	st.objects["v1/2026-12-18/huge.tar.age"] = []byte("x")
	st.sizes["v1/2026-12-18/huge.tar.age"] = maxArchiveBytes + 1
	lg, _ := newLogger()
	r, err := pull(context.Background(), st, data, 0, lg)
	if err != nil || r != (pullResult{Skipped: 2}) {
		t.Errorf("%+v %v", r, err)
	}
}

func TestPullListError(t *testing.T) {
	st := newFakeStore()
	st.listErr = errors.New("denied")
	lg, _ := newLogger()
	if _, err := pull(context.Background(), st, t.TempDir(), 0, lg); err == nil {
		t.Error("no error")
	}
}

// The copy's mtime is when the bucket received the archive, which derive
// uses to cap the archive's own exported_at.
func TestPullKeepsTheBucketsTime(t *testing.T) {
	data := t.TempDir()
	st := newFakeStore()
	at := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	st.objects["v1/2026-12-18/a.tar.age"] = []byte("one")
	st.added["v1/2026-12-18/a.tar.age"] = at
	lg, _ := newLogger()
	if _, err := pull(context.Background(), st, data, 0, lg); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(data, "raw", "v1", "2026-12-18", "a.tar.age"))
	if err != nil || !fi.ModTime().Equal(at) {
		t.Errorf("mtime %v %v", fi.ModTime(), err)
	}
}

// Anyone with the runners' token can fill the bucket, so pull stops before
// the disk does.
func TestPullStopsAtTheDiskFloor(t *testing.T) {
	data := t.TempDir()
	st := newFakeStore()
	st.objects["v1/2026-12-18/a.tar.age"] = []byte("0123456789")
	old := freeBytes
	t.Cleanup(func() { freeBytes = old })
	freeBytes = func(string) (uint64, error) { return 109, nil }
	lg, _ := newLogger()
	r, err := pull(context.Background(), st, data, 100, lg)
	if err == nil || !strings.Contains(err.Error(), "AGENT_RUNS_MIN_FREE_GB") || r.Copied != 0 || len(st.gets) != 0 {
		t.Errorf("%+v %v gets %v", r, err, st.gets)
	}
	freeBytes = func(string) (uint64, error) { return 110, nil }
	if r, err := pull(context.Background(), st, data, 100, lg); err != nil || r.Copied != 1 {
		t.Errorf("%+v %v", r, err)
	}
}
