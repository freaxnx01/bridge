# Only trusted pipeline PRs hold, gate or block an issue — design (#410)

Status: approved (headless `/enrich --quick`; no human review before dispatch)

## Intent

bridge decides on pull requests in three places by their body alone
(`Closes/Fixes/Resolves #N`). On a public repo any account can therefore freeze
dispatch and retry of any issue by opening a PR whose body says `Fixes #N`
(live example: bridge#409 against #401). The merge itself is already safe; the
gap is availability and visibility — the issue drops silently into Held.

Goal: one trust predicate decides which closing PRs count. Untrusted ("foreign")
closing PRs never hold, gate or block an issue, but are made visible on board
cards, Inbox cards and in the dispatch journal.

## Goals

- `HasOpenPR` (dispatch eligibility, retry/Inbox `StateFor`) counts only PRs
  authored by a trusted pipeline identity.
- Foreign closing PRs are reported separately: `foreignPRs` on board
  `IssueCard`s and `InboxCard`s, `foreign_prs` on journal decisions, a badge in
  the web cards.
- One trust predicate and one env parser shared by `bridge dispatch` and
  `bridge serve`; case-insensitive; documented default when unset.

## Non-goals

- agent-workflow's ai-merge lane (`find-pipeline-pr.sh`) — separate issue.
- Auto-closing, labelling or commenting on foreign PRs. Nothing is written to a
  foreign PR.
- A separate allowlist of trusted humans (see Assumptions A2).

## Anti-goals

- A foreign PR must never become a merge candidate or count as a WIP slot
  (already true today; must stay true).
- An empty `BRIDGE_PIPELINE_BOTS` must never mean "trust nobody" in one place
  and "trust `github-actions[bot]`" in another.

## Current state

- `dispatch.HasOpenPR` (`internal/dispatch/eligible.go:75`) ignores the author;
  its doc comment states this deliberately ("whoever opened it").
- `dispatch.trustedAuthor` (`internal/dispatch/attempts.go:71`) is unexported;
  `AttemptCount` and `AgentPRs` (`tick.go:70`) apply the
  `DefaultPipelineBot` fallback themselves.
- `cockpit.isTrusted` (`internal/cockpit/merge.go:143`) is a second copy with
  **no** fallback. It is only ever called with the parsed env list, which
  already carries the default, so it is not broken today — just a second source.
- The env parser `pipelineBots` (`cmd/bridge/merge.go:46`) is already the single
  parser, used by `serve.go:240` and `dispatch_config.go:33`.
- The merge card's "several open PRs" check (`collector.go:674-681`) already uses
  `ClosingPipelinePRs` (`merge.go:288`), which filters to trusted authors. AC 3
  is therefore met today; it needs a regression test and the foreign-PR note.
- `BuildBoard`'s `Input` (`board.go:115`) has no `Bots` field;
  `InboxInput` (`inbox.go:69`) does.

## Approaches

1. **Thread `bots` through the pure predicates (chosen).** Export
   `dispatch.TrustedAuthor`, add `dispatch.ClosingPRs(prs, issue, bots) (trusted,
   foreign []forge.PullRequest)`, make `HasOpenPR`, `Eligible`, `StateFor` and
   `CollectCandidates` take `bots`. Pure, table-testable, matches how
   `AttemptCount`/`AgentPRs` already take `bots`.
2. **Pre-filter `RepoInput.PRs`/`RepoData.PRs` at fetch time.** Fewer signature
   changes, but the foreign PRs vanish before anything can report them, and the
   WIP/merge code would silently depend on a filter applied elsewhere. Rejected.
3. **Put the bot list into a package-level var.** Violates the "no package-level
   mutable state" rule of the Go overlay. Rejected.

## Design

### dispatch package

- `TrustedAuthor(bots []string, login string) bool` — exported, replaces
  `trustedAuthor`. Empty `bots` means `DefaultPipelineBot` alone; matching is
  `strings.EqualFold`. `AttemptCount` and `AgentPRs` call it and drop their own
  fallback blocks.
- `ClosingPRs(prs []forge.PullRequest, issue int, bots []string) (trusted,
  foreign []forge.PullRequest)` — splits the PRs that close `issue`.
- `ForeignPRNumbers(prs, issue, bots) []int` — the numbers of the foreign half,
  nil when none (convenience for cards/journal).
- `HasOpenPR(prs, issue, bots)` — `len(trusted) > 0`. Doc comment rewritten.
- `Eligible(i, active, prs, bots)` — passes `bots` to `HasOpenPR`.
- `StateFor(i, comments, runs, prs, bots, now)` — passes `bots` to `HasOpenPR`.
- `CollectCandidates(repos, bots)` — passes `bots` to `Eligible`; sets the new
  `Candidate.ForeignPRs []int`.
- `JournalDecision.ForeignPRs []int \`json:"foreign_prs,omitempty"\`` — add-only,
  per the journal contract.

### cmd/bridge

- `evaluate.go` passes `in.Config.PipelineBots` to `CollectCandidates`.
- `dispatch.go:386` and the retry pass (`dispatch_retry.go:81`) pass `bots`;
  `retryCandidate` fills `ForeignPRs`.
- `journalDecisions` maps `c.ForeignPRs`.

### cockpit

- `Input` gains `Bots []string`; `rebuildLocked` passes `c.src.Bots`.
- `gate` passes `in.Bots` to `Eligible`; `card(...)` gets the foreign numbers.
  `IssueCard.ForeignPRs []int \`json:"foreignPRs,omitempty"\``.
- `classify`/`mergeCard` in `inbox.go` pass `in.Bots` to `StateFor` and set
  `InboxCard.ForeignPRs` the same way.
- `collector.go:799` passes `c.src.Bots` to `CollectCandidates`.
- `isTrusted` is deleted; `LatestVerdict` and `ClosingPipelinePRs` call
  `dispatch.TrustedAuthor` (`ClosingPipelinePRs` returns the trusted half of
  `dispatch.ClosingPRs`).

### web

- `IssueCard.svelte`, `InboxCard.svelte`, `MergeCard.svelte`: when
  `card.foreignPRs?.length`, render a badge line `foreign PR #N` (each a link
  built with `prUrl(card.repo, n)` from `lib/inbox.js`), styled as a muted
  warning. Vitest tests for presence and absence.

### docs

- `docs/dispatch.md` rule 7 and the 15c row: only trusted PRs hold; foreign
  PRs show as a badge and `foreign_prs` in the journal.
- `docs/cockpit.md`: Held reason, merge card note, `foreignPRs` on the
  `/api/pipeline` and `/api/inbox` card shapes, `BRIDGE_PIPELINE_BOTS` default.
- `CHANGELOG.md` `[Unreleased]` → `Fixed`.

## Assumptions

- **A1** [high] Merge card AC is met by existing code; work is a regression test
  plus the foreign note. Rejected: rewriting the several-PRs check.
  `collector.go:674` uses `ClosingPipelinePRs`, which filters trusted at
  `merge.go:291`.
- **A2** [med] Trusted means "author in the pipeline-bot set", nothing else — the
  operator's own hand-written PR closing an issue is now foreign, so the issue is
  dispatched on top of it (with a visible badge). Rejected: also trusting the
  repo owner / collaborators — `forge.PullRequest` (`internal/forge/client.go:235`)
  has no author-association field, and the issue defines the predicate
  explicitly. Reverses the documented intent at `docs/dispatch.md:73` and
  `eligible.go:72-74`.
- **A3** [high] Existing tests whose fixture PRs have no `Author`
  (`eligible_test.go:107`, `retry_test.go:179`) get `Author: DefaultPipelineBot`
  so they keep asserting "a pipeline PR holds". This is a deliberate spec change
  of the fixtures, not editing a test to go green; new cases cover the foreign
  side. Rejected: treating an empty author as trusted — an unknown author must
  fail open for availability, which is the point of the issue.
- **A4** [high] Reuse `pipelineBots` (`cmd/bridge/merge.go:46`) as the one env
  parser; the one predicate is `dispatch.TrustedAuthor`. Rejected: a new config
  key — the env var is already the documented source (`docs/dispatch.md:82`).
- **A5** [high] Foreign PRs are carried as PR numbers (`[]int`), not full PR
  objects. Rejected: embedding PR bodies in API/journal — they are untrusted
  text and only the number is needed for a link.
- **A6** [high] The badge goes on every board and Inbox card that has a foreign
  closing PR, not only Held ones — after this change such issues land in Ready.
  `board.go:258-270`.

## Consequences

- An issue the operator is fixing by hand will be dispatched by the next acting
  tick unless parked; the badge and journal entry are the only signal.
- The journal record and both cockpit JSON payloads grow an optional field;
  consumers that ignore unknown fields are unaffected.
- Board/Inbox payloads change when a foreign PR appears or closes, so the
  collector emits a change event for it (pre-existing diffing at
  `collector.go:1003`).
- The morning report sees `foreign_prs` only once its reader surfaces that
  field; bridge's `/api` journal passthrough (`serve.go:276`) already carries it.

## Left to the builder

- Exact badge wording/colour within the existing CSS variables.
- Test names, following `TestFunc_State_Expected`.
