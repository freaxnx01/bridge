# Dispatch budget per subscription — Implementation Plan

> **For agentic workers:** implement task by task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Measure and enforce the usage-budget rung per Claude subscription. Business sessions on the dispatch host must stop refusing private-subscription dispatches. A config with no subscriptions must behave exactly as it does today.

**Architecture:**

- `dispatch.Budget` gains an optional `Subscriptions` list. Each subscription is keyed on the repo owner. The top-level values form an implicit `default` subscription.
- The measurement attributes cost per subscription:
  - host transcripts go to the `host_sessions` subscription;
  - ledger runs go to their owner's subscription.
- `BudgetState` keeps its fields as the default account and gains a map of named accounts.
- `ApplyCaps` charges each candidate against its own owner's account.
- Reporting is additive: the legacy gate fields carry the tightest account, and a new `budgets` array carries every account.

**Tech Stack:** Go, stdlib `testing` (table-driven, hand-rolled fakes), Cobra.

**Spec:** [docs/superpowers/specs/2026-12-17-dispatch-budget-per-subscription-design.md](../specs/2026-12-17-dispatch-budget-per-subscription-design.md)

## Global Constraints

- **Backward compatibility.** A `dispatch.json` with no `budget.subscriptions` must produce identical decisions, reason strings, `Gates` fields and status output.
  - Existing assertions on behaviour must not change.
  - Only call sites whose **signature** changes are updated (`NewBudgetState`, `MeasureWindowUSD` → `MeasureWindow`, `TickInput.UsedUSD/UsedKnown` → `TickInput.Usage`). That is a mechanical edit, not a semantic one.
- **Fail closed, as before.** An unreadable usage source makes every account `Unknown`. A ledger run with no owner counts toward every account.
- **No new modules.** No `os.Exit` or stderr output below `cmd/bridge`. No package-level mutable state.
- **Required after every task:**
  - `gofmt -l .` prints nothing;
  - `go vet` is clean on the packages the task touched;
  - that package's `go test -race` passes.
- **Signature changes break `cmd/bridge` for a while.** Tasks 3–6 change signatures whose `cmd/bridge` callers are only rewired in Task 7, so `./cmd/bridge` does not compile in between.
  - From Task 7 on, `go vet ./...` and `go test -race ./...` must pass the **full** suite.
  - Every `internal/` package must compile after every task.
- **Before the PR:** `golangci-lint run` is clean.
- **Out of scope:**
  - real run cost from run markers;
  - web `GateStrip` changes;
  - editing the host-local `~/.config/bridge/dispatch.json`.

## File Structure

| File | Responsibility |
|---|---|
| `internal/dispatch/subscription.go` (new) | `Subscription` type, owner → subscription resolution, per-subscription value resolution, validation |
| `internal/dispatch/types.go` | `Budget.Subscriptions` field |
| `internal/dispatch/config.go` | Validate the budget in `LoadConfig` |
| `internal/usage/ledger.go` | `Run.Owner` |
| `internal/dispatch/budget.go` | `Usage`, the per-account `BudgetState`, `BudgetGate`, tightest-account reporting |
| `internal/dispatch/caps.go` | Per-subscription spend in `ApplyCaps` |
| `internal/dispatchrun/budget.go` | `MeasureWindow` → `dispatch.Usage` |
| `internal/dispatch/evaluate.go` | `TickInput.Usage`, `Gates.Budgets` |
| `cmd/bridge/dispatch.go`, `cmd/bridge/pipeline.go` | Wiring, ledger owner/cost, status output |
| `docs/dispatch.md`, `CHANGELOG.md` | Operator documentation |

---

### Task 1: Subscription config, resolution and validation

**Files:** `internal/dispatch/subscription.go`, `internal/dispatch/subscription_test.go`, `internal/dispatch/types.go`, `internal/dispatch/config.go`, `internal/dispatch/config_test.go`

- [ ] **Step 1: Write the failing tests** in `internal/dispatch/subscription_test.go`:

