<script>
  import { t } from '../i18n/index.js';

  let { project, title } = $props();
  let action = $derived($t('detail.viewOnSource', { source: project.source }));
</script>

{#if project.url}
  <a class="issue-link" href={project.url} target="_blank" rel="noopener noreferrer"
    aria-label="{action} · {project.label} · {title}">{action}</a>
{/if}
