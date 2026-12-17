# Surface new Go stdlib fixes (scheduled govulncheck) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A vulnerable pinned Go patch is reported by a daily scheduled `govulncheck` run on `main` (plus an issue), and the Go bump procedure is documented once in `docs/setup.md`.

**Architecture:** Add `schedule` + `workflow_dispatch` triggers to the existing `govulncheck.yml`, plus a second job that opens/comments a fixed-title issue when a *scheduled* scan fails. `docs/setup.md` drops its copied version literal and gains a single *Bumping the Go version* subsection that the workflow comment points to.

**Tech Stack:** GitHub Actions YAML, `gh` CLI on the runner, Markdown.

**Spec:** `docs/superpowers/specs/2026-12-17-ci-go-patch-surfacing-design.md`

## Global Constraints

- Do **not** edit `.github/workflows/go.yml` (#348 edits it concurrently; #251 owns its comment AC).
- Job `govulncheck` keeps its name, steps, `go-version-file: go.mod` and the workflow-level `permissions: contents: read`. It is the required status check (ADR-002 gate 5).
- `issues: write` is granted at **job level** on `report-scheduled-failure` only.
- Cron: `'17 5 * * *'` (daily).
- Failure issue title, exact: `ci: scheduled govulncheck on main failed`
- Bump-commit/PR title style, exact: `fix(deps): bump Go to 1.26.N for <GO-ID>`
- Doc section heading, exact: `### Bumping the Go version` (under `## 7. Developing bridge`).
- No new Go modules, no Renovate/Dependabot config.

## Review Focus

- **Report job on PR/push failures:** a red `govulncheck` on a PR must **not** open an issue — the `if:` must include `github.event_name == 'schedule'`. Task 1 Step 3 checks it.
- **Duplicate issues:** a second failed scheduled run while the issue is open must comment, not create. Search must be by exact title among **open** issues (`gh issue list --state open --search 'in:title "…"' --json number,title` then filter by exact title with `--jq`).
- **Report job when the scan passes:** `failure()` makes the job skipped on a green scan — skipped, not failed, so the scheduled run stays green.
- **Required-check drift:** adding the second job must not rename or restructure `govulncheck`; diff the job block (Task 1 Step 3).
- **Stale version literal:** after Task 2, `grep -n '1\.26\.1[0-9]' docs/setup.md` prints nothing.

---

### Task 1: Schedule govulncheck on `main` and report scheduled failures as an issue

**Files:** `.github/workflows/govulncheck.yml`

- Modify: `.github/workflows/govulncheck.yml`

**Interfaces:**
- Produces: issue title `ci: scheduled govulncheck on main failed`; points readers to `docs/setup.md` → *Bumping the Go version* (Task 2).

- [ ] **Step 1: Add triggers.** Under `on:` add, keeping `push`/`pull_request` unchanged:

```yaml
  schedule:
    # Daily: go.mod pins the exact Go patch, so a new stdlib advisory only
    # shows up when the scan runs. See "Bumping the Go version" in docs/setup.md.
    - cron: '17 5 * * *'
  workflow_dispatch:
```

- [ ] **Step 2: Add the report job** after `govulncheck`:

  - `report-scheduled-failure:` with `needs: govulncheck`, `if: failure() && github.event_name == 'schedule'`, `runs-on: ubuntu-latest`, `permissions: { issues: write }`.
  - One step, `env: GH_TOKEN: ${{ github.token }}`, `GH_REPO: ${{ github.repository }}`, `RUN_URL: ${{ github.server_url }}/${{ github.repository }}/actions/runs/${{ github.run_id }}`; `run:` with `set -euo pipefail`:
    1. `title='ci: scheduled govulncheck on main failed'`
    2. `number=$(gh issue list --state open --search "in:title \"$title\"" --json number,title --jq "map(select(.title == \"$title\")) | .[0].number // empty")`
    3. If `number` is non-empty: `gh issue comment "$number" --body "Still failing: $RUN_URL"`.
    4. Else `gh issue create --title "$title" --body "…"` — body names `$RUN_URL`, says the Go patch pinned in `go.mod` probably has a reachable stdlib vulnerability, and links `docs/setup.md` § *Bumping the Go version*.

  Also extend the file's header comment by one sentence: the scan uses the patch pinned in `go.mod`, and the daily schedule makes a new advisory surface here instead of on a PR.

- [ ] **Step 3: Verify the YAML and the guard.**

Run: `python3 -c "import yaml,sys;d=yaml.safe_load(open('.github/workflows/govulncheck.yml'));print(sorted(d[True].keys()), list(d['jobs']), d['jobs']['report-scheduled-failure']['if'], d['jobs']['report-scheduled-failure']['permissions'])"`
Expected: `['pull_request', 'push', 'schedule', 'workflow_dispatch'] ['govulncheck', 'report-scheduled-failure'] failure() && github.event_name == 'schedule' {'issues': 'write'}`

Run: `git diff -U0 .github/workflows/govulncheck.yml | grep '^-' | grep -v '^---'`
Expected: no output (nothing removed from the existing job), or only the header-comment line you rewrote.

If `actionlint` is installed, `actionlint .github/workflows/govulncheck.yml` must be clean (skip if missing; do not install it).

- [ ] **Step 4: Commit**

```bash
git add .github/workflows/govulncheck.yml
git commit -m "ci(govulncheck): run daily on main and open an issue on failure (#360)"
```

### Task 2: Document the Go bump procedure once and drop the copied version

**Files:** `docs/setup.md`

- Modify: `docs/setup.md` (§1 lines ~51–64; new subsection at the end of §7, before the `---` that precedes `## 8.`)

**Interfaces:**
- Consumes: issue title from Task 1.
- Produces: heading `### Bumping the Go version` (the anchor the workflow comment refers to).

- [ ] **Step 1: Show the stale literal (the "failing test").**

Run: `grep -n '1\.26\.1[0-9]' docs/setup.md`
Expected: three hits (lines ~51, 60, 64) naming `1.26.10`, while `go.mod` says `go 1.26.12`.

- [ ] **Step 2: Rewrite §1** so it names no version: "Bridge needs the Go version on the `go` line of `go.mod`"; the `go version` example comment becomes `# → the version from go.mod's go line`; "If your distro already ships that Go version or newer you can skip this…".

- [ ] **Step 3: Add `### Bumping the Go version`** to §7 with these numbered steps (prose wording is free, content is fixed):
  1. When: the `ci: scheduled govulncheck on main failed` issue / a red scheduled `govulncheck` run, or a new Go patch is wanted. CI installs exactly the patch in `go.mod`, so nothing upgrades by itself.
  2. `go mod edit -go=1.26.N` (only the `go` line; there is no `toolchain` line).
  3. `just install-go-toolchain`, then `go version` shows `go1.26.N`.
  4. `go build ./... && go test ./... && govulncheck ./...`
  5. Open a PR titled `fix(deps): bump Go to 1.26.N for <GO-ID>` (precedent: #377, #444). No other file names the version — CI reads `go.mod`.
  6. After merge and a green `main`, close the scheduled-failure issue.

- [ ] **Step 4: Verify.**

Run: `grep -n '1\.26\.1[0-9]' docs/setup.md; grep -c '^### Bumping the Go version$' docs/setup.md`
Expected: no version hits; count `1`.

- [ ] **Step 5: Commit**

```bash
git add docs/setup.md
git commit -m "docs(setup): document the Go bump procedure in one place (#360)"
```

### Task 3: Final check

**Files:** none (verification only)

- [ ] **Step 1:** `git diff --name-only origin/main...HEAD` lists exactly `.github/workflows/govulncheck.yml` and `docs/setup.md` (no `go.yml`, no `go.mod`).
- [ ] **Step 2:** `go build ./... && go test ./...` still pass (nothing Go changed; sanity only).
- [ ] **Step 3:** After merge, the operator triggers the workflow once via *Run workflow* (`workflow_dispatch`) to confirm it runs green on `main`; the report job shows as skipped.
