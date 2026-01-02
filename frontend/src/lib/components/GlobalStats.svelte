<script>
  import { onMount, tick } from 'svelte';
  import { getAdminStats } from '../api/client.js';
  import { t } from '../i18n/index.js';
  import { theme } from '../stores/theme.js';
  import { Chart, registerables } from 'chart.js';

  Chart.register(...registerables);

  const dispatch = createEventDispatcher();
  import { createEventDispatcher } from 'svelte';

  // Get theme-appropriate colors for chart
  function getChartColors() {
    const isDark = $theme === 'dark';
    return {
      text: isDark ? 'rgba(255, 255, 255, 0.8)' : 'rgba(0, 0, 0, 0.8)',
      textMuted: isDark ? 'rgba(255, 255, 255, 0.6)' : 'rgba(0, 0, 0, 0.6)',
      grid: isDark ? 'rgba(255, 255, 255, 0.1)' : 'rgba(0, 0, 0, 0.1)'
    };
  }

  let stats = null;
  let loading = true;
  let error = null;
  let period = 'all';
  let languageChart = null;
  let chartCanvas;

  const periods = ['today', 'week', 'month', 'year', 'all'];

  async function loadStats() {
    loading = true;
    error = null;
    try {
      stats = await getAdminStats(period);
    } catch (e) {
      console.error('Failed to load stats:', e);
      error = e.message;
    } finally {
      loading = false;
      // Wait for DOM to update after loading = false, then render chart
      await tick();
      if (chartCanvas) {
        updateChart();
      }
    }
  }

  function updateChart() {
    if (!stats?.language_save_rates?.length) return;

    const data = stats.language_save_rates.slice(0, 10);
    const labels = data.map(d => d.language);
    const saves = data.map(d => d.saves);
    const skips = data.map(d => d.skips);
    const colors = getChartColors();

    if (languageChart) {
      languageChart.destroy();
    }

    languageChart = new Chart(chartCanvas, {
      type: 'bar',
      data: {
        labels,
        datasets: [
          {
            label: 'Saves',
            data: saves,
            backgroundColor: 'rgba(52, 211, 153, 0.8)',
            borderColor: 'rgb(52, 211, 153)',
            borderWidth: 1
          },
          {
            label: 'Skips',
            data: skips,
            backgroundColor: 'rgba(248, 113, 113, 0.8)',
            borderColor: 'rgb(248, 113, 113)',
            borderWidth: 1
          }
        ]
      },
      options: {
        responsive: true,
        maintainAspectRatio: false,
        plugins: {
          legend: {
            labels: {
              color: colors.text
            }
          }
        },
        scales: {
          x: {
            ticks: { color: colors.textMuted },
            grid: { color: colors.grid }
          },
          y: {
            ticks: { color: colors.textMuted },
            grid: { color: colors.grid }
          }
        }
      }
    });
  }

  function handlePeriodChange(newPeriod) {
    period = newPeriod;
    loadStats();
  }

  function handleBack() {
    dispatch('back');
  }

  function truncateTitle(title, maxLen = 40) {
    if (!title) return '';
    return title.length > maxLen ? title.slice(0, maxLen) + '...' : title;
  }

  onMount(() => {
    loadStats();
    return () => {
      if (languageChart) {
        languageChart.destroy();
      }
    };
  });
</script>

