# Install direnv in CI Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The three direnv-guarded Go tests execute (PASS, never SKIP) in the `go` workflow on every PR and push to `main`.

**Architecture:** One new step in `.github/workflows/go.yml`, job `build`, between `actions/setup-go` and `build`. It downloads a pinned direnv release binary, checks its sha256, installs it to `/usr/local/bin` and prints `direnv version`. The tests already guard on `exec.LookPath("direnv")`, so nothing else changes.

**Tech Stack:** GitHub Actions YAML, bash, `curl`, `sha256sum`.

**Spec:** `docs/superpowers/specs/2026-12-17-ci-direnv-install-design.md`

## Global Constraints

- Edit only `.github/workflows/go.yml`. No Go file changes; the tests' `t.Skip("direnv not installed")` guard stays.
- Do **not** touch `.github/workflows/test.yml` (it runs shellcheck/bats, not Go tests).
- Pinned version `v2.38.2`, asset `direnv.linux-amd64`, sha256 `148820a187930d36ca6a204504e5cdb30d8396cd1a97e64c3b3f10d793c11247`.
- No `apt-get` in the new step (the `apt-get update` hang from PR #347 is what this avoids).
- The step is guarded with `if: runner.os == 'Linux'`.
- No branch-protection or repo-settings changes.

## Review Focus

- **Step order:** the install step must come before the `test` step (`go test ./...`), or the tests still skip. Task 1 Step 3 checks the order.
- **Checksum actually enforced:** `sha256sum -c` must run before `install`, and the step must use bash's default `-e` behaviour (GitHub's default `run` shell is `bash -e`), so a mismatch fails the job.
- **Matrix re-expansion:** when `macos-latest`/`windows-latest` return to the matrix, the Linux-only guard must skip this step there. Task 1 Step 3 checks the `if:`.
- **Silent skip regression:** a green job is not proof — skipped tests are green. Task 2 checks for `--- PASS` on all three tests.
- **PATH:** `/usr/local/bin` is on the runner's PATH for later steps; `direnv version` at the end of the step proves the binary is callable.

---

### Task 1: Add the direnv install step to the `go` workflow

**Files:** `.github/workflows/go.yml`

- Modify: `.github/workflows/go.yml` (new step in `jobs.build.steps`)

- [ ] **Step 1: Observe the skip (the "failing test")**

On a machine without direnv (the agent runner is one; confirm with `command -v direnv || echo missing`), run:

`go test -v -run 'TestEnvFromDirenv_SymlinkedDir_ResolvesVars|TestFetchTargetRepos_Forgejo_ResolvesAPIBaseFromEnvrc|TestCreateForgejo_ApiUrlFromEnvrc' ./internal/remote ./cmd/bridge`

Expected: all three report `--- SKIP` with `direnv not installed`.

- [ ] **Step 2: Insert the step** in `jobs.build.steps`, directly after the `actions/setup-go@v5` step and before `- name: build`, exactly:

```yaml
      - name: install direnv (linux)
        # Pinned release binary instead of apt: avoids the apt-get update hang
        # (PR #347) and lets the direnv-guarded tests run instead of skip (#348).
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

- [ ] **Step 3: Check the YAML and step order**

Run: `python3 -c "import yaml;s=yaml.safe_load(open('.github/workflows/go.yml'))['jobs']['build']['steps'];n=[x.get('name',x.get('uses')) for x in s];print(n);i=n.index('install direnv (linux)');assert i<n.index('test');assert s[i]['if']==\"runner.os == 'Linux'\""`
Expected: prints the step list with `install direnv (linux)` before `build` and `test`; no assertion error. (If PyYAML is missing, check the order by reading the file.)

- [ ] **Step 4: Run the step's commands locally** (the runner has `sudo`):

Run the four `run:` lines with `DIRENV_VERSION=v2.38.2` and `DIRENV_SHA256=148820a187930d36ca6a204504e5cdb30d8396cd1a97e64c3b3f10d793c11247` exported.
Expected: `/tmp/direnv: OK`, then `2.38.2`.

- [ ] **Step 5: Commit**

```bash
git add .github/workflows/go.yml
git commit -m "ci(go): install pinned direnv so envrc tests run in CI" -m "Closes #348"
```

### Task 2: Verify the three tests now run

**Files:** none (verification only)

- [ ] **Step 1: Run the guarded tests with direnv on PATH**

Run: `go test -v -run 'TestEnvFromDirenv_SymlinkedDir_ResolvesVars|TestFetchTargetRepos_Forgejo_ResolvesAPIBaseFromEnvrc|TestCreateForgejo_ApiUrlFromEnvrc' ./internal/remote ./cmd/bridge`
Expected: three `--- PASS` lines, zero `--- SKIP`.

- [ ] **Step 2: Run the full suite**

Run: `gofmt -l . && go vet ./... && go test -race ./...`
Expected: `gofmt` prints nothing; vet clean; all packages `ok`.

- [ ] **Step 3: Confirm on the PR**

After pushing, the `go` workflow's `build (ubuntu-latest)` job shows the `install direnv (linux)` step printing `2.38.2`, and the `test` step is green. Note in the PR description that this check is not a required status check on `main` (required: `golangci-lint`, `govulncheck`), so making it required is a separate settings change.
