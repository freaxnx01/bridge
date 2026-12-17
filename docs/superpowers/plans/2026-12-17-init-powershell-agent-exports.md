# `bridge init` PowerShell agent env lines (#290) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make `bridge init --shell powershell` honour `--agent` / `--agent-args` (plus the claude default-fill) by upserting `$env:BRIDGE_DEFAULT_AGENT*` lines into `$PROFILE`, mirroring `initBash`.

**Architecture:** A pure, in-package helper `planPowerShellProfile` computes the new profile content from the old one (testable on Linux CI); `initPowerShell` becomes a thin read/print/write wrapper around it. PowerShell gets its own quoting (`psQuote`) and line matcher (`upsertPSEnv`) — `shellQuote` / `upsertExport` stay bash-only.

**Tech Stack:** Go, stdlib `regexp` / `strings`, cobra, stdlib `testing`.

**Spec:** `docs/superpowers/specs/2026-12-17-init-powershell-agent-exports-design.md`

## Global Constraints

- Default-fill values, verbatim: agent `claude`, args `--remote-control --dangerously-skip-permissions`; args defaulted only when `--agent-args` is also empty; default-fill only when `--agent` is empty and no `$env:BRIDGE_DEFAULT_AGENT =` assignment exists.
- Line format written: `$env:NAME = 'value'` (single quotes always, embedded `'` doubled).
- Matcher: `(?i)^\s*\$env:NAME\s*=` with `NAME` passed through `regexp.QuoteMeta`.
- Empty value → that env line is neither written nor changed.
- Non-Windows behaviour stays "print a paste block, write nothing"; profile path still from `os.Getenv("PROFILE")`.
- Do not change the bash path, `shellQuote`, `upsertExport`, or `doctor.go`.
- No new modules; hand-rolled tests only (no testify).

## Review Focus

- CRLF profile (Windows default): re-running init with the same values must report "already configured", not rewrite → test `TestUpsertPSEnv_CRLFUnchanged_NoChange` in Task 1.
- `BRIDGE_DEFAULT_AGENT_ARGS` line present but `BRIDGE_DEFAULT_AGENT` absent: matcher must not treat the `_ARGS` line as the agent line → test `TestUpsertPSEnv_ArgsLineOnly_AppendsAgentLine` in Task 1.
- User wrote `$ENV:bridge_default_agent='opencode'` (different case, no spaces): treated as existing, no clobber by default-fill → test `TestPlanPowerShellProfile_ExistingAgentCaseInsensitive_NoDefaultFill` in Task 1.
- Value containing a single quote: written as `''` → test `TestPSQuote_EmbeddedQuote_Doubled` in Task 1.
- `--dry-run` on Windows writes nothing — the file-writing branch is Windows-only and has no CI; keep the dry-run return before any write (code review, manual check noted in PR).

---

### Task 1: Pure PowerShell profile planner

**Files:** `cmd/bridge/init_powershell.go`, `cmd/bridge/init_powershell_test.go`

**Interfaces:**
- Consumes: nothing new.
- Produces (package `main`):
  - `func psQuote(value string) string`
  - `func upsertPSEnv(content, name, value string) (string, bool)` — `(newContent, changed)`
  - `type psProfilePlan struct { Content string; SourceBlock string; SourceAdded int; EnvSet []string }` — `Content` is the input with env lines upserted (source block **not** yet appended); `EnvSet` holds each changed line exactly as written (e.g. `$env:BRIDGE_DEFAULT_AGENT = 'claude'`).
  - `func planPowerShellProfile(content, agent, agentArgs string) psProfilePlan`
  - `var psManagedLines []string` (shim line, completion line — moved verbatim from `init.go:260-261`) and `const psManagedHeader` (from `init.go:259`).

- [ ] **Step 1: Write the failing tests** in `cmd/bridge/init_powershell_test.go` (table-driven where natural):

