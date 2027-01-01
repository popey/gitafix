<script>
  import { createEventDispatcher, onMount } from 'svelte';
  import { getPreferences, getStats, getConfig, deleteAccount } from '../api/client.js';
  import { languageOptions, selectedLanguageIds } from '../languages.js';
  import { userPreferences } from '../stores/user.js';
  import { resetIssues, saveFilters, filtersReady, failedFilters } from '../stores/issues.js';
  import { favorites, blocks, targetLabel } from '../stores/favorites.js';
  import { t, locale, locales, setLocale } from '../i18n/index.js';

  const dispatch = createEventDispatcher();

  let preferences = null;
  let stats = null;
  let loading = true;
  export let settings = false;
  let revision = 0;
  let refreshing = false;
  $: countsPending = refreshing || !!$failedFilters;
  let platforms = [];
  let selected = null;
  let platformEdited = false;
  let preferred = '';
  let preferenceEdited = false;
  let pendingReset = '';
  let filtersEdited = false;
  $: activePlatforms = platforms.filter(p => selected === null || selected.includes(p.id));
  $: unavailable = selected !== null && activePlatforms.length < selected.length;
  let showDeleteConfirm = false;
  let activeTab = settings ? 'settings' : 'stats'; // 'stats' | 'settings'

  let languageInput = '';
  let languageError = '';
  let languages = [];
  let frameworkInput = '';
  let frameworkError = '';
  let frameworks = [];
  let validFrameworks = []; // Known frameworks from config (flat list)
  let humanLanguages = ['en'];
  let availableHumanLanguages = [];
  let validLanguages = new Map();
  let minRepoStars = 0;
  let issueAgePreference = 0;

  function handleShowIssueList(type) {
    dispatch('showIssueList', { type });
  }

  function handleShowSiteStats() {
    dispatch('showSiteStats');
  }

  function handleDeleteData() {
    showDeleteConfirm = true;
  }

  let deleting = false;
  let deleteFailed = false;

  async function confirmDelete() {
    if (deleting) return;
    deleting = true;
    deleteFailed = false;
    try {
      await deleteAccount();
      for (const key of Object.keys(localStorage)) {
        if (key.startsWith('gitafix_')) localStorage.removeItem(key);
      }
      window.location.reload();
    } catch {
      deleteFailed = true;
      deleting = false;
    }
  }

  function cancelDelete() {
    if (deleting) return;
    showDeleteConfirm = false;
  }

  onMount(async () => {
    try {
      await filtersReady();
      // Fetch preferences, stats, and config in parallel
      const [prefsResult, statsResult, configResult] = await Promise.all([
        getPreferences(),
        getStats(),
        getConfig()
      ]);
      const failed = $failedFilters?.preferences;
      preferences = { ...prefsResult, ...failed };
      platformEdited = failed?.platforms !== undefined;
      filtersEdited = failed?.languages !== undefined;
      pendingReset = $failedFilters?.pendingReset || '';
      platforms = configResult.platforms || [];
      selected = preferences.platforms ?? null;
      // Another tab or a source change may have made a failed choice invalid.
      // Discard only that edit. Never retry an empty legacy form.
      const eligible = id => !id || (platforms.some(p => p.id === id) && (!selected || selected.includes(id)));
      preferenceEdited = failed?.preferred_platform !== undefined && eligible(failed.preferred_platform);
      preferred = preferenceEdited ? failed.preferred_platform : prefsResult.preferred_platform || '';
      if (!eligible(preferred) || preferred === pendingReset) preferred = '';
      if (failed && !platformEdited && !filtersEdited && !preferenceEdited) $failedFilters = null;
      stats = statsResult;
      validLanguages = languageOptions(configResult.languages || []);
      languages = selectedLanguageIds(preferences.languages || [], validLanguages);
      frameworks = preferences.frameworks || [];
      humanLanguages = preferences.human_languages || ['en'];
      minRepoStars = preferences.min_repo_stars || 0;
      issueAgePreference = preferences.issue_age_preference || 0;
      availableHumanLanguages = configResult.humanLanguages || [
        { id: 'en', label: 'English' },
        { id: 'es', label: 'Spanish' },
        { id: 'fr', label: 'French' },
        { id: 'de', label: 'German' },
      ];
      // Build flat list of valid framework IDs from all languages
      const frameworksConfig = configResult.frameworks || {};
      validFrameworks = Object.values(frameworksConfig).flat().map(fw => fw.id.toLowerCase());
    } catch (e) {
      console.error('Failed to load profile data:', e);
    } finally {
      loading = false;
    }
  });

  async function addLanguage() {
    languageError = '';
    if (!languageInput.trim()) return;

    const input = languageInput.trim();

    // Length check (Stuart-proofing)
    if (input.length > 50) {
      languageError = $t('profile.validation.languageTooLong');
      return;
    }

    // Find matching language (case-insensitive)
    const inputLower = input.toLowerCase();
    const isValid = validLanguages.has(inputLower);

    if (!isValid && validLanguages.size > 0) {
      // Try to find a close match for helpful error message
      const closeMatch = [...validLanguages.keys()].find(v => v.startsWith(inputLower) || inputLower.startsWith(v));
      if (closeMatch) {
        const suggestion = validLanguages.get(closeMatch).label;
        languageError = $t('profile.validation.unknownLanguageDidYouMean', { input, suggestion });
      } else {
        languageError = $t('profile.validation.unknownLanguage', { input });
      }
      return;
    }

    const updated = selectedLanguageIds([...languages, input], validLanguages);
    if (updated.length > languages.length) {
      languages = updated;
      languageInput = '';
      await savePreferences();
    } else {
      languageError = $t('profile.validation.languageAlreadyAdded');
    }
  }

  function removeLanguage(lang) {
    languages = languages.filter(l => l !== lang);
    savePreferences();
  }

  function choosePlatform(id) {
    if (id === null) {
      selected = null;
    } else {
      const ids = selected === null ? [] : activePlatforms.map(p => p.id);
      selected = ids.includes(id) ? ids.filter(value => value !== id) : [...ids, id];
    }
    if (preferred && selected && !selected.includes(preferred)) {
      // Let the server validate its current preference. Remember the old ID
      // in case the reader reselects it before a save succeeds.
      pendingReset = preferred;
      preferred = '';
      preferenceEdited = false;
    }
    platformEdited = true;
    submitPreferences();
  }

  function changePreference(event) {
    pendingReset = '';
    preferred = event.target.value;
    preferenceEdited = true;
    submitPreferences();
  }

  function savePreferences() {
    filtersEdited = true;
    return submitPreferences();
  }

  async function submitPreferences() {
    refreshing = true;
    const request = ++revision;
    const reselected = pendingReset && (!selected || selected.includes(pendingReset));
    const saved = await saveFilters({
      ...(reselected && { clear_preferred_if: pendingReset }),
      ...(preferenceEdited && { preferred_platform: preferred }),
      ...(platformEdited && { platforms: selected }),
      // Only include the full form when it has unsaved edits. A different
      // tab may have changed these filters since this one loaded.
      ...(filtersEdited && {
        github_username: $userPreferences.githubUsername || '',
        languages,
        human_languages: humanLanguages,
        frameworks,
        organizations: preferences?.organizations || [],
        issue_age_preference: issueAgePreference,
        min_repo_stars: minRepoStars,
        tag_weights: preferences?.tag_weights || {}
      })
    }, pendingReset);
    if (!saved || request !== revision) return;
    preferred = saved.preferred_platform ?? preferred;
    pendingReset = '';
    filtersEdited = platformEdited = preferenceEdited = false;
    try {
      const result = await getStats();
      if (request === revision) stats = result;
    } catch (e) {
      if (request === revision) {
        // The write succeeded. Keep the lists usable without stale counts.
        stats.remaining.available = null;
        stats.remaining.filtered = null;
      }
      console.error('Failed to refresh stats:', e);
    } finally {
      if (request === revision) refreshing = false;
    }
  }

  async function addFramework() {
    frameworkError = '';
    if (!frameworkInput.trim()) return;

    const input = frameworkInput.trim();

    // Length check
    if (input.length > 100) {
      frameworkError = $t('profile.validation.frameworkTooLong');
      return;
    }

    // Find matching framework (case-insensitive)
    const inputLower = input.toLowerCase();
    const isValid = validFrameworks.includes(inputLower);

    if (!isValid && validFrameworks.length > 0) {
      // Try to find a close match for helpful error message
      const closeMatch = validFrameworks.find(v => v.startsWith(inputLower) || inputLower.startsWith(v));
      if (closeMatch) {
        frameworkError = $t('profile.validation.unknownFrameworkDidYouMean', { input, suggestion: closeMatch });
      } else {
        frameworkError = $t('profile.validation.unknownFramework', { input });
      }
      return;
    }

    if (!frameworks.some(f => f.toLowerCase() === inputLower)) {
      frameworks = [...frameworks, input];
      frameworkInput = '';
      await savePreferences();
    } else {
      frameworkError = $t('profile.validation.frameworkAlreadyAdded');
    }
  }

  function removeFramework(fw) {
    frameworks = frameworks.filter(f => f !== fw);
    savePreferences();
  }

  function handleFrameworkKeydown(event) {
    if (event.key === 'Enter') {
      addFramework();
    }
  }

  function handleVibrancyChange(event) {
    minRepoStars = parseInt(event.target.value, 10);
    savePreferences();
  }

  function handleFreshnessChange(event) {
    issueAgePreference = parseInt(event.target.value, 10);
    savePreferences();
  }

  function toggleHumanLanguage(id) {
    if (humanLanguages.includes(id)) {
      // Don't allow removing the last language
      if (humanLanguages.length > 1) {
        humanLanguages = humanLanguages.filter(l => l !== id);
        savePreferences();
      }
    } else {
      humanLanguages = [...humanLanguages, id];
      savePreferences();
    }
  }

  async function handleLocaleChange(event) {
    const newLocale = event.target.value;
    // Reset select to current locale while loading (in case it fails)
    event.target.value = $locale;
    await setLocale(newLocale);
  }

  function handleKeydown(event) {
    if (event.key === 'Enter') {
      addLanguage();
    }
  }

  async function removeFavorite(item) {
    await favorites.remove(item);
    // Clear issue queue so changes take effect
    resetIssues();
  }

  async function removeBlock(item) {
    await blocks.remove(item);
    // Clear issue queue so changes take effect
    resetIssues();
  }

  // Group favorites and blocks by type
  $: favoriteRepos = ($favorites || []).filter(f => f.item_type === 'repo');
  $: favoriteOrgs = ($favorites || []).filter(f => f.item_type === 'org');
  $: blockedRepos = ($blocks || []).filter(b => b.item_type === 'repo');
  $: blockedOrgs = ($blocks || []).filter(b => b.item_type === 'org');
