<script>
  import { createEventDispatcher } from 'svelte';
  import { t } from '../i18n/index.js';

  export let isOpen = false;
  export let title = '';
  export let issues = [];
  export let page = 0;
  export let more = false;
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
      <button class="close-btn" on:click={close}>{$t('common.close')}</button>
    </div>
    <div class="modal-scroll">
      {#if loading}
        <div class="loading">{$t('common.loading')}</div>
      {:else if issues.length === 0}
        <div class="empty">{$t('common.noResults')}</div>
      {:else}
        <table class="issues-table">
          <thead>
            <tr>
              <th>{$t('issueList.headers.id')}</th>
              <th>{$t('issueList.headers.language')}</th>
              <th>{$t('issueList.headers.repo')}</th>
              <th>{$t('issueList.headers.title')}</th>
              <th>{$t('issueList.headers.created')}</th>
              <th>{$t('issueList.headers.link')}</th>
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
                <td><a href={issue.url} target="_blank" rel="noopener">{$t('common.open')}</a></td>
              </tr>
            {/each}
          </tbody>
        </table>
        {#if page || more}
          <div class="pagination">
            <button class="close-btn" disabled={!page} on:click={() => dispatch('page', page - 1)}>{$t('common.back')}</button>
            {page + 1}
            <button class="close-btn" disabled={!more} on:click={() => dispatch('page', page + 1)}>{$t('common.continue')}</button>
          </div>
        {/if}
      {/if}
    </div>
  </div>
{/if}

<style>
  .pagination { display: flex; justify-content: space-between; align-items: center; padding: 1rem; }
  .pagination button:disabled { opacity: 0.45; }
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
