package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MRUTouch appends path to the MRU file. The most-recently-used path is the
// last line. Concurrent writers serialize via flock on "<file>.lock".
//
// Append-only on the hot path: dedupe happens at read time (see core.LoadMRU).
// Keeps writes O(1) and crash-safe — no rewrite, so a torn write can only ever
// drop the current append, never corrupt earlier history. Deletes (MRURemove,
// MRUClear) are rare and user-initiated, and keep that guarantee by rewriting
// into a temp file and renaming it over the original.
func MRUTouch(path, target string) error {
	if target == "" {
		return errors.New("MRUTouch: empty target")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	lock, err := AcquireLock(path + ".lock")
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }() // best-effort unlock on exit

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }() // best-effort close; write errors are checked below
	if _, err := f.WriteString(target + "\n"); err != nil {
		return err
	}
	return f.Sync()
}

// MRURemove drops every line equal to target from the MRU file, keeping the
// order of the rest. All copies go: the file is append-only, so one path can
// appear many times, and core.LoadMRU would resurface the entry from any line
// left behind. Blank lines are dropped with them (LoadMRU ignores those too).
// A missing file is a no-op and is not created. Serializes via flock on
// "<file>.lock", like MRUTouch.
func MRURemove(path, target string) error {
	if target == "" {
		return errors.New("MRURemove: empty target")
	}
	lock, err := AcquireLock(path + ".lock")
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }() // best-effort unlock on exit

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var kept strings.Builder
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == target {
			continue
		}
		kept.WriteString(line + "\n")
	}
	return replaceFileAtomic(path, []byte(kept.String()))
}

// MRUClear empties the MRU file. A missing file is a no-op and is not created.
// Serializes via flock on "<file>.lock", like MRUTouch.
func MRUClear(path string) error {
	lock, err := AcquireLock(path + ".lock")
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }() // best-effort unlock on exit

	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return replaceFileAtomic(path, nil)
}

// replaceFileAtomic writes data to a temp file beside path and renames it over
// path, so a crash leaves either the whole old file or the whole new one.
// os.Rename replaces the destination on Windows as well as on Unix.
func replaceFileAtomic(path string, data []byte) error {
	fail := func(err error) error { return fmt.Errorf("replace %s: %w", path, err) }

	tmp, err := os.CreateTemp(filepath.Dir(path), ".mru-*")
	if err != nil {
		return fail(err)
	}
	name := tmp.Name()
	if err := writeAndClose(tmp, data); err != nil {
		_ = os.Remove(name) // best-effort cleanup; the write error is what matters
		return fail(err)
	}
	if err := os.Chmod(name, 0o644); err != nil {
		_ = os.Remove(name) // best-effort cleanup; the chmod error is what matters
		return fail(err)
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name) // best-effort cleanup; the rename error is what matters
		return fail(err)
	}
	return nil
}

// writeAndClose writes data to f, flushes it to disk and closes f, so the
// renamed file is durable rather than only in the page cache.
func writeAndClose(f *os.File, data []byte) error {
	if _, err := f.Write(data); err != nil {
		_ = f.Close() // best-effort close; the write error is the one to report
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close() // best-effort close; the sync error is the one to report
		return err
	}
	return f.Close()
}
