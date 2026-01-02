<script>
  import { createEventDispatcher, onMount } from 'svelte';
  import { getPreferences, updatePreferences, getStats, getConfig } from '../api/client.js';
  import { userId, resetUser, userPreferences } from '../stores/user.js';
  import { resetIssues } from '../stores/issues.js';
  import { favorites, blocks } from '../stores/favorites.js';
  import { t, locale, locales, setLocale } from '../i18n/index.js';

  const dispatch = createEventDispatcher();

  let preferences = null;
  let stats = null;
  let loading = true;
  let saving = false;
  let showDeleteConfirm = false;
  let activeTab = 'stats'; // 'stats' | 'settings'

  let languageInput = '';
  let languageError = '';
  let languages = [];
  let frameworkInput = '';
  let frameworkError = '';
  let frameworks = [];
  let validFrameworks = []; // Known frameworks from config (flat list)
  let humanLanguages = ['en'];
  let availableHumanLanguages = [];
  let validLanguages = []; // Known languages from config
  let minRepoStars = 0;
  let issueAgePreference = 0;

  // Filter options
  const vibrancyOptions = [
    { value: 0, label: 'Any' },
    { value: 1, label: '1+ stars' },
    { value: 10, label: '10+ stars' },
    { value: 100, label: '100+ stars' },
    { value: 1000, label: '1,000+ stars' },
    { value: 10000, label: '10,000+ stars' },
  ];

  const freshnessOptions = [
    { value: 0, label: 'Any age' },
    { value: 7, label: 'This week' },
    { value: 30, label: 'This month' },
    { value: 90, label: 'This quarter' },
    { value: 365, label: 'This year' },
  ];

  function handleShowIssueList(type) {
    dispatch('showIssueList', { type });
  }

  function handleShowSiteStats() {
    dispatch('showSiteStats');
  }

  function handleDeleteData() {
    showDeleteConfirm = true;
  }

  function confirmDelete() {
    localStorage.clear();
    resetIssues();
    resetUser();
    window.location.reload();
  }

  function cancelDelete() {
    showDeleteConfirm = false;
  }

  onMount(async () => {
    try {
      // Fetch preferences, stats, and config in parallel
      const [prefsResult, statsResult, configResult] = await Promise.all([
        getPreferences($userId),
        getStats($userId),
        getConfig()
      ]);
      preferences = prefsResult;
      stats = statsResult;
      languages = preferences.languages || [];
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
      // Build list of valid language names (github_name and github_names)
      validLanguages = (configResult.languages || []).flatMap(lang => {
        const names = [];
        if (lang.github_name) names.push(lang.github_name.toLowerCase());
        if (lang.github_names) names.push(...lang.github_names.map(n => n.toLowerCase()));
        if (lang.label) names.push(lang.label.toLowerCase());
        return names;
      });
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
    const isValid = validLanguages.includes(inputLower);

    if (!isValid && validLanguages.length > 0) {
      // Try to find a close match for helpful error message
      const closeMatch = validLanguages.find(v => v.startsWith(inputLower) || inputLower.startsWith(v));
      if (closeMatch) {
        const suggestion = closeMatch.charAt(0).toUpperCase() + closeMatch.slice(1);
        languageError = $t('profile.validation.unknownLanguageDidYouMean', { input, suggestion });
      } else {
        languageError = $t('profile.validation.unknownLanguage', { input });
      }
      return;
    }

    // Use proper casing from GitHub
    const properName = input.charAt(0).toUpperCase() + input.slice(1);

    if (!languages.some(l => l.toLowerCase() === inputLower)) {
      languages = [...languages, properName];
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

  async function savePreferences() {
    saving = true;
    try {
      await updatePreferences($userId, {
        languages,
        human_languages: humanLanguages,
        frameworks,
        organizations: preferences?.organizations || [],
        issue_age_preference: issueAgePreference,
        min_repo_stars: minRepoStars,
        tag_weights: preferences?.tag_weights || {}
      });
      // Clear issue queue so new filters take effect
      resetIssues();
      // Refresh stats to show updated filter counts
      stats = await getStats($userId);
    } catch (e) {
      console.error('Failed to save preferences:', e);
    } finally {
      saving = false;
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

  async function removeFavorite(itemType, itemName) {
    await favorites.remove(itemType, itemName);
    // Clear issue queue so changes take effect
    resetIssues();
  }

  async function removeBlock(itemType, itemName) {
    await blocks.remove(itemType, itemName);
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
  {:else if activeTab === 'settings'}
    <!-- Settings Tab Content -->
    <section class="section">
      <h3>{$t('profile.userInfo')}</h3>
      <div class="info-card">
        <div class="info-row">
          <span class="label">{$t('profile.userId')}</span>
          <span class="value">{$userId}</span>
        </div>
      </div>
    </section>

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
          <img
            src="https://github.com/{$userPreferences.githubUsername}.png?size=80"
            alt="{$userPreferences.githubUsername}'s avatar"
            class="account-avatar"
          />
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
            {lang}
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
          <label for="vibrancy">{$t('profile.githubStars')}</label>
          <select id="vibrancy" bind:value={minRepoStars} on:change={handleVibrancyChange}>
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
                  <span class="list-item-name">{item.item_name}</span>
                  <button class="list-item-remove" on:click={() => removeFavorite('repo', item.item_name)} aria-label="Remove {item.item_name} from favorites">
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
                  <span class="list-item-name">{item.item_name}</span>
                  <button class="list-item-remove" on:click={() => removeFavorite('org', item.item_name)} aria-label="Remove {item.item_name} from favorites">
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
                  <span class="list-item-name">{item.item_name}</span>
                  <button class="list-item-remove" on:click={() => removeBlock('repo', item.item_name)}>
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
                  <span class="list-item-name">{item.item_name}</span>
                  <button class="list-item-remove" on:click={() => removeBlock('org', item.item_name)}>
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
        <button class="stat stat-clickable" on:click={() => handleShowIssueList('available')}>
          <span class="stat-value">{stats?.remaining?.available ?? '-'}</span>
          <span class="stat-label">{$t('profile.availableToSwipe')}</span>
        </button>
        <button class="stat stat-clickable" on:click={() => handleShowIssueList('filtered')}>
          <span class="stat-value">{stats?.remaining?.filtered ?? '-'}</span>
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
      <div class="confirm-actions">
        <button class="cancel-btn" on:click={cancelDelete}>{$t('profile.resetCancel')}</button>
        <button class="confirm-delete-btn" on:click={confirmDelete}>{$t('profile.resetConfirm')}</button>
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

  .info-card {
    background: var(--bg-card);
    border-radius: 12px;
    padding: 16px;
  }

  .info-row {
    display: flex;
    justify-content: space-between;
  }

  .label {
    color: var(--text-secondary);
  }

  .value {
    color: var(--text-primary);
    font-weight: 500;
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

  .account-avatar {
    width: 40px;
    height: 40px;
    border-radius: 50%;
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
