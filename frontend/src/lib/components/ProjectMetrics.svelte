<script>
  let { issue, size = 'swipe' } = $props();

  function formatNumber(count) {
    if (count >= 1000000) return `${(count / 1000000).toFixed(1)}M`;
    if (count >= 1000) return `${(count / 1000).toFixed(1)}k`;
    return String(count);
  }
</script>

{#if issue.repo_stars != null || issue.repo_forks != null || issue.repo_contributors != null}
  <div class="stats-inline {size}">
    {#if issue.repo_stars != null}
      <span class="stat"><i class="fa-solid fa-star"></i> {formatNumber(issue.repo_stars)}</span>
    {/if}
    {#if issue.repo_forks != null}
      <span class="stat"><i class="fa-solid fa-code-fork"></i> {formatNumber(issue.repo_forks)}</span>
    {/if}
    {#if issue.repo_contributors != null}
      <span class="stat"><i class="fa-solid fa-users"></i> {formatNumber(issue.repo_contributors)}</span>
    {/if}
  </div>
{/if}

<style>
  .stats-inline {
    display: flex;
    color: var(--text-tertiary);
    gap: 12px;
    font-size: 13px;
  }

  .stats-inline.saved {
    gap: 10px;
    font-size: 12px;
  }

  .stats-inline.detail {
    gap: 14px;
    font-size: 14px;
  }

  .stat {
    display: flex;
    align-items: center;
    gap: 4px;
  }

  .stat i {
    font-size: calc(1em - 1px);
  }

  @media (min-width: 640px) {
    .stats-inline.swipe {
      font-size: 15px;
    }
  }
</style>
