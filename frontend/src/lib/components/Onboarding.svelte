<script>
  import { onMount } from 'svelte';
  import { getConfig, lookupGitHubProfile } from '../api/client.js';
  import { t, locale, locales, setLocale } from '../i18n/index.js';
  import { completeOnboarding } from '../stores/user.js';

  let saving = false;
  let saveFailed = false;

  let step = 0; // Start at step 0 (welcome screen)
  const totalSteps = 5; // Welcome, Languages, GitHub, Programming, Frameworks
  let configLoaded = false;

  // Selected values
  let selectedSkills = [];
  let selectedLanguages = [];
  let selectedFrameworks = {}; // Now keyed by language: { python: ['django'], rust: ['tokio'] }
  let selectedHumanLanguages = [getBaseLanguage($locale)]; // Default to current app language
  let customLanguage = ''; // For "Other" option
  let customLanguages = []; // Custom languages added by user

  // Extract base language code from locale (e.g., 'en-GB' -> 'en', 'de' -> 'de')
  function getBaseLanguage(loc) {
    return loc?.split('-')[0] || 'en';
  }

  // GitHub account state
  let githubUsername = '';
  let githubLookupState = 'idle'; // 'idle' | 'loading' | 'success' | 'error'
  let githubError = '';
  let githubProfile = null; // { username, avatar_url, languages, skills, stats }

  // Config-driven options (fetched from API)
  let skills = [];
  let languages = [];
  let frameworkMap = {};
  let humanLanguages = [];
  let limits = { maxLanguages: 5, maxFrameworksPerLanguage: 5 };

  // Fallback defaults in case API fails
  const defaultSkills = [
    { id: 'docs', label: 'Writing docs', icon: '📝' },
    { id: 'code', label: 'Coding fixes', icon: '💻' },
    { id: 'testing', label: 'Testing / QA', icon: '🧪' },
    { id: 'design', label: 'UI / Design', icon: '🎨' },
    { id: 'triage', label: 'Bug triage', icon: '🔍' },
    { id: 'review', label: 'Code review', icon: '👀' },
  ];

  const defaultLanguages = [
    { id: 'python', label: 'Python', color: '#3776ab' },
    { id: 'javascript', label: 'JavaScript', color: '#f7df1e' },
    { id: 'typescript', label: 'TypeScript', color: '#3178c6' },
    { id: 'rust', label: 'Rust', color: '#dea584' },
    { id: 'go', label: 'Go', color: '#00add8' },
    { id: 'java', label: 'Java', color: '#b07219' },
    { id: 'ruby', label: 'Ruby', color: '#cc342d' },
    { id: 'cpp', label: 'C / C++', color: '#f34b7d' },
    { id: 'csharp', label: 'C#', color: '#178600' },
    { id: 'php', label: 'PHP', color: '#4f5d95' },
    { id: 'swift', label: 'Swift', color: '#fa7343' },
    { id: 'kotlin', label: 'Kotlin', color: '#a97bff' },
  ];

  const defaultHumanLanguages = [
    { id: 'en', label: 'English' },
    { id: 'zh', label: 'Chinese' },
    { id: 'es', label: 'Spanish' },
    { id: 'pt', label: 'Portuguese' },
    { id: 'fr', label: 'French' },
    { id: 'de', label: 'German' },
    { id: 'ja', label: 'Japanese' },
    { id: 'ko', label: 'Korean' },
    { id: 'ru', label: 'Russian' },
    { id: 'pl', label: 'Polish' },
    { id: 'uk', label: 'Ukrainian' },
    { id: 'vi', label: 'Vietnamese' },
    { id: 'id', label: 'Indonesian' },
    { id: 'cy', label: 'Welsh' },
  ];

  onMount(async () => {
    try {
      const config = await getConfig();
      skills = config.skills || defaultSkills;
      languages = config.languages || defaultLanguages;
      frameworkMap = config.frameworks || {};
      humanLanguages = config.humanLanguages || defaultHumanLanguages;
      limits = config.limits || { maxLanguages: 5, maxFrameworksPerLanguage: 5 };
      configLoaded = true;
    } catch (e) {
      console.error('Failed to load config, using defaults:', e);
      skills = defaultSkills;
      languages = defaultLanguages;
      frameworkMap = {};
      humanLanguages = defaultHumanLanguages;
      limits = { maxLanguages: 5, maxFrameworksPerLanguage: 5 };
      configLoaded = true;
    }
  });

  // Total selected languages (config + custom)
  $: totalSelectedLanguages = selectedLanguages.length + customLanguages.length;
  $: canAddMoreLanguages = totalSelectedLanguages < limits.maxLanguages;

  // Get frameworks grouped by selected language
  function getFrameworksByLanguage(langs) {
    const result = {};
    for (const lang of langs) {
      const frameworks = frameworkMap[lang] || [];
      if (frameworks.length > 0) {
        result[lang] = frameworks;
      }
    }
    return result;
  }

  $: frameworksByLanguage = getFrameworksByLanguage(selectedLanguages);
  $: hasAnyFrameworks = Object.keys(frameworksByLanguage).length > 0;

  function toggleSkill(id) {
    if (selectedSkills.includes(id)) {
      selectedSkills = selectedSkills.filter(s => s !== id);
    } else {
      selectedSkills = [...selectedSkills, id];
    }
  }

  function toggleLanguage(id) {
    if (selectedLanguages.includes(id)) {
      selectedLanguages = selectedLanguages.filter(l => l !== id);
      // Also remove frameworks for this language
      const { [id]: removed, ...rest } = selectedFrameworks;
      selectedFrameworks = rest;
    } else if (canAddMoreLanguages) {
      selectedLanguages = [...selectedLanguages, id];
    }
  }

  function toggleFramework(langId, fwId) {
    const current = selectedFrameworks[langId] || [];
    if (current.includes(fwId)) {
      selectedFrameworks = {
        ...selectedFrameworks,
        [langId]: current.filter(f => f !== fwId)
      };
    } else if (current.length < limits.maxFrameworksPerLanguage) {
      selectedFrameworks = {
        ...selectedFrameworks,
        [langId]: [...current, fwId]
      };
    }
  }

  function addCustomLanguage() {
    const trimmed = customLanguage.trim();
    if (!trimmed || !canAddMoreLanguages) return;

    // Check if it matches an existing language (case-insensitive)
    const matchingLang = languages.find(l =>
      [l.label, l.id, ...(l.aliases || []), l.github_name, ...(l.github_names || [])]
        .some(name => name?.toLowerCase() === trimmed.toLowerCase())
    );

    if (matchingLang) {
      // Select the existing language instead of adding a custom one
      if (!selectedLanguages.includes(matchingLang.id)) {
        selectedLanguages = [...selectedLanguages, matchingLang.id];
      }
      customLanguage = '';
      return;
    }

    // Check if already in custom languages (case-insensitive)
    const alreadyCustom = customLanguages.some(l => l.toLowerCase() === trimmed.toLowerCase());
    if (!alreadyCustom) {
      customLanguages = [...customLanguages, trimmed];
    }
    customLanguage = '';
  }

  function removeCustomLanguage(lang) {
    customLanguages = customLanguages.filter(l => l !== lang);
  }

  function getLangLabel(id) {
    const lang = languages.find(l => l.id === id);
    return lang?.label || id;
  }

  function toggleHumanLanguage(id) {
    if (selectedHumanLanguages.includes(id)) {
      // Don't allow deselecting the last language
      if (selectedHumanLanguages.length > 1) {
        selectedHumanLanguages = selectedHumanLanguages.filter(l => l !== id);
      }
    } else {
      selectedHumanLanguages = [...selectedHumanLanguages, id];
    }
  }

  async function lookupGitHub() {
    if (!githubUsername.trim()) return;

    githubLookupState = 'loading';
    githubError = '';

    try {
      const profile = await lookupGitHubProfile(githubUsername.trim());
      githubProfile = profile;
      githubLookupState = 'success';

      // Pre-fill languages from GitHub (they're already gitafix IDs)
      if (profile.languages && profile.languages.length > 0) {
        selectedLanguages = [...profile.languages];
      }

      // Pre-fill skills from GitHub
      if (profile.skills && profile.skills.length > 0) {
        selectedSkills = [...profile.skills];
      }
    } catch (err) {
      githubLookupState = 'error';
      if (err.code === 'user_not_found') {
        githubError = "Couldn't find that username";
      } else if (err.code === 'rate_limited') {
        githubError = "GitHub is busy, try again in a minute";
      } else {
        githubError = "Unable to connect to GitHub";
      }
    }
  }

  function clearGitHub() {
    githubUsername = '';
    githubProfile = null;
    githubLookupState = 'idle';
    githubError = '';
  }

  function nextStep() {
    if (step < totalSteps - 1) {
      step++;
    } else {
      complete();
    }
  }

  function prevStep() {
    saveFailed = false;
    if (step > 0) {
      step--;
    }
  }

  async function complete() {
    if (saving) return;
    saving = true;
    saveFailed = false;
    try {
      await completeOnboarding({
        skills: selectedSkills,
        languages: [...selectedLanguages, ...customLanguages],
        frameworks: Object.values(selectedFrameworks).flat(),
        humanLanguages: selectedHumanLanguages,
        githubUsername: githubProfile?.username || null,
      });
    } catch {
      saveFailed = true;
    } finally {
      saving = false;
    }
  }

  // Step 0 (welcome) can always proceed
  // Step 1 requires at least one human language selected
  // Step 2 requires at least one skill
  // Step 3 requires at least one programming language (config or custom)
  // Step 4 can always proceed (frameworks are optional)
  $: canProceed = step === 0 ? true :
                  step === 1 ? selectedHumanLanguages.length > 0 :
                  step === 2 ? selectedSkills.length > 0 :
                  step === 3 ? totalSelectedLanguages > 0 :
                  true;

  async function handleLocaleChange(event) {
    const newLocale = event.target.value;
    // Reset select to current locale while loading (in case it fails)
    event.target.value = $locale;
    await setLocale(newLocale);

    // Update reading language selection to match the new app language
    const baseLang = getBaseLanguage(newLocale);
    if (!selectedHumanLanguages.includes(baseLang)) {
      selectedHumanLanguages = [baseLang];
    }
  }
