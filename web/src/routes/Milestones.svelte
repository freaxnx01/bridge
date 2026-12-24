<script>
  import MilestoneCloseDialog from '../lib/components/MilestoneCloseDialog.svelte';
  import { authedGet, authedPost, ensureToken } from '../lib/auth.js';
  import { repos } from '../lib/stores/repos.js';
  import { repoFilter, matches, repoKey } from '../lib/stores/repoFilter.js';

  // Only these forges have a milestone client on the server.
  const FORGES = ['github', 'forgejo'];

  // The repo list entries are {forge, owner, name}; matches() reads `repo`.
  const options = $derived(
    $repos
      .filter((r) => FORGES.includes(r.forge))
      .map((r) => ({ forge: r.forge, repo: `${r.owner}/${r.name}` }))
      .map((r) => ({ ...r, key: repoKey(r), label: `${r.forge} · ${r.repo}` }))
      .filter((r) => matches($repoFilter, r)),
  );

  let selected = $state(''); // repoKey of the picked repo, '' = none
  let milestones = $state(null); // null = nothing loaded for the picked repo
  let loadError = $state('');
  let tokenMissing = $state(false);
  let result = $state(null); // { ok, text } of the last close
  let closing = $state(null); // the milestone whose dialog is open
  let working = $state(false);
  // Bumped on every pick: an answer for an earlier pick is dropped.
  let request = 0;

  const current = $derived(options.find((o) => o.key === selected) ?? null);

  // A filter change can take the picked repo out of the options.
  $effect(() => {
    if (selected && !current) reset();
  });

  function reset() {
    request++;
    selected = '';
    milestones = null;
    closing = null;
    result = null;
    loadError = '';
  }

  async function pick(event) {
    const key = event.currentTarget.value;
    reset();
    tokenMissing = false;
    selected = key;
    const ref = options.find((o) => o.key === key);
    if (!ref) return;
    const ok = await load(ref);
    // A failed first load drops the pick, so picking the same repo retries.
    if (!ok && selected === key) selected = '';
  }

  // load reads the repo's milestones and reports whether it got them. A late
  // answer for an earlier pick counts as done and changes nothing.
  async function load(ref) {
    const id = ++request;
    const token = await ensureToken();
    if (id !== request) return true;
    if (!token) {
      tokenMissing = true;
      return false;
    }
    try {
      const res = await authedGet(`/api/milestones?forge=${ref.forge}&repo=${encodeURIComponent(ref.repo)}`, token);
      if (id !== request) return true;
      milestones = res?.milestones ?? [];
      loadError = '';
      return true;
    } catch (err) {
      if (id !== request) return true;
      milestones = null;
      loadError = err.message || 'could not read the milestones';
      return false;
    }
  }

  async function close(target) {
    const source = closing;
    const ref = current;
    closing = null;
    if (!source || !ref) return;
    working = true;
    try {
      const token = await ensureToken();
      if (!token) return;
      const body = { forge: ref.forge, repo: ref.repo, milestone: source.number };
      if (target !== null) body.target = target;
      const reload = await post(body, token, source);
      if (reload && selected === ref.key) await load(ref);
    } finally {
      working = false;
    }
  }

  // post runs the close and sets the result line. It answers whether the list
  // should be read again: not after a refused token or origin, where a reload
  // would only fail the same way.
  async function post(body, token, source) {
    try {
      const res = await authedPost('/api/milestones/close', body, token);
      result = { ok: true, text: successText(res, source) };
      return true;
    } catch (err) {
      result = { ok: false, text: failureText(err) };
      return err.status !== 401 && err.status !== 403;
    }
  }

  function successText(res, source) {
    const moved = res?.moved?.length ?? 0;
    const done = `${source.title} is closed`;
    if (moved === 0) return done;
    return `Moved ${moved} issue${moved === 1 ? '' : 's'} to ${res.target} · ${done}`;
  }

  function failureText(err) {
    if (err.status === 401) return 'Token rejected';
    if (err.status === 403) return 'Blocked: wrong origin';
    return err.message || 'request failed';
  }

  // The first ten characters of the ISO date: the browser's time zone must not
  // move a due date to the day before.
  const dueDate = (m) => (m.due_on ? m.due_on.slice(0, 10) : '–');
</script>

<section class="milestones">
  <h2 class="visually-hidden">Milestones</h2>
  <p class="repo-pick">
    <label for="milestones-repo">Repo</label>
    <select id="milestones-repo" value={selected} disabled={working} onchange={pick}>
      <option value="">Pick a repo</option>
      {#each options as o (o.key)}
        <option value={o.key}>{o.label}</option>
      {/each}
    </select>
  </p>

  {#if tokenMissing}
    <p>An API token is needed to read milestones.</p>
  {:else if loadError && !milestones}
    <p class="result error" role="alert">✗ {loadError}</p>
  {:else if !selected}
    <p>Pick a repo to see its milestones.</p>
  {:else if milestones === null}
    <p>Loading…</p>
  {:else if milestones.length === 0}
    <p>No open milestones.</p>
  {:else}
    <div class="table-scroll">
      <table>
        <thead>
          <tr><th>Milestone</th><th>Due</th><th class="num">Open</th><th class="num">Closed</th><th></th></tr>
        </thead>
        <tbody>
          {#each milestones as m (m.number)}
            <tr>
              <td>
                <span>{m.title}</span>
                {#if m.state !== 'open'}<div class="muted">closed</div>{/if}
              </td>
              <td>{dueDate(m)}</td>
              <td class="num">{m.open_issues}</td>
              <td class="num">{m.closed_issues}</td>
              <td>
                <button type="button" class="action" disabled={working} onclick={() => (closing = m)}>
                  {m.state === 'open' ? 'Close…' : 'Move open issues…'}
                </button>
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}

  {#if working}
    <p class="result">working…</p>
  {:else if result?.ok}
    <p class="result ok">✓ {result.text}</p>
  {:else if result}
    <p class="result error" role="alert">✗ {result.text}</p>
  {/if}
</section>

{#if closing}
  <MilestoneCloseDialog milestone={closing} milestones={milestones ?? []} onconfirm={close} oncancel={() => (closing = null)} />
{/if}

<style>
  .repo-pick label {
    margin-right: 0.5rem;
  }
  .table-scroll {
    overflow-x: auto;
  }
  table {
    border-collapse: collapse;
    min-width: 32rem;
  }
  th,
  td {
    padding: 0.3rem 0.75rem 0.3rem 0;
    text-align: left;
    vertical-align: top;
  }
  .num {
    text-align: right;
  }
  .muted {
    font-size: 0.85em;
    opacity: 0.7;
  }
</style>
