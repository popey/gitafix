<script>
  import { createEventDispatcher } from 'svelte';
  import { marked } from 'marked';
  import DOMPurify from 'dompurify';
  import { t } from '../i18n/index.js';
  import { favorites, blocks } from '../stores/favorites.js';
  import { userId } from '../stores/user.js';
  import { flagIssue } from '../api/client.js';

  export let issue;
  export let isOpen = false;
  export let mode = 'swipe'; // 'swipe' | 'saved'

  const dispatch = createEventDispatcher();

  // Menu state
  let showMenu = false;

  // Flag modal state
  let showFlagModal = false;
  let flagReasons = {
    wrong_language: false,
    wrong_framework: false,
    not_beginner: false,
    stale: false,
    not_open_source: false
  };
  let flagSubmitting = false;
  let flagSuccess = false;
  let flagError = false;

  // Configure marked for safe, minimal output
  marked.setOptions({
    breaks: true,
    gfm: true
  });

  function renderMarkdown(text, noDescText) {
    if (!text) return `<p>${noDescText || 'No description available'}</p>`;
    const html = marked.parse(text);
    return DOMPurify.sanitize(html);
  }

  $: descriptionHtml = issue ? renderMarkdown(issue.description, $t('detail.noDescription')) : '';

  function close() {
    dispatch('close');
  }

  function handleKeydown(event) {
    if (!isOpen) return;

    switch (event.key) {
      case 'Escape':
        event.preventDefault();
        close();
        break;
      case 'ArrowLeft':
      case 'a':
      case 'A':
        event.preventDefault();
        if (mode === 'swipe') {
          dispatch('swipeNext', { direction: 'left' });
        } else {
          close();
        }
        break;
      case 'ArrowRight':
      case 'd':
      case 'D':
        event.preventDefault();
        if (mode === 'swipe') {
          dispatch('swipeNext', { direction: 'right' });
        } else {
          dispatch('remove', issue);
          close();
        }
        break;
    }
  }

  function handleBackdropClick(event) {
    if (event.target === event.currentTarget) {
      close();
    }
  }

  function handleSwipe(direction) {
    if (mode === 'swipe') {
      dispatch('swipeNext', { direction });
    } else {
      close();
    }
  }

  function handleRemove() {
    dispatch('remove', issue);
    close();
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

  // Map language names to Devicon class names
  function getDeviconClass(lang) {
    const mapping = {
      'Python': 'devicon-python-plain',
      'JavaScript': 'devicon-javascript-plain',
      'TypeScript': 'devicon-typescript-plain',
      'Go': 'devicon-go-plain',
      'Rust': 'devicon-rust-plain',
      'Java': 'devicon-java-plain',
      'Ruby': 'devicon-ruby-plain',
      'PHP': 'devicon-php-plain',
      'C++': 'devicon-cplusplus-plain',
      'C': 'devicon-c-plain',
      'C#': 'devicon-csharp-plain',
      'Swift': 'devicon-swift-plain',
      'Kotlin': 'devicon-kotlin-plain',
      'Scala': 'devicon-scala-plain',
      'Dart': 'devicon-dart-plain',
      'Vue': 'devicon-vuejs-plain',
      'Shell': 'devicon-bash-plain',
      'HTML': 'devicon-html5-plain',
      'CSS': 'devicon-css3-plain'
    };
    return mapping[lang] || null;
  }

  function formatNumber(count) {
    if (!count || count === 0) return '0';
    if (count >= 1000000) return `${(count / 1000000).toFixed(1)}M`;
    if (count >= 1000) return `${(count / 1000).toFixed(1)}k`;
    return String(count);
  }

  function formatAge(dateStr, translate) {
    if (!dateStr) return '';
    const date = new Date(dateStr);
    const now = new Date();
    const diffMs = now - date;
    const diffDays = Math.floor(diffMs / (1000 * 60 * 60 * 24));

    if (diffDays === 0) return translate('time.today');
    if (diffDays === 1) return translate('time.dayAgo');
    if (diffDays < 7) return translate('time.daysAgo', { n: diffDays });
    if (diffDays < 14) return translate('time.weekAgo');
    if (diffDays < 30) return translate('time.weeksAgo', { n: Math.floor(diffDays / 7) });
    if (diffDays < 60) return translate('time.monthAgo');
    if (diffDays < 365) return translate('time.monthsAgo', { n: Math.floor(diffDays / 30) });
    if (diffDays < 730) return translate('time.yearAgo');
    return translate('time.yearsAgo', { n: Math.floor(diffDays / 365) });
  }

  // Extract org and repo from "org/repo" format
  function parseRepo(repoName) {
    const parts = (repoName || '').split('/');
    return {
      org: parts[0] || '',
      repo: parts[1] || repoName
    };
  }

  $: repoParts = issue ? parseRepo(issue.repo) : { org: '', repo: '' };
  $: issueAge = issue ? formatAge(issue.created_at, $t) : '';
  $: languageIcon = issue ? getDeviconClass(issue.language) : null;

  // Check if repo/org is favorited or blocked
  $: isRepoFavorited = issue && favorites.isFavorite($favorites, 'repo', issue.repo);
  $: isOrgFavorited = issue && repoParts.org && favorites.isFavorite($favorites, 'org', repoParts.org);

  async function toggleRepoFavorite() {
    if (!issue) return;
    if (isRepoFavorited) {
      await favorites.remove('repo', issue.repo);
    } else {
      await favorites.add('repo', issue.repo);
    }
  }

  async function toggleOrgFavorite() {
    if (!issue || !repoParts.org) return;
    if (isOrgFavorited) {
      await favorites.remove('org', repoParts.org);
    } else {
      await favorites.add('org', repoParts.org);
    }
  }

  async function blockRepo() {
    if (!issue) return;
    await blocks.add('repo', issue.repo);
    showMenu = false;
    // Close modal and skip to next issue
    if (mode === 'swipe') {
      dispatch('swipeNext', { direction: 'left' });
    } else {
      close();
    }
  }

  async function blockOrg() {
    if (!issue || !repoParts.org) return;
    await blocks.add('org', repoParts.org);
    showMenu = false;
    // Close modal and skip to next issue
    if (mode === 'swipe') {
      dispatch('swipeNext', { direction: 'left' });
    } else {
      close();
    }
  }

  function toggleMenu() {
    showMenu = !showMenu;
  }

  function closeMenu() {
    showMenu = false;
  }

  function openFlagModal() {
    showMenu = false;
    // Reset state
    flagReasons = {
      wrong_language: false,
      wrong_framework: false,
      not_beginner: false,
      stale: false,
      not_open_source: false
    };
    flagSubmitting = false;
    flagSuccess = false;
    flagError = false;
    showFlagModal = true;
  }

  function closeFlagModal() {
    showFlagModal = false;
  }

  $: selectedReasons = Object.entries(flagReasons)
    .filter(([_, selected]) => selected)
    .map(([reason, _]) => reason);

  async function submitFlag() {
    if (selectedReasons.length === 0 || !issue) return;

    flagSubmitting = true;
    flagError = false;

    try {
      await flagIssue($userId, issue.id, selectedReasons);
      flagSuccess = true;
      // Auto-close after success (give user time to see confirmation)
      setTimeout(() => {
        closeFlagModal();
      }, 2500);
    } catch (e) {
      console.error('Failed to flag issue:', e);
      flagError = true;
    } finally {
      flagSubmitting = false;
    }
  }

  $: if (isOpen) {
    document.body.style.overflow = 'hidden';
  } else {
    document.body.style.overflow = '';
  }
</script>

<svelte:window on:keydown={handleKeydown} />

{#if isOpen && issue}
  <!-- svelte-ignore a11y_click_events_have_key_events a11y_interactive_supports_focus -->
  <div class="modal-backdrop" on:click={handleBackdropClick} role="dialog" aria-modal="true">
    <div class="modal">
      <!-- Language watermark -->
      {#if languageIcon}
        <div class="language-watermark">
          <i class={languageIcon}></i>
        </div>
      {/if}

      <!-- Fixed header -->
      <div class="modal-header">
        <div class="header-left">
          <div class="header-top">
            <div class="repo-info">
              <span class="org-name">{repoParts.org}</span>
              <span class="repo-separator">/</span>
              <span class="repo-name">{repoParts.repo}</span>
            </div>
            <div class="stats-inline">
              <span class="stat"><i class="fa-solid fa-star"></i> {formatNumber(issue.repo_stars)}</span>
              <span class="stat"><i class="fa-solid fa-code-fork"></i> {formatNumber(issue.repo_forks)}</span>
              <span class="stat"><i class="fa-solid fa-users"></i> {formatNumber(issue.repo_contributors)}</span>
            </div>
          </div>
          {#if issue.repo_description}
            <p class="repo-description">{issue.repo_description}</p>
          {/if}
        </div>
        <div class="header-actions">
          <!-- Favorite repo button -->
          <button
            class="header-action-btn"
            class:active={isRepoFavorited}
            on:click={toggleRepoFavorite}
            title={isRepoFavorited ? $t('favorites.unfavoriteRepo') : $t('favorites.favoriteRepo')}
          >
            <i class={isRepoFavorited ? 'fa-solid fa-heart' : 'fa-regular fa-heart'}></i>
          </button>
          <!-- More actions menu -->
          <div class="menu-container">
            <button class="header-action-btn" on:click={toggleMenu} title={$t('common.moreActions')}>
              <i class="fa-solid fa-ellipsis-vertical"></i>
            </button>
            {#if showMenu}
              <!-- svelte-ignore a11y_click_events_have_key_events a11y_interactive_supports_focus -->
              <div class="menu-backdrop" on:click={closeMenu} role="button"></div>
              <div class="menu-dropdown">
                <button class="menu-item" on:click={toggleOrgFavorite}>
                  <i class={isOrgFavorited ? 'fa-solid fa-heart' : 'fa-regular fa-heart'}></i>
                  {isOrgFavorited ? $t('favorites.unfavoriteOrg') : $t('favorites.favoriteOrg')}
                </button>
                <div class="menu-divider"></div>
                <button class="menu-item danger" on:click={blockRepo}>
                  <i class="fa-solid fa-ban"></i>
                  {$t('blocks.blockRepo')}
                </button>
                <button class="menu-item danger" on:click={blockOrg}>
                  <i class="fa-solid fa-ban"></i>
                  {$t('blocks.blockOrg')}
                </button>
                <div class="menu-divider"></div>
                <button class="menu-item" on:click={openFlagModal}>
                  <i class="fa-solid fa-flag"></i>
                  {$t('flag.button')}
                </button>
              </div>
            {/if}
          </div>
          <button class="close-btn" on:click={close} aria-label="Close">✕</button>
        </div>
      </div>

      <!-- Scrollable content -->
      <div class="modal-scroll">
        <h2 class="title">{issue.title}</h2>

        <!-- Issue meta -->
        <div class="issue-meta">
          {#if issueAge}
            <span class="age">{issueAge}</span>
          {/if}
          {#if issue.comment_count > 0}
            <span class="comments"><i class="fa-solid fa-comment"></i> {issue.comment_count}</span>
          {/if}
        </div>

        <div class="description">
          {@html descriptionHtml}
        </div>
      </div>

      <!-- Fixed footer -->
      <div class="modal-footer">
        <div class="footer-left">
          {#if issue.tags && issue.tags.length > 0}
            <div class="tags">
              {#each issue.tags as tag}
                <span class="tag">{tag}</span>
              {/each}
            </div>
          {/if}
        </div>
        <div class="footer-right">
          {#if issue.language}
            <span class="language-badge" style="border-color: {getLanguageColor(issue.language)}">
              <span class="language-pip" style="background-color: {getLanguageColor(issue.language)}"></span>
              {issue.language}
            </span>
          {/if}
        </div>
      </div>

      <!-- Action buttons -->
      <div class="modal-actions">
        <button class="action-btn skip" on:click={() => handleSwipe('left')}>
          {mode === 'saved' ? $t('common.close') : $t('common.skip')}
        </button>
        <a href={issue.url} target="_blank" rel="noopener noreferrer" class="action-btn github">
          <i class="fa-brands fa-github"></i> {$t('detail.viewOnGitHub')}
        </a>
        {#if mode === 'saved'}
          <button class="action-btn remove" on:click={handleRemove}>
            {$t('common.remove')}
          </button>
        {:else}
          <button class="action-btn save" on:click={() => handleSwipe('right')}>
            {$t('common.save')}
          </button>
        {/if}
      </div>

      <!-- Flag Modal -->
      {#if showFlagModal}
        <!-- svelte-ignore a11y_click_events_have_key_events a11y_interactive_supports_focus -->
        <div class="flag-modal-backdrop" on:click={closeFlagModal} role="dialog">
          <!-- svelte-ignore a11y_click_events_have_key_events a11y_interactive_supports_focus -->
          <div class="flag-modal" on:click|stopPropagation role="dialog">
            <h3 class="flag-title">{$t('flag.title')}</h3>
            <p class="flag-description">{$t('flag.description')}</p>

            {#if flagSuccess}
              <div class="flag-success">
                <i class="fa-solid fa-check-circle"></i>
                {$t('flag.success')}
              </div>
            {:else}
              <div class="flag-reasons">
                <label class="flag-reason">
                  <input type="checkbox" bind:checked={flagReasons.wrong_language} />
                  <span>{$t('flag.reasons.wrong_language')}</span>
                </label>
                <label class="flag-reason">
                  <input type="checkbox" bind:checked={flagReasons.wrong_framework} />
                  <span>{$t('flag.reasons.wrong_framework')}</span>
                </label>
                <label class="flag-reason">
                  <input type="checkbox" bind:checked={flagReasons.not_beginner} />
                  <span>{$t('flag.reasons.not_beginner')}</span>
                </label>
                <label class="flag-reason">
                  <input type="checkbox" bind:checked={flagReasons.stale} />
                  <span>{$t('flag.reasons.stale')}</span>
                </label>
                <label class="flag-reason">
                  <input type="checkbox" bind:checked={flagReasons.not_open_source} />
                  <span>{$t('flag.reasons.not_open_source')}</span>
                </label>
              </div>

              {#if flagError}
                <div class="flag-error">{$t('flag.error')}</div>
              {/if}

              <div class="flag-actions">
                <button class="flag-btn cancel" on:click={closeFlagModal}>
                  {$t('flag.cancel')}
                </button>
                <button
                  class="flag-btn submit"
                  on:click={submitFlag}
                  disabled={selectedReasons.length === 0 || flagSubmitting}
                >
                  {flagSubmitting ? '...' : $t('flag.submit')}
                </button>
              </div>
            {/if}
          </div>
        </div>
      {/if}
    </div>
  </div>
{/if}

<style>
  .modal-backdrop {
    position: fixed;
    inset: 0;
    background: var(--bg-primary);
    z-index: 100;
    display: flex;
    flex-direction: column;
  }

  .modal {
    width: 100%;
    height: 100%;
    display: flex;
    flex-direction: column;
    background: var(--bg-card);
    position: relative;
    overflow: hidden;
  }

  /* Language watermark */
  .language-watermark {
    position: absolute;
    bottom: 180px;
    right: 20px;
    font-size: 220px;
    opacity: 0.04;
    color: var(--text-primary);
    pointer-events: none;
    z-index: 0;
    line-height: 1;
  }

  .modal-header {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    padding: 16px;
    padding-top: max(16px, env(safe-area-inset-top));
    border-bottom: 1px solid var(--border-color);
    flex-shrink: 0;
    position: relative;
    z-index: 50;
  }

  .header-left {
    display: flex;
    flex-direction: column;
    gap: 6px;
    flex: 1;
    min-width: 0;
  }

  .header-top {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .repo-info {
    display: flex;
    align-items: baseline;
    gap: 2px;
  }

  .repo-description {
    color: var(--text-tertiary);
    font-size: 14px;
    line-height: 1.4;
    margin: 0;
  }

  .org-name {
    color: var(--text-secondary);
    font-size: 16px;
    font-weight: 500;
  }

  .repo-separator {
    color: var(--text-muted);
    font-size: 16px;
  }

  .repo-name {
    color: var(--text-primary);
    font-size: 16px;
    font-weight: 600;
  }

  .stats-inline {
    display: flex;
    gap: 14px;
  }

  .stat {
    display: flex;
    align-items: center;
    gap: 5px;
    color: var(--text-tertiary);
    font-size: 14px;
  }

  .stat i {
    font-size: 13px;
  }

  .header-actions {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-shrink: 0;
  }

  .header-action-btn {
    background: var(--bg-tertiary);
    border: none;
    color: var(--text-secondary);
    width: 36px;
    height: 36px;
    border-radius: 50%;
    cursor: pointer;
    font-size: 18px;
    display: flex;
    align-items: center;
    justify-content: center;
    transition: background 0.15s, color 0.15s;
  }

  .header-action-btn:hover {
    background: var(--bg-elevated);
    color: var(--text-primary);
  }

  .header-action-btn.active {
    color: #ef4444;
  }

  .header-action-btn.active:hover {
    color: #f87171;
  }

  .menu-container {
    position: relative;
    z-index: 100;
  }

  .menu-backdrop {
    position: fixed;
    inset: 0;
    z-index: 200;
  }

  .menu-dropdown {
    position: absolute;
    top: 100%;
    right: 0;
    margin-top: 8px;
    background: var(--bg-card);
    border: 1px solid var(--border-color);
    border-radius: 10px;
    box-shadow: 0 8px 24px var(--shadow-color);
    min-width: 200px;
    z-index: 201;
    padding: 4px 0;
  }

  .menu-item {
    display: flex;
    align-items: center;
    gap: 10px;
    width: 100%;
    padding: 12px 16px;
    background: transparent;
    border: none;
    color: var(--text-primary);
    font-size: 15px;
    text-align: left;
    cursor: pointer;
  }

  .menu-item:hover {
    background: var(--bg-tertiary);
  }

  .menu-item i {
    width: 18px;
    text-align: center;
    color: var(--text-secondary);
    flex-shrink: 0;
  }

  .menu-item.danger {
    color: var(--color-skip-light);
  }

  .menu-item.danger i {
    color: var(--color-skip-light);
  }

  .menu-item.danger:hover {
    background: rgba(239, 68, 68, 0.1);
  }

  .menu-divider {
    height: 1px;
    background: var(--border-color);
    margin: 4px 0;
  }

  .close-btn {
    background: var(--bg-tertiary);
    border: none;
    color: var(--text-secondary);
    width: 36px;
    height: 36px;
    border-radius: 50%;
    cursor: pointer;
    font-size: 20px;
    display: flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
  }

  .close-btn:hover {
    background: var(--bg-elevated);
    color: var(--text-primary);
  }

  .modal-scroll {
    flex: 1;
    overflow-y: auto;
    -webkit-overflow-scrolling: touch;
    padding: 20px;
    padding-left: max(20px, env(safe-area-inset-left));
    padding-right: max(20px, env(safe-area-inset-right));
  }

  .title {
    font-size: 24px;
    font-weight: 600;
    color: var(--text-primary);
    margin-bottom: 12px;
    line-height: 1.3;
  }

  .issue-meta {
    display: flex;
    align-items: center;
    gap: 14px;
    margin-bottom: 20px;
    color: var(--text-tertiary);
    font-size: 14px;
  }

  .comments {
    display: flex;
    align-items: center;
    gap: 5px;
  }

  .comments i {
    font-size: 13px;
  }

  .description {
    font-family: ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, monospace;
    font-size: 15px;
    line-height: 1.6;
    color: var(--text-secondary);
  }

  /* Markdown element styles */
  .description :global(h1),
  .description :global(h2),
  .description :global(h3),
  .description :global(h4),
  .description :global(h5),
  .description :global(h6) {
    font-family: inherit;
    font-size: 15px;
    font-weight: 700;
    color: var(--text-primary);
    margin: 0 0 12px 0;
  }

  .description :global(p) {
    margin: 0 0 16px 0;
  }

  .description :global(p:last-child) {
    margin-bottom: 0;
  }

  .description :global(ul),
  .description :global(ol) {
    margin: 0 0 16px 0;
    padding-left: 24px;
  }

  .description :global(li) {
    margin-bottom: 8px;
  }

  .description :global(code) {
    background: var(--bg-tertiary);
    padding: 2px 6px;
    border-radius: 4px;
    font-size: 14px;
  }

  .description :global(pre) {
    background: var(--bg-tertiary);
    padding: 16px;
    border-radius: 8px;
    overflow-x: auto;
    margin: 0 0 16px 0;
  }

  .description :global(pre code) {
    background: none;
    padding: 0;
  }

  .description :global(a) {
    color: var(--color-link);
  }

  .description :global(strong) {
    color: var(--text-primary);
    font-weight: 600;
  }

  .description :global(blockquote) {
    border-left: 3px solid var(--border-color);
    margin: 0 0 16px 0;
    padding-left: 16px;
    color: var(--text-tertiary);
  }

  .description :global(hr) {
    border: none;
    border-top: 1px solid var(--border-color);
    margin: 24px 0;
  }

  .description :global(img) {
    max-width: 100%;
    border-radius: 8px;
  }

  .modal-footer {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 12px;
    padding: 12px 16px;
    border-top: 1px solid var(--border-color);
    flex-shrink: 0;
    background: var(--bg-secondary);
    position: relative;
    z-index: 1;
  }

  .footer-left {
    flex: 1;
    min-width: 0;
  }

  .footer-right {
    flex-shrink: 0;
  }

  .tags {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
  }

  .tag {
    padding: 4px 10px;
    background: var(--bg-tertiary);
    color: var(--text-secondary);
    border-radius: 5px;
    font-size: 13px;
    font-weight: 500;
  }

  .language-badge {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 4px 10px;
    background: var(--bg-tertiary);
    border: 1px solid;
    border-radius: 6px;
    font-size: 13px;
    font-weight: 500;
    color: var(--text-primary);
  }

  .language-pip {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    flex-shrink: 0;
  }

  .modal-actions {
    display: flex;
    gap: 12px;
    padding: 16px;
    padding-bottom: max(16px, env(safe-area-inset-bottom));
    flex-shrink: 0;
    background: var(--bg-tertiary);
    position: relative;
    z-index: 1;
  }

  .action-btn {
    flex: 1;
    padding: 14px 16px;
    border: none;
    border-radius: 10px;
    font-size: 16px;
    font-weight: 600;
    cursor: pointer;
    text-decoration: none;
    text-align: center;
    transition: transform 0.15s, opacity 0.15s;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 8px;
  }

  .action-btn:hover {
    transform: translateY(-1px);
  }

  .action-btn:active {
    transform: translateY(0);
  }

  .action-btn.skip {
    background: var(--bg-elevated);
    color: var(--color-skip-light);
  }

  .action-btn.github {
    background: var(--bg-elevated);
    color: var(--text-primary);
  }

  .action-btn.save {
    background: var(--color-save);
    color: white;
  }

  .action-btn.remove {
    background: var(--color-skip);
    color: white;
  }

  /* Flag Modal */
  .flag-modal-backdrop {
    position: absolute;
    inset: 0;
    background: rgba(0, 0, 0, 0.6);
    display: flex;
    align-items: center;
    justify-content: center;
    z-index: 300;
    padding: 20px;
  }

  .flag-modal {
    background: var(--bg-card);
    border-radius: 12px;
    padding: 24px;
    max-width: 400px;
    width: 100%;
    box-shadow: 0 8px 32px var(--shadow-color);
  }

  .flag-title {
    font-size: 20px;
    font-weight: 600;
    color: var(--text-primary);
    margin: 0 0 8px 0;
  }

  .flag-description {
    font-size: 14px;
    color: var(--text-secondary);
    margin: 0 0 20px 0;
    line-height: 1.5;
  }

  .flag-reasons {
    display: flex;
    flex-direction: column;
    gap: 12px;
    margin-bottom: 20px;
  }

  .flag-reason {
    display: flex;
    align-items: center;
    gap: 12px;
    cursor: pointer;
    padding: 10px 12px;
    background: var(--bg-tertiary);
    border-radius: 8px;
    transition: background 0.15s;
  }

  .flag-reason:hover {
    background: var(--bg-elevated);
  }

  .flag-reason input[type="checkbox"] {
    width: 18px;
    height: 18px;
    cursor: pointer;
    accent-color: var(--color-save);
  }

  .flag-reason:focus-within {
    background: var(--bg-tertiary);
  }

  .flag-reason:has(input:checked) {
    background: var(--bg-elevated);
    border: 1px solid var(--border-color);
  }

  .flag-reason:not(:has(input:checked)) {
    border: 1px solid transparent;
  }

  .flag-reason span {
    font-size: 15px;
    color: var(--text-primary);
  }

  .flag-success {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 10px;
    padding: 20px;
    color: var(--color-save);
    font-size: 16px;
    font-weight: 500;
  }

  .flag-success i {
    font-size: 24px;
  }

  .flag-error {
    color: var(--color-skip-light);
    font-size: 14px;
    margin-bottom: 16px;
    text-align: center;
  }

  .flag-actions {
    display: flex;
    gap: 12px;
  }

  .flag-btn {
    flex: 1;
    padding: 12px 16px;
    border: none;
    border-radius: 8px;
    font-size: 15px;
    font-weight: 600;
    cursor: pointer;
    transition: opacity 0.15s;
  }

  .flag-btn:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  .flag-btn.cancel {
    background: var(--bg-tertiary);
    color: var(--text-secondary);
  }

  .flag-btn.cancel:hover:not(:disabled) {
    background: var(--bg-elevated);
  }

  .flag-btn.submit {
    background: var(--color-skip);
    color: white;
  }

  .flag-btn.submit:hover:not(:disabled) {
    opacity: 0.9;
  }

  @media (min-width: 640px) {
    .modal-backdrop {
      background: rgba(0, 0, 0, 0.85);
      padding: 20px;
      align-items: center;
      justify-content: center;
    }

    .modal {
      max-width: 700px;
      max-height: 90vh;
      border-radius: 16px;
      height: auto;
    }

    .language-watermark {
      font-size: 300px;
      bottom: 200px;
      right: 30px;
    }

    .modal-header {
      padding: 16px 20px;
    }

    .header-top {
      flex-direction: row;
      align-items: center;
      gap: 20px;
    }

    .modal-scroll {
      padding: 24px;
    }

    .title {
      font-size: 28px;
    }

    .modal-footer {
      padding: 12px 20px;
    }

    .modal-actions {
      padding: 16px 20px;
    }

    .action-btn {
      padding: 12px 20px;
    }
  }
</style>
