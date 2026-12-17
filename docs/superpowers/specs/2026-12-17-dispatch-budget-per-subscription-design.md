# bridge dispatch — usage budget per subscription

**Date:** 2026-12-17
**Status:** Design approved (quick mode, headless enrich)
**Issue:** [#401](https://github.com/freaxnx01/bridge/issues/401)
**Builds on:** [docs/specs/2026-09-07-dispatch-usage-budget-design.md](../../specs/2026-09-07-dispatch-usage-budget-design.md)

## Problem

The usage-budget rung (`dispatchrun.MeasureWindowUSD`,
`internal/dispatchrun/budget.go:15-30`) adds two things over the trailing quota
window:

- every Claude Code transcript under `~/.claude/projects` on the dispatch host;
- the run ledger, which books `mean_run_cost_usd` per dispatched run.

It then compares the sum against **one** `window_budget_usd`. The 2026-09-07
design assumed that the operator's interactive sessions and the pipeline share
one subscription ("Subscription limits are account-scoped").

That assumption is false on srvdmsk8s01:

- Interactive sessions on the host run on the **business (Team)** account.
- Every repo the dispatcher actually dispatches is `freaxnx01/*`. Their
  `CLAUDE_CODE_OAUTH_TOKEN` comes from the **private** subscription.
- `anim-bossinfo-ch/*` repos would use the business subscription.

As a result, business work refused private dispatch all day. On 2026-11-16,
from 09:00 to 16:00, every candidate was refused with
`budget-exhausted 167.23/9.60 USD`. The stopgap is `budget_rung: false` on the
daytime window.

## Findings that shape the design

- **Transcript rows carry no account identity.** A probe over three days of
  transcripts (1,743 rows) found `credential` ∈ {`login`, `unrecorded`, `none`}
  and `provider` ∈ {`anthropic`, `unrecorded`}. There is no org or account
  UUID, so usage cannot be attributed per row. Attribution is possible only per
  host: every transcript on a host belongs to whichever account that host is
  logged in to.
- **The pipeline token is owner-scoped.** `CLAUDE_CODE_OAUTH_TOKEN` is a repo or
  org secret, so the repo **owner** is the natural key for "which subscription
  pays". Lanes cannot be the key: `Lane.Repos` holds bare names with no owner
  (`internal/dispatch/types.go:94-110`, and the live `dispatch.json`).
- **The ledger cannot attribute runs today.** `usage.Run` has `Repo` but no
  `Owner` (`internal/usage/ledger.go:17-22`).
- **Real run cost exists, but it arrives late.** The run marker carries
  `cost_usd` (`internal/dispatch/runrecord.go:40`). It is posted only once the
  run has finished. Reading it means forge reads that `dispatch status` is
  documented not to make (`cmd/bridge/dispatch.go:556-559`).
- **The budget gate fields are read by the web UI.** `usedUsd`, `allowedUsd`
  and `budgetKnown` in `dispatch.Gates` (`internal/dispatch/evaluate.go:58-60`)
  are read by `GateStrip`. They must keep their meaning.

## Solution

### Config

Add an optional `budget.subscriptions` list. Each entry has these keys:

| Key | Meaning |
|---|---|
| `name` | Unique. `default` is reserved. |
| `owners` | `path.Match` globs on the repo owner, e.g. `["freaxnx01"]`. |
| `window_budget_usd`, `daytime_cap`, `mean_run_cost_usd` | Optional overrides. `0` or absent inherits the top-level value. |
| `host_sessions` | `true` on at most one entry: this host's interactive transcripts belong to that subscription. |

`window_hours` and `pricing` stay global. The rung timing reads `window_hours`
once (`internal/dispatch/timing.go:35`), and both subscriptions use the same
5-hour window.

```json
"budget": {
  "subscriptions": [
    { "name": "private",  "owners": ["freaxnx01"] },
    { "name": "business", "owners": ["anim-bossinfo-ch"], "host_sessions": true }
  ]
}
```

The top-level budget values form an implicit subscription named **`default`**.
It covers every owner that no entry matches. It owns the host's transcripts
unless some entry claims them with `host_sessions`.

**With no `subscriptions`, behaviour is exactly today's.** `default` covers
every owner, all transcripts and the whole ledger. The live
`~/.config/bridge/dispatch.json` has no `budget` block at all, and it must keep
working unchanged.

`LoadConfig` rejects the following, and fails fast with an error:

- a subscription named `default`;
- duplicate names;
- an entry with no `owners`;
- more than one `host_sessions: true`.

### Measurement

`dispatchrun.MeasureWindow` replaces `MeasureWindowUSD`. It returns
`dispatch.Usage{Known bool, BySubscription map[string]float64}`, with one entry
for `default` and one for every configured subscription:

- **Transcript cost** goes to `Budget.HostSubscription()`.
- **Each ledger run** goes to `Budget.SubscriptionFor(run.Owner)`.
- **A legacy run with no owner** counts toward **every** subscription. This is
  the fail-closed direction. Such rows leave the 5-hour window within hours of
  the upgrade.
- **An unreadable source** (corrupt ledger, unreadable transcripts) makes the
  whole reading `Known: false`. Unreadable is never read as zero, as before.

### Accounting

`BudgetState` keeps its fields, which describe the `default` subscription. It
gains `Subscriptions map[string]BudgetState` for the named ones.
`NewBudgetState(b Budget, enabled bool, u Usage)` builds the default state and
every named state, each with its own limit (`window × cap`), its own per-run
estimate, and the same fail-closed checks.

`ApplyCaps` resolves each candidate's subscription by `c.Owner` and checks
`budget-unknown` and `budget-exhausted` against **that** subscription's state.
It keeps a `spent` counter per subscription. A dry-run lane still advances no
spend.

The refusal reason names the subscription only when subscriptions are
configured:

```text
budget-exhausted 3.10/9.60 USD (private)
```

A config without subscriptions produces exactly today's string.

The ledger booking sites (`cmd/bridge/dispatch.go:443`, `:462`) record `Owner`,
and use the candidate's subscription's `mean_run_cost_usd` as `EstUSD`.

### Reporting

- **`Gates`**: `usedUsd`, `allowedUsd` and `budgetKnown` report the **tightest**
  subscription. "Unknown" counts as tightest, then the highest used/allowed
  ratio. With no subscriptions that is `default`, so nothing changes. A new
  `budgets` array carries `{name, usedUsd, allowedUsd, known}` per
  subscription. It is omitted when no subscriptions are configured.
- **Journal**: `JournalBudget` keeps its fields from `Gates`, which already holds
  the per-subscription array. No new journal type.
- **`dispatch status`**: text output prints one `budget window` line per
  subscription, prefixed with the name, when subscriptions are configured. The
  JSON output adds `budget_subscriptions`. Existing keys keep the tightest
  reading.

## Assumptions

Each assumption says what was decided, what was rejected and why, and how
confident the decision is.

- **A1 [high]** Subscriptions are keyed on the repo **owner**. Rejected: keying
  on lanes. Lanes hold bare repo names (`internal/dispatch/types.go:96`,
  `dispatch.json` `lanes[].repos`), and the OAuth token is an owner-level secret.
- **A2 [med]** The host's transcripts are attributed through an explicit
  `host_sessions: true` in config. Rejected: reading
  `~/.claude.json` → `oauthAccount.organizationUuid` at tick time. That file is
  Claude Code's private state, it holds personal account data, and it edges
  toward credentials. Transcript rows carry no account identity, so either way
  attribution is per host (probe in *Findings*). The cost is that the flag goes
  stale if the operator logs the host in to a different account.
- **A3 [med]** A subscription with no host sessions is **known, pipeline-only**:
  its usage is the ledger runs this host dispatched. Rejected: treating it as
  unknown, which fails closed and would refuse the private lane forever.
  Interactive use of that subscription on other machines stays invisible. See
  *Consequences*.
- **A4 [high]** With no `subscriptions`, behaviour is byte-for-byte today's,
  including reason strings and `Gates`. The live config has no budget block, and
  the existing tests pin today's behaviour.
- **A5 [med]** An owner that no entry matches falls back to the implicit
  `default` subscription (the top-level values). Rejected: refusing it with a
  new `budget-unmapped` reason. That would make adding a subscription a breaking
  change for every unlisted owner.
- **A6 [high]** Ledger rows without an owner count toward every subscription.
  This is the fail-closed stance of `internal/dispatch/budget.go:16-19`, and the
  rows leave the window within hours.
- **A7 [med]** Replacing the flat `mean_run_cost_usd` estimate with the real
  `cost_usd` from run markers is **out of scope** and becomes a follow-up issue.
  Rejected: doing it here. It is only known after a run finishes, so an
  in-flight run still needs the estimate. It also needs forge reads that
  `dispatch status` promises not to make (`cmd/bridge/dispatch.go:556-559`). The
  issue words it as optional ("could be replaced").
- **A8 [med]** The legacy gate fields report the tightest subscription, and the
  new per-subscription data is additive. The web `GateStrip` is not changed.
  Rejected: renaming or removing fields, because `GateStrip` and the journal
  readers rely on them.
- **A9 [high]** `window_hours` and `pricing` stay global. Only the budget size,
  the cap and the per-run estimate are per subscription.
- **A10 [high]** Calibrating `window_budget_usd` per subscription and turning
  `budget_rung` back on in the host-local `dispatch.json` are operator steps.
  They are not plan tasks: the file is not in the repo, and calibration needs
  the TUI-only `/usage`.

## Consequences

- **Blind spot.** The private subscription's interactive use on other machines
  (laptop, Win11) is not counted. The private budget therefore under-reads by
  whatever was used elsewhere in the same 5-hour window. It is still an
  improvement: today it over-reads by all of the business usage.
- **Re-enabling the daytime rung becomes possible** once
  `~/.config/bridge/dispatch.json` declares the two subscriptions. Until the
  operator edits it, nothing changes on srvdmsk8s01.
- **The ledger grows by one field per run** (`owner`). Old binaries reading a
  new ledger ignore it, and new binaries reading an old ledger treat it as
  missing (see A6).
- **The cockpit gate strip shows one number**: the tightest subscription's.
  During the day that can be a subscription that does not gate the candidate in
  front of you. The per-subscription breakdown is only in `budgets[]`,
  `dispatch status` and the journal.
- **The `TODO.md` calibration items** become per subscription. Each
  `window_budget_usd` needs its own `/usage` reading, taken while logged in to
  that account.

- **File overlap with #456.** #456 rewrites the same `MeasureWindowUSD`
  (`internal/dispatchrun/budget.go`) to deduplicate transcript rows. Whichever
  issue lands second has to rebase onto the other. The plan's Task 5 says how.
  Do not dispatch both at once.

## Out of scope / follow-ups

- Booking real run cost from `<!-- ai-run: … -->` markers into the ledger (A7).
- Per-subscription rendering in the web `GateStrip`.
- Usage on other hosts (shared ledger, or a usage-reporting endpoint).
