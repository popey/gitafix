<script>
  import { renderMarkdown } from '../markdown.js';
  import { t } from '../i18n/index.js';

  let { text, markdown } = $props();
</script>

{#if markdown}
  {@html renderMarkdown(text, $t('detail.noDescription'))}
{:else}
  <div class="plain">{text || $t('detail.noDescription')}</div>
{/if}

<style>
  .plain {
    white-space: pre-wrap;
  }
</style>
