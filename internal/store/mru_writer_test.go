package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMRUTouchAppendsLine(t *testing.T) {
	p := filepath.Join(t.TempDir(), "mru")
	if err := MRUTouch(p, "/a"); err != nil {
		t.Fatal(err)
	}
	if err := MRUTouch(p, "/b"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) != 2 || lines[0] != "/a" || lines[1] != "/b" {
		t.Errorf("got %v", lines)
	}
}

func TestMRUTouchCreatesParent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nested", "mru")
	if err := MRUTouch(p, "/x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Errorf("file not created: %v", err)
	}
}

func TestMRUTouchRejectsEmptyPath(t *testing.T) {
	if err := MRUTouch(filepath.Join(t.TempDir(), "mru"), ""); err == nil {
		t.Error("expected error on empty path")
	}
}

func TestMRURemove_DropsAllCopiesKeepsOrder(t *testing.T) {
	p := filepath.Join(t.TempDir(), "mru")
	if err := os.WriteFile(p, []byte("/a\n/b\n/a\n\n/c\n/a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := MRURemove(p, "/a"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if got := string(b); got != "/b\n/c\n" {
		t.Errorf("got %q, want %q", got, "/b\n/c\n")
	}
}

func TestMRURemove_RejectsEmptyTarget(t *testing.T) {
	if err := MRURemove(filepath.Join(t.TempDir(), "mru"), ""); err == nil {
		t.Error("expected error on empty target")
	}
}

func TestMRUClear_EmptiesFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "mru")
	if err := os.WriteFile(p, []byte("/a\n/b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := MRUClear(p); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil || len(b) != 0 {
		t.Errorf("want empty existing file, got %q err=%v", b, err)
	}
}

func TestMRURemoveAndClear_MissingFile_NoOp(t *testing.T) {
	tests := []struct {
		name string
		call func(p string) error
	}{
		{"remove", func(p string) error { return MRURemove(p, "/a") }},
		{"clear", MRUClear},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "mru")
			if err := tt.call(p); err != nil {
				t.Fatalf("missing file should be a no-op, got %v", err)
			}
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Errorf("missing file must not be created, stat err=%v", err)
			}
		})
	}
}

func TestMRURemoveAndClear_HoldLock(t *testing.T) {
	tests := []struct {
		name string
		call func(p string) error
	}{
		{"remove", func(p string) error { return MRURemove(p, "/a") }},
		{"clear", MRUClear},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "mru")
			if err := os.WriteFile(p, []byte("/a\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			lock, err := AcquireLock(p + ".lock")
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- tt.call(p) }()
			select {
			case <-done:
				t.Fatal("returned while lock held")
			case <-time.After(100 * time.Millisecond):
				// good
			}
			if err := lock.Release(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Errorf("after release: %v", err)
			}
		})
	}
}

func TestMRUTouchHoldsLockDuringWrite(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "mru")
	lock, err := AcquireLock(p + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- MRUTouch(p, "/a")
	}()
	select {
	case <-done:
		t.Fatal("MRUTouch returned while lock held")
	case <-time.After(100 * time.Millisecond):
		// good
	}
	_ = lock.Release()
	if err := <-done; err != nil {
		t.Errorf("MRUTouch after release: %v", err)
	}
}
