<script>
  import { toast, dismissToast, handleUndo } from '../stores/toast.js';
  import { lastSwipe } from '../stores/issues.js';
  import { t } from '../i18n/index.js';

  function truncate(str, maxLen = 25) {
    if (!str) return '';
    return str.length > maxLen ? str.slice(0, maxLen) + '…' : str;
  }
</script>

{#if $toast && $toast.issue === $lastSwipe?.issue}
  <div class="toast" class:saved={$toast.direction === 'right'} class:skipped={$toast.direction === 'left'}>
    <span class="toast-text">
      <span class="toast-action">
        {$toast.direction === 'right' ? $t('swipeToast.saved') : $t('swipeToast.skipped')}
      </span>
      <span class="toast-title">{truncate($toast.issue?.title)}</span>
    </span>
    <button class="toast-undo" on:click={handleUndo}>{$t('common.undo')}</button>
    <button class="toast-dismiss" on:click={dismissToast} aria-label="Dismiss">×</button>
  </div>
{/if}

<style>
  .toast {
    position: fixed;
    bottom: calc(20px + env(safe-area-inset-bottom));
    left: 50%;
    transform: translateX(-50%);
    display: flex;
    align-items: center;
    gap: 12px;
    padding: 12px 16px;
    background: var(--bg-secondary);
    border: 1px solid var(--border-color);
    border-radius: 12px;
    box-shadow: 0 4px 20px rgba(0, 0, 0, 0.3);
    z-index: 1000;
    animation: slideUp 0.2s ease-out;
    max-width: calc(100vw - 32px);
  }

  @keyframes slideUp {
    from {
      opacity: 0;
      transform: translateX(-50%) translateY(20px);
    }
    to {
      opacity: 1;
      transform: translateX(-50%) translateY(0);
    }
  }

  .toast.saved {
    border-color: var(--color-save);
  }

  .toast.skipped {
    border-color: var(--color-skip);
  }

  .toast-text {
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: 15px;
    color: var(--text-primary);
    min-width: 0;
  }

  .toast-action {
    font-weight: 600;
    flex-shrink: 0;
  }

  .saved .toast-action {
    color: var(--color-save);
  }

  .skipped .toast-action {
    color: var(--color-skip);
  }

  .toast-title {
    color: var(--text-secondary);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .toast-undo {
    padding: 6px 12px;
    background: var(--text-primary);
    border: none;
    border-radius: 6px;
    color: var(--bg-primary);
    font-size: 14px;
    font-weight: 500;
    cursor: pointer;
    flex-shrink: 0;
  }

  .toast-undo:hover {
    opacity: 0.9;
  }

  .toast-dismiss {
    padding: 4px 8px;
    background: none;
    border: none;
    color: var(--text-tertiary);
    font-size: 20px;
    cursor: pointer;
    line-height: 1;
    flex-shrink: 0;
  }

  .toast-dismiss:hover {
    color: var(--text-secondary);
  }
</style>
