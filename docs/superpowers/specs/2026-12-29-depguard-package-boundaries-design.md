# Package boundaries enforced by depguard — design

Issue: freaxnx01/bridge#552.

## Problem

Agents implement most bridge issues. Nothing in CI checks the package boundaries they
work within, and written rules alone do not guarantee that an agent follows them.

## Goals

- A forbidden import between internal packages fails the required `golangci-lint` check.
- The message tells the author which boundary was crossed.
- A change to the rules cannot land through an AI merge.

Non-goals: refactoring packages, rules for every internal package, architecture tests in
other repos, a new workflow or required check.

## What Go already prevents

An import that closes a cycle does not compile. All of `api`, `mcp`, `nav` and `tui`
import `core`, directly or through `overview`, so "core never imports a surface" (the
issue's first proposal) cannot be violated today. A useful rule covers the imports the
compiler allows.

## Approaches

1. **Allow-lists for the inner packages, plus "surfaces don't import each other"
   (chosen).** Catches every new internal dependency of `store`, `forge`, `core` and
   `dispatch`. A legitimate new dependency needs a deliberate rule change.
2. The issue's deny-list of surfaces. Less friction, but mostly repeats the compiler.
3. A Go test that walks `go list` output. No linter config, but it is a second mechanism
   beside a linter that is already required.

## Design

| Package | May import from `internal/` |
|---|---|
| `store` | nothing |
| `forge` | `store` |
| `core` | `forge`, `store` |
| `dispatch` | `forge`, `store`, `usage` |
| `api`, `mcp`, `nav`, `tui` | anything except each other |

Each inner package may also import itself, so an external test package
(`package core_test`) keeps working. The surface rule skips test files for the same
reason.

`list-mode: lax` is required on every rule. In depguard's default mode an `allow` list
also blocks the standard library.

`.claude-auto-merge-blocklist` lists `.golangci.yml` and itself. It stops only the AI
merge; on the human-merge lane the reviewer has to notice a rule change.

## Evidence

Checked on 2026-12-29 against `f5dea6a` with golangci-lint v2.1.6, the CI version:

- current code: 0 issues with all enabled linters
- seven deliberately forbidden imports: seven findings, one each
- external test packages for `store`, `core` and `nav`: no findings
