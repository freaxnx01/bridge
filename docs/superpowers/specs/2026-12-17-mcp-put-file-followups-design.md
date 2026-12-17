# MCP `put_file` follow-ups (#229) — design

Size: small change. Four deferred findings from #228's final review.

## Intent

Close the minor gaps #228's review left: stale/incomplete docs, a missing
audit trail for security-relevant denials, and a test that makes an
incidental strictness read as intentional. None is security-load-bearing;
the point is that docs match the code and every refused confirmed write
leaves a trace.

## Goals

1. `--read-only` docs describe the omitted tools as a category, not an
   enumeration that goes stale with each new write tool.
2. All three places that describe `PathAllowlist` syntax document the third
   form, `dir/**/<glob>`, which the shipped default `docs/**/*.md` uses:
   - `internal/mcp/pathallow.go:7-15` (type doc comment)
   - `cmd/bridge/mcp.go:62` (`--put-file-allowlist` help text)
   - `docs/mcp-cheatsheet.md:40` and `:95`
3. A confirmed call refused by a policy gate writes an audit entry with
   `outcome:"refused"`:
   - `put_file` allowlist / `.github` denial (`internal/mcp/tools_write.go:487`)
   - `update_repo` archive refused without `--allow-destructive`
     (`internal/mcp/tools_write.go:184`)
4. `pathallow_test.go` gains an explicit `"docs/"` (trailing slash) case
   expected `false`, named so the strictness reads as intentional.

## Non-goals

- No change to `audit.Entry`'s schema (no new field, no new outcome value —
  `"refused"` already exists, `internal/audit/audit.go:20`).
- No auditing of drafts (`confirm:false`) — the documented contract is
  "every confirmed write" (`docs/mcp-cheatsheet.md:50`), pinned by
  `TestHandleUpdateRepo_DraftDoesNotLogAudit`.
- No auditing of plain input-validation errors (missing path/message,
  "at least one field required") — those are malformed calls, not policy
  refusals.
- No renaming of the misleadingly named existing test case
  `docs-dir-itself-not-matched-without-trailing-content`
  (`pathallow_test.go:14`) — out of scope.
- No behaviour change to `PathAllowlist.Allows`.

## Approaches (audit gap)

- **A — log `refused` in the denial branch, only when `in.Confirm`** (chosen).
  Keeps the allowlist check before the draft gate (drafts still reject bad
  paths) and keeps the "confirmed calls only" audit contract.
- B — log every denial, drafts included. Rejected: breaks the documented
  contract and the existing draft-no-audit test's intent.
- C — move the allowlist check after the confirm gate. Rejected: a draft for
  a forbidden path would then look valid.

## Design

- `handlePutFile`: in the `!allowlist.Allows(in.Path)` branch, when
  `in.Confirm`, call `d.auditLog(audit.Entry{… Tool:"put_file", Confirm:true,
  Outcome:"refused"})` before returning the existing error. Error text
  unchanged.
- `handleUpdateRepo`: in the `--allow-destructive` refusal branch (already
  after the confirm gate), log `Tool:"update_repo", Confirm:true,
  Outcome:"refused"` before returning.
- Docs: cheatsheet line 50 says confirmed writes are logged "success, error,
  or refused (a policy gate such as the path allowlist or
  `--allow-destructive` turned it down)".
- `--read-only` row (cheatsheet :91): "Omits every write tool (each row above
  marked *Not registered when `--read-only`*). They're never registered, not
  just gated." The flag help (`cmd/bridge/mcp.go:58`) already says "disable
  write tools (none of them is registered)" — no change.
- Allowlist syntax, three forms, described the way `matchesAllowlistPattern`
  implements them:
  - `dir/**` — `dir` itself or any path under it, any depth
  - `dir/**/<glob>` — any path under `dir/`, at any depth, whose **file name**
    matches `<glob>` (e.g. `docs/**/*.md`)
  - `*.ext` (any pattern without `/`) — a root-level file matching the glob
  - anything else with a `/` — exact path

## Left to the builder

Exact doc wording within the above; test names following
`TestFunc_State_Expected`.
