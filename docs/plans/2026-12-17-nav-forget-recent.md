# nav: forget Recent entries — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** In `bridge nav`, let the user remove the selected Recent repo from the
MRU file (`x` / `delete`), or clear the whole MRU file (`X`, then `y`).

**Architecture:**

- Two new lock-holding, atomic-rewrite writers in `internal/store`.
- They are injected into `nav.Config` as funcs, wired in `cmd/bridge/nav.go`.
- nav runs them as `tea.Cmd`s and updates `m.mruPaths` from the result messages.
- Clear-all uses a dedicated `confirmClearRecent` model field. It cannot use
  `m.status`, because every keypress resets the status (`internal/nav/update.go:231-236`).

**Tech Stack:** Go stdlib, Bubble Tea, existing `store.AcquireLock`.

**Spec:** `docs/specs/2026-12-17-nav-forget-recent-design.md`

## Global Constraints

- No new Go modules.
- No `testify`. Use hand-rolled fakes.
- Use `t.TempDir()` for files.
- Do not change `go.mod`'s `go` line.
- No I/O in `Update` or `View`. Disk writes happen inside `tea.Cmd` funcs only.
- Copy, verbatim:
  - hint segment: ` · x forget · X clear all`
  - armed hint: `clear all recent repos? y confirm · any other key cancels`
  - success statuses: `forgot <label>` and `recent list cleared`
  - error statuses: `forget recent failed: <err>` and `clear recent failed: <err>`
- The hint segment appears **only** while `pickerFocus == focusRecent`. Existing
  goldens (`picker_recent_section` etc.) must stay byte-identical.
- Keep the MRU file format unchanged (newline-delimited paths).
- Windows parity: the atomic replace uses `os.Rename`, which replaces the
  destination on Windows too.

## Review Focus

1. **Duplicate lines for the same path.** The file is append-only, so `/r/a` can
   appear many times. Forgetting it must remove **all** copies, or `LoadMRU`
   resurfaces it. Task 1 tests this.
2. **Forgetting the last visible Recent row.** Focus must move back to the
   filter, not stay on an empty section. Task 3 tests this.
3. **`X` followed by a navigation key (↓, esc, q).** It must cancel and be
   swallowed. It must not move the cursor, and it must not quit. Task 3 tests
   this with `q`, which the picker-global switch would otherwise turn into
   `tea.Quit`.
4. **Write failure** (read-only cache dir). The status shows the error and
   `mruPaths` stays unchanged. Task 3 tests this.
5. **Missing MRU file.** Remove and Clear return nil and do not create the file.
   Task 1 tests this.

---

### Task 1: store `MRURemove` / `MRUClear`

**Files:** `internal/store/mru_writer.go`, `internal/store/mru_writer_test.go`

**Interfaces:**

- Produces:
  - `func MRURemove(path, target string) error`
  - `func MRUClear(path string) error`
  - both in package `store`

- [ ] **Step 1: Write the failing tests** in `internal/store/mru_writer_test.go`

```go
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
```

- [ ] **Step 2: Run, expect FAIL** (undefined: `MRURemove`, `MRUClear`)

Run: `go test ./internal/store -run 'TestMRURemove|TestMRUClear'`

- [ ] **Step 3: Implement** in `internal/store/mru_writer.go`

- `MRURemove`:
  - Validate the target.
  - Acquire `path+".lock"`.
  - `os.ReadFile`. `os.ErrNotExist` → return nil.
  - Keep lines whose `strings.TrimSpace` value is non-empty and `!= target`.
    Join each kept line with a trailing `\n`.
  - Call `replaceFileAtomic`.
- `MRUClear`:
  - Acquire the lock.
  - `os.Stat`. Not-exist → nil.
  - `replaceFileAtomic(path, nil)`.
- Unexported `replaceFileAtomic(path string, data []byte) error`:
  - `os.CreateTemp(filepath.Dir(path), ".mru-*")`, then write, `Sync`, `Close`.
  - `os.Chmod(tmp, 0o644)`.
  - `os.Rename(tmp, path)`.
  - On any error, `os.Remove(tmp)` and return the wrapped error
    (`fmt.Errorf("replace %s: %w", path, err)`).