```go
func TestPSQuote_PlainValue_SingleQuoted(t *testing.T) {
	if got := psQuote("claude"); got != "'claude'" { t.Errorf("got %q", got) }
}
func TestPSQuote_EmbeddedQuote_Doubled(t *testing.T) {
	if got := psQuote("it's"); got != "'it''s'" { t.Errorf("got %q", got) }
}
func TestUpsertPSEnv_Missing_Appends(t *testing.T) {
	got, changed := upsertPSEnv("# x", "BRIDGE_DEFAULT_AGENT", "claude")
	// want "# x\n$env:BRIDGE_DEFAULT_AGENT = 'claude'\n", changed == true
}
func TestUpsertPSEnv_ExistingDifferent_ReplacedInPlace(t *testing.T) {
	in := "a\n  $env:BRIDGE_DEFAULT_AGENT='claude'\nb\n"
	// want "a\n$env:BRIDGE_DEFAULT_AGENT = 'opencode'\nb\n", changed == true, exactly one BRIDGE_DEFAULT_AGENT line
}
func TestUpsertPSEnv_ExistingSame_NoChange(t *testing.T) {
	in := "$env:BRIDGE_DEFAULT_AGENT = 'claude'\n"
	// want out == in, changed == false
}
func TestUpsertPSEnv_CRLFUnchanged_NoChange(t *testing.T) {
	in := "x\r\n$env:BRIDGE_DEFAULT_AGENT = 'claude'\r\ny\r\n"
	// want out == in, changed == false
}
func TestUpsertPSEnv_CRLFReplaced_KeepsCR(t *testing.T) {
	in := "$env:BRIDGE_DEFAULT_AGENT = 'claude'\r\n"
	// want "$env:BRIDGE_DEFAULT_AGENT = 'opencode'\r\n"
}
func TestUpsertPSEnv_ArgsLineOnly_AppendsAgentLine(t *testing.T) {
	in := "$env:BRIDGE_DEFAULT_AGENT_ARGS = '--x'\n"
	// upsert BRIDGE_DEFAULT_AGENT=claude → ARGS line unchanged, agent line appended
}
func TestPlanPowerShellProfile_EmptyProfile_DefaultsToClaude(t *testing.T) {
	p := planPowerShellProfile("", "", "")
	// p.Content contains "$env:BRIDGE_DEFAULT_AGENT = 'claude'" and
	// "$env:BRIDGE_DEFAULT_AGENT_ARGS = '--remote-control --dangerously-skip-permissions'";
	// len(p.EnvSet) == 2; p.SourceAdded == 2; p.SourceBlock contains "bridge-shim.ps1" and "completion powershell"
}
func TestPlanPowerShellProfile_ExplicitAgent_Written(t *testing.T) {
	p := planPowerShellProfile("", "opencode", "--foo")
	// Content has 'opencode' and '--foo'; no 'claude'
}
func TestPlanPowerShellProfile_ExistingAgentCaseInsensitive_NoDefaultFill(t *testing.T) {
	p := planPowerShellProfile("$ENV:bridge_default_agent='opencode'\n", "", "")
	// Content unchanged w.r.t. agent lines: no 'claude', no ARGS line added; len(p.EnvSet) == 0
}
func TestPlanPowerShellProfile_AgentSwap_ReplacesInPlace(t *testing.T) {
	in := "$env:BRIDGE_DEFAULT_AGENT = 'claude'\n$env:BRIDGE_DEFAULT_AGENT_ARGS = '--remote-control --dangerously-skip-permissions'\n"
	p := planPowerShellProfile(in, "opencode", "")
	// exactly one BRIDGE_DEFAULT_AGENT line, value 'opencode'; ARGS line untouched; len(p.EnvSet) == 1
}
func TestPlanPowerShellProfile_FullyConfigured_NothingToDo(t *testing.T) {
	// profile already holds both source lines and both env lines with the default values
	// → p.SourceBlock == "", p.SourceAdded == 0, len(p.EnvSet) == 0, p.Content == input
}
```

Fill in the `// want` comments as real assertions.

- [ ] **Step 2: Run** `go test ./cmd/bridge -run 'TestPSQuote|TestUpsertPSEnv|TestPlanPowerShellProfile'` — expected: build failure, undefined `psQuote` etc.

- [ ] **Step 3: Implement** the Interfaces above in `cmd/bridge/init_powershell.go`. `upsertPSEnv` splits on `\n`, compares `strings.TrimSuffix(line, "\r")` against the target, re-adds `\r` on replace, appends (with a separating `\n` if content lacks a trailing one) when no line matches — same shape as `upsertExport` (`init.go:194-212`). `planPowerShellProfile`: source-line presence check reproduces the current logic of `init.go:277-283` unchanged; default-fill per Global Constraints using the `upsertPSEnv` matcher for detection; source block = `"\n" + psManagedHeader + "\n" + missing lines joined + "\n"` when any are missing.

