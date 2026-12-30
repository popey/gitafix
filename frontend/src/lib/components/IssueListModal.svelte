<script>
  import { openDialog } from '../dialog.js';
  import { projectInfo } from '../project.js';
  import ProjectName from './ProjectName.svelte';
  import IssueLink from './IssueLink.svelte';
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

  function handleKeydown(event) {
    if (event.key === 'Escape' && isOpen) {
      close();
    }
  }
</script>

<svelte:window on:keydown={handleKeydown} />

{#if isOpen}
  <dialog use:openDialog={close} class="modal-container" aria-label="{title}">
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
              {@const project = projectInfo(issue)}
              <tr>
                <td>{issue.id}</td>
                <td>{issue.language || '-'}</td>
                <td><ProjectName {project} /></td>
                <td>{issue.title}</td>
                <td>{formatDate(issue.created_at)}</td>
                <td><IssueLink {project} title={issue.title} /></td>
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
  </dialog>
{/if}

<style>
  .pagination { display: flex; justify-content: space-between; align-items: center; padding: 1rem; }
  .pagination button:disabled { opacity: 0.45; }
  .modal-container:global([open]) {
    width: 100%;
    height: 100%;
    max-width: none;
    max-height: none;
    margin: 0;
    padding: 0;
    color: inherit;
    border: 0;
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
    overflow-wrap: anywhere;
    table-layout: fixed;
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

  .issues-table :global(.issue-link) {
    color: var(--color-link);
  }

  @media (min-width: 700px) {
    th:first-child { width: 10%; }
    th:nth-child(3), th:nth-child(4) { width: 25%; }
  }

  @media (max-width: 699px) {
    thead {
      position: absolute;
      clip-path: inset(50%);
      width: 1px;
      height: 1px;
      overflow: hidden;
    }

    .issues-table tbody tr {
      display: grid;
      grid-template-columns: repeat(3, minmax(0, 1fr));
      border-bottom: 1px solid var(--border-color);
      padding: 8px 0;
    }

    .issues-table td {
      min-width: 0;
      border: 0;
      padding: 4px 8px;
    }

    td:nth-child(3), td:nth-child(4), td:last-child {
      grid-column: 1 / -1;
    }

    td:nth-child(5) {
      grid-area: 1 / 3;
    }
  }
</style>
