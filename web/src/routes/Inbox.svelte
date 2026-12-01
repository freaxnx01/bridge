<script>
  import InboxCard from '../lib/components/InboxCard.svelte';
  import MergeCard from '../lib/components/MergeCard.svelte';
  import IssueDetail from '../lib/components/IssueDetail.svelte';
  import WaitLine from '../lib/components/WaitLine.svelte';
  import FilterEmpty from '../lib/components/FilterEmpty.svelte';
  import { inbox, inboxError } from '../lib/stores/inbox.js';
  import { repoFilter, matches, isFiltered } from '../lib/stores/repoFilter.js';
  import { now } from '../lib/stores/now.js';
  import { detailHash } from '../lib/route.js';

  // Which issue's detail is open comes from the route, not from here, so the
  // open panel has a URL of its own.
  let { detail = null } = $props();

  let parkedOpen = $state(false);

  const data = $derived($inbox);
  const loadError = $derived(data ? null : $inboxError);
  const cards = $derived(mine(data?.cards));
  const waiting = $derived(mine(data?.waiting));
  const parked = $derived(mine(data?.parked));
  const errors = $derived(Object.entries(data?.errors ?? {}));
  // Only a loaded payload can be empty *because of* the filter: before that
  // the page still owes the operator its loading state or the load error.
  const hiddenByFilter = $derived(
    Boolean(data) &&
      isFiltered($repoFilter) && cards.length === 0 && waiting.length === 0 && parked.length === 0,
  );

  function mine(list) {
    return (list ?? []).filter((card) => matches($repoFilter, card));
  }

  // Opening pushes a history entry, so Back closes the panel again. Closing
  // pops that entry instead of pushing a second one — otherwise Back right
  // after a close would re-open the detail rather than take the operator back
  // to where they came from. A detail reached by deep link has no entry of
  // ours behind it, so there closing sets the hash.
  let openedFromCard = false;

  function open(card) {
    openedFromCard = true;
    window.location.hash = detailHash(card.repo, card.number);
  }

  function close() {
    if (openedFromCard) {
      window.history.back();
      return;
    }
    window.location.hash = '#inbox';
  }

  function cardKey(card) {
    return `${card.repo}#${card.number}`;
  }

  // The payload keys a failed read "comments owner/name#5" or
  // "merge owner/name#5", like the board's source errors; the warning line
  // says which of the two failed.
  function issueRef(key) {
    return key.replace(/^(comments|merge) /, '');
  }

  function errorLabel(key) {
    return key.startsWith('merge ') ? 'Could not read the merge evidence' : 'Could not read comments';
  }
</script>

<div class="inbox">
  {#if loadError}
    <p class="load-error" role="alert">{loadError}</p>
  {/if}

  {#if hiddenByFilter}
    <FilterEmpty />
  {:else}
  <section class="needs">
    {#if cards.length === 0}
      <p class="empty">Nothing needs you.</p>
    {:else}
      <ul class="cards">
        {#each cards as card (cardKey(card))}
          {#if card.kind === 'merge'}
            <MergeCard {card} now={$now} onopen={open} />
          {:else}
            <InboxCard {card} now={$now} onopen={open} />
          {/if}
        {/each}
      </ul>
    {/if}

    {#if parked.length > 0}
      <button type="button" class="collapse" aria-expanded={parkedOpen} onclick={() => (parkedOpen = !parkedOpen)}>
        {parkedOpen ? '▾' : '▸'} Parked ({parked.length})
      </button>
      {#if parkedOpen}
        <ul class="cards">
          {#each parked as card (cardKey(card))}
            <InboxCard {card} now={$now} onopen={open} />
          {/each}
        </ul>
      {/if}
    {/if}
  </section>

  <section class="waiting">
    <h2>Running &amp; waiting</h2>
    {#if waiting.length === 0}
      <p class="empty">Nothing running.</p>
    {:else}
      <ul class="lines">
        {#each waiting as card (cardKey(card))}
          <WaitLine {card} now={$now} onopen={open} />
        {/each}
      </ul>
    {/if}
  </section>
  {/if}

  <!-- Outside the filter branch: a filter that hides every card must not also
       hide which comment reads failed. -->
  {#each errors as [key, message] (key)}
    <p class="warn" role="status">⚠ {errorLabel(key)}: {issueRef(key)} — {message}</p>
  {/each}

  {#if detail}
    <IssueDetail repo={detail.repo} number={detail.number} onclose={close} />
  {/if}
</div>

<style>
  .inbox {
    display: grid;
    gap: 1rem;
  }
  .cards {
    display: grid;
    gap: 0.5rem;
    margin: 0;
    padding: 0;
  }
  .lines {
    margin: 0;
    padding: 0;
  }
  h2 {
    margin: 0 0 0.5rem;
    font-size: 0.95rem;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: var(--muted);
  }
  .empty,
  .load-error {
    color: var(--muted);
  }
  .load-error {
    color: var(--error);
  }
  .collapse {
    min-height: 44px;
    margin-top: 0.75rem;
    border-color: transparent;
    background: none;
  }
  @media (min-width: 900px) {
    .inbox {
      grid-template-columns: 2fr 1fr;
      align-items: start;
    }
    .warn {
      grid-column: 1 / -1;
    }
    .cards {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
  }
</style>
