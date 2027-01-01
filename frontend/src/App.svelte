<script>
  import { onMount, onDestroy } from 'svelte';
  import CardStack from './lib/components/CardStack.svelte';
  import DetailModal from './lib/components/DetailModal.svelte';
  import SavedList from './lib/components/SavedList.svelte';
  import Profile from './lib/components/Profile.svelte';
  import About from './lib/components/About.svelte';
  import Onboarding from './lib/components/Onboarding.svelte';
  import IssueListModal from './lib/components/IssueListModal.svelte';
  import SwipeToast from './lib/components/SwipeToast.svelte';
  import GlobalStats from './lib/components/GlobalStats.svelte';
  import { view, onboardingComplete } from './lib/stores/user.js';
  import { currentIssue, swipe } from './lib/stores/issues.js';
  import { removeSavedIssue } from './lib/stores/saved.js';
  import { theme, toggleTheme } from './lib/stores/theme.js';
  import { favorites, blocks } from './lib/stores/favorites.js';
  import { getLibrary, startSession } from './lib/api/client.js';
  import { initLocale, t, getSavedLocale } from './lib/i18n/index.js';

  let i18nReady = false;
  let sessionError = false;
  let migrationFailed = false;

  function startFresh() {
    localStorage.removeItem('gitafix_device_id');
    localStorage.removeItem('gitafix_onboarding_complete');
    localStorage.removeItem('gitafix_preferences');
    location.reload();
  }

  // Keyboard handler for closing detail modal
  function handleKeydown(event) {
    if (event.target.tagName === 'INPUT' || event.target.tagName === 'TEXTAREA') return;

    // Down arrow, S, or Escape closes detail modal
    if (showDetails && (event.key === 'ArrowDown' || event.key === 's' || event.key === 'S' || event.key === 'Escape')) {
      event.preventDefault();
      showDetails = false;
    }
  }

  onMount(async () => {
    // Initialize i18n with saved preference or browser language
    const savedLocale = getSavedLocale();
    await initLocale(savedLocale ? [savedLocale] : []);
    try {
      await startSession();
    } catch (error) {
      sessionError = true;
      migrationFailed = error.status === 409;
      return;
    }
    i18nReady = true;

    // Load favorites and blocks
    favorites.load();
    blocks.load();

    // Add keyboard listener for modal close
    window.addEventListener('keydown', handleKeydown);
  });

  onDestroy(() => {
    window.removeEventListener('keydown', handleKeydown);
  });

  let showDetails = false;
  let detailMode = 'swipe'; // 'swipe' | 'saved'
  let detailIssue = null;

  // Issue list modal state
  let showIssueList = false;
  let issueListTitle = '';
  let issueListItems = [];
  let issueListLoading = false;

  function handleShowDetails() {
    if ($currentIssue) {
      detailIssue = $currentIssue;
      detailMode = 'swipe';
      showDetails = true;
    }
  }

  function handleShowSavedDetails(issue) {
    detailIssue = issue;
    detailMode = 'saved';
    showDetails = true;
  }

  function handleRemoveFromSaved(event) {
    if (event.detail?.id) {
      removeSavedIssue(event.detail.id);
    }
  }

  async function handleSwipeNext(event) {
    const { direction } = event.detail;

    // Record the swipe and advance to next issue
    await swipe(direction);

    // Check if there's a next issue
    if ($currentIssue) {
      // Show next issue in detail mode
      detailIssue = $currentIssue;
    } else {
      // No more issues, close the modal
      showDetails = false;
    }
  }

  let listType;
  let pageRequest = 0;
  let page = 0;
  let more = false;

  async function handleShowIssueList(event) {
    listType = event.detail.type;
    showIssueList = true;
    issueListTitle = $t(`issueList.title.${listType}`);
    await loadPage(0);
  }

  async function loadPage(number) {
    const request = ++pageRequest;
    issueListLoading = true;
    try {
      const response = await getLibrary(listType, number);
      if (request !== pageRequest) return;
      page = number;
      more = response.has_more;
      issueListItems = response.issues;
    } catch {
      if (request !== pageRequest) return;
      issueListItems = [];
      more = false;
    } finally {
      if (request === pageRequest) issueListLoading = false;
    }
  }

  function closeIssueList() {
    pageRequest++;
    showIssueList = false;
    issueListItems = [];
  }

  function handleShowSiteStats() {
    view.set('stats');
  }

  function handleBackFromStats() {
    view.set('profile');
  }
