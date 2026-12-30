<script>
  let { project } = $props();
</script>

<div class="project" title={project.label} role="group" aria-label={project.label}>
  <span class="source-host">{project.host}</span>
  <span class="repo-info">
    {#if project.namespace}
      <span class="org-name">{project.namespace}</span><span>/</span>
    {/if}
    <span class="repo-name">{project.name}</span>
  </span>
</div>

<style>
  .project {
    min-width: 0;
    max-width: 100%;
    color: var(--text-secondary);
    font-weight: 500;
  }

  .source-host, .org-name, .repo-name {
    display: block;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .source-host {
    font-size: 13px;
    margin-bottom: 2px;
  }

  .repo-info {
    display: flex;
    gap: 2px;
    align-items: baseline;
  }

  .repo-name {
    font-weight: 600;
    color: var(--text-primary);
  }
</style>
