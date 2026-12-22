# Dispatch Billing Label Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `bridge dispatch` puts the host's `billing:team` / `billing:personal` label on every issue before the `ai-implement` trigger.

**Architecture:** A new file in `internal/dispatch` parses `host.conf` and applies the label pair. `applyDecisionsBooked` resolves the setting once and calls it at one point that covers new dispatches and retries.

**Tech Stack:** Go, stdlib only.

**Spec:** `docs/superpowers/specs/2026-12-22-dispatch-billing-label-design.md`

## Global Constraints

- Path: `$AGENT_WORKFLOW_HOST_CONF` when non-empty, else `~/.config/agent-workflow/host.conf`. Never consult `XDG_CONFIG_HOME`.
- Valid values are exactly `team` and `personal`, case-sensitive. Anything else present is an error, never a fallback.
- No new modules, no testify, no change to `Redispatch` or its step numbers.
- After every task: `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...`.

## Review Focus

- CRLF `host.conf` edited on Windows: `billing=team\r\n` is valid (Task 1).
- `billing=team` followed by a later `billing=`: the last line wins, so it is an error (Task 1).
- `host.conf` is a directory: an error, not "no setting" (Task 1).
- Removing the opposite label fails after the host label landed: no trigger, nothing booked (Task 2).
- A billing failure on a retry: no `ai:retrying` left behind (Task 2).

---

### Task 1: Parse host.conf and apply the label pair

**Files:** `internal/dispatch/hostbilling.go`, `internal/dispatch/hostbilling_test.go`

- Create: `internal/dispatch/hostbilling.go`
- Test: `internal/dispatch/hostbilling_test.go`

**Interfaces:**
- Consumes: `labelSwapper` (`internal/dispatch/redispatch.go`); in tests `fakeSwapper` (`internal/dispatch/redispatch_test.go`), which logs calls as `add [x]` and `remove x` and fails call number `failAt`.
- Produces:
  - `type HostBilling struct { Label, Opposite string }`; the zero value means "no setting"
  - `func ReadHostBilling(path string) (HostBilling, error)`
  - `func ApplyBillingLabel(ctx context.Context, gh labelSwapper, owner, repo string, number int, b HostBilling) error`

- [ ] **Step 1: Write the failing tests**

```go
package dispatch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReadHostBilling_Content_Table(t *testing.T) {
	team := HostBilling{Label: "billing:team", Opposite: "billing:personal"}
	personal := HostBilling{Label: "billing:personal", Opposite: "billing:team"}
	tests := []struct {
		name, body string
		want       HostBilling
		wantErr    string // substring, "" = no error
	}{
		{"team", "billing=team\n", team, ""},
		{"personal without newline", "billing=personal", personal, ""},
		{"spaces around key and value", "  billing =  team  \n", team, ""},
		{"CRLF", "# host\r\nbilling=team\r\n", team, ""},
		{"last line wins", "billing=team\nbilling=personal\n", personal, ""},
		{"empty file", "", HostBilling{}, ""},
		{"no billing key", "# billing=team\n\nnot a pair\nother=x\n", HostBilling{}, ""},
		{"empty value", "billing=\n", HostBilling{}, `billing must be team or personal, got ""`},
		{"later empty value wins", "billing=team\nbilling=\n", HostBilling{}, `got ""`},
		{"wrong case", "billing=Team\n", HostBilling{}, `billing must be team or personal, got "Team"`},
		{"trailing comment is part of the value", "billing=team # x\n", HostBilling{}, `got "team # x"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "host.conf")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ReadHostBilling(path)
			if got != tc.want {
				t.Errorf("got %+v want %+v", got, tc.want)
			}
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), path) {
				t.Errorf("error %v must name %q and the file", err, tc.wantErr)
			}
		})
	}
}

