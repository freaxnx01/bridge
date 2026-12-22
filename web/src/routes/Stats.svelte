<script>
  import { onMount } from 'svelte';
  import { loadUsage } from '../lib/stores/usage.js';
  import { onTokenSaved } from '../lib/token.js';

  // Source order is fixed so a day's stacked bar keeps its colours when the
  // mix changes from day to day.
  const SOURCES = ['interactive', 'autopilot', 'pipeline'];

  let data = $state(null);
  let loadError = $state(null);
  let showPrevious = $state(false);

  onMount(() => {
    refresh();
    // The weekly usage needs the bearer (#518): a saved token fills the page
    // at once, since nothing else reloads it.
    return onTokenSaved(refresh);
  });

  async function refresh() {
    loadError = null;
    try {
      data = await loadUsage();
    } catch (err) {
      data = null;
      loadError = err.message || 'could not read the weekly usage';
    }
  }

  const window_ = $derived(showPrevious ? data?.previous : data?.current);
  const projection = $derived(window_?.projection ?? null);
  const warnings = $derived(data?.warnings ?? []);
  // The widest day sets the bar scale, so a quiet week still reads as a shape
  // rather than a row of slivers.
  const peakDay = $derived(Math.max(0, ...(window_?.days ?? []).map((d) => d.usd)));

  const money = new Intl.NumberFormat(undefined, {
    style: 'currency',
    currency: 'USD',
    maximumFractionDigits: 0,
  });
  const usd = (n) => money.format(n ?? 0);
  const pct = (share) => `${Math.round((share ?? 0) * 100)}%`;

  function when(iso) {
    return iso ? new Date(iso).toLocaleString() : '';
  }

  function dayLabel(date) {
    return new Date(`${date}T00:00:00`).toLocaleDateString(undefined, { weekday: 'short', day: '2-digit' });
  }

  // widthOf is the share of the widest day one source took, as a CSS width.
  function widthOf(day, source) {
    if (peakDay <= 0) return '0%';
    return `${((day.bySource?.[source] ?? 0) / peakDay) * 100}%`;
  }

  const tokens = (n) => `${Math.round((n ?? 0) / 1000)}k`;
  const shortId = (id) => (id ?? '').slice(0, 8);
</script>