- Update the `MRUTouch` doc comment: append-only on the hot path, deletes use the
  atomic temp-and-rename.

- [ ] **Step 4: Run, expect PASS**

Run: `go test -race ./internal/store`

- [ ] **Step 5: Commit**

```bash
git add internal/store/mru_writer.go internal/store/mru_writer_test.go
git commit -m "feat(store): add MRURemove and MRUClear"
```

### Task 2: nav Config funcs and wiring

**Files:** `internal/nav/types.go`, `cmd/bridge/nav.go`

**Interfaces:**

- Consumes: `store.MRURemove`, `store.MRUClear` (Task 1)
- Produces:
  - `Config.ForgetRecent func(path string) error`
  - `Config.ClearRecent func() error`
  - nil disables the matching key

- [ ] **Step 1: Add the two fields** to `Config` in `internal/nav/types.go`, next to
  `RecentPath`. Doc comments say they write the MRU file and that nil disables
  `x` / `X`.
- [ ] **Step 2: Wire them in `cmd/bridge/nav.go`**
  - Hoist `mruPath := filepath.Join(cacheRoot(), "mru")`.
  - Use it for `RecentPath`.
  - `ForgetRecent: func(p string) error { return store.MRURemove(mruPath, p) }`
  - `ClearRecent: func() error { return store.MRUClear(mruPath) }`
- [ ] **Step 3: Verify:** `go build ./... && go vet ./internal/nav ./cmd/bridge` is clean.
- [ ] **Step 4: Commit**

```bash
git add internal/nav/types.go cmd/bridge/nav.go
git commit -m "feat(nav): inject MRU forget/clear funcs into nav config"
```

### Task 3: nav keys, messages and state

**Files:** `internal/nav/model.go`, `internal/nav/update.go`, `internal/nav/data.go`, `internal/nav/recent_forget_test.go`

**Interfaces:**

- Consumes:
  - `Config.ForgetRecent`, `Config.ClearRecent` (Task 2)
  - existing `recentModel()` test helper (`internal/nav/update_test.go`)
- Produces:
  - `Model.confirmClearRecent bool`
  - `recentForgottenMsg{path, label string; err error}`
  - `recentClearedMsg{err error}`
  - `forgetRecentCmd(fn func(string) error, path, label string) tea.Cmd`
    and `clearRecentCmd(fn func() error) tea.Cmd`, in `data.go`

- [ ] **Step 1: Write the failing tests** in `internal/nav/recent_forget_test.go`