func TestReadHostBilling_MissingFile_NoSetting(t *testing.T) {
	got, err := ReadHostBilling(filepath.Join(t.TempDir(), "absent"))
	if err != nil || got != (HostBilling{}) {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestReadHostBilling_Directory_Errors(t *testing.T) {
	dir := t.TempDir()
	if _, err := ReadHostBilling(dir); err == nil || !strings.Contains(err.Error(), dir) {
		t.Errorf("want an error naming %s, got %v", dir, err)
	}
}

func TestApplyBillingLabel_AddsThenRemovesOpposite(t *testing.T) {
	f := &fakeSwapper{}
	b := HostBilling{Label: "billing:team", Opposite: "billing:personal"}
	if err := ApplyBillingLabel(context.Background(), f, "freaxnx01", "bridge", 41, b); err != nil {
		t.Fatal(err)
	}
	if want := []string{"add [billing:team]", "remove billing:personal"}; !slices.Equal(f.calls, want) {
		t.Errorf("calls = %v want %v", f.calls, want)
	}
	if f.owner != "freaxnx01" || f.repo != "bridge" || f.number != 41 {
		t.Errorf("target = %s/%s#%d", f.owner, f.repo, f.number)
	}
}

func TestApplyBillingLabel_NoSetting_NoCalls(t *testing.T) {
	f := &fakeSwapper{}
	if err := ApplyBillingLabel(context.Background(), f, "o", "r", 1, HostBilling{}); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 0 {
		t.Errorf("calls = %v", f.calls)
	}
}

func TestApplyBillingLabel_CallFails_StopsAndWraps(t *testing.T) {
	boom := errors.New("boom")
	for failAt := 1; failAt <= 2; failAt++ {
		f := &fakeSwapper{failAt: failAt, err: boom}
		err := ApplyBillingLabel(context.Background(), f, "o", "r", 1,
			HostBilling{Label: "billing:team", Opposite: "billing:personal"})
		if !errors.Is(err, boom) || len(f.calls) != failAt {
			t.Errorf("failAt %d: err=%v calls=%v", failAt, err, f.calls)
		}
	}
}
```

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/dispatch -run 'HostBilling|BillingLabel'`
Expected: build failure, `undefined: HostBilling`.

- [ ] **Step 3: Implement the three declarations in `internal/dispatch/hostbilling.go`**

Follow the spec's "Reading the setting" table. `os.Stat` first: `fs.ErrNotExist` returns the zero value, a non-regular file returns `<path>: not a regular file`. Track whether a `billing` key was seen, so an empty value is told apart from a missing key. Value error text: `<path>: billing must be team or personal, got "<value>"` (`%q`). Wrap the label errors as `add <label>: %w` and `remove <label>: %w`. The doc comment on `ReadHostBilling` says it mirrors agent-workflow's `scripts/lib/host-billing.sh`, so the two must change together.

- [ ] **Step 4: Run the package tests**

Run: `go test -race ./internal/dispatch`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/dispatch/hostbilling.go internal/dispatch/hostbilling_test.go
git commit -m "feat(dispatch): read the host's billing setting from host.conf"
```

### Task 2: Apply the label before the trigger

**Files:** `cmd/bridge/dispatch.go`, `cmd/bridge/dispatch_billing_test.go`, `cmd/bridge/main_test.go`, `docs/dispatch.md`, `CHANGELOG.md`

- Create: `cmd/bridge/dispatch_billing_test.go`
- Modify: `cmd/bridge/dispatch.go`
- Modify: `cmd/bridge/main_test.go`
- Modify: `docs/dispatch.md`
- Modify: `CHANGELOG.md`

**Interfaces:**
- Consumes: `dispatch.HostBilling`, `dispatch.ReadHostBilling`, `dispatch.ApplyBillingLabel` (Task 1); test helpers `newRetryGithub`, `retryFixture`, `retryTickEnv`, `runRetryTick`, `labelsOf`, `eligibleIssueJSON` (`cmd/bridge/dispatch_retry_test.go`), `setDispatchFlags` (`cmd/bridge/dispatch_test.go`), `onlyRecord` (`cmd/bridge/dispatch_journal_test.go`).
- Produces: `func hostConfPath() (string, error)` in `cmd/bridge/dispatch.go`.

- [ ] **Step 1: Isolate the test binary from the real host.conf**

In `TestMain` (`cmd/bridge/main_test.go`), directly after `CLAUDE_CONFIG_DIR` is set:

```go
	// A developer's real host.conf would add billing calls to every dispatch
	// test. Tests that need a setting override this with t.Setenv.
	os.Setenv("AGENT_WORKFLOW_HOST_CONF", filepath.Join(claudeDir, "absent-host.conf"))
```

- [ ] **Step 2: Write the failing tests in `cmd/bridge/dispatch_billing_test.go`**

```go
package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/usage"
)

const (
	freshIssues  = "[" + eligibleIssueJSON + "]"
	freshLabels  = "/repos/freaxnx01/bridge/issues/41/labels"
	freshComment = "POST /repos/freaxnx01/bridge/issues/41/comments"
	retryLabels  = "/repos/freaxnx01/bridge/issues/43/labels"
)

func setHostConf(t *testing.T, body string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "host.conf")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_WORKFLOW_HOST_CONF", path)
}

