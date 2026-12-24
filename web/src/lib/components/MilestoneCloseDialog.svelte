<script>
  import { onMount } from 'svelte';

  // milestone is the source, milestones the repo's whole list. onconfirm gets
  // the target's number, or null when nothing has to move. Not ConfirmDialog:
  // that one is tied to an issue and announces a paid Claude session.
  let { milestone, milestones, onconfirm, oncancel } = $props();

  let dialog;

  const isOpen = (m) => m.state === 'open';
  const closing = $derived(isOpen(milestone));
  const title = $derived(closing ? `Close ${milestone.title}?` : `Move open issues out of ${milestone.title}?`);
  const verb = $derived(closing ? 'Close' : 'Move');
  const needsTarget = $derived(milestone.open_issues > 0);

  // Only other open milestones can take the issues; the server refuses the rest.
  const targets = $derived(milestones.filter((m) => isOpen(m) && m.number !== milestone.number));

  // The server's default is the open `backlog`, any case, so the dialog
  // preselects the same one and the confirmation always names its target.
  // The dialog mounts once per click, so reading the props once is intended.
  // svelte-ignore state_referenced_locally
  const backlog = milestones.find(
    (m) => isOpen(m) && m.number !== milestone.number && m.title.toLowerCase() === 'backlog',
  );
  // A <select> value is a string; the server takes a number.
  let choice = $state(backlog ? String(backlog.number) : '');
  const target = $derived(choice ? Number(choice) : null);

  // The dispatcher filters a repo by milestone only while it has an open
  // milestone with a due date: closing the last one widens dispatch.
  const widensDispatch = $derived(
    closing && Boolean(milestone.due_on) && !targets.some((m) => Boolean(m.due_on)),
  );

  onMount(() => dialog?.focus());

  function onkeydown(event) {
    if (event.key === 'Escape') oncancel();
  }

  function confirm() {
    onconfirm(needsTarget ? target : null);
  }
</script>

<div class="backdrop">
  <div
    class="dialog"
    role="dialog"
    aria-modal="true"
    aria-labelledby="milestone-close-title"
    tabindex="-1"
    bind:this={dialog}
    {onkeydown}
  >
    <h2 id="milestone-close-title">{title}</h2>
    {#if needsTarget}
      <p>
        <label for="milestone-close-target">Move open issues to</label>
        <select
          id="milestone-close-target"
          bind:value={choice}
        >
          <option value="" disabled>Pick a milestone</option>
          {#each targets as m (m.number)}
            <option value={String(m.number)}>{m.title}</option>
          {/each}
        </select>
      </p>
      <p>
        The forge counts {milestone.open_issues} open items, pull requests included. Issues move; pull requests stay.
      </p>
    {:else}
      <p>It has no open issues.</p>
    {/if}
    {#if widensDispatch}
      <p class="note" role="note">
        ⚠ This is the only open milestone with a due date. Once it is closed, the dispatcher no longer filters this
        repo by milestone, so any ready issue can be dispatched.
      </p>
    {/if}
    <div class="buttons">
      <button type="button" onclick={oncancel}>Cancel</button>
      <button type="button" class="primary" disabled={needsTarget && target === null} onclick={confirm}>{verb} ▶</button>
    </div>
  </div>
</div>