```go
package dispatch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func twoSubs() Budget {
	return Budget{
		WindowHours: 5, WindowBudgetUSD: 12, DaytimeCap: 0.8, MeanRunCostUSD: 2,
		Subscriptions: []Subscription{
			{Name: "private", Owners: []string{"freaxnx01"}, WindowBudgetUSD: 20},
			{Name: "business", Owners: []string{"anim-*"}, MeanRunCostUSD: 3, HostSessions: true},
		},
	}
}

func TestSubscriptionFor_OwnerGlobs_ResolveInListOrder(t *testing.T) {
	b := twoSubs()
	tests := []struct{ owner, want string }{
		{"freaxnx01", "private"},
		{"anim-bossinfo-ch", "business"},
		{"someone-else", DefaultSubscription},
		{"", DefaultSubscription},
	}
	for _, tc := range tests {
		t.Run(tc.owner, func(t *testing.T) {
			if got := b.SubscriptionFor(tc.owner); got != tc.want {
				t.Errorf("SubscriptionFor(%q) = %q, want %q", tc.owner, got, tc.want)
			}
		})
	}
}

func TestHostSubscription_FlaggedEntryElseDefault(t *testing.T) {
	if got := twoSubs().HostSubscription(); got != "business" {
		t.Errorf("got %q, want business", got)
	}
	if got := (Budget{}).HostSubscription(); got != DefaultSubscription {
		t.Errorf("got %q, want default", got)
	}
}

func TestSubscriptionNames_DefaultFirstThenConfigured(t *testing.T) {
	got := strings.Join(twoSubs().SubscriptionNames(), ",")
	if got != "default,private,business" {
		t.Errorf("got %q", got)
	}
}

func TestResolved_OverridesOverTopLevel_ZeroInherits(t *testing.T) {
	b := twoSubs()
	p := b.Resolved("private")
	if p.WindowBudgetUSD != 20 || p.DaytimeCap != 0.8 || p.MeanRunCostUSD != 2 || p.WindowHours != 5 {
		t.Errorf("private: %+v", p)
	}
	bz := b.Resolved("business")
	if bz.WindowBudgetUSD != 12 || bz.MeanRunCostUSD != 3 {
		t.Errorf("business: %+v", bz)
	}
	if d := b.Resolved(DefaultSubscription); d.WindowBudgetUSD != 12 || len(d.Subscriptions) != 0 {
		t.Errorf("default: %+v", d)
	}
}

func TestValidate_RejectsAmbiguousSubscriptions(t *testing.T) {
	tests := []struct {
		name string
		subs []Subscription
	}{
		{"reserved name", []Subscription{{Name: DefaultSubscription, Owners: []string{"a"}}}},
		{"empty name", []Subscription{{Owners: []string{"a"}}}},
		{"duplicate name", []Subscription{{Name: "x", Owners: []string{"a"}}, {Name: "x", Owners: []string{"b"}}}},
		{"no owners", []Subscription{{Name: "x"}}},
		{"two host_sessions", []Subscription{
			{Name: "x", Owners: []string{"a"}, HostSessions: true},
			{Name: "y", Owners: []string{"b"}, HostSessions: true},
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := (Budget{Subscriptions: tc.subs}).Validate(); err == nil {
				t.Error("want an error")
			}
		})
	}
	if err := twoSubs().Validate(); err != nil {
		t.Errorf("valid config rejected: %v", err)
	}
	if err := (Budget{}).Validate(); err != nil {
		t.Errorf("no subscriptions must be valid: %v", err)
	}
}

func TestLoadConfig_InvalidSubscriptions_IsAnError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "dispatch.json")
	body := `{"budget":{"subscriptions":[{"name":"default","owners":["x"]}]}}`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(p); err == nil {
		t.Error("LoadConfig must reject a reserved subscription name")
	}
}

func TestLoadConfig_Subscriptions_KeepTopLevelDefaults(t *testing.T) {
	p := filepath.Join(t.TempDir(), "dispatch.json")
	body := `{"budget":{"subscriptions":[{"name":"private","owners":["freaxnx01"]}]}}`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Budget.WindowBudgetUSD != 12 || len(c.Budget.Subscriptions) != 1 {
		t.Errorf("%+v", c.Budget)
	}
}
```

- [ ] **Step 2: Run them and confirm they fail.** Command: `go test ./internal/dispatch -run 'Subscription|Resolved|Validate|LoadConfig_'`. The expected failure is a compile error: undefined `Subscription`, `DefaultSubscription` and the rest.

- [ ] **Step 3: Implement.** Add this field to `Budget` in `internal/dispatch/types.go`:

```go
	// Subscriptions splits the rung per Claude subscription (#401). Empty
	// means one implicit "default" subscription covering everything — the
	// pre-#401 behaviour.
	Subscriptions []Subscription `json:"subscriptions,omitempty"`
```

Create `internal/dispatch/subscription.go`:

```go
package dispatch

import (
	"errors"
	"fmt"
	"path"
)

// DefaultSubscription names the implicit subscription the top-level budget
// values describe. It covers every owner no configured subscription matches.
const DefaultSubscription = "default"

// Subscription is one Claude subscription that pipeline runs or this host's
// interactive sessions draw on. Zero-valued budget fields inherit the
// top-level Budget value.
type Subscription struct {
	Name            string   `json:"name"`
	Owners          []string `json:"owners"`
	WindowBudgetUSD float64  `json:"window_budget_usd,omitempty"`
	DaytimeCap      float64  `json:"daytime_cap,omitempty"`
	MeanRunCostUSD  float64  `json:"mean_run_cost_usd,omitempty"`
	// HostSessions says this host's Claude Code transcripts belong to this
	// subscription. Transcripts carry no account identity, so attribution is
	// per host and has to be declared.
	HostSessions bool `json:"host_sessions,omitempty"`
}

// SubscriptionFor names the subscription paying for owner's pipeline runs:
// the first entry with a matching owner glob, else the default.
func (b Budget) SubscriptionFor(owner string) string {
	for _, s := range b.Subscriptions {
		if matchesAny(s.Owners, owner) {
			return s.Name
		}
	}
	return DefaultSubscription
}

func matchesAny(patterns []string, owner string) bool {
	for _, p := range patterns {
		if ok, err := path.Match(p, owner); err == nil && ok {
			return true
		}
	}
	return false
}

// HostSubscription names the subscription this host's transcripts count toward.
func (b Budget) HostSubscription() string {
	for _, s := range b.Subscriptions {
		if s.HostSessions {
			return s.Name
		}
	}
	return DefaultSubscription
}

// SubscriptionNames lists the default first, then the configured ones in order.
func (b Budget) SubscriptionNames() []string {
	out := []string{DefaultSubscription}
	for _, s := range b.Subscriptions {
		out = append(out, s.Name)
	}
	return out
}

// Resolved returns the budget values in force for the named subscription: its
// overrides over the top-level values. The result has no Subscriptions.
func (b Budget) Resolved(name string) Budget {
	r := Budget{WindowHours: b.WindowHours, WindowBudgetUSD: b.WindowBudgetUSD,
		DaytimeCap: b.DaytimeCap, MeanRunCostUSD: b.MeanRunCostUSD, Pricing: b.Pricing}
	for _, s := range b.Subscriptions {
		if s.Name == name {
			r.WindowBudgetUSD = override(s.WindowBudgetUSD, r.WindowBudgetUSD)
			r.DaytimeCap = override(s.DaytimeCap, r.DaytimeCap)
			r.MeanRunCostUSD = override(s.MeanRunCostUSD, r.MeanRunCostUSD)
		}
	}
	return r
}

func override(own, inherited float64) float64 {
	if own > 0 {
		return own
	}
	return inherited
}

// Validate rejects a subscription list the rung could not apply unambiguously.
func (b Budget) Validate() error {
	seen := map[string]bool{}
	hosts := 0
	for _, s := range b.Subscriptions {
		switch {
		case s.Name == "" || s.Name == DefaultSubscription:
			return fmt.Errorf("subscription name %q is empty or reserved", s.Name)
		case seen[s.Name]:
			return fmt.Errorf("subscription %q is declared twice", s.Name)
		case len(s.Owners) == 0:
			return fmt.Errorf("subscription %q has no owners", s.Name)
		}
		seen[s.Name] = true
		if s.HostSessions {
			hosts++
		}
	}
	if hosts > 1 {
		return errors.New("more than one subscription claims host_sessions")
	}
	return nil
}
```

