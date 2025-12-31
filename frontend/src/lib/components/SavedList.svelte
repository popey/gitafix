<script>
  import { onMount } from 'svelte';
  import { savedIssues, savedLoading, savedError, fetchSavedIssues, removeSavedIssue } from '../stores/saved.js';
  import { t } from '../i18n/index.js';

  export let onShowDetails = () => {};

  let sortBy = 'date'; // 'date' | 'language' | 'status' | 'repo'

  onMount(() => {
    fetchSavedIssues();
  });

  function formatDate(dateStr) {
    return new Date(dateStr).toLocaleDateString('en-US', {
      month: 'short',
      day: 'numeric',
      year: 'numeric'
    });
  }

  function formatNumber(count) {
    if (!count || count === 0) return '0';
    if (count >= 1000000) return `${(count / 1000000).toFixed(1)}M`;
    if (count >= 1000) return `${(count / 1000).toFixed(1)}k`;
    return String(count);
  }

  function getLanguageColor(lang) {
    const colors = {
      'Python': '#3776ab',
      'JavaScript': '#f7df1e',
      'TypeScript': '#3178c6',
      'Go': '#00add8',
      'Rust': '#dea584',
      'Java': '#b07219',
      'Ruby': '#cc342d',
      'PHP': '#4f5d95',
      'C++': '#f34b7d',
      'C': '#555555',
      'C#': '#178600',
      'Swift': '#fa7343',
      'Kotlin': '#a97bff',
      'Scala': '#c22d40',
      'Dart': '#00b4ab',
      'Vue': '#42b883',
      'Shell': '#89e051',
      'HTML': '#e34c26',
      'CSS': '#563d7c'
    };
    return colors[lang] || '#6b7280';
  }

  // Extract org and repo from "org/repo" format
  function parseRepo(repoName) {
    const parts = (repoName || '').split('/');
    return {
      org: parts[0] || '',
      repo: parts[1] || repoName
    };
  }

  // Group issues based on sort mode
  function groupIssues(issues, mode, translate) {
    if (mode === 'date') {
      return [{ key: null, label: null, items: issues }];
    }

    const unknownLabel = translate('savedList.unknown');
    const groups = {};
    for (const saved of issues) {
      let key;
      if (mode === 'language') {
        key = saved.issue.language || unknownLabel;
      } else if (mode === 'status') {
        key = saved.issue.state === 'closed' ? 'closed' : 'open';
      } else if (mode === 'repo') {
        key = saved.issue.repo || unknownLabel;
      }

      if (!groups[key]) {
        groups[key] = [];
      }
      groups[key].push(saved);
    }

    // Sort groups
    let sortedKeys = Object.keys(groups);
    if (mode === 'status') {
      // Open first, then closed
      sortedKeys = ['open', 'closed'].filter(k => groups[k]);
    } else {
      sortedKeys.sort((a, b) => {
        // Unknown at the end
        if (a === unknownLabel) return 1;
        if (b === unknownLabel) return -1;
        return a.localeCompare(b);
      });
    }

    return sortedKeys.map(key => ({
      key,
      label: mode === 'status' ? (key === 'open' ? translate('savedList.openIssues') : translate('savedList.closedIssues')) : key,
      items: groups[key]
    }));
  }

  $: groupedIssues = groupIssues($savedIssues, sortBy, $t);

  function handleItemClick(saved) {
    onShowDetails(saved.issue);
  }
</script>

