# Nav status notice clears on the next keypress — design

Issue: [#288](https://github.com/freaxnx01/bridge/issues/288). Status: approved 2026-12-01 (headless).

## Intent

Since #286 a nav outcome (`Model.status`) replaces the footer hint line. The notice is
only reset by `execDoneMsg` and `enterDash`, so one transient failure costs the key
hints for the rest of the screen: `esc` back to the picker and moving the row
selection do not clear it. The notice should be seen once, then give the hints back.

## Goals

- Any keypress clears the notice and restores the hint line, including `esc` and
  selection moves, on every screen (picker, dashboard, overview, agents, modals,
  legend overlay).
- The frame height stays fixed (#256/#258): the notice already replaces the hint
  text, and clearing only swaps the text back.

## Non-goals

- Severity (#287): errors persisting until acknowledged, progress notices behaving
  differently. #287 may refine this rule later; nothing here implements it.
- Time-based expiry.
- Clearing on non-key messages (async results, resize, spinner ticks).

## Design

One place: the `tea.KeyMsg` case of `Model.Update` (`internal/nav/update.go:227`).
Right after the debug-key log, before any screen routing, set `m.status` to the
settled `"ready"` value. `statusNotice` (`internal/nav/view.go:883`) already treats
`"ready"` as "nothing to report" and renders the hints.

Because the clear runs *before* the key handler, a notice that the keypress itself
produces survives: overview `enter` (`overview.go:62`), `launchIssue`
(`update.go:834`, "creating worktree for #N…"), `openRepoRow` ("cloning …"),
`launchRow` and picker-attach errors. The next key then clears it.

The key is not swallowed: the keypress that dismisses a notice also performs its
normal action (`esc` goes back, `j` moves the selection).

## Assumptions

- **A1** [confirmed] Clear on the next keypress. Question: "When should a footer
  status notice in the nav TUI clear?" Answer: "Next keypress": any key clears it and
  restores the hints, including esc and selection moves. Simple and predictable; the
  user has seen it once they act. Severity (#287) can refine this later; do not
  implement #287 here.
- **A2** [high] The clear is one assignment at the top of the `tea.KeyMsg` case, not a
  per-handler reset. Rejected: clearing in `updatePicker`, `updateDash*`,
  `updateOverviewKeys`, `updateAgentsKeys`, `updateModal`. `update.go:227-259` shows
  all key routing passes through that case, and several handlers return early.
- **A3** [high] The cleared value is the existing `"ready"` string. Rejected: `""`.
  `statusNotice` only suppresses `"ready"` (`view.go:884`), and `execDoneMsg` /
  `enterDash` already use it (`update.go:156`, `update.go:915`).
- **A4** [high] Only `tea.KeyMsg` clears. Async messages (`remoteErrMsg`, `agentsErrMsg`,
  `overviewErrMsg`, `execDoneMsg`) and `tea.WindowSizeMsg` do not, so a failure that
  lands after a keypress is shown until the next key (`update.go:151-156`, `209`, `223`).
- **A5** [med] The dismissing keypress still performs its action; it is not swallowed.
  Rejected: swallow-first-key, which makes a key look dead, the exact symptom #286
  fixed, and contradicts "esc and selection moves" clearing the notice.
- **A6** [med] The clear also applies while a modal, the filter input or the legend
  overlay is active. Rejected: exempting them. "Any key" is the confirmed rule and
  the modals have their own error field (`m.modal.err`), so no notice is lost there.
- **A7** [high] No change to `statusNotice` / `hintLine` / frame budgeting. The
  invariant holds because clearing only swaps the footer text (`view.go:856-862`).

## Consequences

- A key pressed while a progress notice is shown ("cloning …", "creating worktree for
  #N…") clears it, so a user who navigates during a slow clone loses that text. The
  clone/worktree result message still arrives and acts normally. #287 is where
  progress vs error would be told apart.
- A failure that arrives between a keypress and the next one is visible only until
  that next key. A user who is not looking can miss it; accepted by the confirmed rule.
- Overview `enter` shows the target URL/path until the next key, whereas before it
  stayed until the screen changed.

## Testing

TDD, driving `Model.Update` directly (no TUI launch), in a new
`internal/nav/status_clear_test.go`: keypress clears on picker, dashboard, overview;
`esc` and selection move clear; a key that sets its own notice keeps it; non-key
messages leave it; frame height is identical before and after the clear.