In `internal/dispatch/config.go` `LoadConfig`, replace the final `return c, nil` with:

```go
	if err := c.Budget.Validate(); err != nil {
		return DefaultConfig(), fmt.Errorf("dispatch config budget: %w", err)
	}
	return c, nil
```

Add `"fmt"` to the imports.

- [ ] **Step 4: Run** `go test -race ./internal/dispatch` and confirm it passes.

- [ ] **Step 5: Commit.** Message: `feat(dispatch): add budget subscriptions config (#401)`.

### Task 2: Ledger runs record their owner

**Files:** `internal/usage/ledger.go`, `internal/usage/ledger_test.go`

- [ ] **Step 1: Write the failing test** in `internal/usage/ledger_test.go`:

```go
func TestLedger_Owner_RoundTripsAndIsOptional(t *testing.T) {
	p := filepath.Join(t.TempDir(), "usage.json")
	var l Ledger
	l.Append(Run{At: time.Unix(100, 0).UTC(), Owner: "freaxnx01", Repo: "bridge", Issue: 401, EstUSD: 2})
	if err := WriteLedger(p, l); err != nil {
		t.Fatal(err)
	}
	got, err := LoadLedger(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Runs[0].Owner != "freaxnx01" {
		t.Errorf("owner lost: %+v", got.Runs[0])
	}

	legacy := filepath.Join(t.TempDir(), "legacy.json")
	if err := os.WriteFile(legacy, []byte(`{"runs":[{"at":"2026-11-16T09:00:00Z","repo":"bridge","issue":1,"est_usd":2}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := LoadLedger(legacy)
	if err != nil || old.Runs[0].Owner != "" {
		t.Errorf("a pre-#401 ledger must load with an empty owner: %+v %v", old, err)
	}
}
```

Add the `os`, `path/filepath` and `time` imports if they are missing.

- [ ] **Step 2: Run it and confirm it fails.** Command: `go test ./internal/usage -run Owner`. The expected failure is a compile error: unknown field `Owner`.

- [ ] **Step 3: Implement.** Add this field to `usage.Run`, between `At` and `Repo`:

```go
	// Owner is the repo owner, which decides the subscription the run is
	// charged to (#401). Empty on runs booked before it existed; those count
	// toward every subscription.
	Owner string `json:"owner,omitempty"`
```

- [ ] **Step 4: Run** `go test -race ./internal/usage` and confirm it passes.

- [ ] **Step 5: Commit.** Message: `feat(usage): record the repo owner on ledger runs (#401)`.

### Task 3: Per-subscription budget state

**Files:** `internal/dispatch/budget.go`, `internal/dispatch/budget_test.go`, `internal/dispatch/evaluate.go`

- [ ] **Step 1: Write the failing tests** in `internal/dispatch/budget_test.go`:

```go
func TestNewBudgetState_Subscriptions_EachGetsItsOwnLimitAndUsage(t *testing.T) {
	b := twoSubs() // default 12*0.8, private 20*0.8, business per-run 3
	s := NewBudgetState(b, true, Usage{Known: true, BySubscription: map[string]float64{
		DefaultSubscription: 1, "private": 2, "business": 167.23,
	}})

	tests := []struct {
		name           string
		used, limit, r float64
	}{
		{DefaultSubscription, 1, 9.6, 2},
		{"private", 2, 16, 2},
		{"business", 167.23, 9.6, 3},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := s.For(tc.name)
			if a.Unknown || a.UsedUSD != tc.used || math.Abs(a.LimitUSD-tc.limit) > 1e-9 || a.PerRunUSD != tc.r {
				t.Errorf("%+v", a)
			}
		})
	}
}

func TestNewBudgetState_UnknownUsage_MakesEverySubscriptionUnknown(t *testing.T) {
	s := NewBudgetState(twoSubs(), true, Usage{Known: false})
	for _, name := range twoSubs().SubscriptionNames() {
		if !s.For(name).Unknown {
			t.Errorf("%s must fail closed", name)
		}
	}
}

func TestNewBudgetState_NoSubscriptions_HasNoNamedAccounts(t *testing.T) {
	s := NewBudgetState(DefaultConfig().Budget, true, SingleUsage(3, true))
	if s.Subscriptions != nil || s.UsedUSD != 3 {
		t.Errorf("%+v", s)
	}
}

func TestBudgetGates_TightestAccountIsReported(t *testing.T) {
	b := twoSubs()
	s := NewBudgetState(b, true, Usage{Known: true, BySubscription: map[string]float64{
		DefaultSubscription: 0, "private": 2, "business": 167.23,
	}})
	gates := BudgetGates(b, s)
	if len(gates) != 3 || gates[1].Name != "private" {
		t.Fatalf("%+v", gates)
	}
	if got := Tightest(gates, s); got.Name != "business" {
		t.Errorf("tightest = %+v", got)
	}
	unknown := NewBudgetState(b, true, Usage{Known: false})
	if got := Tightest(BudgetGates(b, unknown), unknown); got.Known {
		t.Errorf("unknown must win: %+v", got)
	}
}

func TestBudgetGates_NoSubscriptions_IsNilAndTightestIsDefault(t *testing.T) {
	b := DefaultConfig().Budget
	s := NewBudgetState(b, true, SingleUsage(4, true))
	if g := BudgetGates(b, s); g != nil {
		t.Errorf("want nil, got %+v", g)
	}
	if got := Tightest(nil, s); got.UsedUSD != 4 || !got.Known {
		t.Errorf("%+v", got)
	}
}
```

Add `"math"` to the test imports. Mechanical edit: existing calls of the form `NewBudgetState(b, enabled, used, known)` in `budget_test.go` become `NewBudgetState(b, enabled, SingleUsage(used, known))`. Their assertions stay unchanged.

- [ ] **Step 2: Run** `go test ./internal/dispatch -run 'BudgetState|BudgetGates'` and confirm it fails.

- [ ] **Step 3: Implement.** Replace `internal/dispatch/budget.go` with:

```go
package dispatch

// Usage is the measured trailing-window consumption per subscription.
// Known false means it could not be measured — every account fails closed.
type Usage struct {
	Known          bool
	BySubscription map[string]float64
}

// SingleUsage is a reading for a config with no subscriptions.
func SingleUsage(usedUSD float64, known bool) Usage {
	return Usage{Known: known, BySubscription: map[string]float64{DefaultSubscription: usedUSD}}
}

// BudgetState is the tick's already-measured budget position. Measuring is the
// caller's job — keeping it out of here is what lets ApplyCaps stay a pure
// function with no clock and no filesystem. Its own fields are the default
// subscription's account; Subscriptions holds the named ones (#401).
type BudgetState struct {
	Enabled       bool    // the current window turns the rung on
	Unknown       bool    // usage could not be measured — refuse everything
	UsedUSD       float64 // trailing-window consumption, interactive + pipeline
	LimitUSD      float64 // WindowBudgetUSD * DaytimeCap
	PerRunUSD     float64 // projected cost of one dispatched run
	Subscriptions map[string]BudgetState
}

// NewBudgetState builds the rung's input for one tick: the default account
// plus one per configured subscription.
//
// An unknown reading is not the same as zero used: the rung exists to protect
// the operator's headroom, so unreadable usage must block rather than wave
// work through. Nonsensical configuration (no budget, no cap, no per-run
// estimate) fails closed for the same reason.
func NewBudgetState(b Budget, enabled bool, u Usage) BudgetState {
	s := account(b.Resolved(DefaultSubscription), enabled, u.BySubscription[DefaultSubscription], u.Known)
	if len(b.Subscriptions) == 0 {
		return s
	}
	s.Subscriptions = make(map[string]BudgetState, len(b.Subscriptions))
	for _, sub := range b.Subscriptions {
		s.Subscriptions[sub.Name] = account(b.Resolved(sub.Name), enabled, u.BySubscription[sub.Name], u.Known)
	}
	return s
}

func account(b Budget, enabled bool, usedUSD float64, usedKnown bool) BudgetState {
	return BudgetState{
		Enabled:   enabled,
		UsedUSD:   usedUSD,
		LimitUSD:  b.WindowBudgetUSD * b.DaytimeCap,
		PerRunUSD: b.MeanRunCostUSD,
		Unknown: !usedKnown || b.WindowBudgetUSD <= 0 ||
			b.DaytimeCap <= 0 || b.MeanRunCostUSD <= 0,
	}
}

// For returns the named subscription's account; the default (or any name not
// configured) is the receiver itself.
func (s BudgetState) For(name string) BudgetState {
	if sub, ok := s.Subscriptions[name]; ok {
		return sub
	}
	return s
}

// BudgetGate is one subscription's reading, as the cockpit and status show it.
type BudgetGate struct {
	Name       string  `json:"name"`
	UsedUSD    float64 `json:"usedUsd"`
	AllowedUSD float64 `json:"allowedUsd"`
	Known      bool    `json:"known"`
}

// BudgetGates lists every account, default first. Nil without subscriptions,
// so the pre-#401 JSON shape is unchanged.
func BudgetGates(b Budget, s BudgetState) []BudgetGate {
	if len(b.Subscriptions) == 0 {
		return nil
	}
	out := make([]BudgetGate, 0, len(b.Subscriptions)+1)
	for _, name := range b.SubscriptionNames() {
		a := s.For(name)
		out = append(out, BudgetGate{Name: name, UsedUSD: a.UsedUSD, AllowedUSD: a.LimitUSD, Known: !a.Unknown})
	}
	return out
}

// Tightest is the account closest to (or past) its limit; an unknown account
// beats any known one. With no gates it is the default account.
func Tightest(gates []BudgetGate, s BudgetState) BudgetGate {
	best := BudgetGate{Name: DefaultSubscription, UsedUSD: s.UsedUSD, AllowedUSD: s.LimitUSD, Known: !s.Unknown}
	for _, g := range gates {
		if tighter(g, best) {
			best = g
		}
	}
	return best
}

func tighter(a, b BudgetGate) bool {
	if a.Known != b.Known {
		return !a.Known
	}
	return ratio(a) > ratio(b)
}

func ratio(g BudgetGate) float64 {
	if g.AllowedUSD <= 0 {
		return 0
	}
	return g.UsedUSD / g.AllowedUSD
}
```

Keep the `dispatch` package compiling: in `internal/dispatch/evaluate.go`, change the existing call to `NewBudgetState(in.Config.Budget, timing.RungOn, SingleUsage(in.UsedUSD, in.UsedKnown))`. This bridge is temporary, and Task 6 replaces it.

- [ ] **Step 4: Run** `go test -race ./internal/dispatch` and confirm it passes. `cmd/bridge` still calls the old signature and is rewired in Task 7, so do not run the full suite yet.

- [ ] **Step 5: Commit.** Message: `feat(dispatch): budget state per subscription (#401)`.

### Task 4: ApplyCaps charges each candidate's own subscription

**Files:** `internal/dispatch/caps.go`, `internal/dispatch/budget_test.go`

- [ ] **Step 1: Write the failing tests** in `internal/dispatch/budget_test.go`:

```go
func ownerCand(owner, repo string, n int) Candidate {
	c := cand(repo, n)
	c.Owner = owner
	return c
}

func subsConfig() Config {
	cfg := DefaultConfig()
	cfg.Limits.PerRepo = 5
	cfg.Limits.GlobalOpenPRs = 10
	cfg.Budget = Budget{WindowHours: 5, WindowBudgetUSD: 10, DaytimeCap: 1, MeanRunCostUSD: 2,
		Subscriptions: []Subscription{
			{Name: "private", Owners: []string{"freaxnx01"}},
			{Name: "business", Owners: []string{"anim-*"}, HostSessions: true},
		}}
	return cfg
}

func TestApplyCaps_Subscriptions_BusinessSpendDoesNotBlockPrivate(t *testing.T) {
	cfg := subsConfig()
	budget := NewBudgetState(cfg.Budget, true, Usage{Known: true, BySubscription: map[string]float64{
		DefaultSubscription: 0, "private": 0, "business": 167.23,
	}})
	ds := ApplyCaps([]Candidate{
		ownerCand("freaxnx01", "bridge", 1),
		ownerCand("anim-bossinfo-ch", "work", 2),
	}, cfg, Counts{}, budget)

	if !ds[0].Dispatch {
		t.Errorf("private candidate must dispatch: %+v", ds[0])
	}
	if ds[1].Dispatch || ds[1].Reason != "budget-exhausted 167.23/10.00 USD (business)" {
		t.Errorf("business candidate: %+v", ds[1])
	}
}

func TestApplyCaps_Subscriptions_SpendAccumulatesPerSubscription(t *testing.T) {
	cfg := subsConfig()
	budget := NewBudgetState(cfg.Budget, true, Usage{Known: true, BySubscription: map[string]float64{
		DefaultSubscription: 0, "private": 7, "business": 7,
	}})
	ds := ApplyCaps([]Candidate{
		ownerCand("freaxnx01", "a", 1),        // 7+2 = 9 <= 10
		ownerCand("freaxnx01", "b", 2),        // 9+2 = 11 > 10
		ownerCand("anim-bossinfo-ch", "c", 3), // business has its own 7+2
	}, cfg, Counts{}, budget)

	if !ds[0].Dispatch || ds[1].Dispatch || !ds[2].Dispatch {
		t.Fatalf("%+v", ds)
	}
	if ds[1].Reason != "budget-exhausted 9.00/10.00 USD (private)" {
		t.Errorf("reason = %q", ds[1].Reason)
	}
}

func TestApplyCaps_Subscriptions_UnmappedOwnerUsesDefault(t *testing.T) {
	cfg := subsConfig()
	budget := NewBudgetState(cfg.Budget, true, Usage{Known: true, BySubscription: map[string]float64{
		DefaultSubscription: 9.5, "private": 0, "business": 0,
	}})
	ds := ApplyCaps([]Candidate{ownerCand("stranger", "x", 1)}, cfg, Counts{}, budget)
	if ds[0].Dispatch || ds[0].Reason != "budget-exhausted 9.50/10.00 USD (default)" {
		t.Errorf("%+v", ds[0])
	}
}

func TestApplyCaps_NoSubscriptions_ReasonStringUnchanged(t *testing.T) {
	cfg := DefaultConfig()
	budget := NewBudgetState(Budget{WindowBudgetUSD: 10, DaytimeCap: 1, MeanRunCostUSD: 2}, true, SingleUsage(9, true))
	ds := ApplyCaps([]Candidate{ownerCand("freaxnx01", "a", 1)}, cfg, Counts{}, budget)
	if ds[0].Reason != "budget-exhausted 9.00/10.00 USD" {
		t.Errorf("reason = %q", ds[0].Reason)
	}
}
```

- [ ] **Step 2: Run** `go test ./internal/dispatch -run ApplyCaps_` and confirm it fails. Every owner is currently charged to the single account, and no suffix is printed.

- [ ] **Step 3: Implement** in `internal/dispatch/caps.go`. Replace `spent := budget.UsedUSD` with a per-subscription map:

```go
	spent := make(map[string]float64)
```

At the top of the loop body, resolve the account. A subscription's spend is seeded on first use:

```go
		sub := cfg.Budget.SubscriptionFor(c.Owner)
		acct := budget.For(sub)
		if _, ok := spent[sub]; !ok {
			spent[sub] = acct.UsedUSD
		}
		suffix := subscriptionSuffix(cfg.Budget, sub)
```

Change the two budget cases to:

```go
		case budget.Enabled && acct.Unknown:
			out = append(out, Decision{Candidate: c, Reason: "budget-unknown" + suffix})
		case budget.Enabled && spent[sub]+acct.PerRunUSD > acct.LimitUSD:
			out = append(out, Decision{Candidate: c, Reason: fmt.Sprintf("budget-exhausted %.2f/%.2f USD%s", spent[sub], acct.LimitUSD, suffix)})
```

In the live (non-dry-run) dispatch branch, replace `spent += budget.PerRunUSD` with `spent[sub] += acct.PerRunUSD`. Add the helper:

```go
// subscriptionSuffix names the charged subscription in a budget reason, only
// when subscriptions are configured — a pre-#401 config keeps its exact strings.
func subscriptionSuffix(b Budget, sub string) string {
	if len(b.Subscriptions) == 0 {
		return ""
	}
	return " (" + sub + ")"
}
```

Update the `ApplyCaps` doc comment: the `budget` line now reads "budget — the remaining headroom of the candidate's own subscription (#401)".

- [ ] **Step 4: Run** `go test -race ./internal/dispatch` and confirm it passes. That includes every existing `TestApplyCaps*` test, unchanged.

- [ ] **Step 5: Commit.** Message: `feat(dispatch): charge each candidate to its own subscription (#401)`.

### Task 5: Measure usage per subscription

**Files:** `internal/dispatchrun/budget.go`, `internal/dispatchrun/budget_test.go`

- [ ] **Step 1: Write the failing test** in `internal/dispatchrun/budget_test.go`. The test writes one transcript turn worth $75 and three ledger runs:

```go
func TestMeasureWindow_Subscriptions_AttributeTranscriptsAndRuns(t *testing.T) {
	projects := t.TempDir()
	ledgerPath := filepath.Join(t.TempDir(), "usage.json")
	now := time.Now().UTC()

	line := `{"type":"assistant","timestamp":"` + now.Add(-time.Hour).Format(time.RFC3339) +
		`","message":{"model":"claude-opus-4-7","usage":{"input_tokens":0,"output_tokens":1000000,` +
		`"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`
	dir := filepath.Join(projects, "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.jsonl"), []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var l usage.Ledger
	l.Append(usage.Run{At: now.Add(-time.Minute), Owner: "freaxnx01", Repo: "bridge", Issue: 1, EstUSD: 2})
	l.Append(usage.Run{At: now.Add(-time.Minute), Owner: "stranger", Repo: "x", Issue: 2, EstUSD: 4})
	l.Append(usage.Run{At: now.Add(-time.Minute), Repo: "legacy", Issue: 3, EstUSD: 1}) // no owner
	if err := usage.WriteLedger(ledgerPath, l); err != nil {
		t.Fatal(err)
	}

	cfg := dispatch.DefaultConfig()
	cfg.Budget.Subscriptions = []dispatch.Subscription{
		{Name: "private", Owners: []string{"freaxnx01"}},
		{Name: "business", Owners: []string{"anim-*"}, HostSessions: true},
	}
	got := MeasureWindow(context.Background(), cfg, projects, ledgerPath, now.Add(-5*time.Hour), now)

	if !got.Known {
		t.Fatal("measurement should be known")
	}
	want := map[string]float64{
		dispatch.DefaultSubscription: 4 + 1, // stranger's run + the ownerless run
		"private":                    2 + 1, // its run + the ownerless run
		"business":                   75 + 1, // host transcripts + the ownerless run
	}
	for name, w := range want {
		if d := got.BySubscription[name] - w; d > 0.01 || d < -0.01 {
			t.Errorf("%s = %v, want %v", name, got.BySubscription[name], w)
		}
	}
}
```

Mechanical edit to the three existing tests: call `MeasureWindow` instead of `MeasureWindowUSD`. Then:

- read `got.BySubscription[dispatch.DefaultSubscription]` where the old code read `got`;
- read `got.Known` where it read `ok`.

The expected numbers stay 77, 0 and unknown.

**Sequencing with #456.** #456 also edits `internal/dispatchrun/budget.go`: it switches the scan to the deduplicating `usage.Scanner` and `usage.SumEntries`, and adds `TestMeasureWindowUSD_*` dedup tests. If `main` already has those changes when you start this task:

- keep its scan and sum calls in place of `usage.ScanTranscripts` / `usage.SumWindow` below, and change only the attribution;
- give #456's tests the same mechanical `MeasureWindow` edit as the existing tests;
- treat the transcript figure in the new test as the deduplicated one. The single-row fixture is unaffected.

Do not revert #456.

- [ ] **Step 2: Run** `go test ./internal/dispatchrun -run MeasureWindow` and confirm it fails. The expected failure is a compile error: undefined `MeasureWindow`.

- [ ] **Step 3: Implement.** Replace `internal/dispatchrun/budget.go` with:

```go
package dispatchrun

import (
	"context"
	"log/slog"
	"time"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/usage"
)

// MeasureWindow sums interactive and pipeline consumption over the trailing
// quota window, per subscription (#401). This host's transcripts go to the
// host_sessions subscription; each ledger run goes to its owner's. Known false
// means fail closed, and is never the same as a measured zero.
func MeasureWindow(ctx context.Context, cfg dispatch.Config,
	transcriptRoot, ledgerPath string, from, to time.Time) dispatch.Usage {
	turns, err := usage.ScanTranscripts(ctx, transcriptRoot, from)
	if err != nil {
		slog.Warn("dispatch: cannot read Claude transcripts — guarded dispatch will be blocked", "error", err)
		return dispatch.Usage{}
	}
	ledger, err := usage.LoadLedger(ledgerPath)
	if err != nil {
		slog.Warn("dispatch: cannot read the usage ledger — guarded dispatch will be blocked", "error", err)
		return dispatch.Usage{}
	}

	by := make(map[string]float64)
	for _, name := range cfg.Budget.SubscriptionNames() {
		by[name] = 0
	}
	pricing := usage.DefaultPricing().Merge(cfg.Budget.Pricing)
	by[cfg.Budget.HostSubscription()] += usage.SumWindow(turns, pricing, from, to)
	bookRuns(by, ledger.Runs, cfg.Budget, from)
	return dispatch.Usage{Known: true, BySubscription: by}
}

// bookRuns charges every run at or after from to its owner's subscription. A
// run booked before owners were recorded counts toward every subscription —
// the fail-closed direction, and such runs age out of the window within hours.
func bookRuns(by map[string]float64, runs []usage.Run, b dispatch.Budget, from time.Time) {
	for _, r := range runs {
		if r.At.Before(from) {
			continue
		}
		if r.Owner == "" {
			for name := range by {
				by[name] += r.EstUSD
			}
			continue
		}
		by[b.SubscriptionFor(r.Owner)] += r.EstUSD
	}
}
```

- [ ] **Step 4: Run** `go test -race ./internal/dispatchrun` and confirm it passes.

- [ ] **Step 5: Commit.** Message: `feat(dispatchrun): measure the budget window per subscription (#401)`.

### Task 6: Evaluate takes Usage and reports per-subscription gates

**Files:** `internal/dispatch/evaluate.go`, `internal/dispatch/evaluate_test.go`

- [ ] **Step 1: Write the failing test** in `internal/dispatch/evaluate_test.go`:

```go
func TestEvaluate_Subscriptions_GatesCarryEveryAccountAndTheTightest(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Budget.Subscriptions = []Subscription{
		{Name: "private", Owners: []string{"*"}},
	}
	tick := Evaluate(TickInput{
		Repos: evalRepo(), Config: cfg,
		Usage: Usage{Known: true, BySubscription: map[string]float64{DefaultSubscription: 20, "private": 1}},
		Now:   tickAt(14, 0), Mode: GateNow,
	})

	if len(tick.Gates.Budgets) != 2 || tick.Gates.Budgets[1].Name != "private" {
		t.Fatalf("Budgets = %+v", tick.Gates.Budgets)
	}
	if tick.Gates.UsedUSD != 20 {
		t.Errorf("legacy UsedUSD must carry the tightest account, got %v", tick.Gates.UsedUSD)
	}
	for _, d := range tick.Decisions {
		if strings.HasPrefix(d.Reason, "budget-") {
			t.Errorf("private has headroom, must not be refused on budget: %+v", d)
		}
	}
}
```

Mechanical edit to the existing `TestEvaluate_RungExhausted_SkipsWithBudgetReason`: `UsedUSD: 20, UsedKnown: true,` becomes `Usage: SingleUsage(20, true),`. Its assertions stay unchanged.

- [ ] **Step 2: Run** `go test ./internal/dispatch -run Evaluate` and confirm it fails to compile: unknown field `Usage` / `Budgets`.

- [ ] **Step 3: Implement** in `internal/dispatch/evaluate.go`:

1. In `TickInput`, replace the `UsedUSD` and `UsedKnown` fields with:

   ```go
   	Usage Usage // measured trailing usage per subscription
   ```

2. In `Gates`, add this after `BudgetKnown`:

   ```go
   	// Budgets is every subscription's reading (#401); UsedUSD/AllowedUSD/
   	// BudgetKnown above carry the tightest of them. Omitted without
   	// subscriptions, so the pre-#401 shape is unchanged.
   	Budgets []BudgetGate `json:"budgets,omitempty"`
   ```

3. In `Evaluate`, build the budget and the gates like this:

   ```go
   	budget := NewBudgetState(in.Config.Budget, timing.RungOn, in.Usage)
   	budgets := BudgetGates(in.Config.Budget, budget)
   	tight := Tightest(budgets, budget)
   ```

4. In the returned `Gates`, set:
   - `UsedUSD: tight.UsedUSD`
   - `AllowedUSD: tight.AllowedUSD`
   - `BudgetKnown: tight.Known`
   - `Budgets: budgets`

- [ ] **Step 4: Run** `go test -race ./internal/dispatch` and confirm it passes.

- [ ] **Step 5: Commit.** Message: `feat(dispatch): per-subscription budget gates (#401)`.

### Task 7: CLI wiring: tick, preview, ledger booking, status

**Files:** `cmd/bridge/dispatch.go`, `cmd/bridge/pipeline.go`, `cmd/bridge/dispatch_test.go`

- [ ] **Step 1: Write the failing tests** in `cmd/bridge/dispatch_test.go`:

```go
func TestRunCost_UsesTheOwnersSubscriptionEstimate(t *testing.T) {
	cfg := dispatch.DefaultConfig()
	cfg.Budget.Subscriptions = []dispatch.Subscription{
		{Name: "business", Owners: []string{"anim-*"}, MeanRunCostUSD: 3},
	}
	if got := runCost(cfg, "anim-bossinfo-ch"); got != 3 {
		t.Errorf("business run = %v, want 3", got)
	}
	if got := runCost(cfg, "freaxnx01"); got != 2 {
		t.Errorf("default run = %v, want the top-level 2", got)
	}
}

func TestRunDispatchStatus_Subscriptions_OneLinePerSubscription(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("BRIDGE_CLAUDE_PROJECTS", filepath.Join(t.TempDir(), "absent"))
	if err := os.MkdirAll(filepath.Join(cfgDir, "bridge"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"budget":{"subscriptions":[{"name":"private","owners":["freaxnx01"],"window_budget_usd":20}]}}`
	if err := os.WriteFile(filepath.Join(cfgDir, "bridge", "dispatch.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)
	if err := runDispatchStatus(cmd, nil); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"budget window (default):", "budget window (private):", "$16.00"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}
```

Add the `os` import if it is missing. The existing `TestRunDispatchStatusReportsBudget` and `TestRunDispatchStatusJSONCarriesBudgetFields` stay unchanged. They pin the no-subscription output (`budget window:` and `9.60`).

- [ ] **Step 2: Run** `go test ./cmd/bridge -run 'RunCost|DispatchStatus'` and confirm it fails: undefined `runCost`, and no per-subscription lines.

- [ ] **Step 3: Implement** in `cmd/bridge/dispatch.go`.

1. Replace `measureWindowUSD` with:

   ```go
   // measureWindow sums the trailing quota window per subscription from this
   // host's transcript root and run ledger.
   func measureWindow(ctx context.Context, cfg dispatch.Config, from, to time.Time) dispatch.Usage {
   	return dispatchrun.MeasureWindow(ctx, cfg, transcriptRoot(), dispatchLedgerPath(), from, to)
   }

   // runCost is the estimate a dispatched run is booked at: its owner's
   // subscription's mean_run_cost_usd, else the top-level one.
   func runCost(cfg dispatch.Config, owner string) float64 {
   	return cfg.Budget.Resolved(cfg.Budget.SubscriptionFor(owner)).MeanRunCostUSD
   }
   ```

2. In `runTick`, replace the `usedUSD, usedKnown` block with the following, and pass `Usage: used` to `TickInput`:

   ```go
   	used := dispatch.Usage{Known: true}
   	if timing.RungOn {
   		used = measureWindow(ctx, cfg, timing.MeasureFrom, now)
   	}
   ```

3. Change both `usage.Run{...}` booking literals (the retry branch and the label branch) to `usage.Run{At: timing.Now, Owner: owner, Repo: repo, Issue: num, EstUSD: runCost(cfg, owner)}`.

4. In `runDispatchStatus`:

   - Measure and build the budget state:

     ```go
     	used := measureWindow(context.Background(), cfg, measureFrom, now)
     	budget := dispatch.NewBudgetState(cfg.Budget, timing.RungOn, used)
     	budgets := dispatch.BudgetGates(cfg.Budget, budget)
     	tight := dispatch.Tightest(budgets, budget)
     ```

   - In the JSON struct, set the legacy fields from the tightest account: `BudgetUsedUSD: tight.UsedUSD`, `BudgetLimitUSD: tight.AllowedUSD`, `BudgetKnown: tight.Known`.

   - Add a JSON field: ``BudgetSubscriptions []dispatch.BudgetGate `json:"budget_subscriptions,omitempty"` ``, set to `budgets`.

   - Replace the text-output `if budget.Unknown { … } else { … }` block with `printBudgetLines(w, cfg.Budget.WindowHours, budgets, tight)` and add:

     ```go
     // printBudgetLines prints one "budget window" line, or one per subscription
     // when subscriptions are configured (#401).
     func printBudgetLines(w io.Writer, hours float64, budgets []dispatch.BudgetGate, tight dispatch.BudgetGate) {
     	if len(budgets) == 0 {
     		printBudgetLine(w, "budget window", hours, tight)
     		return
     	}
     	for _, g := range budgets {
     		printBudgetLine(w, "budget window ("+g.Name+")", hours, g)
     	}
     }

     func printBudgetLine(w io.Writer, label string, hours float64, g dispatch.BudgetGate) {
     	if !g.Known {
     		fmt.Fprintf(w, "%s: %gh — usage unreadable, daytime dispatch blocked\n", label, hours)
     		return
     	}
     	pct := 0.0
     	if g.AllowedUSD > 0 {
     		pct = g.UsedUSD / g.AllowedUSD * 100
     	}
     	fmt.Fprintf(w, "%s: %gh — used $%.2f of $%.2f (%.0f%%)\n", label, hours, g.UsedUSD, g.AllowedUSD, pct)
     }
     ```

     Add `"io"` to the imports if it is missing.

5. In `cmd/bridge/pipeline.go`:
   - `previewBudget` returns `dispatch.Usage`;
   - its rung-off branch returns `dispatch.Usage{Known: true}`;
   - it calls `measureWindow`;
   - the caller passes `Usage: used` to `TickInput`.

- [ ] **Step 4: Run** `go build ./... && go test -race ./...` and confirm the full suite passes.

- [ ] **Step 5: Commit.** Message: `feat(dispatch): wire per-subscription budget into tick, preview and status (#401)`.

### Task 8: Operator documentation and changelog

**Files:** `docs/dispatch.md`, `CHANGELOG.md`

- [ ] **Step 1:** In `docs/dispatch.md`, under `## Usage-budget rung`, add a `### Subscriptions` subsection. It must cover:
  - the `budget.subscriptions` keys (`name`, `owners` globs, the optional `window_budget_usd` / `daytime_cap` / `mean_run_cost_usd` overrides, and `host_sessions`);
  - the implicit `default` subscription;
  - the rule that no subscriptions means the old single budget;
  - the validation errors;
  - the reason suffix (`budget-exhausted … USD (private)`);
  - the blind spot: a subscription's interactive use on **other** hosts is not counted, because transcripts carry no account identity and only this host's are read.

  Include the srvdmsk8s01 example from the spec (`private` → `freaxnx01`, `business` → `anim-*` with `host_sessions: true`). Add `budget-unknown (<name>)` and `budget-exhausted … (<name>)` to the reason list.

- [ ] **Step 2:** In `CHANGELOG.md` under `[Unreleased]` → `Added`, add: `Dispatch usage budget per subscription: budget.subscriptions maps repo owners to their own budget, and the host's sessions count only toward the subscription they run on (#401).`

- [ ] **Step 3: Commit.** Message: `docs(dispatch): document per-subscription budgets (#401)`.

### Task 9: Final verification

**Files:** none (verification only)

- [ ] **Step 1:** `gofmt -l .` prints nothing.
- [ ] **Step 2:** `go vet ./...` is clean.
- [ ] **Step 3:** `golangci-lint run` is clean.
- [ ] **Step 4:** `go test -race ./...` passes the full suite.
- [ ] **Step 5:** `git grep -n "MeasureWindowUSD\|measureWindowUSD\|UsedKnown"` returns nothing in `*.go`, so no stale caller is left behind.
