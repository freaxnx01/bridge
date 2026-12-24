<script>
  let {
    area,
    staleCount = 0,
    dispatchPaused = false,
    inboxCount = 0,
    scopeHidden = 0,
    scope = null,
    onToken,
  } = $props();

  const placeholders = ['Repos', 'Issues&PRs', 'Integration', 'Infra'];

  // The patterns doing the hiding, one line each: the count alone would leave
  // the operator guessing which repos are missing and why.
  const scopeTitle = $derived(
    [
      scope?.exclude?.length ? `exclude: ${scope.exclude.join(', ')}` : '',
      scope?.include?.length ? `include: ${scope.include.join(', ')}` : '',
    ]
      .filter(Boolean)
      .join('\n'),
  );
</script>

<header class="app-header">
  <span class="brand">◆ bridge cockpit</span>
  <nav aria-label="Areas">
    <!-- Real links, not buttons: an area is addressable, so middle-click,
         long-press and "copy link" have to work on it. -->
    <a class="nav" href="#inbox" aria-current={area === 'inbox' ? 'page' : undefined} class:active={area === 'inbox'}>
      Inbox{#if inboxCount > 0}<span class="badge">{inboxCount}</span>{/if}
    </a>
    <a class="nav" href="#pipeline" aria-current={area === 'pipeline' ? 'page' : undefined} class:active={area === 'pipeline'}>Pipeline</a>
    <a class="nav" href="#milestones" aria-current={area === 'milestones' ? 'page' : undefined} class:active={area === 'milestones'}>Milestones</a>
    <a class="nav" href="#dispatcher" aria-current={area === 'dispatcher' ? 'page' : undefined} class:active={area === 'dispatcher'}>Dispatcher</a>
    <a class="nav" href="#stats" aria-current={area === 'stats' ? 'page' : undefined} class:active={area === 'stats'}>Stats</a>
    {#each placeholders as name (name)}
      <button type="button" class="nav" disabled title="Coming later">{name}</button>
    {/each}
    <a class="nav" href="#arch" aria-current={area === 'arch' ? 'page' : undefined} class:active={area === 'arch'}>Arch</a>
  </nav>
  <span class="signals">
    {#if staleCount > 0}<span class="signal warn">⚠ {staleCount} source{staleCount === 1 ? '' : 's'} stale</span>{/if}
    {#if dispatchPaused}<span class="signal">⏸ dispatch paused</span>{/if}
    {#if scopeHidden > 0}<span class="signal" title={scopeTitle}
        >{scopeHidden} repo{scopeHidden === 1 ? '' : 's'} hidden by scope</span
      >{/if}
    <button type="button" class="token" aria-label="API token" title="API token" onclick={onToken}>🔑</button>
  </span>
</header>

<style>
  .badge {
    display: inline-block;
    min-width: 1.4em;
    margin-left: 0.4em;
    padding: 0 0.35em;
    border-radius: 999px;
    background: var(--accent);
    color: var(--accent-text);
    font-size: 0.8em;
    font-weight: 700;
    text-align: center;
  }
</style>