</script>

{#if sessionError}
  <div class="session-error" role="alert">
    <p>{$t(migrationFailed ? 'profile.migrationFailed' : 'profile.sessionFailed')}</p>
    <button on:click={() => location.reload()}>{$t('common.retry')}</button>
    {#if migrationFailed}<button on:click={startFresh}>{$t('profile.startFresh')}</button>{/if}
  </div>
{:else if !i18nReady}
  <!-- Wait for translations to load -->
  <div class="app loading-screen"></div>
{:else if !$onboardingComplete}
  <div class="app onboarding-screen">
    <main>
      <Onboarding />
    </main>
  </div>
{:else}
  <div class="app">
    <header>
      <button class="logo" on:click={() => view.set('swipe')}>
        {$t('app.name')}
      </button>
      <nav>
        <button
          class="theme-toggle"
          on:click={toggleTheme}
          aria-label={$t('nav.toggleTheme')}
          title={$theme === 'dark' ? $t('nav.switchToLight') : $t('nav.switchToDark')}
        >
          {#if $theme === 'dark'}
            <svg viewBox="0 0 24 24" fill="currentColor" width="18" height="18">
              <path d="M12 3a9 9 0 109 9c0-.46-.04-.92-.1-1.36a5.389 5.389 0 01-4.4 2.26 5.403 5.403 0 01-3.14-9.8c-.44-.06-.9-.1-1.36-.1z"/>
            </svg>
          {:else}
            <svg viewBox="0 0 24 24" fill="currentColor" width="18" height="18">
              <path d="M12 7c-2.76 0-5 2.24-5 5s2.24 5 5 5 5-2.24 5-5-2.24-5-5-5zM2 13h2c.55 0 1-.45 1-1s-.45-1-1-1H2c-.55 0-1 .45-1 1s.45 1 1 1zm18 0h2c.55 0 1-.45 1-1s-.45-1-1-1h-2c-.55 0-1 .45-1 1s.45 1 1 1zM11 2v2c0 .55.45 1 1 1s1-.45 1-1V2c0-.55-.45-1-1-1s-1 .45-1 1zm0 18v2c0 .55.45 1 1 1s1-.45 1-1v-2c0-.55-.45-1-1-1s-1 .45-1 1zM5.99 4.58a.996.996 0 00-1.41 0 .996.996 0 000 1.41l1.06 1.06c.39.39 1.03.39 1.41 0s.39-1.03 0-1.41L5.99 4.58zm12.37 12.37a.996.996 0 00-1.41 0 .996.996 0 000 1.41l1.06 1.06c.39.39 1.03.39 1.41 0a.996.996 0 000-1.41l-1.06-1.06zm1.06-10.96a.996.996 0 000-1.41.996.996 0 00-1.41 0l-1.06 1.06c-.39.39-.39 1.03 0 1.41s1.03.39 1.41 0l1.06-1.06zM7.05 18.36a.996.996 0 000-1.41.996.996 0 00-1.41 0l-1.06 1.06c-.39.39-.39 1.03 0 1.41s1.03.39 1.41 0l1.06-1.06z"/>
            </svg>
          {/if}
        </button>
        <button
          class:active={$view === 'about'}
          on:click={() => view.set($view === 'about' ? 'swipe' : 'about')}
          aria-label={$t('nav.about')}
        >
          <svg viewBox="0 0 24 24" fill="currentColor" width="20" height="20">
            <path d="M12 2C6.48 2 2 6.48 2 12s4.48 10 10 10 10-4.48 10-10S17.52 2 12 2zm1 15h-2v-6h2v6zm0-8h-2V7h2v2z"/>
          </svg>
        </button>
        <button
          class:active={$view === 'saved'}
          on:click={() => view.set($view === 'saved' ? 'swipe' : 'saved')}
          aria-label={$t('nav.saved')}
        >
          <svg viewBox="0 0 24 24" fill="currentColor" width="20" height="20">
            <path d="M12 21.35l-1.45-1.32C5.4 15.36 2 12.28 2 8.5 2 5.42 4.42 3 7.5 3c1.74 0 3.41.81 4.5 2.09C13.09 3.81 14.76 3 16.5 3 19.58 3 22 5.42 22 8.5c0 3.78-3.4 6.86-8.55 11.54L12 21.35z"/>
          </svg>
        </button>
        <button
          class:active={$view === 'profile' || $view === 'settings'}
          on:click={() => view.set($view === 'profile' || $view === 'settings' ? 'swipe' : 'profile')}
          aria-label={$t('nav.profile')}
        >
          <svg viewBox="0 0 24 24" fill="currentColor" width="20" height="20">
            <path d="M12 12c2.21 0 4-1.79 4-4s-1.79-4-4-4-4 1.79-4 4 1.79 4 4 4zm0 2c-2.67 0-8 1.34-8 4v2h16v-2c0-2.66-5.33-4-8-4z"/>
          </svg>
        </button>
      </nav>
    </header>

    <main>
      {#if $view === 'swipe'}
        <CardStack onShowDetails={handleShowDetails} />
      {:else if $view === 'saved'}
        <SavedList onShowDetails={handleShowSavedDetails} />
      {:else if $view === 'profile' || $view === 'settings'}
        <Profile settings={$view === 'settings'} on:showIssueList={handleShowIssueList} on:showSiteStats={handleShowSiteStats} />
      {:else if $view === 'about'}
        <About />
      {:else if $view === 'stats'}
        <GlobalStats on:back={handleBackFromStats} />
      {/if}
    </main>

    <DetailModal
      issue={detailIssue}
      isOpen={showDetails}
      mode={detailMode}
      on:close={() => showDetails = false}
      on:remove={handleRemoveFromSaved}
      on:swipeNext={handleSwipeNext}
    />

    <IssueListModal
      isOpen={showIssueList}
      title={issueListTitle}
      issues={issueListItems}
      loading={issueListLoading}
      {page} {more}
      on:page={event => loadPage(event.detail)}
      on:close={closeIssueList}
    />

    <SwipeToast />
  </div>
{/if}

<style>
  .session-error { padding: 2rem; text-align: center; }
  .session-error button { padding: 0.75rem; margin: 0.5rem; }
  .app {
    height: 100vh;
    height: 100dvh;
    display: flex;
    flex-direction: column;
    /* iOS safe area: pad content away from notch and home indicator */
    padding-top: env(safe-area-inset-top);
    padding-bottom: env(safe-area-inset-bottom);
    padding-left: env(safe-area-inset-left);
    padding-right: env(safe-area-inset-right);
    box-sizing: border-box;
  }

  .app.onboarding-screen,
  .app.loading-screen {
    background: var(--bg-primary);
  }

  header {
    display: flex;
    justify-content: space-between;
    align-items: center;
    padding: 12px 16px;
    background: var(--bg-secondary);
    border-bottom: 1px solid var(--border-color);
  }

  .logo {
    font-size: 22px;
    font-weight: 600;
    color: var(--text-primary);
    background: none;
    border: none;
    cursor: pointer;
    padding: 4px 8px;
    border-radius: 8px;
  }

  .logo:hover {
    background: var(--bg-tertiary);
  }

  nav {
    display: flex;
    gap: 8px;
  }

  nav button {
    width: 40px;
    height: 40px;
    padding: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    background: transparent;
    border: 1px solid var(--border-color);
    border-radius: 50%;
    color: var(--text-secondary);
    cursor: pointer;
  }

  nav button:hover {
    border-color: var(--text-tertiary);
    color: var(--text-primary);
  }

  nav button.active {
    background: var(--text-primary);
    border-color: var(--text-primary);
    color: var(--bg-primary);
  }

  nav button.theme-toggle {
    color: var(--text-secondary);
  }

  nav button.theme-toggle:hover {
    color: var(--text-primary);
    background: var(--bg-tertiary);
  }

  main {
    flex: 1;
    overflow: hidden;
  }
</style>