{#snippet shares(title, rows)}
  <table class="shares">
    <caption>{title}</caption>
    <tbody>
      {#each rows as row (row.key)}
        <tr>
          <td>{row.key}</td>
          <td class="num">{pct(row.share)}</td>
          <td class="num muted">{usd(row.usd)}</td>
        </tr>
      {:else}
        <tr><td colspan="3" class="muted">nothing recorded</td></tr>
      {/each}
    </tbody>
  </table>
{/snippet}

<section class="stats">
  <h2>Subscription usage</h2>
  <p class="subtitle">
    Cost shown is API-equivalent — what these turns would have cost through the API, this host only. It is not your subscription's quota.
  </p>

  {#if loadError}
    <p class="error" role="alert">{loadError}</p>
    <button type="button" onclick={() => refresh()}>Retry</button>
  {:else if !data}
    <p class="muted">Scanning transcripts…</p>
  {:else}
    <div class="controls">
      <button type="button" class="period" class:active={!showPrevious} onclick={() => (showPrevious = false)}>
        Current window
      </button>
      <button type="button" class="period" class:active={showPrevious} onclick={() => (showPrevious = true)}>
        Previous window
      </button>
      <span class="range muted">{when(window_?.from)} → {when(window_?.to)}</span>
    </div>

    {#if !data.resetConfigured}
      <p class="banner">
        No reset configured — showing a rolling 7 days. Set usage.weekly_reset (e.g. "Sun 18:00 Europe/Zurich") in dispatch.json to align these windows with your subscription.
      </p>
    {/if}
    {#each warnings as warning (warning)}
      <p class="banner">{warning}</p>
    {/each}

    <p class="total">{usd(window_?.totalUsd)}<span class="muted"> in this window</span></p>

    {#if projection}
      <div class="projection" class:warn={projection.warning} role={projection.warning ? 'alert' : undefined}>
        {#if projection.reachesBudgetAt}
          <p class="headline">
            ⚠ At this pace you reach {usd(projection.budgetUsd)} on {when(projection.reachesBudgetAt)} — before the reset.
          </p>
        {/if}
        <p>
          Pace {usd(projection.paceUsdPerDay)}/day · projected {usd(projection.projectedUsd)} by the reset ·
          previous window {usd(projection.previousUsd)}
        </p>
      </div>
    {/if}

    <h3>Per day</h3>
    <ul class="days">
      {#each window_?.days ?? [] as day (day.date)}
        <li>
          <span class="daylabel">{dayLabel(day.date)}</span>
          <span class="bar">
            {#each SOURCES as source (source)}
              <span class="seg {source}" style="width: {widthOf(day, source)}"></span>
            {/each}
          </span>
          <span class="num">{usd(day.usd)}</span>
        </li>
      {:else}
        <li class="muted">nothing recorded</li>
      {/each}
    </ul>
    <p class="legend muted">
      <span class="swatch interactive"></span> interactive
      <span class="swatch autopilot"></span> autopilot
      <span class="swatch pipeline"></span> pipeline
    </p>

    <div class="grid">
      {@render shares('Source', window_?.bySource ?? [])}
      {@render shares('Model (transcripts only)', window_?.byModel ?? [])}
      {@render shares('Main / subagent', window_?.byAgent ?? [])}
      {@render shares('Token class', window_?.byTokenClass ?? [])}
    </div>

    <p class="context">
      {window_?.context?.heavyTurns ?? 0} of {window_?.context?.turns ?? 0} turns carried more than
      {tokens(window_?.context?.threshold)} of context → {usd(window_?.context?.heavyUsd)}.
    </p>

    {@render shares('Top projects', window_?.byProject ?? [])}

    <table class="sessions">
      <caption>Top sessions · pipeline runs leave no session here</caption>
      <thead>
        <tr>
          <th>Session</th><th>Project</th><th>Worktree</th><th>Source</th><th>Start</th>
          <th class="num">Cost</th><th class="num">Turns</th><th class="num">Subagent</th><th class="num">Peak ctx</th>
        </tr>
      </thead>
      <tbody>
        {#each window_?.topSessions ?? [] as session (session.id)}
          <tr>
            <td title={session.id}>{shortId(session.id)}</td>
            <td>{session.project}</td>
            <td>{session.worktree}</td>
            <td>{session.source}</td>
            <td>{when(session.start)}</td>
            <td class="num">{usd(session.usd)}</td>
            <td class="num">{session.turns}</td>
            <td class="num">{usd(session.subagentUsd)}</td>
            <td class="num">{tokens(session.peakContext)}</td>
          </tr>
        {:else}
          <tr><td colspan="9" class="muted">nothing recorded</td></tr>
        {/each}
      </tbody>
    </table>
  {/if}
</section>

<style>
  .stats {
    padding: 0 1rem 2rem;
  }
  .subtitle {
    color: var(--muted);
    margin: 0.2rem 0 0.8rem;
  }
  .muted {
    color: var(--muted);
  }
  .controls {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    margin: 0.6rem 0;
    flex-wrap: wrap;
  }
  .period.active {
    font-weight: 700;
    text-decoration: underline;
  }
  .banner {
    background: var(--warn-bg);
    color: var(--warn);
    border: 1px solid var(--warn);
    border-radius: 4px;
    padding: 0.4rem 0.6rem;
  }
  .error {
    color: var(--error);
    background: var(--error-bg);
    padding: 0.4rem 0.6rem;
    border-radius: 4px;
  }
  .total {
    font-size: 1.6rem;
    font-weight: 700;
    margin: 0.4rem 0;
  }
  .total .muted {
    font-size: 1rem;
    font-weight: 400;
  }
  .projection {
    border: 1px solid var(--border);
    border-radius: 4px;
    padding: 0.4rem 0.6rem;
    margin-bottom: 0.8rem;
  }
  .projection.warn {
    border-color: var(--warn);
    background: var(--warn-bg);
  }
  .projection p {
    margin: 0.2rem 0;
  }
  .headline {
    font-weight: 700;
  }
  .days {
    list-style: none;
    padding: 0;
    margin: 0;
  }
  .days li {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    padding: 0.1rem 0;
  }
  .daylabel {
    width: 6rem;
    color: var(--muted);
  }
  .bar {
    display: flex;
    flex: 1;
    height: 0.8rem;
  }
  .seg {
    height: 100%;
  }
  .seg.interactive,
  .swatch.interactive {
    background: var(--accent);
  }
  .seg.autopilot,
  .swatch.autopilot {
    background: var(--ok);
  }
  .seg.pipeline,
  .swatch.pipeline {
    background: var(--warn);
  }
  .swatch {
    display: inline-block;
    width: 0.8rem;
    height: 0.8rem;
    vertical-align: middle;
  }
  .grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(16rem, 1fr));
    gap: 0 1.5rem;
  }
  table {
    width: 100%;
    border-collapse: collapse;
  }
  caption {
    text-align: left;
    color: var(--muted);
    padding: 0.6rem 0 0.2rem;
  }
  th,
  td {
    text-align: left;
    padding: 0.2rem 0.5rem;
    border-bottom: 1px solid var(--border);
  }
  .num {
    text-align: right;
    font-variant-numeric: tabular-nums;
  }
</style>
