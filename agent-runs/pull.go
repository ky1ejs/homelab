package main

// pull copies new archives from the bucket into <data>/raw/, and never
// changes or deletes one already there: the bucket and raw/ are both
// append-only, so the copy here is also the backup of the bucket.
//
// Each copy's mtime is set to the time the bucket received it, which derive
// uses to cap the uploader's exported_at. And pull stops before the data
// folder's disk falls below minFree bytes free, so archives that anyone with
// the runners' token can add cannot fill the disk.

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
)

// The prefix the exporter writes under, and the only keys pull accepts. The
// date folder and the safe characters mean a key can never name a path
// outside raw/v1/, whatever the bucket holds.
const pullPrefix = "v1/"

var keyPattern = regexp.MustCompile(`^v1/[0-9]{4}-[0-9]{2}-[0-9]{2}/[A-Za-z0-9][A-Za-z0-9._-]{0,200}\.tar\.age$`)

// maxArchiveBytes is the largest object pull copies. A run's archive is tens
// of MB; anything this size is a mistake or not ours, and is skipped.
const maxArchiveBytes = 2 << 30

var plainMD5 = regexp.MustCompile(`^[0-9a-f]{32}$`)

type pullResult struct {
	Copied, Present, Skipped int
}

// freeBytes is the space free to this process on dir's file system. A
// variable so the tests can run out of disk.
var freeBytes = func(dir string) (uint64, error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(dir, &fs); err != nil {
		return 0, err
	}
	return uint64(fs.Bavail) * uint64(fs.Bsize), nil
}

func pull(ctx context.Context, st Store, dataDir string, minFree uint64, lg *log.Logger) (pullResult, error) {
	var res pullResult
	objs, err := st.List(ctx, pullPrefix)
	if err != nil {
		return res, err
	}
	var failed int
	for _, o := range objs {
		if !keyPattern.MatchString(o.Key) {
			lg.Printf("pull: skipped %q: not a key the exporter writes", o.Key)
			res.Skipped++
			continue
		}
		if o.Size <= 0 || o.Size > maxArchiveBytes {
			lg.Printf("pull: skipped %s: %d bytes", o.Key, o.Size)
			res.Skipped++
			continue
		}
		dst := filepath.Join(dataDir, "raw", filepath.FromSlash(o.Key))
		if fi, err := os.Stat(dst); err == nil {
			if fi.Size() != o.Size {
				// Objects are never overwritten (README: The bucket), so this is
				// a damaged copy here or a changed object there. Keep both
				// sides as they are and say so; a person decides.
				lg.Printf("pull: %s is %d bytes here and %d in the bucket; left alone", o.Key, fi.Size(), o.Size)
			}
			res.Present++
			continue
		}
		free, err := freeBytes(dataDir)
		if err != nil {
			return res, fmt.Errorf("pull: free space: %w", err)
		}
		if free < minFree+uint64(o.Size) {
			return res, fmt.Errorf("pull: stopped with %d bytes free, under AGENT_RUNS_MIN_FREE_GB; %s and any after it wait", free, o.Key)
		}
		if err := fetch(ctx, st, o, dst); err != nil {
			lg.Printf("pull: %s: %v", o.Key, err)
			failed++
			continue
		}
		res.Copied++
	}
	if failed > 0 {
		return res, fmt.Errorf("pull: %d of %d archives failed", failed, len(objs))
	}
	return res, nil
}

// fetch writes o to dst through a temporary file in the same folder, so dst
// either holds the whole object or does not exist.
func fetch(ctx context.Context, st Store, o Object, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	body, err := st.Get(ctx, o.Key)
	if err != nil {
		return err
	}
	defer body.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".pull-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	h := md5.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(body, o.Size+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n != o.Size {
		return fmt.Errorf("got %d bytes, the listing said %d", n, o.Size)
	}
	// A single-part upload's ETag is its MD5. A multipart one's has a dash
	// and is not, so only the size checks it.
	if plainMD5.MatchString(o.ETag) && hex.EncodeToString(h.Sum(nil)) != o.ETag {
		return errors.New("MD5 does not match the ETag")
	}
	if !o.LastModified.IsZero() {
		if err := os.Chtimes(tmp.Name(), o.LastModified, o.LastModified); err != nil {
			return err
		}
	}
	return os.Rename(tmp.Name(), dst)
}