// assertNothingBooked checks the failed tick spent nothing but still persisted
// its state and journalled the error.
func assertNothingBooked(t *testing.T) {
	t.Helper()
	ledger, err := usage.LoadLedger(dispatchLedgerPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger.Runs) != 0 {
		t.Errorf("no trigger, so nothing is booked: %+v", ledger.Runs)
	}
	state, err := dispatch.ReadState(dispatchStatePath())
	if err != nil {
		t.Fatal(err)
	}
	if state.LastTick.IsZero() {
		t.Error("state must be persisted even when billing fails")
	}
	if rec := onlyRecord(t); rec.Error == "" {
		t.Error("the journal must carry the error")
	}
}

func TestRunDispatch_HostBilling_LabelsNewIssueBeforeTrigger(t *testing.T) {
	for value, other := range map[string]string{"team": "personal", "personal": "team"} {
		t.Run(value, func(t *testing.T) {
			srv, log := newRetryGithub(t, retryFixture{issues: freshIssues})
			retryTickEnv(t, srv)
			setDispatchFlags(t, false, false)
			setHostConf(t, "billing="+value+"\n")

			if _, err := runRetryTick(t); err != nil {
				t.Fatalf("runDispatch: %v", err)
			}

			calls, bodies := log.snapshot()
			want := []string{
				"POST " + freshLabels,
				"DELETE " + freshLabels + "/billing:" + other,
				"POST " + freshLabels,
				freshComment,
			}
			if !slices.Equal(calls, want) {
				t.Fatalf("writes =\n  %v\nwant\n  %v", calls, want)
			}
			if got := labelsOf(t, bodies[0]); !slices.Equal(got, []string{"billing:" + value}) {
				t.Errorf("billing labels = %v", got)
			}
			if got := labelsOf(t, bodies[2]); !slices.Equal(got, []string{"ai-implement"}) {
				t.Errorf("trigger labels = %v", got)
			}
		})
	}
}

func TestRunDispatch_HostBilling_LabelsRetryBeforeSwap(t *testing.T) {
	srv, log := newRetryGithub(t, retryFixture{})
	retryTickEnv(t, srv)
	setDispatchFlags(t, false, false)
	setHostConf(t, "billing=team\n")

	if _, err := runRetryTick(t); err != nil {
		t.Fatalf("runDispatch: %v", err)
	}

	calls, bodies := log.snapshot()
	want := []string{
		"POST " + retryLabels,
		"DELETE " + retryLabels + "/billing:personal",
		"POST " + retryLabels,
		"DELETE " + retryLabels + "/ai-implement",
		"POST " + retryLabels,
		"DELETE " + retryLabels + "/ai:retrying",
		"POST /repos/freaxnx01/bridge/issues/43/comments",
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("writes =\n  %v\nwant\n  %v", calls, want)
	}
	if got := labelsOf(t, bodies[0]); !slices.Equal(got, []string{"billing:team"}) {
		t.Errorf("first write = %v", got)
	}
	if got := labelsOf(t, bodies[2]); !slices.Equal(got, []string{"ai:retrying"}) {
		t.Errorf("swap step 1 = %v", got)
	}
}

func TestRunDispatch_HostBillingInvalid_WritesNothing(t *testing.T) {
	for name, tc := range map[string]struct{ issues, ref string }{
		"new issue": {freshIssues, "bridge#41"},
		"retry":     {"", "bridge#43"},
	} {
		t.Run(name, func(t *testing.T) {
			srv, log := newRetryGithub(t, retryFixture{issues: tc.issues})
			retryTickEnv(t, srv)
			setDispatchFlags(t, false, false)
			setHostConf(t, "billing=Team\n")

			_, err := runRetryTick(t)
			if err == nil {
				t.Fatal("an invalid billing value must stop the dispatch")
			}
			for _, want := range []string{tc.ref, `got "Team"`, "host.conf"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q must contain %q", err, want)
				}
			}
			if calls, _ := log.snapshot(); len(calls) != 0 {
				t.Errorf("no writes expected: %v", calls)
			}
			assertNothingBooked(t)
		})
	}
}

func TestRunDispatch_NoHostBilling_WritesOnlyTheTrigger(t *testing.T) {
	for name, setup := range map[string]func(*testing.T){
		"no host.conf":   func(*testing.T) {}, // TestMain points at a missing file
		"no billing key": func(t *testing.T) { setHostConf(t, "other=x\n") },
	} {
		t.Run(name, func(t *testing.T) {
			srv, log := newRetryGithub(t, retryFixture{issues: freshIssues})
			retryTickEnv(t, srv)
			setDispatchFlags(t, false, false)
			setup(t)

			if _, err := runRetryTick(t); err != nil {
				t.Fatalf("runDispatch: %v", err)
			}
			calls, _ := log.snapshot()
			if want := []string{"POST " + freshLabels, freshComment}; !slices.Equal(calls, want) {
				t.Errorf("writes = %v want %v", calls, want)
			}
		})
	}
}

