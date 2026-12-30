<script>
  import { t } from '../i18n/index.js';
</script>

<div class="about">
  <h2>{$t('about.title')}</h2>

  <section class="section">
    <h3>{$t('about.whatIs')}</h3>
    <p>{$t('about.whatIsDesc')}</p>
    <p>{$t('onboarding.github.optional')}</p>
  </section>

  <section class="section">
    <h3>{$t('about.howItWorks')}</h3>
    <div class="how-to">
      <div class="step">
        <span class="gesture">👈</span>
        <span class="action">{$t('about.swipeLeft')}</span>
      </div>
      <div class="step">
        <span class="gesture">👉</span>
        <span class="action">{$t('about.swipeRight')}</span>
      </div>
      <div class="step">
        <span class="gesture">👆</span>
        <span class="action">{$t('about.tapDetails')}</span>
      </div>
    </div>
  </section>

  <section class="section">
    <h3>{$t('about.keyboard')}</h3>
    <div class="shortcuts">
      <div class="shortcut">
        <span class="key">←</span> {$t('common.or')} <span class="key">A</span>
        <span class="desc">{$t('about.keySkip')}</span>
      </div>
      <div class="shortcut">
        <span class="key">→</span> {$t('common.or')} <span class="key">D</span>
        <span class="desc">{$t('about.keySave')}</span>
      </div>
      <div class="shortcut">
        <span class="key">↑</span> {$t('common.or')} <span class="key">W</span>
        <span class="desc">{$t('about.keyDetails')}</span>
      </div>
      <div class="shortcut">
        <span class="key">Esc</span>
        <span class="desc">{$t('about.keyClose')}</span>
      </div>
    </div>
    <p class="data-note">{$t('about.keyboardNote')}</p>
  </section>

  <section class="section">
    <h3>{$t('about.whyContribute')}</h3>
    <ul>
      <li><strong>Learn</strong> - {$t('about.whyLearn')}</li>
      <li><strong>Portfolio</strong> - {$t('about.whyPortfolio')}</li>
      <li><strong>Community</strong> - {$t('about.whyCommunity')}</li>
      <li><strong>Impact</strong> - {$t('about.whyImpact')}</li>
    </ul>
  </section>

  <section class="section">
    <h3>{$t('about.tips')}</h3>
    <ul>
      <li>{$t('about.tip1')}</li>
      <li>{$t('about.tip2')}</li>
      <li>{$t('about.tip3')}</li>
      <li>{$t('about.tip4')}</li>
      <li>{$t('about.tip5')}</li>
    </ul>
  </section>

  <section class="section">
    <h3>{$t('about.labels')}</h3>
    <div class="labels">
      <span class="label">good first issue</span>
      <span class="label">help wanted</span>
      <span class="label">beginner-friendly</span>
      <span class="label">first-timers-only</span>
      <span class="label">easy</span>
    </div>
  </section>

  <section class="section">
    <h3>{$t('about.filtering')}</h3>
    <p>{$t('about.filteringDesc')}</p>
    <ul>
      <li><strong>{$t('profile.projectStars')}</strong> - {$t('about.filterSize')}</li>
      <li><strong>{$t('profile.issueFreshness')}</strong> - {$t('about.filterFreshness')}</li>
      <li><strong>{$t('profile.programmingLanguages')}</strong> - {$t('about.filterLangs')}</li>
      <li><strong>{$t('profile.readingLanguages')}</strong> - {$t('about.filterReading')}</li>
    </ul>
    <p class="data-note">{$t('about.filterNote')}</p>
  </section>

  <section class="section">
    <h3>{$t('about.favoritesBlocks')}</h3>
    <p>{$t('about.favoritesBlocksDesc')}</p>
    <ul>
      <li><strong>❤️ Favorites</strong> - {$t('about.favoritesExplain')}</li>
      <li><strong>🚫 Blocks</strong> - {$t('about.blocksExplain')}</li>
    </ul>
    <p class="data-note">{$t('about.manageFavoritesBlocks')}</p>
  </section>

  <section class="section">
    <h3>{$t('about.yourData')}</h3>
    <p>{$t('about.yourDataDesc')}</p>
    <ul>
      <li><strong>Anonymous ID</strong> - {$t('about.dataId')}</li>
      <li><strong>Preferences</strong> - {$t('about.dataPrefs')}</li>
      <li><strong>Swipe history</strong> - {$t('about.dataHistory')}</li>
      <li><strong>{$t('onboarding.github.placeholder')}</strong> - {$t('about.dataGithub')}</li>
    </ul>
    <p class="data-note">{$t('about.dataNote')}</p>
  </section>

  <section class="section credits">
    <p>
      {$t('about.credits')}<br/>
      {$t('about.creditsSource')}
    </p>
  </section>
</div>

<style>
  .about {
    height: 100%;
    padding: 20px;
    overflow-y: auto;
  }

  h2 {
    font-size: 28px;
    margin-bottom: 24px;
    color: var(--text-primary);
  }

  .section {
    margin-bottom: 28px;
  }

  h3 {
    font-size: 18px;
    font-weight: 600;
    margin-bottom: 12px;
    color: var(--text-primary);
  }

  p {
    font-size: 15px;
    line-height: 1.6;
    color: var(--text-secondary);
  }

  ul {
    padding-left: 20px;
    font-size: 15px;
    line-height: 1.8;
    color: var(--text-secondary);
  }

  li strong {
    color: var(--text-primary);
  }

  .how-to {
    display: flex;
    flex-direction: column;
    gap: 12px;
  }

  .step {
    display: flex;
    align-items: center;
    gap: 12px;
    font-size: 15px;
  }

  .gesture {
    font-size: 28px;
  }

  .action {
    color: var(--text-secondary);
  }

  .labels {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
  }

  .label {
    padding: 6px 12px;
    background: var(--bg-tertiary);
    border-radius: 16px;
    font-size: 14px;
    color: var(--text-secondary);
  }

  .credits {
    border-top: 1px solid var(--border-color);
    padding-top: 20px;
    margin-top: 32px;
  }

  .credits p {
    font-size: 14px;
    color: var(--text-tertiary);
    text-align: center;
  }

  .data-note {
    margin-top: 12px;
    font-size: 15px;
  }

  .shortcuts {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .shortcut {
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 15px;
    color: var(--text-secondary);
  }

  .key {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-width: 28px;
    height: 28px;
    padding: 0 8px;
    background: var(--bg-tertiary);
    border: 1px solid var(--border-color);
    border-radius: 6px;
    font-size: 14px;
    font-weight: 500;
    color: var(--text-primary);
  }

  .shortcut .desc {
    margin-left: auto;
    color: var(--text-tertiary);
  }
</style>