<div class="saved-list">
  <div class="header">
    <h2>{$t('savedList.title')}</h2>
    {#if $savedIssues.length > 0}
      <div class="sort-control">
        <label for="sort-select">{$t('savedList.groupBy')}</label>
        <select id="sort-select" bind:value={sortBy}>
          <option value="date">{$t('savedList.groupDate')}</option>
          <option value="language">{$t('savedList.groupLanguage')}</option>
          <option value="status">{$t('savedList.groupStatus')}</option>
          <option value="repo">{$t('savedList.groupRepo')}</option>
        </select>
      </div>
    {/if}
  </div>

  {#if $savedLoading}
    <div class="loading">{$t('savedList.loading')}</div>
  {:else if $savedError}
    <div class="error">
      <p>{$t('savedList.failedToLoad')}</p>
      <button on:click={() => fetchSavedIssues()}>{$t('common.retry')}</button>
    </div>
  {:else if $savedIssues.length === 0}
    <div class="empty">
      <p>{$t('savedList.empty')}</p>
      <p class="hint">{$t('savedList.emptyHint')}</p>
    </div>
  {:else}
    <div class="list">
      {#each groupedIssues as group}
        {#if group.label}
          <div class="group-header">
            <span class="group-label">{group.label}</span>
            <span class="group-count">{group.items.length}</span>
          </div>
        {/if}
        {#each group.items as saved (saved.id)}
          {@const repoParts = parseRepo(saved.issue.repo)}
          <div class="saved-item" class:closed={saved.issue.state === 'closed'}>
            <button class="item-content" on:click={() => handleItemClick(saved)}>
              <!-- Header: repo + stats -->
              <div class="item-header">
                <div class="repo-info">
                  <span class="org-name">{repoParts.org}</span>
                  <span class="repo-separator">/</span>
                  <span class="repo-name">{repoParts.repo}</span>
                </div>
                <div class="stats-inline">
                  <span class="stat"><i class="fa-solid fa-star"></i> {formatNumber(saved.issue.repo_stars)}</span>
                  <span class="stat"><i class="fa-solid fa-code-fork"></i> {formatNumber(saved.issue.repo_forks)}</span>
                  <span class="stat"><i class="fa-solid fa-users"></i> {formatNumber(saved.issue.repo_contributors)}</span>
                </div>
              </div>

              <!-- Title -->
              <h3 class="item-title">{saved.issue.title}</h3>

              <!-- Footer: tags + language -->
              <div class="item-footer">
                <div class="footer-left">
                  {#if saved.issue.tags && saved.issue.tags.length > 0}
                    {#each saved.issue.tags.slice(0, 2) as tag}
                      <span class="tag">{tag}</span>
                    {/each}
                  {/if}
                  {#if saved.issue.state === 'closed'}
                    <span class="status-badge closed">{$t('savedList.closed')}</span>
                  {/if}
                </div>
                <div class="footer-right">
                  {#if saved.issue.language}
                    <span class="language-badge" style="border-color: {getLanguageColor(saved.issue.language)}">
                      <span class="language-pip" style="background-color: {getLanguageColor(saved.issue.language)}"></span>
                      {saved.issue.language}
                    </span>
                  {/if}
                </div>
              </div>

              <!-- Saved date -->
              <div class="item-meta">
                <span>{$t('savedList.savedOn', { date: formatDate(saved.saved_at) })}</span>
              </div>
            </button>
            <button class="remove-btn" on:click|stopPropagation={() => removeSavedIssue(saved.issue.id)} title={$t('common.remove')}>
              <i class="fa-solid fa-xmark"></i>
            </button>
          </div>
        {/each}
      {/each}
    </div>
  {/if}
</div>

<style>
  .saved-list {
    height: 100%;
    padding: 20px;
    overflow-y: auto;
  }

  .header {
    display: flex;
    justify-content: space-between;
    align-items: center;
    margin-bottom: 20px;
    flex-wrap: wrap;
    gap: 12px;
  }

  h2 {
    font-size: 28px;
    color: var(--text-primary);
    margin: 0;
  }

  .sort-control {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .sort-control label {
    font-size: 14px;
    color: var(--text-tertiary);
  }

  .sort-control select {
    padding: 6px 10px;
    background: var(--bg-secondary);
    border: 1px solid var(--border-color);
    border-radius: 6px;
    color: var(--text-primary);
    font-size: 14px;
    cursor: pointer;
  }

  .sort-control select:focus {
    outline: none;
    border-color: var(--text-secondary);
  }

  .loading, .error, .empty {
    text-align: center;
    color: var(--text-secondary);
    padding: 40px 20px;
  }

  .error button {
    margin-top: 16px;
    padding: 10px 20px;
    background: var(--text-primary);
    color: var(--bg-primary);
    border: none;
    border-radius: 8px;
    cursor: pointer;
  }

  .hint {
    font-size: 15px;
    margin-top: 8px;
  }

  .list {
    display: flex;
    flex-direction: column;
    gap: 12px;
  }

  .group-header {
    display: flex;
    align-items: center;
    gap: 8px;
    margin-top: 8px;
    margin-bottom: 4px;
    padding: 0 4px;
  }

  .group-header:first-child {
    margin-top: 0;
  }

  .group-label {
    font-size: 15px;
    font-weight: 600;
    color: var(--text-secondary);
    text-transform: capitalize;
  }

  .group-count {
    font-size: 13px;
    color: var(--text-tertiary);
    background: var(--bg-tertiary);
    padding: 2px 8px;
    border-radius: 10px;
  }

  .saved-item {
    display: flex;
    align-items: stretch;
    background: var(--bg-card);
    border-radius: 12px;
    overflow: hidden;
    transition: transform 0.2s;
  }

  .saved-item:hover {
    transform: translateX(4px);
  }

  .saved-item.closed {
    opacity: 0.7;
  }

  .item-content {
    flex: 1;
    padding: 16px;
    cursor: pointer;
    background: none;
    border: none;
    text-align: left;
    color: inherit;
    font: inherit;
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .item-header {
    display: flex;
    justify-content: space-between;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
  }

  .repo-info {
    display: flex;
    align-items: baseline;
    gap: 2px;
  }

  .org-name {
    color: var(--text-secondary);
    font-size: 14px;
    font-weight: 500;
  }

  .repo-separator {
    color: var(--text-muted);
    font-size: 14px;
  }

  .repo-name {
    color: var(--text-primary);
    font-size: 14px;
    font-weight: 600;
  }

  .stats-inline {
    display: flex;
    gap: 10px;
  }

  .stat {
    display: flex;
    align-items: center;
    gap: 4px;
    color: var(--text-tertiary);
    font-size: 12px;
  }

  .stat i {
    font-size: 11px;
  }

  .item-title {
    font-size: 18px;
    font-weight: 500;
    color: var(--text-primary);
    margin: 0;
    display: -webkit-box;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .item-footer {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 8px;
  }

  .footer-left {
    display: flex;
    gap: 6px;
    flex-wrap: wrap;
    align-items: center;
  }

  .footer-right {
    flex-shrink: 0;
  }

  .tag {
    padding: 3px 8px;
    background: var(--bg-tertiary);
    color: var(--text-secondary);
    border-radius: 4px;
    font-size: 12px;
    font-weight: 500;
  }

  .status-badge {
    padding: 2px 8px;
    border-radius: 10px;
    font-size: 12px;
    font-weight: 500;
  }

  .status-badge.closed {
    background: rgba(239, 68, 68, 0.2);
    color: var(--color-skip-light);
  }

  .language-badge {
    display: flex;
    align-items: center;
    gap: 5px;
    padding: 3px 8px;
    background: var(--bg-tertiary);
    border: 1px solid;
    border-radius: 5px;
    font-size: 12px;
    font-weight: 500;
    color: var(--text-primary);
  }

  .language-pip {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    flex-shrink: 0;
  }

  .item-meta {
    font-size: 12px;
    color: var(--text-tertiary);
  }

  .remove-btn {
    padding: 16px;
    background: none;
    border: none;
    color: var(--text-tertiary);
    font-size: 18px;
    cursor: pointer;
    transition: color 0.2s;
    display: flex;
    align-items: center;
  }

  .remove-btn:hover {
    color: var(--color-skip);
  }
</style>