func TestRunDispatch_BillingCallFails_NoTrigger(t *testing.T) {
	post, del := "POST "+freshLabels, "DELETE "+freshLabels+"/billing:personal"
	for _, tc := range []struct {
		name, failWrite string
		want            []string
	}{
		{"add fails", post, []string{post}},
		{"remove fails", del, []string{post, del}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, log := newRetryGithub(t, retryFixture{issues: freshIssues, failWrite: tc.failWrite})
			retryTickEnv(t, srv)
			setDispatchFlags(t, false, false)
			setHostConf(t, "billing=team\n")

			if _, err := runRetryTick(t); err == nil || !strings.Contains(err.Error(), "bridge#41") {
				t.Fatalf("want an error naming the issue, got %v", err)
			}
			if calls, _ := log.snapshot(); !slices.Equal(calls, tc.want) {
				t.Errorf("writes = %v want %v", calls, tc.want)
			}
			assertNothingBooked(t)
		})
	}
}

func TestHostConfPath_DefaultIgnoresXDG(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AGENT_WORKFLOW_HOST_CONF", "")

	got, err := hostConfPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".config", "agent-workflow", "host.conf"); got != want {
		t.Errorf("got %q want %q", got, want)
	}
}
```

- [ ] **Step 3: Run them to see them fail**

Run: `go test ./cmd/bridge -run 'HostBilling|BillingCall|HostConfPath'`
Expected: build failure, `undefined: hostConfPath`.

- [ ] **Step 4: Wire it into `cmd/bridge/dispatch.go`**

- Add `hostConfPath` next to `dispatchConfigPath`. Return the `os.UserHomeDir` error; discarding it would turn a broken home into "no setting".
- Add `func loadHostBilling() (dispatch.HostBilling, error)`: `hostConfPath`, then `dispatch.ReadHostBilling`.
- In `applyDecisionsBooked`, call `loadHostBilling` once before the loop and keep the error.
- In the loop, after `owner, repo, num` are set and **before** `if d.Candidate.Retry`: if the load failed, or `dispatch.ApplyBillingLabel` fails, set `dispatchErr = fmt.Errorf("billing label %s#%d: %w", repo, num, err)` and `break`. Do not return early, because the ledger and state writes after the loop must run.
- Update the `applyDecisions` doc comment, which says the dispatcher writes "the one label": it now writes the lane's labels and the host's billing label, still never `agent:*` or `model:*`.

- [ ] **Step 5: Run the command tests**

Run: `go test -race ./cmd/bridge`
Expected: PASS, including the unchanged `TestRunDispatch_RetryCandidate_SwapsLabelsInOrder`.

- [ ] **Step 6: Document it**

- `docs/dispatch.md`, "Labels" table, after the `ai-implement` row: `billing:team`, `billing:personal`; which Claude subscription the run bills; set by bridge dispatch (from `host.conf`, before the trigger) or `/gh:implement`.
- `docs/dispatch.md`, new `### Billing label` directly after that table: the path and its override, the outcome table from the spec, that an error stops the tick before any trigger, and that `XDG_CONFIG_HOME` is not consulted.
- `docs/dispatch.md`, "The swap": one sentence after the numbered list saying the billing label is applied before step 1, so a billing failure leaves no `ai:retrying`.
- `CHANGELOG.md`, first bullet under `[Unreleased]` → `### Fixed`:

```markdown
- `bridge dispatch` applies the host's `billing:team` / `billing:personal` label
  before `ai-implement`, for new dispatches and retries, and removes the opposite
  one. It reads `billing` from `~/.config/agent-workflow/host.conf`, like
  `/gh:implement`. An invalid value stops the dispatch; without the setting
  nothing changes. (#511)
```

- [ ] **Step 7: Full checks**

Run: `gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...`
Expected: no `gofmt` output, everything passes.

- [ ] **Step 8: Commit**

```bash
git add cmd/bridge/dispatch.go cmd/bridge/dispatch_billing_test.go cmd/bridge/main_test.go docs/dispatch.md CHANGELOG.md
git commit -m "fix(dispatch): apply the host's billing label before ai-implement"
```
