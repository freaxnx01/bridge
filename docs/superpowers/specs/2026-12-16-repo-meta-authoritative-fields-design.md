# repo-meta.json: let a forge clear a field it reports — design

Issue: #321 · Size: small change (one function in `internal/remote`, plus tests)

## Intent

`mergeRefIntoMeta` (`internal/remote/remote.go:126-148`) keeps the cached
`Description` / `Topics` whenever the fetched ref's value is empty. That guards
forges whose list API never carries the field (ADO, and topics on
GitLab/Forgejo), but it also means a field a forge **genuinely cleared** —
e.g. a GitHub description deleted, a GitHub topic removed — survives in
`repo-meta.json` forever. `bridge open <keyword>` (`cmd/bridge/open.go:122-126`)
and `bridge __complete-meta` then keep matching stale text.

Success: after a refresh, an empty description / empty topic list from a forge
that *reports* that field replaces the cached value; a forge that cannot report
it still keeps the cached value.

## Goals / non-goals

- Goal: key the fallback off **which forge can report a field**, not off the
  field being empty (as the issue asks).
- Non-goal: making GitLab/Forgejo list calls return topics. `fjRepo` decodes
  `topics` (`internal/forge/forgejo.go:64`) but `ListRepos` drops it
  (`forgejo.go:415-420`); wiring it through is a separate change.
- Non-goal: changing `DefaultBranch` / `RemoteURL` fallback behaviour.
- Anti-goal: blanking an ADO clone's description or a GitLab/Forgejo clone's
  topics on refresh (the regression #301 fixed —
  `TestBuildRepoMeta_RefWithoutTopicsKeepsCachedOnes` must stay green).

## Approaches

1. **Per-forge capability lookup in `internal/remote` (chosen).** Two small
   predicates `reportsDescription(forge)` / `reportsTopics(forge)` (a `switch`
   on the forge name) consulted by `mergeRefIntoMeta`. Consumer-side, no
   interface change, no global state.
2. Capability flags on `forge.RepoRef` (e.g. `HasTopics bool`) set by each
   client. Most precise (a client could signal per-call), but changes the
   shared `RepoRef` type and its JSON cache shape for one consumer — more
   surface than the bug warrants.
3. A method on `forge.Client` reporting capabilities. `Refresh` never holds a
   client per ref (refs are merged across targets before pairing), so this
   would need plumbing through `fetchTargetRepos`; rejected for the same reason.

## Design

Capability table, derived from what each forge's `ListRepos` actually fills
(the path `Refresh` uses, `internal/remote/remote.go:307-350`):

| Forge | Description | Topics | Evidence |
|---|---|---|---|
| github | reports | reports | `internal/forge/github.go:437-448` |
| gitlab | reports | — | `internal/forge/gitlab.go:66-71` |
| forgejo | reports | — | `internal/forge/forgejo.go:415-420` |
| ado | — | — | `internal/forge/ado.go:75-82` |
| unknown name | — | — | safe default: keep cache |

`mergeRefIntoMeta`: for `Description`, use the ref's value verbatim when the
ref's forge reports descriptions, otherwise fall back to `prev` when empty (as
today). Same for `Topics`. Forge-name matching is case-insensitive, matching
`refIdentity`. `DefaultBranch` / `RemoteURL` keep their existing empty-fallback.
An authoritative empty topic list is stored as empty (`omitempty` drops it from
the JSON, `internal/core/repo_meta.go:17`).

The doc comment on `mergeRefIntoMeta` is updated to describe the capability
rule.

## Left to the builder

Exact helper names and whether they share one `switch`; test names follow
`TestFunc_State_Expected`.