</script>

<div class="onboarding">
  {#if !configLoaded}
    <div class="loading">
      <p>{$t('common.loading')}</p>
    </div>
  {:else}
  <div class="progress">
    {#each Array(totalSteps) as _, i}
      <div class="progress-dot" class:active={i <= step} class:current={i === step}></div>
    {/each}
  </div>

  {#if step === 0}
    <!-- Welcome screen -->
    <div class="step welcome-step">
      <div class="welcome-header">
        <div class="welcome-icon">👋</div>
        <div class="locale-selector">
          <select value={$locale} on:change={handleLocaleChange}>
            {#each Object.entries(locales) as [code, name]}
              <option value={code}>{name}</option>
            {/each}
          </select>
        </div>
      </div>
      <h1>{$t('welcome.title')}</h1>
      <p class="subtitle">{$t('welcome.subtitle')}</p>

      <div class="welcome-content">
        <div class="welcome-section">
          <h2>{$t('welcome.whatIs')}</h2>
          <p>{$t('welcome.whatIsDesc')}</p>
        </div>

        <div class="welcome-section">
          <h2>{$t('welcome.howItWorks')}</h2>
          <div class="how-to-list">
            <div class="how-to-item">
              <span class="gesture">👈</span>
              <span>{$t('welcome.swipeLeft')}</span>
            </div>
            <div class="how-to-item">
              <span class="gesture">👉</span>
              <span>{$t('welcome.swipeRight')}</span>
            </div>
            <div class="how-to-item">
              <span class="gesture">👆</span>
              <span>{$t('welcome.tapToRead')}</span>
            </div>
          </div>
          <p class="keyboard-hint">{$t('welcome.keyboard')}</p>
        </div>
      </div>
    </div>

  {:else if step === 1}
    <div class="step">
      <h1>{$t('onboarding.aboutYou')}</h1>
      <p class="subtitle">{$t('onboarding.selectLanguages')}</p>

      <div class="human-languages-section">
        <div class="human-languages-grid">
          {#each humanLanguages as lang}
            <button
              class="human-lang-btn"
              class:selected={selectedHumanLanguages.includes(lang.id)}
              on:click={() => toggleHumanLanguage(lang.id)}
            >
              {$t('humanLanguages.' + lang.id) || lang.label}
            </button>
          {/each}
        </div>
      </div>

      <div class="section-divider">
        <span>{$t('onboarding.connectAccounts')}</span>
      </div>

      {#if githubLookupState === 'success' && githubProfile}
        <!-- Connected state -->
        <div class="connected-account">
          <img src={githubProfile.avatar_url} alt="" class="avatar" />
          <div class="account-info">
            <span class="account-name">{githubProfile.username}</span>
            <span class="account-detected">
              {#if (githubProfile.languages?.length || 0) === 0}
                {$t('onboarding.github.foundNoLanguages')}
              {:else if (githubProfile.skills?.length || 0) === 0}
                {$t('onboarding.github.foundLanguages', { count: githubProfile.languages.length })}
              {:else}
                {$t('onboarding.github.foundLanguagesAndSkills', {
                  languages: githubProfile.languages.length,
                  skills: githubProfile.skills.join(', ')
                })}
              {/if}
            </span>
          </div>
          <button class="btn-remove" on:click={clearGitHub} title="Remove">
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
              <line x1="18" y1="6" x2="6" y2="18"></line>
              <line x1="6" y1="6" x2="18" y2="18"></line>
            </svg>
          </button>
        </div>
      {:else}
        <!-- Add account state -->
        <div class="add-account-section">
          <div class="platform-input">
            <div class="github-icon">
              <svg width="20" height="20" viewBox="0 0 24 24" fill="currentColor">
                <path d="M12 0C5.374 0 0 5.373 0 12c0 5.302 3.438 9.8 8.207 11.387.599.111.793-.261.793-.577v-2.234c-3.338.726-4.033-1.416-4.033-1.416-.546-1.387-1.333-1.756-1.333-1.756-1.089-.745.083-.729.083-.729 1.205.084 1.839 1.237 1.839 1.237 1.07 1.834 2.807 1.304 3.492.997.107-.775.418-1.305.762-1.604-2.665-.305-5.467-1.334-5.467-5.931 0-1.311.469-2.381 1.236-3.221-.124-.303-.535-1.524.117-3.176 0 0 1.008-.322 3.301 1.23A11.509 11.509 0 0112 5.803c1.02.005 2.047.138 3.006.404 2.291-1.552 3.297-1.23 3.297-1.23.653 1.653.242 2.874.118 3.176.77.84 1.235 1.911 1.235 3.221 0 4.609-2.807 5.624-5.479 5.921.43.372.823 1.102.823 2.222v3.293c0 .319.192.694.801.576C20.566 21.797 24 17.3 24 12c0-6.627-5.373-12-12-12z"/>
              </svg>
            </div>
            <input
              type="text"
              bind:value={githubUsername}
              placeholder={$t('onboarding.github.placeholder')}
              class="username-input"
              class:error={githubLookupState === 'error'}
              on:keydown={(e) => e.key === 'Enter' && lookupGitHub()}
            />
            <button
              class="btn-lookup"
              on:click={lookupGitHub}
              disabled={!githubUsername.trim() || githubLookupState === 'loading'}
            >
              {#if githubLookupState === 'loading'}
                <span class="spinner"></span>
              {:else}
                {$t('onboarding.github.lookUp')}
              {/if}
            </button>
          </div>
          {#if githubError}
            <p class="error-message">{githubError}</p>
          {/if}
        </div>

        <!-- GitHub explanation -->
        <div class="github-explanation">
          <p class="explanation-header">{$t('onboarding.github.whyConnect')}</p>
          <ul class="explanation-list benefits">
            <li>{$t('onboarding.github.benefit1')}</li>
            <li>{$t('onboarding.github.benefit2')}</li>
            <li>{$t('onboarding.github.benefit3')}</li>
          </ul>
          <p class="explanation-header not-used">{$t('onboarding.github.notUsedFor')}</p>
          <ul class="explanation-list">
            <li>{$t('onboarding.github.notUsed1')}</li>
            <li>{$t('onboarding.github.notUsed2')}</li>
            <li>{$t('onboarding.github.notUsed3')}</li>
          </ul>
        </div>

        <div class="platform-hint">
          <span class="hint-label">{$t('onboarding.comingSoon')}</span> {$t('onboarding.comingSoonPlatforms')}
        </div>
      {/if}
    </div>

  {:else if step === 2}
    <div class="step">
      <h1>{$t('onboarding.whatEnjoy')}</h1>
      <p class="subtitle">{$t('onboarding.selectContributions')}</p>

      <div class="options skills-grid">
        {#each skills as skill}
          <button
            class="option-btn"
            class:selected={selectedSkills.includes(skill.id)}
            on:click={() => toggleSkill(skill.id)}
          >
            <span class="option-icon">{skill.icon}</span>
            <span class="option-label">{$t('skills.' + skill.id) || skill.label}</span>
          </button>
        {/each}
      </div>
    </div>

  {:else if step === 3}
    <div class="step">
      <h1>{$t('onboarding.languagesKnow')}</h1>
      <p class="subtitle">{$t('onboarding.selectUpTo', { max: limits.maxLanguages, current: totalSelectedLanguages })}</p>

      {#if customLanguages.length > 0}
        <div class="selected-custom">
          {#each customLanguages as lang}
            <span class="custom-tag">
              {lang}
              <button class="remove-custom" on:click={() => removeCustomLanguage(lang)}>×</button>
            </span>
          {/each}
        </div>
      {/if}

      <div class="options languages-grid">
        {#each languages as lang}
          <button
            class="option-btn language-btn"
            class:selected={selectedLanguages.includes(lang.id)}
            class:disabled={!selectedLanguages.includes(lang.id) && !canAddMoreLanguages}
            on:click={() => toggleLanguage(lang.id)}
            style="--lang-color: {lang.color}"
          >
            <span class="lang-pip"></span>
            <span class="option-label">{lang.label}</span>
          </button>
        {/each}
      </div>

      <div class="other-language">
        <input
          type="text"
          bind:value={customLanguage}
          placeholder={$t('onboarding.otherLanguage')}
          disabled={!canAddMoreLanguages}
          on:keydown={(e) => e.key === 'Enter' && addCustomLanguage()}
        />
        <button
          class="btn-add"
          on:click={addCustomLanguage}
          disabled={!customLanguage.trim() || !canAddMoreLanguages}
        >
          {$t('common.add')}
        </button>
      </div>
    </div>

  {:else if step === 4}
    <div class="step">
      <h1>{$t('onboarding.frameworks')}</h1>
      <p class="subtitle">{$t('onboarding.frameworksOptional', { max: limits.maxFrameworksPerLanguage })}</p>

      {#if !hasAnyFrameworks}
        <p class="no-frameworks">{$t('onboarding.noFrameworks')}</p>
      {:else}
        <div class="frameworks-by-language">
          {#each Object.entries(frameworksByLanguage) as [langId, frameworks]}
            <div class="framework-group">
              <h2 class="framework-group-title">{getLangLabel(langId)}</h2>
              <div class="framework-chips">
                {#each frameworks as fw}
                  {@const isSelected = (selectedFrameworks[langId] || []).includes(fw.id)}
                  {@const currentCount = (selectedFrameworks[langId] || []).length}
                  <button
                    class="framework-chip"
                    disabled={saving}
                    class:selected={isSelected}
                    class:disabled={!isSelected && currentCount >= limits.maxFrameworksPerLanguage}
                    on:click={() => toggleFramework(langId, fw.id)}
                  >
                    {fw.label}
                  </button>
                {/each}
              </div>
            </div>
          {/each}
        </div>
      {/if}
    </div>
  {/if}

  {#if saveFailed}
    <p role="alert">{$t('onboarding.saveFailed')}</p>
  {/if}
  <div class="actions">
    {#if step > 0}
      <button class="btn-back" disabled={saving} on:click={prevStep}>{$t('common.back')}</button>
    {/if}

    <button
      class="btn-next"
      on:click={nextStep}
      disabled={!canProceed || saving}
    >
      {#if saving}
        {$t('common.loading')}
      {:else if saveFailed}
        {$t('common.retry')}
      {:else}
        {step === totalSteps - 1 ? $t('onboarding.letsGo') : step === 0 ? $t('welcome.getStarted') : $t('common.continue')}
      {/if}
    </button>
  </div>
  {/if}
</div>

<style>
  .onboarding {
    height: 100%;
    display: flex;
    flex-direction: column;
    padding: 20px;
    padding-bottom: env(safe-area-inset-bottom, 20px);
  }

  .loading {
    flex: 1;
    display: flex;
    align-items: center;
    justify-content: center;
    color: var(--text-tertiary);
  }

  .progress {
    display: flex;
    justify-content: center;
    gap: 8px;
    margin-bottom: 32px;
  }

  .progress-dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--border-color);
    transition: all 0.3s;
  }

  .progress-dot.active {
    background: var(--text-primary);
  }

  .progress-dot.current {
    width: 24px;
    border-radius: 4px;
  }

  .step {
    flex: 1;
    display: flex;
    flex-direction: column;
    align-items: center;
    overflow-y: auto;
  }

  h1 {
    font-size: 28px;
    font-weight: 600;
    color: var(--text-primary);
    margin-bottom: 8px;
    text-align: center;
  }

  .subtitle {
    font-size: 15px;
    color: var(--text-tertiary);
    margin-bottom: 32px;
    text-align: center;
  }

  .options {
    display: flex;
    flex-wrap: wrap;
    gap: 12px;
    justify-content: center;
    max-width: 400px;
    width: 100%;
  }

  .skills-grid {
    gap: 12px;
  }

  .languages-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(130px, 1fr));
    gap: 10px;
    width: 100%;
  }

  .option-btn {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 12px 16px;
    background: var(--bg-secondary);
    border: 2px solid var(--border-color);
    border-radius: 10px;
    color: var(--text-secondary);
    font-size: 15px;
    cursor: pointer;
    transition: all 0.2s;
  }

  .option-btn:hover {
    border-color: var(--text-muted);
    color: var(--text-primary);
  }

  .option-btn.selected {
    border-color: var(--text-primary);
    background: var(--bg-tertiary);
    color: var(--text-primary);
  }

  .option-icon {
    font-size: 20px;
  }

  .language-btn {
    justify-content: flex-start;
    width: 100%;
  }

  .lang-pip {
    width: 10px;
    height: 10px;
    border-radius: 50%;
    background: var(--lang-color);
    flex-shrink: 0;
  }

  .no-frameworks {
    color: var(--text-tertiary);
    font-size: 15px;
    text-align: center;
    margin-top: 20px;
  }

  /* Disabled state for buttons at limit */
  .option-btn.disabled,
  .framework-chip.disabled {
    opacity: 0.4;
    cursor: not-allowed;
  }

  /* Custom language tags */
  .selected-custom {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    margin-bottom: 16px;
    justify-content: center;
  }

  .custom-tag {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 6px 10px;
    background: var(--bg-tertiary);
    border: 1px solid var(--border-color);
    border-radius: 16px;
    color: var(--text-secondary);
    font-size: 14px;
  }

  .remove-custom {
    background: none;
    border: none;
    color: var(--text-secondary);
    cursor: pointer;
    font-size: 18px;
    line-height: 1;
    padding: 0;
  }

  .remove-custom:hover {
    color: var(--color-skip);
  }

  /* Other language input */
  .other-language {
    display: flex;
    gap: 8px;
    margin-top: 20px;
    max-width: 300px;
    width: 100%;
  }

  .other-language input {
    flex: 1;
    padding: 10px 14px;
    background: var(--bg-secondary);
    border: 2px solid var(--border-color);
    border-radius: 8px;
    color: var(--text-primary);
    font-size: 15px;
  }

  .other-language input:focus {
    outline: none;
    border-color: var(--text-secondary);
  }

  .other-language input:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  .other-language input::placeholder {
    color: var(--text-tertiary);
  }

  .btn-add {
    padding: 10px 16px;
    background: var(--text-primary);
    border: none;
    border-radius: 8px;
    color: var(--bg-primary);
    font-size: 15px;
    font-weight: 500;
    cursor: pointer;
  }

  .btn-add:hover:not(:disabled) {
    opacity: 0.9;
  }

  .btn-add:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  /* Frameworks grouped by language */
  .frameworks-by-language {
    display: flex;
    flex-direction: column;
    gap: 24px;
    width: 100%;
    max-width: 450px;
  }

  .framework-group {
    text-align: left;
  }

  .framework-group-title {
    font-size: 15px;
    font-weight: 600;
    color: var(--text-secondary);
    margin-bottom: 10px;
    padding-left: 4px;
  }

  .framework-chips {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
  }

  .framework-chip {
    padding: 8px 14px;
    background: var(--bg-secondary);
    border: 2px solid var(--border-color);
    border-radius: 8px;
    color: var(--text-secondary);
    font-size: 14px;
    cursor: pointer;
    transition: all 0.2s;
  }

  .framework-chip:hover:not(.disabled) {
    border-color: var(--text-muted);
    color: var(--text-primary);
  }

  .framework-chip.selected {
    border-color: var(--text-primary);
    background: var(--bg-tertiary);
    color: var(--text-primary);
  }

  .actions {
    display: flex;
    gap: 12px;
    margin-top: auto;
    padding-top: 24px;
    padding-bottom: 20px;
  }

  .btn-back {
    flex: 1;
    padding: 14px 24px;
    background: transparent;
    border: 1px solid var(--border-color);
    border-radius: 10px;
    color: var(--text-secondary);
    font-size: 16px;
    font-weight: 500;
    cursor: pointer;
    transition: all 0.2s;
  }

  .btn-back:hover {
    border-color: var(--text-muted);
    color: var(--text-primary);
  }

  .btn-next {
    flex: 2;
    padding: 14px 24px;
    background: var(--text-primary);
    border: none;
    border-radius: 10px;
    color: var(--bg-primary);
    font-size: 16px;
    font-weight: 500;
    cursor: pointer;
    transition: all 0.2s;
  }

  .btn-next:hover:not(:disabled) {
    opacity: 0.9;
  }

  .btn-next:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  /* Step 0 - Human language selection */
  .human-languages-section {
    max-width: 400px;
    width: 100%;
    margin-bottom: 24px;
  }

  .human-languages-grid {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    justify-content: center;
  }

  .human-lang-btn {
    padding: 8px 16px;
    background: var(--bg-secondary);
    border: 2px solid var(--border-color);
    border-radius: 20px;
    color: var(--text-secondary);
    font-size: 15px;
    cursor: pointer;
    transition: all 0.2s;
  }

  .human-lang-btn:hover {
    border-color: var(--text-muted);
    color: var(--text-primary);
  }

  .human-lang-btn.selected {
    border-color: var(--text-primary);
    background: var(--bg-tertiary);
    color: var(--text-primary);
  }

  .section-divider {
    display: flex;
    align-items: center;
    width: 100%;
    max-width: 400px;
    margin: 16px 0;
    gap: 12px;
  }

  .section-divider::before,
  .section-divider::after {
    content: '';
    flex: 1;
    height: 1px;
    background: var(--border-color);
  }

  .section-divider span {
    font-size: 13px;
    color: var(--text-tertiary);
    text-transform: uppercase;
    letter-spacing: 0.05em;
  }

  /* Step 0 - Connect accounts */
  .connected-account {
    display: flex;
    align-items: center;
    gap: 12px;
    padding: 16px;
    background: var(--bg-tertiary);
    border: 1px solid var(--border-color);
    border-radius: 12px;
    max-width: 400px;
    width: 100%;
  }

  .avatar {
    width: 48px;
    height: 48px;
    border-radius: 50%;
    background: var(--bg-secondary);
  }

  .account-info {
    flex: 1;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .account-name {
    font-weight: 600;
    color: var(--text-primary);
    font-size: 16px;
  }

  .account-detected {
    font-size: 14px;
    color: var(--text-secondary);
  }

  .btn-remove {
    padding: 8px;
    background: transparent;
    border: none;
    color: var(--text-tertiary);
    cursor: pointer;
    border-radius: 6px;
    transition: all 0.2s;
  }

  .btn-remove:hover {
    background: rgba(239, 68, 68, 0.1);
    color: var(--color-skip);
  }

  .add-account-section {
    display: flex;
    flex-direction: column;
    gap: 12px;
    max-width: 400px;
    width: 100%;
  }

  .platform-input {
    display: flex;
    align-items: center;
    gap: 0;
    background: var(--bg-secondary);
    border: 2px solid var(--border-color);
    border-radius: 10px;
    overflow: hidden;
    transition: border-color 0.2s;
  }

  .platform-input:focus-within {
    border-color: var(--text-secondary);
  }

  .github-icon {
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 0 12px;
    color: var(--text-secondary);
  }

  .username-input {
    flex: 1;
    padding: 12px 0;
    background: transparent;
    border: none;
    color: var(--text-primary);
    font-size: 16px;
    outline: none;
  }

  .username-input::placeholder {
    color: var(--text-tertiary);
  }

  .username-input.error {
    color: var(--color-skip);
  }

  .btn-lookup {
    padding: 12px 16px;
    background: var(--text-primary);
    border: none;
    color: var(--bg-primary);
    font-size: 15px;
    font-weight: 500;
    cursor: pointer;
    transition: background 0.2s;
    min-width: 80px;
  }

  .btn-lookup:hover:not(:disabled) {
    opacity: 0.9;
  }

  .btn-lookup:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  .spinner {
    display: inline-block;
    width: 16px;
    height: 16px;
    border: 2px solid rgba(255,255,255,0.3);
    border-radius: 50%;
    border-top-color: white;
    animation: spin 0.8s linear infinite;
  }

  @keyframes spin {
    to { transform: rotate(360deg); }
  }

  .error-message {
    color: var(--color-skip);
    font-size: 14px;
    margin: 0;
    padding-left: 4px;
  }

  .platform-hint {
    margin-top: 24px;
    padding: 12px 16px;
    background: var(--bg-secondary);
    border-radius: 8px;
    font-size: 14px;
    color: var(--text-tertiary);
  }

  .hint-label {
    color: var(--text-secondary);
  }

  /* Welcome screen styles */
  .welcome-step {
    text-align: center;
  }

  .welcome-header {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 16px;
    margin-bottom: 16px;
  }

  .welcome-icon {
    font-size: 56px;
  }

  .locale-selector select {
    padding: 8px 32px 8px 12px;
    background: var(--bg-secondary);
    border: 1px solid var(--border-color);
    border-radius: 8px;
    color: var(--text-secondary);
    font-size: 14px;
    cursor: pointer;
    appearance: none;
    background-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='12' height='12' viewBox='0 0 12 12'%3E%3Cpath fill='%23888' d='M6 8L1 3h10z'/%3E%3C/svg%3E");
    background-repeat: no-repeat;
    background-position: right 10px center;
  }

  .locale-selector select:hover {
    border-color: var(--text-muted);
    color: var(--text-primary);
  }

  .locale-selector select:focus {
    outline: none;
    border-color: var(--text-secondary);
  }

  .welcome-content {
    max-width: 400px;
    width: 100%;
    text-align: left;
    margin-top: 24px;
  }

  .welcome-section {
    margin-bottom: 24px;
  }

  .welcome-section h2 {
    font-size: 16px;
    font-weight: 600;
    color: var(--text-primary);
    margin-bottom: 8px;
  }

  .welcome-section p {
    font-size: 15px;
    color: var(--text-secondary);
    line-height: 1.5;
  }

  .how-to-list {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .how-to-item {
    display: flex;
    align-items: center;
    gap: 12px;
    font-size: 15px;
    color: var(--text-secondary);
  }

  .how-to-item .gesture {
    font-size: 22px;
  }

  .keyboard-hint {
    margin-top: 12px;
    font-size: 14px;
    color: var(--text-tertiary);
  }

  /* GitHub explanation styles */
  .github-explanation {
    max-width: 400px;
    width: 100%;
    margin-top: 20px;
    padding: 16px;
    background: var(--bg-secondary);
    border-radius: 10px;
    text-align: left;
  }

  .explanation-header {
    font-size: 14px;
    font-weight: 600;
    color: var(--text-primary);
    margin: 0 0 8px 0;
  }

  .explanation-header.not-used {
    margin-top: 12px;
    color: var(--text-tertiary);
  }

  .explanation-list {
    margin: 0;
    padding-left: 20px;
    font-size: 14px;
    color: var(--text-secondary);
    line-height: 1.6;
  }

  .explanation-list.benefits li {
    color: var(--text-secondary);
  }

  .explanation-list li {
    color: var(--text-tertiary);
  }

  @media (min-width: 640px) {
    h1 {
      font-size: 32px;
    }

    .options {
      max-width: 500px;
    }

    .option-btn {
      padding: 14px 20px;
      font-size: 16px;
    }

    .connected-account {
      max-width: 450px;
    }

    .add-account-section {
      max-width: 450px;
    }
  }
</style>
