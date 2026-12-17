# Install direnv in CI so envrc-dependent tests run (#348)

Status: approved (headless quick-mode enrichment, 2026-12-17)

## Intent

Three Go tests guard on `exec.LookPath("direnv")` and `t.Skip` when it is
missing:

- `TestEnvFromDirenv_SymlinkedDir_ResolvesVars` (`internal/remote/remote_test.go:156-158`)
- `TestFetchTargetRepos_Forgejo_ResolvesAPIBaseFromEnvrc` (`internal/remote/remote_test.go:196-198`)
- `TestCreateForgejo_ApiUrlFromEnvrc` (`cmd/bridge/create_test.go:74-76`)

GitHub's `ubuntu-latest` runner has no direnv, so all three skip in CI and a
regression in them is invisible there. #345 stayed broken on `main` for days
for exactly this reason. Goal: these tests actually execute (PASS or FAIL,
never SKIP) on every PR and push to `main`.

## Where the tests run

The issue says "the `test` job", but `.github/workflows/test.yml` only runs
shellcheck and bats (`test.yml:19-27`). The Go tests run in
`.github/workflows/go.yml`, job `build`, step `test` (`go test ./...`,
`go.yml:27-28`). The install step therefore goes into `go.yml`'s `build` job,
before `test`.

## Design

One new step in `go.yml` → `build`, placed after `actions/setup-go` and before
`build`/`test`:

```yaml
      - name: install direnv (linux)
        if: runner.os == 'Linux'
        env:
          DIRENV_VERSION: v2.38.2
          DIRENV_SHA256: 148820a187930d36ca6a204504e5cdb30d8396cd1a97e64c3b3f10d793c11247
        run: |
          curl -fsSL --retry 3 -o /tmp/direnv \
            "https://github.com/direnv/direnv/releases/download/${DIRENV_VERSION}/direnv.linux-amd64"
          echo "${DIRENV_SHA256}  /tmp/direnv" | sha256sum -c -
          sudo install -m 0755 /tmp/direnv /usr/local/bin/direnv
          direnv version
```

- **Pinned release binary, not apt.** Avoids the `apt-get update` hang seen on
  PR #347's first run, and pins a known version. The sha256 is the release
  asset digest published by GitHub for v2.38.2 (released 2026-10-10).
- **Checksum verified** before install, so a tampered or truncated download
  fails the job rather than running.
- **`if: runner.os == 'Linux'`** — the matrix is `ubuntu-latest` only today,
  but macOS/Windows are "temporarily excluded" (`go.yml:13-17`); a
  linux-amd64 binary would break them when re-added.
- **`direnv version`** ends the step, so a missing binary fails here, loudly,
  instead of silently re-enabling the skips.

## Non-goals

- Changing branch protection. Required checks on `main` are `golangci-lint`
  and `govulncheck` only; `build (ubuntu-latest)` is not required. Making it
  required is a repo-settings change, not a file change, and is out of scope.
- Changing the three tests (their skip guard stays — it is correct for local
  machines without direnv).
- Installing direnv in `test.yml` or the e2e step (no e2e test uses direnv).
- macOS/Windows install paths.

## Approaches considered

1. **Pinned release binary + sha256 (chosen).** Fast, deterministic, no apt.
2. `apt-get install -y direnv` — what the issue lists first, but needs
   `apt-get update` on a fresh runner (the hang #347 hit) and floats the
   version.
3. `go install github.com/direnv/direnv/v2@<tag>` — no apt, but compiles
   direnv on every run (slower) and pulls its module graph.

## Verification

With direnv on `PATH` (installed by the same commands as the CI step), run
`go test -v -run 'Direnv|Envrc' ./internal/remote ./cmd/bridge`: each of the
three tests reports `--- PASS`, none reports `--- SKIP`. On the PR, the
`go` workflow's `install direnv (linux)` step prints `direnv version` output
(`2.38.2`) and the `test` step is green. A green run alone proves nothing —
skipped tests are green too — which is why the `-v` check matters.
