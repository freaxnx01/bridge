<script>
  import './app.css';
  import { onMount } from 'svelte';
  import Header from './lib/components/Header.svelte';
  import RepoFilterBar from './lib/components/RepoFilterBar.svelte';
  import TokenDialog from './lib/components/TokenDialog.svelte';
  import Inbox from './routes/Inbox.svelte';
  import Pipeline from './routes/Pipeline.svelte';
  import Milestones from './routes/Milestones.svelte';
  import Dispatcher from './routes/Dispatcher.svelte';
  import Stats from './routes/Stats.svelte';
  import { pipeline } from './lib/stores/pipeline.js';
  import { inbox, loadInbox, startInboxPolling } from './lib/stores/inbox.js';
  import { repos, loadRepos } from './lib/stores/repos.js';
  import { repoFilter, initRepoFilter, repoKey, matches } from './lib/stores/repoFilter.js';
  import { now } from './lib/stores/now.js';
  import { requestToken } from './lib/stores/tokenPrompt.js';
  import { staleSourceCount } from './lib/freshness.js';
  import { parseHash } from './lib/route.js';
  import architectureSvg from './lib/architecture.svg?raw';

  // The URL hash is the single source of which area shows, so a link, a
  // bookmark and Back/Forward all work. An unknown hash is the Inbox, and the
  // query string — where the repo filter lives — is never rewritten.
  let route = $state(parseHash(window.location.hash));

  const area = $derived(route.view);

  const staleCount = $derived(staleSourceCount($pipeline, $now));
  const inboxCount = $derived(($inbox?.cards ?? []).filter((card) => matches($repoFilter, card)).length);

  // Every item the current tab can show, so the dropdown can put a count next
  // to each repo.
  const areaItems = $derived.by(() => {
    if (area === 'inbox') return [...($inbox?.cards ?? []), ...($inbox?.waiting ?? []), ...($inbox?.parked ?? [])];
    if (area === 'pipeline') {
      const board = $pipeline;
      return [...(board?.running ?? []), ...(board?.ready ?? []), ...(board?.held ?? []), ...(board?.needsEnrichment ?? [])];
    }
    return [];
  });
  const counts = $derived.by(() => {
    const perRepo = {};
    for (const item of areaItems) {
      if (!item.repo) continue;
      const key = repoKey(item);
      perRepo[key] = (perRepo[key] ?? 0) + 1;
    }
    return perRepo;
  });

  // The inbox loads for every area, so the header badge stays live off the
  // Inbox page too.
  onMount(() => {
    loadInbox();
    loadRepos();
    const stopFilter = initRepoFilter();
    const stopPolling = startInboxPolling();
    return () => {
      stopFilter();
      stopPolling();
    };
  });
</script>

<svelte:window onhashchange={() => (route = parseHash(window.location.hash))} />

<Header
  {area}
  {staleCount}
  dispatchPaused={$pipeline?.dispatchPaused ?? false}
  scopeHidden={$pipeline?.scopeHidden ?? 0}
  scope={$pipeline?.scope ?? null}
  {inboxCount}
  onToken={() => requestToken()}
/>

<!-- Architecture is a static diagram, Dispatcher is the dispatcher's own
     record and Stats is host-wide: none of them has anything to filter. -->
{#if area !== 'arch' && area !== 'dispatcher' && area !== 'stats'}
  <RepoFilterBar repos={$repos} filter={$repoFilter} {counts} />
{/if}

<main>
  {#if area === 'inbox'}
    <Inbox detail={route.detail} />
  {:else if area === 'pipeline'}
    <Pipeline />
  {:else if area === 'milestones'}
    <Milestones />
  {:else if area === 'dispatcher'}
    <Dispatcher />
  {:else if area === 'stats'}
    <Stats />
  {:else}
    <section class="arch">
      <h2>Architecture</h2>
      <p>How ai-instructions, bridge, and agent-pipeline fit together:</p>
      {@html architectureSvg}
    </section>
  {/if}
</main>

<TokenDialog />