```go
type mruFake struct {
	forgot  []string
	cleared int
	err     error
}

func (f *mruFake) forget(p string) error { f.forgot = append(f.forgot, p); return f.err }
func (f *mruFake) clear() error          { f.cleared++; return f.err }

func recentFocused(f *mruFake) Model {
	m := recentModel() // mruPaths /r/b, /r/a; labels github/public/b, github/public/a
	m.cfg.ForgetRecent, m.cfg.ClearRecent = f.forget, f.clear
	m.pickerFocus = focusRecent
	m.filter.Blur()
	return m
}

func runCmd(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected a cmd")
	}
	out, _ := m.Update(cmd())
	return out.(Model)
}

func TestFocusRecent_X_ForgetsSelected(t *testing.T) {
	f := &mruFake{}
	m := recentFocused(f)
	m.recentSel = 1 // /r/a
	out, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	got := runCmd(t, out.(Model), cmd)
	if len(f.forgot) != 1 || f.forgot[0] != "/r/a" {
		t.Fatalf("ForgetRecent calls = %v, want [/r/a]", f.forgot)
	}
	if len(got.mruPaths) != 1 || got.mruPaths[0] != "/r/b" {
		t.Errorf("mruPaths = %v, want [/r/b]", got.mruPaths)
	}
	if got.recentSel != 0 || got.status != "forgot github/public/a" {
		t.Errorf("sel=%d status=%q", got.recentSel, got.status)
	}
}

func TestFocusRecent_Delete_ForgetsSelected(t *testing.T) {
	f := &mruFake{}
	m := recentFocused(f)
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyDelete})
	runCmd(t, m, cmd)
	if len(f.forgot) != 1 || f.forgot[0] != "/r/b" {
		t.Errorf("delete key: ForgetRecent calls = %v, want [/r/b]", f.forgot)
	}
}

func TestFocusRecent_ForgetLastRow_FocusesFilter(t *testing.T) {
	m := recentFocused(&mruFake{})
	m.mruPaths = []string{"/r/a"}
	out, _ := m.Update(recentForgottenMsg{path: "/r/a", label: "github/public/a"})
	if got := out.(Model); got.pickerFocus != focusFilter {
		t.Errorf("focus = %d, want focusFilter", got.pickerFocus)
	}
}

func TestFocusRecent_ForgetError_KeepsPaths(t *testing.T) {
	m := recentFocused(&mruFake{})
	out, _ := m.Update(recentForgottenMsg{path: "/r/b", label: "github/public/b", err: errors.New("ro fs")})
	got := out.(Model)
	if len(got.mruPaths) != 2 || got.status != "forget recent failed: ro fs" {
		t.Errorf("paths=%v status=%q", got.mruPaths, got.status)
	}
}

func TestFocusRecent_ShiftX_Y_ClearsAll(t *testing.T) {
	f := &mruFake{}
	m := recentFocused(f)
	out, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'X'}})
	if cmd != nil || !out.(Model).confirmClearRecent || f.cleared != 0 {
		t.Fatalf("X must only arm: armed=%v cleared=%d", out.(Model).confirmClearRecent, f.cleared)
	}
	out, cmd = out.(Model).Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	got := runCmd(t, out.(Model), cmd)
	if f.cleared != 1 || got.mruPaths != nil || got.confirmClearRecent {
		t.Errorf("cleared=%d paths=%v armed=%v", f.cleared, got.mruPaths, got.confirmClearRecent)
	}
	if got.status != "recent list cleared" || got.pickerFocus != focusFilter {
		t.Errorf("status=%q focus=%d", got.status, got.pickerFocus)
	}
}

func TestFocusRecent_ShiftX_OtherKey_CancelsAndSwallows(t *testing.T) {
	f := &mruFake{}
	m := recentFocused(f)
	out, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'X'}})
	out, cmd := out.(Model).Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	got := out.(Model)
	if cmd != nil || got.confirmClearRecent || f.cleared != 0 || got.pickerFocus != focusRecent {
		t.Errorf("cancel: cmd=%v armed=%v cleared=%d focus=%d", cmd != nil, got.confirmClearRecent, f.cleared, got.pickerFocus)
	}
}

func TestClearRecentError_KeepsPaths(t *testing.T) {
	m := recentFocused(&mruFake{})
	out, _ := m.Update(recentClearedMsg{err: errors.New("ro fs")})
	got := out.(Model)
	if len(got.mruPaths) != 2 || got.status != "clear recent failed: ro fs" {
		t.Errorf("paths=%v status=%q", got.mruPaths, got.status)
	}
}

func TestFocusRecent_NilFuncs_NoOp(t *testing.T) {
	m := recentModel()
	m.pickerFocus = focusRecent
	m.filter.Blur()
	for _, r := range []rune{'x', 'X'} {
		out, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		if cmd != nil || out.(Model).confirmClearRecent {
			t.Errorf("%c with nil funcs must be a no-op", r)
		}
	}
}
```

- [ ] **Step 2: Run, expect FAIL** (undefined: `recentForgottenMsg`, `confirmClearRecent`, …)

Run: `go test ./internal/nav -run 'TestFocusRecent_|TestClearRecent'`

