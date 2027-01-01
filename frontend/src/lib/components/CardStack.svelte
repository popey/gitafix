<script>
  import { onMount, onDestroy } from 'svelte';
  import SwipeCard from './SwipeCard.svelte';
  import { issues, currentIndex, loading, error, fetchIssues, swipe, failedFilters } from '../stores/issues.js';
  import { view } from '../stores/user.js';
  import { showToast } from '../stores/toast.js';
  import { t } from '../i18n/index.js';

  export let onShowDetails = () => {};

  let cardRef = null;
  let showCard = false;
  let lastCardId = null;

  // Single card - Reigns style
  $: currentCard = $issues[$currentIndex] || null;

  // Trigger entry animation only when card actually changes (not on remount)
  $: if (currentCard && currentCard.id !== lastCardId) {
    lastCardId = currentCard.id;
    showCard = false;
    // Small delay to trigger animation
    setTimeout(() => showCard = true, 50);
  } else if (currentCard && currentCard.id === lastCardId && !showCard) {
    // Same card on remount - show immediately without animation
    showCard = true;
  }

  async function handleSwipe(event) {
    const { direction } = event.detail;
    if (direction === 'up') {
      onShowDetails();
    } else {
      const result = await swipe(direction);
      if (result) {
        showToast({ direction: result.direction, issue: result.issue });
      }
    }
  }

  async function triggerSwipeWithAnimation(direction) {
    if (cardRef && cardRef.triggerSwipe) {
      cardRef.triggerSwipe(direction);
    } else {
      const result = await swipe(direction);
      if (result) {
        showToast({ direction: result.direction, issue: result.issue });
      }
    }
  }

  // Track which swipe direction is currently being previewed
  let activePreviewDirection = null;

  function handleKeydown(event) {
    if (event.target.closest?.('dialog')) return;
    if (event.target.tagName === 'INPUT' || event.target.tagName === 'TEXTAREA') return;
    // Ignore key repeat - only respond to initial press
    if (event.repeat) return;

    const direction = getSwipeDirection(event.key);
    if (direction) {
      event.preventDefault();
      if (direction === 'up') {
        // Up arrow shows details immediately (no preview needed)
        onShowDetails();
      } else {
        // Left/right: show preview on keydown
        activePreviewDirection = direction;
        if (cardRef && cardRef.previewSwipe) {
          cardRef.previewSwipe(direction);
        }
      }
    }
  }

  function handleKeyup(event) {
    if (event.target.tagName === 'INPUT' || event.target.tagName === 'TEXTAREA') return;

    const direction = getSwipeDirection(event.key);
    if (direction && direction !== 'up' && activePreviewDirection === direction) {
      event.preventDefault();
      // Execute the swipe on key release
      activePreviewDirection = null;
      triggerSwipeWithAnimation(direction);
    } else if (direction && direction !== 'up') {
      // Key released but wasn't the active preview - cancel preview
      activePreviewDirection = null;
      if (cardRef && cardRef.cancelPreview) {
        cardRef.cancelPreview();
      }
    }
  }

  function getSwipeDirection(key) {
    switch (key) {
      case 'ArrowLeft':
      case 'a':
      case 'A':
        return 'left';
      case 'ArrowRight':
      case 'd':
      case 'D':
        return 'right';
      case 'ArrowUp':
      case 'w':
      case 'W':
        return 'up';
      default:
        return null;
    }
  }

  onMount(() => {
    // Only fetch if we don't already have issues (avoid refetch on view switch)
    if ($issues.length === 0) {
      fetchIssues();
    }
    window.addEventListener('keydown', handleKeydown);
    window.addEventListener('keyup', handleKeyup);
  });

  onDestroy(() => {
    window.removeEventListener('keydown', handleKeydown);
    window.removeEventListener('keyup', handleKeyup);
  });
</script>

<div class="card-stack">
  {#if $loading && !currentCard}
    <div class="loading">
      <div class="spinner"></div>
      <p>{$t('cardStack.loadingIssues')}</p>
    </div>
  {:else if $failedFilters}
    <div class="error" role="alert">
      <p>{$t('onboarding.saveFailed')}</p>
      <button on:click={() => view.set('settings')}>{$t('profileTabs.settings')}</button>
    </div>
  {:else if $error && !currentCard}
    <div class="error">
      <p>{$t('cardStack.failedToLoad')}</p>
      <button on:click={() => fetchIssues()}>{$t('common.retry')}</button>
    </div>
  {:else if !currentCard}
    <div class="empty">
      <p>{$t('cardStack.noMoreIssues')}</p>
      <p class="hint">{$t('cardStack.checkBackLater')}</p>
      <button on:click={() => view.set('settings')}>{$t('profileTabs.settings')}</button>
      <button on:click={() => fetchIssues()}>{$t('common.retry')}</button>
    </div>
  {:else}
    <div class="card-container">
      {#key currentCard.id}
        <div class="card-wrapper" class:entering={showCard}>
          <SwipeCard
            issue={currentCard}
            isTop={true}
            on:swipe={handleSwipe}
            bind:this={cardRef}
          />
        </div>
      {/key}
    </div>
  {/if}
</div>

<style>
  .card-stack {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    height: 100%;
    padding: 12px;
    padding-bottom: env(safe-area-inset-bottom, 12px);
  }

  .card-container {
    position: relative;
    flex: 1;
    width: 100%;
    max-width: 500px;
    display: flex;
    justify-content: center;
    align-items: center;
    min-height: 0;
  }

  .card-wrapper {
    position: absolute;
    width: 100%;
    height: 100%;
    display: flex;
    justify-content: center;
    align-items: center;
    opacity: 0;
    transform: translateY(30px) scale(0.95);
    transition: opacity 0.25s ease-out, transform 0.25s ease-out;
  }

  .card-wrapper.entering {
    opacity: 1;
    transform: translateY(0) scale(1);
  }

  .loading, .error, .empty {
    text-align: center;
    color: var(--text-secondary);
  }

  .spinner {
    width: 40px;
    height: 40px;
    border: 4px solid var(--border-color);
    border-top-color: var(--text-secondary);
    border-radius: 50%;
    animation: spin 1s linear infinite;
    margin: 0 auto 16px;
  }

  @keyframes spin {
    to { transform: rotate(360deg); }
  }

  .empty button, .error button {
    margin-inline: 4px;
    margin-top: 16px;
    padding: 10px 20px;
    background: var(--text-primary);
    color: var(--bg-primary);
    border: none;
    border-radius: 8px;
    cursor: pointer;
  }

  .hint {
    font-size: 15px;
    margin-top: 8px;
  }

  @media (min-width: 640px) {
    .card-stack {
      padding: 20px;
    }
  }
</style>
