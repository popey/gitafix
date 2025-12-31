<script>
  import { createEventDispatcher } from 'svelte';

  export let isOpen = false;
  export let title = 'Issues';
  export let issues = [];
  export let loading = false;

  const dispatch = createEventDispatcher();

  function close() {
    dispatch('close');
  }

  function formatDate(dateStr) {
    return new Date(dateStr).toLocaleDateString();
  }

  function truncate(str, len = 50) {
    if (!str) return '';
    return str.length > len ? str.slice(0, len) + '...' : str;
  }

  function handleKeydown(event) {
    if (event.key === 'Escape' && isOpen) {
      close();
    }
  }
</script>

<svelte:window on:keydown={handleKeydown} />

{#if isOpen}
  <div class="modal-container">
    <div class="modal-header">
      <h3>{title} ({issues.length})</h3>
      <button class="close-btn" on:click={close}>Close</button>
    </div>
    <div class="modal-scroll">
      {#if loading}
        <div class="loading">Loading...</div>
      {:else if issues.length === 0}
        <div class="empty">No issues found</div>
      {:else}
        <table class="issues-table">
          <thead>
            <tr>
              <th>ID</th>
              <th>Language</th>
              <th>Repo</th>
              <th>Title</th>
              <th>Created</th>
              <th>Link</th>
            </tr>
          </thead>
          <tbody>
            {#each issues as issue}
              <tr>
                <td>{issue.id}</td>
                <td>{issue.language || '-'}</td>
                <td>{issue.repo}</td>
                <td>{truncate(issue.title, 40)}</td>
                <td>{formatDate(issue.created_at)}</td>
                <td><a href={issue.url} target="_blank" rel="noopener">Open</a></td>
              </tr>
            {/each}
          </tbody>
        </table>
      {/if}
    </div>
  </div>
{/if}

<style>
  .modal-container {
    position: fixed;
    inset: 0;
    z-index: 100;
    background: var(--bg-primary);
    display: flex;
    flex-direction: column;
  }

  .modal-header {
    display: flex;
    justify-content: space-between;
    align-items: center;
    padding: 12px 16px;
    border-bottom: 1px solid var(--border-color);
    flex-shrink: 0;
  }

  .modal-header h3 {
    margin: 0;
    color: var(--text-primary);
    font-size: 18px;
  }

  .close-btn {
    padding: 6px 12px;
    background: var(--text-primary);
    border: none;
    border-radius: 6px;
    color: var(--bg-primary);
    cursor: pointer;
    font-size: 15px;
  }

  .modal-scroll {
    flex: 1;
    overflow: auto;
    padding: 8px;
  }

  .loading, .empty {
    text-align: center;
    color: var(--text-secondary);
    padding: 40px 20px;
  }

  .issues-table {
    width: 100%;
    border-collapse: collapse;
    font-size: 13px;
    font-family: ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, monospace;
  }

  .issues-table th,
  .issues-table td {
    padding: 8px;
    text-align: left;
    border-bottom: 1px solid var(--border-color);
    color: var(--text-primary);
  }

  .issues-table th {
    background: var(--bg-tertiary);
    color: var(--text-secondary);
    font-weight: 500;
    position: sticky;
    top: 0;
  }

  .issues-table a {
    color: var(--color-link);
  }
</style>
