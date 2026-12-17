# MCP `put_file` follow-ups (#229) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Audit confirmed policy refusals, document the `dir/**/<glob>` allowlist form everywhere, generalise the `--read-only` docs, and pin the trailing-slash rejection with a test.

**Architecture:** Two one-line `auditLog` additions in `internal/mcp/tools_write.go`, doc-comment / flag-help / cheatsheet wording, one table-test row. No behaviour change to `PathAllowlist.Allows`, no `audit.Entry` schema change.

**Tech Stack:** Go, stdlib `testing` (hand-rolled fakes), Cobra.

**Spec:** `docs/superpowers/specs/2026-12-17-mcp-put-file-followups-design.md`

## Global Constraints

- Audit only confirmed calls (`confirm:true`); drafts never write an audit entry (`docs/mcp-cheatsheet.md:50`, `TestHandleUpdateRepo_DraftDoesNotLogAudit`).
- Outcome value for policy refusals is the existing `"refused"`; do not add fields or values to `audit.Entry`.
- Error messages returned to callers stay unchanged.
- No testify/mocks; reuse `newFakeFull`, `depsWith`, `boolPtr`, `audit.Open` as existing tests do.
- After every change: `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...`.

## Review Focus

- A **draft** (`confirm:false`) for a denied path must still return the allowlist error and log nothing — covered in Task 1.
- A `.github/...` denial (deny-prefix branch, not the pattern miss) must also log `refused` — covered in Task 1.
- A refused write must not also call the forge — Task 1 asserts `PutFile` was not called via the fake (`gh.putCalled == false`, `internal/mcp/tools_test.go:63`).
- `update_repo` with `archived:false` must not log `refused` — already covered by `TestHandleUpdateRepo_ArchivedFalseDoesNotRequireAllowDestructive` (it succeeds); no new test.
- `--help` must still show the default `docs/**/*.md,*.md` — unchanged flag default; no new test.

---

### Task 1: Audit `put_file` allowlist / `.github` denials on confirmed calls

**Files:** `internal/mcp/tools_write.go`, `internal/mcp/tools_write_test.go`

**Interfaces:**
- Consumes: `Deps.auditLog(audit.Entry)` (`internal/mcp/tools.go:237`)
- Produces: none

- [ ] **Step 1: Write the failing tests** in `internal/mcp/tools_write_test.go`, following the pattern of `TestHandlePutFile_PutFileErrorLogsErrorOutcome`:

  - `TestHandlePutFile_ConfirmedAllowlistDenialLogsRefused` — table-driven with `t.Run`, two rows:
    - `outside-allowlist`: `d.PathAllowlist = DefaultPathAllowlist`, `Path: "internal/mcp/tools.go"`
    - `github-deny`: `d.PathAllowlist = PathAllowlist{".github/**"}`, `Path: ".github/workflows/ci.yml"`

    Each with `Confirm: true`, `Message: "m"`, `d.Audit` set to a fresh `audit.Open(filepath.Join(t.TempDir(), "audit.jsonl"))`. Assert: `err != nil`; audit file contains `"tool":"put_file"` and `"outcome":"refused"` and `"confirm":true`; `gh.putCalled` is `false`.
  - `TestHandlePutFile_DraftAllowlistDenialDoesNotLogAudit` — `Path: "internal/mcp/tools.go"`, `Confirm: false`, default allowlist. Assert `err != nil` and the audit file is empty (`len(data) == 0`).

- [ ] **Step 2: Run to verify the confirmed test fails**

  Run: `go test ./internal/mcp -run 'TestHandlePutFile_(ConfirmedAllowlistDenial|DraftAllowlistDenial)' -v`
  Expected: `ConfirmedAllowlistDenialLogsRefused` FAILS (empty audit file); the draft test passes.

- [ ] **Step 3: Implement** — in `handlePutFile`, inside the `if !allowlist.Allows(in.Path)` branch (`tools_write.go:487`), before the existing `return`, add: when `in.Confirm`, `d.auditLog(audit.Entry{Forge: in.Forge, Owner: in.Owner, Repo: in.Repo, Tool: "put_file", Confirm: true, Outcome: "refused"})`. Keep the check before the draft gate and keep the error text.

- [ ] **Step 4: Run to verify both pass**

  Run: `go test ./internal/mcp -run TestHandlePutFile -v`
  Expected: PASS (all `TestHandlePutFile_*`).

- [ ] **Step 5: Commit**

  ```bash
  git add internal/mcp/tools_write.go internal/mcp/tools_write_test.go
  git commit -m "fix(mcp): audit confirmed put_file allowlist denials as refused"
  ```

### Task 2: Audit `update_repo` archive refused without `--allow-destructive`

**Files:** `internal/mcp/tools_write.go`, `internal/mcp/tools_write_test.go`, `docs/mcp-cheatsheet.md`

**Interfaces:**
- Consumes: `Deps.auditLog(audit.Entry)`
- Produces: none

