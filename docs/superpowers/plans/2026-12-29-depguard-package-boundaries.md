# Depguard Package Boundaries Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A forbidden import between bridge's internal packages fails the required `golangci-lint` check.

**Architecture:** Enable the `depguard` linter that ships with golangci-lint. Four inner packages get an allow-list, the four surfaces may not import each other. A blocklist file keeps rule changes out of the AI-merge lane.

**Tech Stack:** golangci-lint v2.1.6 (depguard), Go.

**Spec:** `docs/superpowers/specs/2026-12-29-depguard-package-boundaries-design.md`

## Global Constraints

- Do not touch `.github/workflows/`, `go.mod` or `go.sum`.
- Verify with golangci-lint **v2.1.6**, the version in `.github/workflows/go.yml`, built with the repo's Go. A prebuilt binary refuses this `go.mod`.
- Every depguard rule has `list-mode: lax`. Without it an `allow` list also blocks the standard library.
- If the current code violates a rule, stop and report it. Do not weaken the rule or refactor the package.
- The deliberately bad imports are never committed.

## Review Focus

- External test package importing its own package (`package core_test`): allowed. Pinned in Task 1, Step 5.
- Standard library and third-party imports in a restricted package: allowed. Pinned by the clean run in Task 1, Step 3.
- `api` importing `cockpit`: still allowed, `cockpit` is not a surface in this rule. Pinned by the clean run.
- PR that changes only `.claude-auto-merge-blocklist`: blocked from AI merge as well. Pinned in Task 2, Step 1.

---

### Task 1: Enforce the boundaries in golangci-lint

**Files:** `.golangci.yml`

- [ ] **Step 1: Build the CI version of the linter outside the repo**

```bash
export LINT_BIN="$(mktemp -d)"
GOBIN="$LINT_BIN" go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.1.6
"$LINT_BIN/golangci-lint" version
```

Expected: `v2.1.6`. If your shell does not keep variables between commands, reuse the printed path literally.

- [ ] **Step 2: Add a forbidden import and see that nothing catches it yet**

```bash
printf 'package core\n\nimport _ "github.com/freaxnx01/bridge/internal/usage"\n' > internal/core/zz_bad.go
"$LINT_BIN/golangci-lint" run ./internal/core/...
```

Expected: `0 issues.` This is the gap. Then `rm internal/core/zz_bad.go`.

- [ ] **Step 3: Enable depguard with these rules**

In `linters.enable`, add the first line below. Under `linters.settings`, add the `depguard` block before `errcheck`. Extend the policy comment at the top of the file: it says "three" additions, make it four and name depguard.

```yaml
    - depguard    # package boundaries, see settings.depguard
    depguard:
      rules:
        store:
          list-mode: lax
          files:
            - "**/internal/store/**"
          allow:
            - github.com/freaxnx01/bridge/internal/store
          deny:
            - pkg: github.com/freaxnx01/bridge/internal
              desc: "store is the bottom layer: no internal imports"
        forge:
          list-mode: lax
          files:
            - "**/internal/forge/**"
          allow:
            - github.com/freaxnx01/bridge/internal/forge
            - github.com/freaxnx01/bridge/internal/store
          deny:
            - pkg: github.com/freaxnx01/bridge/internal
              desc: "forge may import only internal/store"
        core:
          list-mode: lax
          files:
            - "**/internal/core/**"
          allow:
            - github.com/freaxnx01/bridge/internal/core
            - github.com/freaxnx01/bridge/internal/forge
            - github.com/freaxnx01/bridge/internal/store
          deny:
            - pkg: github.com/freaxnx01/bridge/internal
              desc: "core may import only internal/forge and internal/store"
        dispatch:
          list-mode: lax
          files:
            - "**/internal/dispatch/**"
          allow:
            - github.com/freaxnx01/bridge/internal/dispatch
            - github.com/freaxnx01/bridge/internal/forge
            - github.com/freaxnx01/bridge/internal/store
            - github.com/freaxnx01/bridge/internal/usage
          deny:
            - pkg: github.com/freaxnx01/bridge/internal
              desc: "dispatch may import only internal/forge, store and usage"
        surfaces:
          list-mode: lax
          files:
            - "!$test"
            - "**/internal/api/**"
            - "**/internal/mcp/**"
            - "**/internal/nav/**"
            - "**/internal/tui/**"
          deny:
            - pkg: github.com/freaxnx01/bridge/internal/api
              desc: "a surface must not import another surface"
            - pkg: github.com/freaxnx01/bridge/internal/mcp
              desc: "a surface must not import another surface"
            - pkg: github.com/freaxnx01/bridge/internal/nav
              desc: "a surface must not import another surface"
            - pkg: github.com/freaxnx01/bridge/internal/tui
              desc: "a surface must not import another surface"
```

