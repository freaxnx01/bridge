# core: new-repo conventions (naming + default license) — Design

Issue: #198

Status: **blocked on a human decision** (default license, see A3). Written by a
headless `/enrich --quick` run; no implementation plan exists yet.

## Intent

The issue is a note to self:

> - Conventions for repo names
>   - flowhub
>   - game-gorillazz
> - Pick default license (GitHub only?)

`bridge create <name>` (`cmd/bridge/create.go:40-56`), nav's Ctrl+N
(`cmd/bridge/nav.go:57`) and the WebUI/API (`cmd/bridge/serve.go:163`) all go
through `createAndClone` (`cmd/bridge/create.go:110`). Today it only checks a
permissive regex, `^[A-Za-z0-9][A-Za-z0-9._-]*$` (`cmd/bridge/create.go:19`),
and creates the repo with no license: GitHub gets `auto_init: true` and nothing
else (`internal/forge/github.go:129`).

The goal is that a repo created through bridge follows one naming convention
and starts with the user's default license, so new repos stop drifting.

## What the existing repos show (probe, 2026-12-17)

`gh repo list freaxnx01` — 91 repos (80 public, 11 private):

- **Naming:** recent repos are lower-case kebab-case with an optional category
  prefix: `game-*` (≈45 repos, e.g. `game-gorillazz`), `tool-wclip`,
  `agent-workflow`, `agent-skills`, `flowhub`, `bridge`. Older repos are
  PascalCase (`MusicGrabber`, `StringKing`, `CommonLibrary`, `LINQPad-Queries`,
  `FlowHub-CAS-AISE`).
- **License:** **none of the 91 repos has a detected license.** There is no
  existing default to follow.

## Goals

- One written naming convention for new repos.
- `createAndClone` enforces it for every entry point (CLI, nav, WebUI/API),
  with an error message that states the rule.
- New repos get a default license on the forge(s) the user decides (A3, A4).

## Non-goals

- Renaming or relicensing any existing repo.
- Category prefixes as a closed list (only the shape is enforced).

## Approaches considered

1. **Document only** (README section). Cheap, enforces nothing — drift continues.
2. **Enforce in `validRepoName` + license on create** (recommended). One
   choke point already exists (`createAndClone`), so every entry point inherits
   the rule.
3. **Separate `bridge lint-repos` audit.** Useful later for existing repos;
   out of scope here.

## Assumptions

- **A1** [med] Naming rule = lower-case kebab-case:
  `^[a-z0-9]+(-[a-z0-9]+)*$` (no `.`, `_`, upper case), with an optional
  category prefix such as `game-` / `tool-` that is a convention, not a
  checked list. Rejected: keeping today's permissive regex
  (`cmd/bridge/create.go:19`). Evidence: every repo created since the `game-*`
  series follows it; the two examples in the issue (`flowhub`,
  `game-gorillazz`) fit it. Disagreement risk: legacy-style names (`.NET`
  projects in PascalCase) would now be refused.
- **A2** [low] Enforce by rejecting a non-conforming name (hard error), not by
  warning or auto-lowercasing. Rejected: auto-normalising (`MyRepo` →
  `my-repo`), which silently creates a repo under a name the user didn't type.
  The repo gives no signal on how strict the user wants this.
- **A3** ⛔ **Blocked — which default license.** No repo has one
  (probe above), so nothing in the repo indicates the user's choice
  (MIT / Apache-2.0 / GPL-3.0 / none). Choosing a license for public code is a
  public, legally binding grant that cannot be withdrawn from copies already
  distributed — a one-way door. A human must pick it.
- **A4** [low] Scope of the license: the issue asks "GitHub only?". Proposal:
  apply to **public GitHub** repos only (GitHub's create API takes
  `license_template`; private repos and the homelab Forgejo don't need one).
  Rejected: all forges/visibilities. No repo signal either way.

## Consequences

- Every create entry point (CLI, nav Ctrl+N, WebUI/API, MCP) starts refusing
  names it accepted before; existing tests that create `Foo.Bar`-style names
  would need updating to valid names.
- With a license template, GitHub's initial commit contains `LICENSE` as well
  as the README, so the first clone is no longer README-only.

## Draft acceptance criteria (pending A3)

- `bridge create My_Repo` fails with an error naming the rule; `bridge create
  game-foo` succeeds. Same rule from nav Ctrl+N and the API.
- The convention is documented in `README.md` next to `bridge create`.
- A public GitHub repo created via bridge contains the chosen `LICENSE` file
  (API request carries `license_template`); private/Forgejo repos are
  unchanged (per A4).

## What a human must decide before planning

1. A3 — the default license (SPDX id), or "no license".
2. A4 — public GitHub only, or also private / Forgejo.
3. A2 — reject vs warn on a non-conforming name.