</script>

<div class="profile">
  <h2>{$t('profile.title')}</h2>

  <!-- Tabs -->
  <div class="tabs">
    <button
      class="tab"
      class:active={activeTab === 'stats'}
      on:click={() => activeTab = 'stats'}
    >
      {$t('profileTabs.stats')}
    </button>
    <button
      class="tab"
      class:active={activeTab === 'settings'}
      on:click={() => activeTab = 'settings'}
    >
      {$t('profileTabs.settings')}
    </button>
  </div>

  {#if loading}
    <div class="loading">{$t('profile.loading')}</div>
  {:else if !preferences}
    <button on:click={() => location.reload()}>{$t('common.retry')}</button>
  {:else if activeTab === 'settings'}
    {#if $failedFilters}
      <p role="alert">{$t('onboarding.saveFailed')}</p>
      <button on:click={submitPreferences}>{$t('common.retry')}</button>
    {/if}
    {#if platforms.length > 1 || unavailable}
      <section class="section" aria-labelledby="platforms">
        <h3 id="platforms">{$t('profile.platforms')}</h3>
        {#if unavailable}
          <p class="hint">{$t('profile.platformUnavailable')}</p>
        {/if}
        {#if platforms.length > 1}
          <p class="hint">{$t('profile.platformHint')}</p>
        {/if}
        <div class="human-lang-chips">
          <button class="human-lang-chip" class:selected={selected === null}
            aria-pressed={selected === null} on:click={() => choosePlatform(null)}>
            {$t('profile.allPlatforms')}
          </button>
          {#if platforms.length > 1}
            {#each platforms as platform}
              {@const chosen = selected?.includes(platform.id) ?? false}
              <button class="human-lang-chip" class:selected={chosen} aria-pressed={chosen}
                disabled={chosen && activePlatforms.length === 1}
                on:click={() => choosePlatform(platform.id)}>
                {platform.label}
              </button>
            {/each}
          {/if}
        </div>
        {#if activePlatforms.length >= 2}
          <div class="filter-item preference">
            <label for="preferred-platform">{$t('profile.preferredPlatform')}</label>
            <select id="preferred-platform" value={preferred} aria-describedby="preference-hint"
              on:change={changePreference}>
              <option value="">{$t('profile.noPreference')}</option>
              {#each activePlatforms as platform}
                <option value={platform.id}>{platform.label}</option>
              {/each}
            </select>
            <p class="hint" id="preference-hint">{$t('profile.preferenceHint')}</p>
          </div>
        {/if}
      </section>
    {/if}

    <section class="section">
      <h3>{$t('profile.appLanguage')}</h3>
      <p class="hint">{$t('profile.appLanguageHint')}</p>
      <div class="filter-item">
        <select value={$locale} on:change={handleLocaleChange}>
          {#each Object.entries(locales) as [code, name]}
            <option value={code}>{name}</option>
          {/each}
        </select>
      </div>
    </section>

    {#if $userPreferences.githubUsername}
      <section class="section">
        <h3>{$t('profile.connectedAccounts')}</h3>
        <a
          href="https://github.com/{$userPreferences.githubUsername}"
          target="_blank"
          rel="noopener noreferrer"
          class="account-card"
        >
          <div class="account-info">
            <span class="account-platform">GitHub</span>
            <span class="account-username">@{$userPreferences.githubUsername}</span>
          </div>
          <span class="account-link-icon">↗</span>
        </a>
      </section>
    {/if}

    <section class="section">
      <h3>{$t('profile.readingLanguages')}</h3>
      <p class="hint">{$t('profile.readingLanguagesHint')}</p>
      <div class="human-lang-chips">
        {#each availableHumanLanguages as lang}
          <button
            class="human-lang-chip"
            class:selected={humanLanguages.includes(lang.id)}
            on:click={() => toggleHumanLanguage(lang.id)}
          >
            {$t('humanLanguages.' + lang.id) || lang.label}
          </button>
        {/each}
      </div>
    </section>

    <section class="section">
      <h3>{$t('profile.programmingLanguages')}</h3>
      <p class="hint">{$t('profile.programmingLanguagesHint')}</p>

      <div class="language-input">
        <input
          type="text"
          bind:value={languageInput}
          placeholder={$t('profile.addLanguage')}
          on:keydown={handleKeydown}
          maxlength="50"
        />
        <button on:click={addLanguage}>{$t('common.add')}</button>
      </div>

      {#if languageError}
        <p class="input-error">{languageError}</p>
      {/if}

      <div class="tags">
        {#each languages as lang}
          <span class="tag">
            {validLanguages.get(lang.toLowerCase())?.label ?? lang}
            <button class="remove" on:click={() => removeLanguage(lang)}>✕</button>
          </span>
        {/each}
        {#if languages.length === 0}
          <span class="empty-tags">{$t('profile.noLanguages')}</span>
        {/if}
      </div>
    </section>

    <section class="section">
      <h3>{$t('profile.frameworks')}</h3>
      <p class="hint">{$t('profile.frameworksHint')}</p>

      <div class="language-input">
        <input
          type="text"
          bind:value={frameworkInput}
          placeholder={$t('profile.addFramework')}
          on:keydown={handleFrameworkKeydown}
          maxlength="100"
        />
        <button on:click={addFramework}>{$t('common.add')}</button>
      </div>

      {#if frameworkError}
        <p class="input-error">{frameworkError}</p>
      {/if}

      <div class="tags">
        {#each frameworks as fw}
          <span class="tag">
            {fw}
            <button class="remove" on:click={() => removeFramework(fw)}>✕</button>
          </span>
        {/each}
        {#if frameworks.length === 0}
          <span class="empty-tags">{$t('profile.noFrameworks')}</span>
        {/if}
      </div>
    </section>

    <section class="section">
      <h3>{$t('profile.issueFilters')}</h3>
      <p class="hint">{$t('profile.issueFiltersHint')}</p>
      <div class="filter-grid">
        <div class="filter-item">
          <label for="vibrancy">{$t('profile.projectStars')}</label>
          <select id="vibrancy" aria-describedby="star-hint" bind:value={minRepoStars} on:change={handleVibrancyChange}>
            <option value={0}>{$t('profile.vibrancy.any')}</option>
            <option value={1}>{$t('profile.vibrancy.1')}</option>
            <option value={10}>{$t('profile.vibrancy.10')}</option>
            <option value={100}>{$t('profile.vibrancy.100')}</option>
            <option value={1000}>{$t('profile.vibrancy.1000')}</option>
            <option value={10000}>{$t('profile.vibrancy.10000')}</option>
          </select>
        </div>
        <div class="filter-item">
          <label for="freshness">{$t('profile.issueFreshness')}</label>
          <select id="freshness" bind:value={issueAgePreference} on:change={handleFreshnessChange}>
            <option value={0}>{$t('profile.freshness.any')}</option>
            <option value={7}>{$t('profile.freshness.week')}</option>
            <option value={30}>{$t('profile.freshness.month')}</option>
            <option value={90}>{$t('profile.freshness.quarter')}</option>
            <option value={365}>{$t('profile.freshness.year')}</option>
          </select>
        </div>
      </div>
      <p class="hint" id="star-hint">{$t('profile.starHint')}</p>
    </section>

    <section class="section">
      <h3>{$t('favorites.title')}</h3>
      <p class="hint">{$t('favorites.emptyHint')}</p>
      {#if favoriteRepos.length > 0 || favoriteOrgs.length > 0}
        {#if favoriteRepos.length > 0}
          <div class="list-group">
            <span class="list-group-label">{$t('favorites.repos')}</span>
            <div class="list-items">
              {#each favoriteRepos as item}
                <div class="list-item">
                  <i class="fa-solid fa-heart"></i>
                  <span class="list-item-name">{targetLabel(item)}</span>
                  <button class="list-item-remove" on:click={() => removeFavorite(item)} aria-label="{$t('favorites.unfavoriteRepo')} {targetLabel(item)}">
                    <i class="fa-solid fa-times"></i>
                  </button>
                </div>
              {/each}
            </div>
          </div>
        {/if}
        {#if favoriteOrgs.length > 0}
          <div class="list-group">
            <span class="list-group-label">{$t('favorites.orgs')}</span>
            <div class="list-items">
              {#each favoriteOrgs as item}
                <div class="list-item">
                  <i class="fa-solid fa-heart"></i>
                  <span class="list-item-name">{targetLabel(item)}</span>
                  <button class="list-item-remove" on:click={() => removeFavorite(item)} aria-label="{$t('favorites.unfavoriteOrg')} {targetLabel(item)}">
                    <i class="fa-solid fa-times"></i>
                  </button>
                </div>
              {/each}
            </div>
          </div>
        {/if}
      {:else}
        <div class="empty-list">{$t('favorites.empty')}</div>
      {/if}
    </section>

    <section class="section">
      <h3>{$t('blocks.title')}</h3>
      <p class="hint">{$t('blocks.emptyHint')}</p>
      {#if blockedRepos.length > 0 || blockedOrgs.length > 0}
        {#if blockedRepos.length > 0}
          <div class="list-group">
            <span class="list-group-label">{$t('blocks.repos')}</span>
            <div class="list-items">
              {#each blockedRepos as item}
                <div class="list-item blocked">
                  <i class="fa-solid fa-ban"></i>
                  <span class="list-item-name">{targetLabel(item)}</span>
                  <button class="list-item-remove" on:click={() => removeBlock(item)} aria-label="{$t('blocks.unblock')} {targetLabel(item)}">
                    {$t('blocks.unblock')}
                  </button>
                </div>
              {/each}
            </div>
          </div>
        {/if}
        {#if blockedOrgs.length > 0}
          <div class="list-group">
            <span class="list-group-label">{$t('blocks.orgs')}</span>
            <div class="list-items">
              {#each blockedOrgs as item}
                <div class="list-item blocked">
                  <i class="fa-solid fa-ban"></i>
                  <span class="list-item-name">{targetLabel(item)}</span>
                  <button class="list-item-remove" on:click={() => removeBlock(item)} aria-label="{$t('blocks.unblock')} {targetLabel(item)}">
                    {$t('blocks.unblock')}
                  </button>
                </div>
              {/each}
            </div>
          </div>
        {/if}
      {:else}
        <div class="empty-list">{$t('blocks.empty')}</div>
      {/if}
    </section>

    <section class="section danger-section">
      <h3>{$t('profile.resetAccount')}</h3>
      <p class="hint">{$t('profile.resetAccountHint')}</p>
      <button class="delete-btn" on:click={handleDeleteData}>{$t('profile.resetAccount')}</button>
    </section>

  {:else if activeTab === 'stats'}
    <!-- Stats Tab Content -->
    <section class="section">
      <h3>{$t('profile.swipeStats')}</h3>
      <div class="stats-grid">
        <button class="stat stat-clickable" on:click={() => handleShowIssueList('skipped')}>
          <span class="stat-value">{stats?.swipes?.left ?? '-'}</span>
          <span class="stat-label">{$t('profile.skipped')}</span>
        </button>
        <button class="stat stat-clickable" on:click={() => handleShowIssueList('saved')}>
          <span class="stat-value">{stats?.swipes?.right ?? '-'}</span>
          <span class="stat-label">{$t('profile.saved')}</span>
        </button>
        <div class="stat">
          <span class="stat-value">{stats?.swipes?.total ?? '-'}</span>
          <span class="stat-label">{$t('profile.total')}</span>
        </div>
      </div>
    </section>

    <section class="section">
      <h3>{$t('profile.issuePool')}</h3>
      <p class="hint">{$t('profile.issuePoolHint')}</p>
      <div class="stats-grid stats-grid-3">
        <button class="stat stat-clickable" disabled={countsPending} on:click={() => handleShowIssueList('available')}>
          <span class="stat-value">{countsPending ? '-' : stats?.remaining?.available ?? '-'}</span>
          <span class="stat-label">{$t('profile.availableToSwipe')}</span>
        </button>
        <button class="stat stat-clickable" disabled={countsPending} on:click={() => handleShowIssueList('filtered')}>
          <span class="stat-value">{countsPending ? '-' : stats?.remaining?.filtered ?? '-'}</span>
          <span class="stat-label">{$t('profile.matchFilters')}</span>
        </button>
        <button class="stat stat-clickable" on:click={() => handleShowIssueList('all')}>
          <span class="stat-value">{stats?.remaining?.total ?? '-'}</span>
          <span class="stat-label">{$t('profile.totalInDatabase')}</span>
        </button>
      </div>
    </section>

    <section class="section">
      <button class="site-stats-link" on:click={handleShowSiteStats}>
        {$t('siteStats.viewSiteStats')}
        <i class="fa-solid fa-arrow-right"></i>
      </button>
    </section>
  {/if}
</div>

{#if showDeleteConfirm}
  <div class="confirm-overlay" on:click={cancelDelete} on:keydown={(e) => e.key === 'Escape' && cancelDelete()} role="button" tabindex="0">
    <div class="confirm-dialog" on:click|stopPropagation on:keydown={() => {}} role="dialog" aria-modal="true" tabindex="-1">
      <h3>{$t('profile.resetConfirmTitle')}</h3>
      <p>{$t('profile.resetConfirmMessage')}</p>
      <ul>
        <li>{$t('profile.resetConfirmNewId')}</li>
        <li>{$t('profile.resetConfirmFreshOnboarding')}</li>
        <li>{$t('profile.resetConfirmNoHistory')}</li>
      </ul>
      <p>{$t('profile.resetConfirmNote')}</p>
      {#if deleteFailed}<p role="alert">{$t('profile.deleteFailed')}</p>{/if}
      <div class="confirm-actions">
        <button class="cancel-btn" on:click={cancelDelete}>{$t('profile.resetCancel')}</button>
        <button class="confirm-delete-btn" disabled={deleting} on:click={confirmDelete}>{$t('profile.resetConfirm')}</button>
      </div>
    </div>
  </div>
{/if}

<style>
  .profile {
    height: 100%;
    padding: 20px;
    overflow-y: auto;
  }

  h2 {
    font-size: 28px;
    margin-bottom: 16px;
    color: var(--text-primary);
  }

  h3 {
    font-size: 18px;
    color: var(--text-primary);
    margin-bottom: 8px;
  }

  .tabs {
    display: flex;
    gap: 8px;
    margin-bottom: 24px;
    border-bottom: 1px solid var(--border-color);
    padding-bottom: 12px;
  }

  .tab {
    padding: 10px 20px;
    background: none;
    border: none;
    border-radius: 8px;
    color: var(--text-secondary);
    font-size: 15px;
    font-weight: 500;
    cursor: pointer;
    transition: all 0.2s;
  }

  .tab:hover {
    background: var(--bg-tertiary);
    color: var(--text-primary);
  }

  .tab.active {
    background: var(--text-primary);
    color: var(--bg-primary);
  }

  .loading {
    text-align: center;
    color: var(--text-secondary);
    padding: 40px;
  }

  .section {
    margin-bottom: 32px;
  }

  .hint {
    font-size: 14px;
    color: var(--text-tertiary);
    margin-bottom: 12px;
  }

  .language-input {
    display: flex;
    gap: 8px;
    margin-bottom: 12px;
  }

  .language-input input {
    flex: 1;
    padding: 10px 14px;
    background: var(--bg-secondary);
    border: 1px solid var(--border-color);
    border-radius: 8px;
    color: var(--text-primary);
    font-size: 15px;
  }

  .language-input input::placeholder {
    color: var(--text-tertiary);
  }

  .language-input button {
    padding: 10px 20px;
    background: var(--text-primary);
    color: var(--bg-primary);
    border: none;
    border-radius: 8px;
    cursor: pointer;
    font-weight: 500;
  }

  .language-input button:hover {
    opacity: 0.9;
  }

  .input-error {
    color: var(--color-skip);
    font-size: 14px;
    margin-top: 8px;
    margin-bottom: 8px;
  }

  .tags {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
  }

  .tag {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 6px 12px;
    background: var(--bg-tertiary);
    color: var(--text-secondary);
    border-radius: 16px;
    font-size: 15px;
  }

  .tag .remove {
    background: none;
    border: none;
    color: var(--text-secondary);
    cursor: pointer;
    font-size: 13px;
    padding: 0;
  }

  .tag .remove:hover {
    color: var(--color-skip);
  }

  .empty-tags {
    color: var(--text-tertiary);
    font-size: 15px;
  }

  .stats-grid {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
    gap: 12px;
  }

  .stat {
    background: var(--bg-card);
    border-radius: 12px;
    padding: 20px;
    text-align: center;
  }

  .stat-value {
    display: block;
    font-size: 32px;
    font-weight: 600;
    color: var(--text-primary);
    margin-bottom: 4px;
  }

  .stat-label {
    font-size: 13px;
    color: var(--text-tertiary);
  }

  .stats-grid-3 {
    grid-template-columns: repeat(3, 1fr);
  }

  .account-card {
    display: flex;
    align-items: center;
    gap: 12px;
    padding: 12px 16px;
    background: var(--bg-card);
    border-radius: 12px;
    text-decoration: none;
    transition: background 0.2s;
  }

  .account-card:hover {
    background: var(--bg-tertiary);
  }

  .account-info {
    display: flex;
    flex-direction: column;
    flex: 1;
  }

  .account-platform {
    font-size: 13px;
    color: var(--text-tertiary);
  }

  .account-username {
    font-size: 15px;
    color: var(--text-primary);
    font-weight: 500;
  }

  .account-link-icon {
    color: var(--text-tertiary);
    font-size: 15px;
  }

  .human-lang-chips {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
  }

  .human-lang-chip {
    padding: 8px 16px;
    background: var(--bg-secondary);
    border: 2px solid var(--border-color);
    border-radius: 20px;
    color: var(--text-secondary);
    font-size: 15px;
    cursor: pointer;
    transition: all 0.2s;
  }

  .human-lang-chip:hover {
    border-color: var(--text-muted);
    color: var(--text-primary);
  }

  #platforms ~ .human-lang-chips .selected {
    background: var(--text-primary);
    color: var(--bg-primary);
  }

  .human-lang-chip.selected {
    border-color: var(--text-primary);
    background: var(--bg-tertiary);
    color: var(--text-primary);
  }

  .filter-grid {
    display: grid;
    grid-template-columns: repeat(2, 1fr);
    gap: 16px;
  }

  .preference {
    margin-top: 16px;
  }

  .preference select {
    max-width: 100%;
  }

  .filter-item {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .filter-item label {
    font-size: 14px;
    color: var(--text-secondary);
  }

  .filter-item select {
    padding: 10px 14px;
    background: var(--bg-secondary);
    border: 1px solid var(--border-color);
    border-radius: 8px;
    color: var(--text-primary);
    font-size: 15px;
    cursor: pointer;
    appearance: none;
    background-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='12' height='12' viewBox='0 0 12 12'%3E%3Cpath fill='%23888' d='M6 8L1 3h10z'/%3E%3C/svg%3E");
    background-repeat: no-repeat;
    background-position: right 12px center;
    padding-right: 36px;
  }

  .filter-item select:hover {
    border-color: var(--text-muted);
  }

  .filter-item select:focus {
    outline: none;
    border-color: var(--text-primary);
  }

  @media (max-width: 400px) {
    .filter-grid {
      grid-template-columns: 1fr;
    }
  }

  .stat-clickable {
    cursor: pointer;
    transition: all 0.2s;
    border: 2px solid transparent;
  }

  .stat-clickable:hover {
    background: var(--bg-tertiary);
    border-color: var(--text-muted);
  }

  .danger-section {
    margin-top: 40px;
    padding-top: 24px;
    border-top: 1px solid var(--border-color);
  }

  .delete-btn {
    padding: 12px 24px;
    background: transparent;
    border: 2px solid var(--color-skip);
    border-radius: 8px;
    color: var(--color-skip);
    font-size: 15px;
    font-weight: 500;
    cursor: pointer;
    transition: all 0.2s;
  }

  .delete-btn:hover {
    background: var(--color-skip);
    color: var(--bg-primary);
  }

  .confirm-overlay {
    position: fixed;
    inset: 0;
    background: rgba(0, 0, 0, 0.7);
    display: flex;
    align-items: center;
    justify-content: center;
    z-index: 200;
    padding: 20px;
  }

  .confirm-dialog {
    background: var(--bg-card);
    border-radius: 16px;
    padding: 24px;
    max-width: 400px;
    width: 100%;
  }

  .confirm-dialog h3 {
    margin-bottom: 16px;
    color: var(--text-primary);
  }

  .confirm-dialog p {
    color: var(--text-secondary);
    margin-bottom: 12px;
    font-size: 15px;
  }

  .confirm-dialog ul {
    margin: 12px 0;
    padding-left: 20px;
    color: var(--text-secondary);
    font-size: 15px;
  }

  .confirm-dialog li {
    margin: 4px 0;
  }

  .confirm-actions {
    display: flex;
    gap: 12px;
    margin-top: 24px;
  }

  .cancel-btn {
    flex: 1;
    padding: 12px 16px;
    background: var(--bg-secondary);
    border: 1px solid var(--border-color);
    border-radius: 8px;
    color: var(--text-primary);
    font-size: 15px;
    cursor: pointer;
    transition: background 0.2s;
  }

  .cancel-btn:hover {
    background: var(--bg-tertiary);
  }

  .confirm-delete-btn {
    flex: 1;
    padding: 12px 16px;
    background: var(--color-skip);
    border: none;
    border-radius: 8px;
    color: white;
    font-size: 15px;
    font-weight: 500;
    cursor: pointer;
    transition: opacity 0.2s;
  }

  .confirm-delete-btn:hover {
    opacity: 0.9;
  }

  /* Favorites and Blocks lists */
  .list-group {
    margin-bottom: 16px;
  }

  .list-group-label {
    display: block;
    font-size: 13px;
    color: var(--text-tertiary);
    margin-bottom: 8px;
    text-transform: uppercase;
    letter-spacing: 0.5px;
  }

  .list-items {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .list-item {
    display: flex;
    align-items: center;
    gap: 12px;
    padding: 12px 16px;
    background: var(--bg-card);
    border-radius: 10px;
    transition: background 0.15s;
  }

  .list-item i {
    color: #ef4444;
    font-size: 14px;
    width: 18px;
    text-align: center;
  }

  .list-item.blocked i {
    color: var(--color-skip-light);
  }

  .list-item-name {
    overflow-wrap: anywhere;
    flex: 1;
    color: var(--text-primary);
    font-size: 15px;
    font-weight: 500;
  }

  .list-item-remove {
    background: none;
    border: none;
    color: var(--text-tertiary);
    cursor: pointer;
    padding: 4px 8px;
    font-size: 13px;
    border-radius: 4px;
    transition: all 0.15s;
  }

  .list-item-remove:hover {
    color: var(--color-skip-light);
    background: var(--bg-tertiary);
  }

  .empty-list {
    padding: 20px;
    text-align: center;
    color: var(--text-tertiary);
    font-size: 15px;
    background: var(--bg-card);
    border-radius: 10px;
  }

  .site-stats-link {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 10px;
    width: 100%;
    padding: 16px 24px;
    background: var(--bg-card);
    border: 2px solid var(--border-color);
    border-radius: 12px;
    color: var(--text-primary);
    font-size: 16px;
    font-weight: 500;
    cursor: pointer;
    transition: all 0.2s;
  }

  .site-stats-link:hover {
    border-color: var(--text-muted);
    background: var(--bg-tertiary);
  }

  .site-stats-link i {
    font-size: 14px;
    transition: transform 0.2s;
  }

  .site-stats-link:hover i {
    transform: translateX(4px);
  }
</style>