- [ ] **Step 4: Run** the same command — expected: PASS.

- [ ] **Step 5: Commit** `feat(init): add PowerShell profile planner for agent env lines`

### Task 2: Wire `initPowerShell` to the planner

**Files:** `cmd/bridge/init.go`, `cmd/bridge/init_test.go`, `README.md`, `CHANGELOG.md`

**Interfaces:**
- Consumes: `planPowerShellProfile`, `psProfilePlan`, `psManagedHeader`, `psManagedLines` from Task 1.
- Produces: `func initPowerShell(out io.Writer, dryRun bool, agent, agentArgs string) error`.

- [ ] **Step 1: Write the failing test** in `cmd/bridge/init_test.go` (runs the binary like the bash tests; on Linux this exercises the paste path):

```go
func TestInitPowerShell_NonWindowsPaste_IncludesAgentEnvLines(t *testing.T) {
	cmd := bridgeCmd("init", "--shell", "powershell", "--agent", "opencode", "--agent-args", "--foo")
	cmd.Env = append(os.Environ(), "BRIDGE_SHIM_LOADED=1")
	out, err := cmd.CombinedOutput()
	// err == nil; out contains "$env:BRIDGE_DEFAULT_AGENT = 'opencode'",
	// "$env:BRIDGE_DEFAULT_AGENT_ARGS = '--foo'", "bridge-shim.ps1"
}
func TestInitPowerShell_NonWindowsPasteNoAgent_DefaultsToClaude(t *testing.T) {
	// bridge init --shell powershell → out contains "$env:BRIDGE_DEFAULT_AGENT = 'claude'"
	// and "'--remote-control --dangerously-skip-permissions'"
}
```

Guard both with `if runtime.GOOS == "windows" { t.Skip("paste path is non-Windows only") }`.

- [ ] **Step 2: Run** `go test ./cmd/bridge -run TestInitPowerShell` — expected: FAIL (output lacks `$env:` lines).

- [ ] **Step 3: Implement.** Change `RunE` (`init.go:70`) to pass `agent, agentArgs`. Rewrite `initPowerShell` (`init.go:254-303`) as:
  - non-Windows or `$PROFILE` unset → `plan := planPowerShellProfile("", agent, agentArgs)`; print the existing paste preamble followed by `plan.SourceBlock` (trimmed of its leading `\n`) and `plan.Content`.
  - otherwise read the profile (missing file → empty), plan, then: nothing to do → `✓ <profile> already configured for bridge; nothing to add.`; `dryRun` → `Would append to <profile>:\n<SourceBlock>` (if any) and one `Would set in <profile>: <line>` per `EnvSet`, return; else `os.WriteFile(profile, Content+SourceBlock, 0o644)` and print `✓ Updated <profile> (N source line(s) added, M env var(s) set)` plus `  Open a new PowerShell session (or run . $PROFILE) to activate.` when anything changed.
  - Move the header/lines into `psManagedHeader`/`psManagedLines` (Task 1) — no duplicate literals left in `init.go`.
  - Update the `Long` help (`init.go:44-56`): "exports" → "exports (bash) / `$env:` lines (PowerShell)".
- [ ] **Step 4: Docs.** `README.md:263`: say `init --shell powershell` also writes `$env:BRIDGE_DEFAULT_AGENT*` (claude default-fill, `--agent`/`--agent-args`). `CHANGELOG.md` `[Unreleased]` → `### Fixed`: "`bridge init --shell powershell` now writes `$env:BRIDGE_DEFAULT_AGENT` / `_ARGS` (with the claude default-fill) instead of silently dropping `--agent` / `--agent-args` (#290)."
- [ ] **Step 5: Verify:** `gofmt -l .` empty; `go vet ./...`; `golangci-lint run`; `go test -race ./...` full suite PASS; `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./cmd/bridge` builds.
- [ ] **Step 6: Commit** `fix(init): write BRIDGE_DEFAULT_AGENT env lines on PowerShell` with `Closes #290`. In the PR, note the Windows write path has no CI and was covered via the planner unit tests.
