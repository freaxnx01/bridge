# Surface new Go stdlib fixes while `go.mod` pins the patch — design (#360)

Status: approved by quick/headless enrichment (no human gate) — 2026-12-17

## Intent

Since #353 every CI job installs the **exact** Go patch on the `go` line of
`go.mod` (`go-version-file: go.mod`; today `go 1.26.12`). That makes CI
reproducible, but a new stdlib security fix no longer reaches CI by itself: the
first sign of a vulnerable pinned toolchain is the required `govulncheck` check
turning red on somebody's PR (#352's symptom). This change makes that signal
arrive on `main`, on a schedule, as a visible issue — before a contributor's PR
trips over it — and writes the bump procedure down once.

## Goals

- A new advisory against the pinned Go patch shows up as a failed **scheduled**
  `govulncheck` run on `main` and an open GitHub issue, without waiting for a PR.
- The Go bump procedure lives in exactly one place (`docs/setup.md`); workflow
  comments point to it instead of repeating it.
- `docs/setup.md` stops copying the version literal (it still says 1.26.10 while
  `go.mod` has moved to 1.26.11 (#377) and 1.26.12 (#444)).

## Non-goals

- Automatic bump PRs (Renovate or similar).
- Un-pinning or floating the toolchain again.
- Touching `.github/workflows/go.yml` (#348's plan edits it today; #251's go.yml
  comment AC stays with #251).
- Pinning `govulncheck@latest` — it floats on purpose so the vuln DB client stays current.

## Anti-goals

- Renaming the `govulncheck` job or changing its trigger/permission set for
  PRs: it is the required status check (ADR-002 gate 5).
- A scheduled run that fails silently (nobody notified).

## Approaches considered

1. **Scheduled `govulncheck` on `main` + issue on failure** — chosen. Uses the
   existing workflow and the existing `GITHUB_TOKEN`; no new third-party
   access; red run + issue appear within a day of the advisory landing in the
   vuln DB.
2. **Renovate bumping the `go` directive** — rejected. Needs a third-party App
   installed with write access on the repo (a standing permission and
   dependency, edge of a one-way door). Dependabot's gomod ecosystem does not
   bump the `go` line, so it is not an alternative.
3. **Manual bumps, documented only** — rejected as the whole answer: it fails
   AC1 (the first failure would still be a contributor's PR). Its doc part is
   kept as the second half of approach 1.

## Design

### `.github/workflows/govulncheck.yml`

- Add triggers `schedule: - cron: '17 5 * * *'` (daily, off the hour) and
  `workflow_dispatch:` alongside the existing `push`/`pull_request`.
- Keep job `govulncheck` byte-for-byte otherwise (name, steps, `contents: read`).
  The scan must keep using `go-version-file: go.mod`: scanning the pinned
  toolchain is exactly what reveals that the pin is vulnerable.
  (`check-latest: true` has no effect against an exact patch; leave it.)
- Add a second job `report-scheduled-failure`:
  - `needs: govulncheck`
  - `if: failure() && github.event_name == 'schedule'`
  - job-level `permissions: issues: write` (workflow-level stays `contents: read`)
  - one `run:` step using `gh` with `GH_TOKEN: ${{ github.token }}` and
    `GH_REPO: ${{ github.repository }}`: look for an **open** issue whose title
    is exactly `ci: scheduled govulncheck on main failed`; if found, comment
    with the run URL; otherwise create it with a body naming the run URL and
    pointing at the bump procedure in `docs/setup.md`.
- Add a header comment: the scan runs against the patch pinned in `go.mod`;
  the daily schedule exists so a new stdlib advisory turns up here instead of
  on a PR; to fix, follow *Bumping the Go version* in `docs/setup.md`.

### `docs/setup.md`

- §1: replace the literal `1.26.10` (lines 51, 60, 64) with wording that
  refers to the `go` line in `go.mod` (`go version` → "the version on the `go`
  line of `go.mod`").
- §7 *Developing bridge*: add a subsection **Bumping the Go version** — the
  single documented procedure:
  1. When: the scheduled `govulncheck` issue/run is red, or a new Go patch is
     wanted.
  2. `go mod edit -go=1.26.N` (only the `go` line; there is no `toolchain` line).
  3. `just install-go-toolchain` and confirm `go version`.
  4. `go build ./... && go test ./... && govulncheck ./...` locally.
  5. PR titled in the existing style `fix(deps): bump Go to 1.26.N for <GO-ID>`
     (see #377, #444); CI picks the new patch up from `go.mod`, nothing else to edit.
  6. Close the `ci: scheduled govulncheck on main failed` issue once `main` is green.

## Left to the builder

Exact wording of comments/doc prose and the issue body; the shell inside the
report step (keep it small, `set -euo pipefail`).
