package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"filippo.io/age"
)

// newKey makes an age key pair for one test.
func newKey(t *testing.T) (*age.X25519Identity, []age.Identity, []age.Recipient) {
	t.Helper()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	return id, []age.Identity{id}, []age.Recipient{id.Recipient()}
}

// file is one entry for makeArchive.
type file struct{ name, body string }

// makeArchive returns an encrypted archive holding m and files, in order.
func makeArchive(t *testing.T, m Meta, files []file, rs []age.Recipient) []byte {
	t.Helper()
	var entries []archiveFile
	for _, f := range files {
		body := f.body
		entries = append(entries, archiveFile{Name: f.name, Open: func() (io.ReadCloser, int64, error) {
			return io.NopCloser(strings.NewReader(body)), int64(len(body)), nil
		}})
	}
	var buf bytes.Buffer
	if err := writeArchive(&buf, m, entries, rs); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// putArchive writes an archive under <data>/raw/<key>.
// setReceived sets when the bucket received an archive, as pull does.
func setReceived(t *testing.T, data, key string, at time.Time) {
	t.Helper()
	p := filepath.Join(data, "raw", filepath.FromSlash(key))
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

func putArchive(t *testing.T, data, key string, b []byte) {
	t.Helper()
	p := filepath.Join(data, "raw", filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	// Received far in the future, so it never caps exported_at unless a
	// test sets it with setReceived.
	setReceived(t, data, key, time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC))
}

// readTable decodes <data>/tables/<name>.jsonl into rows of T.
func readTable[T any](t *testing.T, data, name string) []T {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(data, "tables", name+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var rows []T
	dec := json.NewDecoder(bytes.NewReader(b))
	for dec.More() {
		var r T
		if err := dec.Decode(&r); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, r)
	}
	return rows
}

// lines joins JSON values, one a line, as a transcript or event log.
func lines(t *testing.T, vs ...any) string {
	t.Helper()
	var b strings.Builder
	for _, v := range vs {
		if s, ok := v.(string); ok {
			b.WriteString(s + "\n")
			continue
		}
		j, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(j)
		b.WriteByte('\n')
	}
	return b.String()
}

// testLog collects what the code logs, for tests that check a warning.
type testLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *testLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *testLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func newLogger() (*log.Logger, *testLog) {
	tl := &testLog{}
	return log.New(tl, "", 0), tl
}

// fakeStore is a bucket in memory.
type fakeStore struct {
	objects map[string][]byte
	etags   map[string]string // overrides the MD5 ETag
	sizes   map[string]int64  // overrides the listed size
	listErr error
	getErr  map[string]error
	added   map[string]time.Time // the listed LastModified
	gets    []string
}

func newFakeStore() *fakeStore {
	return &fakeStore{objects: map[string][]byte{}, etags: map[string]string{},
		sizes: map[string]int64{}, getErr: map[string]error{}, added: map[string]time.Time{}}
}

func (f *fakeStore) List(_ context.Context, prefix string) ([]Object, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []Object
	for k, b := range f.objects {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		sum := md5.Sum(b)
		o := Object{Key: k, Size: int64(len(b)), ETag: hex.EncodeToString(sum[:]), LastModified: f.added[k]}
		if e, ok := f.etags[k]; ok {
			o.ETag = e
		}
		if s, ok := f.sizes[k]; ok {
			o.Size = s
		}
		out = append(out, o)
	}
	return out, nil
}

func (f *fakeStore) Get(_ context.Context, key string) (io.ReadCloser, error) {
	f.gets = append(f.gets, key)
	if err := f.getErr[key]; err != nil {
		return nil, err
	}
	b, ok := f.objects[key]
	if !ok {
		return nil, errors.New("no such key")
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}
