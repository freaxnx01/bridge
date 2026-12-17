# Lane gate accepts a trailing YAML comment — design

Issue: [#429](https://github.com/freaxnx01/bridge/issues/429)

## Problem

`internal/dispatchrun/gate.go:26` decides whether a repo's `agent.yml` opts into
the ai-merge lane with

```go
var aiMergeRE = regexp.MustCompile(`(?m)^[^\S\n]*ai-review-ai-merge:[^\S\n]*true[^\S\n]*$`)
```

A line such as `ai-review-ai-merge: true  # flipped 2026-12-06` is valid YAML and
GitHub Actions reads it as `true`, so the pipeline merges on its own. Bridge does
not match it and downgrades the repo `auto→hitl` ("agent.yml lacks
ai-review-ai-merge: true"). Seen on game-rhyflitzer (freaxnx01/game-rhyflitzer#1429,
worked around in #1442).

## Design

Extend the regex with an optional YAML comment after `true`:

```go
var aiMergeRE = regexp.MustCompile(`(?m)^[^\S\n]*ai-review-ai-merge:[^\S\n]*true(?:[^\S\n]+#[^\n]*)?[^\S\n]*$`)
```

- `[^\S\n]+#` — YAML only starts a comment at a `#` preceded by whitespace, so
  `true#x` stays a non-match (it is the string `true#x`, not a boolean).
- The anchor `^[^\S\n]*ai-review-ai-merge` is unchanged, so a commented-out line
  (`# ai-review-ai-merge: true`) is still rejected.
- No YAML dependency is added; the doc comment above `aiMergeRE` keeps its
  rationale and gains one sentence on trailing comments.

## Tests

`TestAgentYAMLOptsIntoAIMerge` in `internal/dispatchrun/gate_test.go` gains rows:

| Case | Input line | Want |
|---|---|---|
| trailing comment | `ai-review-ai-merge: true  # note` | true |
| trailing comment, single space | `ai-review-ai-merge: true # note` | true |
| comment with no space before `#` | `ai-review-ai-merge: true#note` | false |
| disabled with comment | `ai-review-ai-merge: false  # note` | false |

The existing "mentioned in a comment" row (`# ai-review-ai-merge: true`) stays and
keeps passing.

## Out of scope

- The same strict match in agent-workflow `scripts/lib/autopilot-eligible.sh:74`
  is a different repo; it needs its own issue there.
- Quoted values (`"true"`), CRLF line endings, flow-style mappings.