Run: `"$LINT_BIN/golangci-lint" config verify && "$LINT_BIN/golangci-lint" run ./...`
Expected: exit 0, `0 issues.`

- [ ] **Step 4: Show the gate going red, one bad import per rule**

```bash
for x in store:scope forge:scope core:usage dispatch:tui nav:tui api:tui mcp:nav; do
  printf 'package %s\n\nimport _ "github.com/freaxnx01/bridge/internal/%s"\n' "${x%:*}" "${x#*:}" > "internal/${x%:*}/zz_bad.go"
done
"$LINT_BIN/golangci-lint" run --enable-only depguard ./internal/{store,forge,core,dispatch,nav,api,mcp}/...
```

Expected: exit 1, `7 issues`, one per package, each with its `desc` text. Keep the output for Step 6. Then `rm internal/*/zz_bad.go`.

- [ ] **Step 5: Show that external test packages stay allowed**

```bash
for p in store core nav; do
  printf 'package %s_test\n\nimport _ "github.com/freaxnx01/bridge/internal/%s"\n' "$p" "$p" > "internal/$p/zz_ext_test.go"
done
"$LINT_BIN/golangci-lint" run --enable-only depguard ./internal/{store,core,nav}/...
rm internal/*/zz_ext_test.go
```

Expected: `0 issues.`

- [ ] **Step 6: Commit, with the red output from Step 4 in the commit body**

`git status --short` must list only `.golangci.yml`.

```bash
git add .golangci.yml
git commit -m "ci(lint): enforce package boundaries with depguard" -m "<the seven findings from Step 4>"
```

### Task 2: Protect and document the rules

**Files:** `.claude-auto-merge-blocklist`, `AGENT-NOTES.md`, `CHANGELOG.md`

- [ ] **Step 1: Create `.claude-auto-merge-blocklist`** with exactly:

```text
# Paths an AI merge may never land (agent-workflow ADR-002, gate 6).
# The package-boundary rules and this list itself need a human merge.
.golangci.yml
.claude-auto-merge-blocklist
```

- [ ] **Step 2: Add a section `## Package boundaries` to `AGENT-NOTES.md`**, before `## Working across sessions`. It says:

- `depguard` in `.golangci.yml` is the source of truth. Do not repeat the rule table in the notes.
- `store`, `forge`, `core` and `dispatch` have an allow-list; the surfaces `api`, `mcp`, `nav` and `tui` never import each other.
- When a change needs a new internal import there, first look for a design that does not. If the import is right, change the rule in the same PR and give the reason in the PR description.
- Never silence it with `//nolint:depguard`.

- [ ] **Step 3: Add one line to `CHANGELOG.md`** under `[Unreleased]` → `### Added` (create the heading if it is missing):

```markdown
- CI rejects imports that cross bridge's internal package boundaries (`depguard`, #552).
```

- [ ] **Step 4: Verify and commit**

Run: `go build ./... && git status --short`
Expected: the build passes and only the three files of this task are listed.

```bash
git add .claude-auto-merge-blocklist AGENT-NOTES.md CHANGELOG.md
git commit -m "docs: document and protect the package boundaries"
```