<div class="global-stats">
  <header class="header">
    <button class="back-btn" on:click={handleBack} aria-label="Back to profile">
      <i class="fa-solid fa-arrow-left"></i>
    </button>
    <h2>{$t('siteStats.title')}</h2>
  </header>

  <!-- Period selector hidden for now - uncomment when there's more historical data
  <div class="period-selector">
    {#each periods as p}
      <button
        class="period-btn"
        class:active={period === p}
        on:click={() => handlePeriodChange(p)}
      >
        {$t(`siteStats.period.${p}`)}
      </button>
    {/each}
  </div>
  -->

  {#if loading}
    <div class="loading">{$t('siteStats.loading')}</div>
  {:else if error}
    <div class="error">{$t('siteStats.error')}</div>
  {:else if stats}
    <div class="stats-content">
      <!-- Usage Overview -->
      <section class="section">
        <h3>{$t('siteStats.usageOverview')}</h3>
        <div class="metrics-grid">
          <div class="metric">
            <span class="metric-value">{stats.total_users}</span>
            <span class="metric-label">{$t('siteStats.totalUsers')}</span>
          </div>
          <div class="metric">
            <span class="metric-value">{stats.active_users_today}</span>
            <span class="metric-label">{$t('siteStats.activeToday')}</span>
          </div>
          <div class="metric">
            <span class="metric-value">{stats.active_users_week}</span>
            <span class="metric-label">{$t('siteStats.activeThisWeek')}</span>
          </div>
          <div class="metric">
            <span class="metric-value">{stats.swipes_in_period}</span>
            <span class="metric-label">{$t('siteStats.swipesInPeriod')}</span>
          </div>
          <div class="metric">
            <span class="metric-value">{stats.saves_in_period}</span>
            <span class="metric-label">{$t('siteStats.savesInPeriod')}</span>
          </div>
          <div class="metric highlight">
            <span class="metric-value">{stats.save_rate?.toFixed(1)}%</span>
            <span class="metric-label">{$t('siteStats.saveRate')}</span>
          </div>
        </div>
      </section>

      <!-- Content Overview -->
      <section class="section">
        <h3>{$t('siteStats.contentOverview')}</h3>
        <div class="metrics-grid metrics-grid-2">
          <div class="metric">
            <span class="metric-value">{stats.total_issues?.toLocaleString()}</span>
            <span class="metric-label">{$t('siteStats.totalIssues')}</span>
          </div>
          <div class="metric">
            <span class="metric-value">{stats.open_issues?.toLocaleString()}</span>
            <span class="metric-label">{$t('siteStats.openIssues')}</span>
          </div>
        </div>
      </section>

      <!-- Language Chart -->
      {#if stats.language_save_rates?.length > 0}
        <section class="section">
          <h3>{$t('siteStats.languageSaveRates')}</h3>
          <div class="chart-container">
            <canvas bind:this={chartCanvas}></canvas>
          </div>
        </section>
      {/if}

      <!-- Most Saved Issues -->
      {#if stats.most_saved_issues?.length > 0}
        <section class="section">
          <h3>{$t('siteStats.mostSavedIssues')}</h3>
          <div class="table-container">
            <table>
              <thead>
                <tr>
                  <th>{$t('siteStats.issue')}</th>
                  <th>{$t('siteStats.repo')}</th>
                  <th class="text-right">{$t('siteStats.saves')}</th>
                </tr>
              </thead>
              <tbody>
                {#each stats.most_saved_issues as issue}
                  <tr>
                    <td>
                      <a href={issue.url} target="_blank" rel="noopener noreferrer" class="issue-link">
                        {truncateTitle(issue.title)}
                      </a>
                    </td>
                    <td>
                      <a href={issue.repo_url} target="_blank" rel="noopener noreferrer" class="repo-link">
                        {issue.repo}
                      </a>
                    </td>
                    <td class="count saves">{issue.count}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        </section>
      {/if}

      <!-- Most Skipped Issues -->
      {#if stats.most_skipped_issues?.length > 0}
        <section class="section">
          <h3>{$t('siteStats.mostSkippedIssues')}</h3>
          <div class="table-container">
            <table>
              <thead>
                <tr>
                  <th>{$t('siteStats.issue')}</th>
                  <th>{$t('siteStats.repo')}</th>
                  <th class="text-right">{$t('siteStats.skips')}</th>
                </tr>
              </thead>
              <tbody>
                {#each stats.most_skipped_issues as issue}
                  <tr>
                    <td>
                      <a href={issue.url} target="_blank" rel="noopener noreferrer" class="issue-link">
                        {truncateTitle(issue.title)}
                      </a>
                    </td>
                    <td>
                      <a href={issue.repo_url} target="_blank" rel="noopener noreferrer" class="repo-link">
                        {issue.repo}
                      </a>
                    </td>
                    <td class="count skips">{issue.count}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        </section>
      {/if}

      <!-- Most Popular Repos -->
      {#if stats.most_saved_repos?.length > 0}
        <section class="section">
          <h3>{$t('siteStats.mostPopularRepos')}</h3>
          <div class="table-container">
            <table>
              <thead>
                <tr>
                  <th>{$t('siteStats.repo')}</th>
                  <th class="text-right">{$t('siteStats.saves')}</th>
                </tr>
              </thead>
              <tbody>
                {#each stats.most_saved_repos as repo}
                  <tr>
                    <td>
                      <a href={repo.url} target="_blank" rel="noopener noreferrer" class="repo-link">
                        {repo.name}
                      </a>
                    </td>
                    <td class="count saves">{repo.count}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        </section>
      {/if}

      <!-- Most Active Users -->
      {#if stats.most_active_users?.length > 0}
        <section class="section">
          <h3>{$t('siteStats.mostActiveUsers')}</h3>
          <div class="table-container">
            <table>
              <thead>
                <tr>
                  <th>{$t('siteStats.userId')}</th>
                  <th class="text-right">{$t('siteStats.swipes')}</th>
                  <th class="text-right">{$t('siteStats.saves')}</th>
                </tr>
              </thead>
              <tbody>
                {#each stats.most_active_users as user}
                  <tr>
                    <td class="user-id">{user.user_id}</td>
                    <td class="count">{user.swipe_count}</td>
                    <td class="count saves">{user.save_count}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        </section>
      {/if}

      <!-- Most Favorited -->
      {#if stats.most_favorited_repos?.length > 0}
        <section class="section">
          <h3>{$t('siteStats.mostFavoritedRepos')}</h3>
          <div class="table-container">
            <table>
              <thead>
                <tr>
                  <th>{$t('siteStats.repo')}</th>
                  <th class="text-right">{$t('siteStats.count')}</th>
                </tr>
              </thead>
              <tbody>
                {#each stats.most_favorited_repos as repo}
                  <tr>
                    <td>
                      <a href={repo.url} target="_blank" rel="noopener noreferrer" class="repo-link">
                        {repo.name}
                      </a>
                    </td>
                    <td class="count">{repo.count}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        </section>
      {/if}

      <!-- Most Blocked -->
      {#if stats.most_blocked_repos?.length > 0}
        <section class="section">
          <h3>{$t('siteStats.mostBlockedRepos')}</h3>
          <div class="table-container">
            <table>
              <thead>
                <tr>
                  <th>{$t('siteStats.repo')}</th>
                  <th class="text-right">{$t('siteStats.count')}</th>
                </tr>
              </thead>
              <tbody>
                {#each stats.most_blocked_repos as repo}
                  <tr>
                    <td>
                      <a href={repo.url} target="_blank" rel="noopener noreferrer" class="repo-link">
                        {repo.name}
                      </a>
                    </td>
                    <td class="count skips">{repo.count}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        </section>
      {/if}
    </div>
  {/if}
</div>

<style>
  .global-stats {
    height: 100%;
    padding: 20px;
    overflow-y: auto;
  }

  .header {
    display: flex;
    align-items: center;
    gap: 12px;
    margin-bottom: 20px;
  }

  .back-btn {
    background: none;
    border: none;
    color: var(--text-secondary);
    font-size: 18px;
    cursor: pointer;
    padding: 8px;
    border-radius: 8px;
    transition: all 0.2s;
  }

  .back-btn:hover {
    background: var(--bg-tertiary);
    color: var(--text-primary);
  }

  h2 {
    font-size: 28px;
    color: var(--text-primary);
    margin: 0;
  }

  h3 {
    font-size: 18px;
    color: var(--text-primary);
    margin-bottom: 12px;
  }

  .period-selector {
    display: flex;
    gap: 8px;
    margin-bottom: 24px;
    flex-wrap: wrap;
  }

  .period-btn {
    padding: 8px 16px;
    background: var(--bg-secondary);
    border: 2px solid var(--border-color);
    border-radius: 20px;
    color: var(--text-secondary);
    font-size: 14px;
    cursor: pointer;
    transition: all 0.2s;
  }

  .period-btn:hover {
    border-color: var(--text-muted);
    color: var(--text-primary);
  }

  .period-btn.active {
    border-color: var(--text-primary);
    background: var(--bg-tertiary);
    color: var(--text-primary);
  }

  .loading, .error {
    text-align: center;
    padding: 40px;
    color: var(--text-secondary);
  }

  .error {
    color: var(--color-skip);
  }

  .section {
    margin-bottom: 32px;
  }

  .metrics-grid {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
    gap: 12px;
  }

  .metrics-grid-2 {
    grid-template-columns: repeat(2, 1fr);
  }

  @media (max-width: 500px) {
    .metrics-grid {
      grid-template-columns: repeat(2, 1fr);
    }
  }

  .metric {
    background: var(--bg-card);
    border-radius: 12px;
    padding: 16px;
    text-align: center;
  }

  .metric.highlight {
    background: linear-gradient(135deg, var(--bg-card) 0%, rgba(52, 211, 153, 0.1) 100%);
    border: 1px solid rgba(52, 211, 153, 0.3);
  }

  .metric-value {
    display: block;
    font-size: 28px;
    font-weight: 600;
    color: var(--text-primary);
    margin-bottom: 4px;
  }

  .metric-label {
    font-size: 12px;
    color: var(--text-tertiary);
  }

  .chart-container {
    background: var(--bg-card);
    border-radius: 12px;
    padding: 16px;
    height: 300px;
  }

  .table-container {
    background: var(--bg-card);
    border-radius: 12px;
    overflow: hidden;
  }

  table {
    width: 100%;
    border-collapse: collapse;
  }

  th, td {
    padding: 12px 16px;
    text-align: left;
  }

  th {
    background: var(--bg-tertiary);
    color: var(--text-secondary);
    font-size: 12px;
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.5px;
  }

  td {
    border-top: 1px solid var(--border-color);
    color: var(--text-primary);
    font-size: 14px;
  }

  .issue-link, .repo-link {
    color: var(--text-primary);
    text-decoration: none;
    transition: color 0.2s;
  }

  .issue-link:hover, .repo-link:hover {
    color: var(--color-save);
  }

  .repo-link {
    color: var(--text-secondary);
    font-size: 13px;
  }

  .text-right {
    text-align: right;
  }

  .count {
    font-weight: 600;
    text-align: right;
  }

  .count.saves {
    color: var(--color-save);
  }

  .count.skips {
    color: var(--color-skip);
  }

  .user-id {
    font-family: monospace;
    color: var(--text-secondary);
  }

  @media (max-width: 500px) {
    th, td {
      padding: 10px 12px;
    }

    .metric-value {
      font-size: 24px;
    }

    .period-btn {
      padding: 6px 12px;
      font-size: 13px;
    }
  }
</style>