- [ ] **Step 1: Write the failing test** `TestHandleUpdateRepo_ArchiveWithoutAllowDestructiveLogsRefused`: `d.AllowDestructive = false`, `d.Audit` from `audit.Open` on a temp path, input `Archived: boolPtr(true), Confirm: true`. Assert `err != nil` and the audit file contains `"tool":"update_repo"` and `"outcome":"refused"`.

- [ ] **Step 2: Run to verify it fails**

  Run: `go test ./internal/mcp -run TestHandleUpdateRepo_ArchiveWithoutAllowDestructiveLogsRefused -v`
  Expected: FAIL (empty audit file).

- [ ] **Step 3: Implement** — in `handleUpdateRepo`'s `in.Archived != nil && *in.Archived && !d.AllowDestructive` branch (`tools_write.go:184`), before the `return`, add `d.auditLog(audit.Entry{Forge: in.Forge, Owner: in.Owner, Repo: in.Repo, Tool: "update_repo", Confirm: true, Outcome: "refused"})`. (The branch is already after the confirm gate.)

- [ ] **Step 4: Run to verify it passes**

  Run: `go test ./internal/mcp -run TestHandleUpdateRepo -v`
  Expected: PASS.

- [ ] **Step 5: Document the refused outcome** — `docs/mcp-cheatsheet.md:50-52`: change "success or error" so it reads that every confirmed write is logged with outcome success, error, or **refused** (a policy gate — the `put_file` path allowlist or `--allow-destructive` — turned it down). Commit together:

  ```bash
  git add internal/mcp/tools_write.go internal/mcp/tools_write_test.go docs/mcp-cheatsheet.md
  git commit -m "fix(mcp): audit update_repo archive refusals and document refused outcome"
  ```

### Task 3: Document the `dir/**/<glob>` allowlist form and generalise `--read-only`

**Files:** `internal/mcp/pathallow.go`, `cmd/bridge/mcp.go`, `docs/mcp-cheatsheet.md`

**Interfaces:** none (docs and help text only)

- [ ] **Step 1: `PathAllowlist` doc comment** (`internal/mcp/pathallow.go:7-15`) lists three forms, matching `matchesAllowlistPattern`:
  - `"dir/**"` — `dir` itself or any path under `dir/`, at any depth
  - `"dir/**/<glob>"` — any path under `dir/`, at any depth, whose file name matches `<glob>` (e.g. the default `"docs/**/*.md"`)
  - `"*.ext"` (any pattern without `/`) — a root-level file matching the glob

  Keep the "anything else is an exact-path match" and nil/empty sentences.

- [ ] **Step 2: Flag help** (`cmd/bridge/mcp.go:62`): replace `(each entry is "dir/**" or a root-level "*.ext" glob)` with `(each entry is "dir/**", "dir/**/<glob>" matching file names at any depth, a root-level "*.ext" glob, or an exact path)`. Default value unchanged.

- [ ] **Step 3: Cheatsheet**
  - `docs/mcp-cheatsheet.md:95` (`--put-file-allowlist` row): add the three pattern forms in the same words as Step 1.
  - `docs/mcp-cheatsheet.md:91` (`--read-only` row): replace the tool enumeration with "Omits every write tool — each row above marked *Not registered when `--read-only`*. They're never registered, not just gated".

- [ ] **Step 4: Verify**

  Run: `go build ./... && go run ./cmd/bridge mcp serve --help | grep -A1 put-file-allowlist`
  Expected: help line shows `dir/**/<glob>` and default `docs/**/*.md,*.md`.

- [ ] **Step 5: Commit**

  ```bash
  git add internal/mcp/pathallow.go cmd/bridge/mcp.go docs/mcp-cheatsheet.md
  git commit -m "docs(mcp): document dir/**/glob allowlist form and generalise --read-only"
  ```

### Task 4: Pin trailing-slash rejection in `pathallow_test.go`

**Files:** `internal/mcp/pathallow_test.go`

**Interfaces:** none

This is a characterization test: it passes immediately (`filepath.Clean("docs/") == "docs"` ≠ input, `pathallow.go:45`). That is expected — the point is to make the strictness explicit.

- [ ] **Step 1: Add rows** to `TestPathAllowlist_Allows`:

  ```go
  {"trailing-slash-dir-rejected-by-clean-equality", PathAllowlist{"docs/**"}, "docs/", false},
  {"trailing-slash-nested-dir-rejected-by-clean-equality", PathAllowlist{"docs/**"}, "docs/ai-notes/", false},
  ```

- [ ] **Step 2: Run**

  Run: `go test ./internal/mcp -run TestPathAllowlist_Allows -v`
  Expected: PASS, including the two new subtests.

- [ ] **Step 3: Commit**

  ```bash
  git add internal/mcp/pathallow_test.go
  git commit -m "test(mcp): pin trailing-slash rejection in path allowlist"
  ```

### Task 5: Full verification

**Files:** none (verification only)

- [ ] **Step 1:** `gofmt -l .` — expected: no output
- [ ] **Step 2:** `go vet ./...` — expected: clean
- [ ] **Step 3:** `golangci-lint run` — expected: clean
- [ ] **Step 4:** `go test -race ./...` — expected: all packages `ok`