- [ ] **Step 3: Implement**
  - `model.go`: add `confirmClearRecent bool` next to `recentSel`.
  - `data.go`: add the two msg types and `forgetRecentCmd` / `clearRecentCmd`.
    Each calls its fn and wraps the result in its msg.
  - `update.go`, top-level `Update` switch:
    - `recentForgottenMsg`:
      - On error, set status `forget recent failed: <err>`.
      - Otherwise filter `path` out of `m.mruPaths`, clamp `recentSel`, and set
        status `forgot <label>`.
      - Then, if `!m.recentVisible()` and focus is `focusRecent`, set
        `pickerFocus = focusFilter` and call `filter.Focus()`.
    - `recentClearedMsg`: same shape. Success sets `mruPaths = nil` and status
      `recent list cleared`.
  - `update.go`, `updatePicker` (`:433`): put the armed check **first**, right
    after the `repoModal` guard and before the picker-global `switch`.
    Otherwise `q`, `esc` or `ctrl+c` would quit (`:438-457`) instead of
    cancelling.
    - If `m.confirmClearRecent`: set it to false, then if the key is `y` and
      `ClearRecent != nil`, return `clearRecentCmd`. Otherwise return `m, nil`
      (the key is swallowed).
  - Recent-focus key switch (`:529`), add cases:
    - `"x", "delete"`: if `ForgetRecent != nil`, return
      `forgetRecentCmd(fn, rows[sel].repo.Path, rows[sel].label)`.
    - `"X"`: if `ClearRecent != nil`, set `confirmClearRecent = true`.
  - The status reset at `:236` runs before these handlers. That is fine,
    because the msg handlers set the status afterwards.

- [ ] **Step 4: Run, expect PASS**

Run: `go test -race ./internal/nav`. The whole package must pass, existing
goldens included.

- [ ] **Step 5: Commit**

```bash
git add internal/nav/model.go internal/nav/update.go internal/nav/data.go internal/nav/recent_forget_test.go
git commit -m "feat(nav): forget a Recent entry (x) or clear all (X, y)"
```

### Task 4: hint line

**Files:** `internal/nav/view.go`, `internal/nav/recent_forget_test.go`

**Interfaces:**

- Consumes: `Model.confirmClearRecent`, `Config.ForgetRecent` (Tasks 2–3)

- [ ] **Step 1: Write the failing test** (append to `recent_forget_test.go`)

```go
func TestViewPicker_RecentHints(t *testing.T) {
	m := recentFocused(&mruFake{})
	m.width, m.height = 200, 40
	if !strings.Contains(stripANSI(m.viewPicker()), "x forget · X clear all") {
		t.Error("Recent focus should advertise x/X")
	}
	m.pickerFocus = focusFilter
	if strings.Contains(stripANSI(m.viewPicker()), "x forget") {
		t.Error("x/X hint must only show in Recent focus")
	}
	m.pickerFocus = focusRecent
	m.confirmClearRecent = true
	if !strings.Contains(stripANSI(m.viewPicker()), "clear all recent repos? y confirm · any other key cancels") {
		t.Error("armed state should show the confirm prompt")
	}
}
```

- [ ] **Step 2: Run, expect FAIL**

Run: `go test ./internal/nav -run TestViewPicker_RecentHints`

- [ ] **Step 3: Implement** in `viewPicker`'s hint block (`view.go:318-335`):
  - If `m.confirmClearRecent`, the hint is the armed prompt verbatim.
  - Else, if `pickerFocus == focusRecent` and `cfg.ForgetRecent != nil`, append
    ` · x forget · X clear all` before ` · q quit`.

- [ ] **Step 4: Run, expect PASS**

Run: `go test -race ./internal/nav`. All goldens stay unchanged; do **not** run
`-update`.

- [ ] **Step 5: Commit**

```bash
git add internal/nav/view.go internal/nav/recent_forget_test.go
git commit -m "feat(nav): advertise x/X in the Recent hint line"
```

### Task 5: docs and full verification

**Files:** `README.md`, `CHANGELOG.md`

- [ ] **Step 1:** In the `bridge nav` paragraph of `README.md` (line ~65), add one
  sentence: on a Recent row, `x` (or Delete) forgets that repo, and `X` then `y`
  clears the whole recent list. The repos themselves are untouched.
- [ ] **Step 2:** Under `CHANGELOG.md` `[Unreleased]` → `### Added`, add:
  `- nav: forget a Recent entry (x) or clear the whole Recent list (X, y) (#199)`.
- [ ] **Step 3: Verify:**
  - `gofmt -l .` prints nothing.
  - `go vet ./...` is clean.
  - `golangci-lint run` is clean.
  - `just test` passes.
- [ ] **Step 4: Commit**

```bash
git add README.md CHANGELOG.md
git commit -m "docs(nav): document forgetting Recent entries"
```
