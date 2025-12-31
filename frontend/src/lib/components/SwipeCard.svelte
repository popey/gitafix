<script>
  import { createEventDispatcher, onMount } from 'svelte';
  import { marked } from 'marked';
  import DOMPurify from 'dompurify';
  import { t } from '../i18n/index.js';

  export let issue;

  // Configure marked for safe, minimal output
  marked.setOptions({
    breaks: true,
    gfm: true
  });

  function renderMarkdown(text, noDescText) {
    if (!text) return noDescText || 'No description available';
    const html = marked.parse(text);
    return DOMPurify.sanitize(html);
  }

  $: descriptionHtml = renderMarkdown(issue.description, $t('detail.noDescription'));
  export let isTop = false;

  const dispatch = createEventDispatcher();

  let card;
  let startX = 0;
  let startY = 0;
  let currentX = 0;
  let currentY = 0;
  let isDragging = false;
  let isExiting = false;
  let exitX = 0;
  let exitY = 0;
  let exitRotation = 0;
  let dragStartTime = 0;
  let hasMoved = false;
  let screenWidth = 400;
  let isPreviewing = false;
  let previewDirection = null;

  // Dynamic threshold: 30% of screen width for horizontal, 15% for vertical (details)
  $: SWIPE_THRESHOLD = screenWidth * 0.3;
  $: SWIPE_THRESHOLD_UP = screenWidth * 0.15;
  const TAP_THRESHOLD = 10;
  const TAP_TIME_THRESHOLD = 300;
  const MAX_ROTATION = 15; // degrees

  onMount(() => {
    screenWidth = window.innerWidth;
    const handleResize = () => screenWidth = window.innerWidth;
    window.addEventListener('resize', handleResize);
    return () => window.removeEventListener('resize', handleResize);
  });

  $: rotation = isExiting ? exitRotation : Math.min(Math.max(currentX * 0.15, -MAX_ROTATION), MAX_ROTATION);
  $: translateX = isExiting ? exitX : currentX;
  $: translateY = isExiting ? exitY : currentY;
  // Drag progress goes 0 to 1 as card approaches 60% of threshold (so indicator is full before commit point)
  $: dragProgressX = Math.min(Math.abs(currentX) / (SWIPE_THRESHOLD * 0.6), 1);
  $: dragProgressY = Math.min(Math.abs(currentY) / (SWIPE_THRESHOLD_UP * 0.6), 1);
  // Apply curve so indicator appears quickly and reaches full brightness faster
  $: indicatorOpacityX = Math.pow(dragProgressX, 0.3);
  $: indicatorOpacityY = Math.pow(dragProgressY, 0.3);
  // Determine dominant direction (only show one indicator at a time)
  $: isVerticalDominant = Math.abs(currentY) > Math.abs(currentX);
  // Show indicator after just 10px of movement, but only for dominant direction
  $: leftIndicator = !isVerticalDominant && currentX < -10 ? indicatorOpacityX : 0;
  $: rightIndicator = !isVerticalDominant && currentX > 10 ? indicatorOpacityX : 0;
  $: upIndicator = isVerticalDominant && currentY < -10 ? indicatorOpacityY : 0;

  function handleStart(e) {
    if (!isTop || isExiting) return;
    e.preventDefault();
    isDragging = true;
    hasMoved = false;
    dragStartTime = Date.now();
    const point = e.touches ? e.touches[0] : e;
    startX = point.clientX;
    startY = point.clientY;
    currentX = 0;
    currentY = 0;
  }

  function handleMove(e) {
    if (!isDragging || !isTop || isExiting) return;
    e.preventDefault();
    const point = e.touches ? e.touches[0] : e;
    const deltaX = point.clientX - startX;
    const deltaY = point.clientY - startY;

    // Check if this qualifies as movement (not a tap)
    if (Math.abs(deltaX) > TAP_THRESHOLD || Math.abs(deltaY) > TAP_THRESHOLD) {
      hasMoved = true;
    }

    currentX = deltaX;
    currentY = deltaY;
  }

  function handleEnd(e) {
    if (!isDragging || !isTop || isExiting) return;
    e?.preventDefault();
    isDragging = false;

    const elapsed = Date.now() - dragStartTime;
    const wasTap = !hasMoved && elapsed < TAP_TIME_THRESHOLD;

    if (wasTap) {
      // It was a tap, show details
      dispatch('swipe', { direction: 'up' });
      currentX = 0;
      currentY = 0;
      return;
    }

    if (currentX > SWIPE_THRESHOLD) {
      animateExit('right');
    } else if (currentX < -SWIPE_THRESHOLD) {
      animateExit('left');
    } else if (currentY < -SWIPE_THRESHOLD_UP) {
      dispatch('swipe', { direction: 'up' });
      currentX = 0;
      currentY = 0;
    } else {
      // Snap back with animation
      currentX = 0;
      currentY = 0;
    }
  }

  function animateExit(direction) {
    isExiting = true;
    exitX = direction === 'right' ? screenWidth + 200 : -screenWidth - 200;
    exitY = currentY * 0.5; // Slight vertical momentum
    exitRotation = direction === 'right' ? 15 : -15;

    setTimeout(() => {
      dispatch('swipe', { direction });
    }, 200);
  }

  // Desktop click zones
  function handleClick(e) {
    if (isDragging || hasMoved || isExiting) return;

    const rect = card.getBoundingClientRect();
    const clickX = e.clientX - rect.left;
    const cardWidth = rect.width;

    // Left third = skip, right third = take, middle = expand
    if (clickX < cardWidth * 0.33) {
      animateExit('left');
    } else if (clickX > cardWidth * 0.67) {
      animateExit('right');
    }
    // Middle click handled by tap detection (expand)
  }

  // Expose for external triggering (button/keyboard)
  export function triggerSwipe(direction) {
    if (isExiting) return;
    isPreviewing = false;
    previewDirection = null;
    animateExit(direction);
  }

  // Preview swipe direction (keydown) - shows indicator without executing
  export function previewSwipe(direction) {
    if (isExiting || isDragging) return;
    isPreviewing = true;
    previewDirection = direction;
    // Move card partially in that direction to show intent
    currentX = direction === 'right' ? SWIPE_THRESHOLD * 0.6 : -SWIPE_THRESHOLD * 0.6;
  }

  // Cancel preview (keyup without swipe, or different key)
  export function cancelPreview() {
    isPreviewing = false;
    previewDirection = null;
    currentX = 0;
    currentY = 0;
  }

  function getLanguageColor(lang) {
    const colors = {
      'Python': '#3776ab',
      'JavaScript': '#f7df1e',
      'TypeScript': '#3178c6',
      'Go': '#00add8',
      'Rust': '#dea584',
      'Java': '#b07219',
      'Ruby': '#cc342d',
      'PHP': '#4f5d95',
      'C++': '#f34b7d',
      'C': '#555555',
      'C#': '#178600',
      'Swift': '#fa7343',
      'Kotlin': '#a97bff',
      'Scala': '#c22d40',
      'Dart': '#00b4ab',
      'Vue': '#42b883',
      'Shell': '#89e051',
      'HTML': '#e34c26',
      'CSS': '#563d7c',
      'SCSS': '#c6538c',
      'Elixir': '#6e4a7e',
      'Haskell': '#5e5086',
      'Lua': '#000080',
      'R': '#198ce7',
      'Julia': '#9558b2',
      'Perl': '#0298c3',
      'Clojure': '#db5855',
      'Erlang': '#b83998',
      'OCaml': '#3be133',
      'Zig': '#f7a41d'
    };
    return colors[lang] || '#6b7280';
  }

  // Map language names to Devicon class names
  function getDeviconClass(lang) {
    const mapping = {
      'Python': 'devicon-python-plain',
      'JavaScript': 'devicon-javascript-plain',
      'TypeScript': 'devicon-typescript-plain',
      'Go': 'devicon-go-plain',
      'Rust': 'devicon-rust-plain',
      'Java': 'devicon-java-plain',
      'Ruby': 'devicon-ruby-plain',
      'PHP': 'devicon-php-plain',
      'C++': 'devicon-cplusplus-plain',
      'C': 'devicon-c-plain',
      'C#': 'devicon-csharp-plain',
      'Swift': 'devicon-swift-plain',
      'Kotlin': 'devicon-kotlin-plain',
      'Scala': 'devicon-scala-plain',
      'Dart': 'devicon-dart-plain',
      'Vue': 'devicon-vuejs-plain',
      'Shell': 'devicon-bash-plain',
      'HTML': 'devicon-html5-plain',
      'CSS': 'devicon-css3-plain',
      'SCSS': 'devicon-sass-original',
      'Elixir': 'devicon-elixir-plain',
      'Haskell': 'devicon-haskell-plain',
      'Lua': 'devicon-lua-plain',
      'R': 'devicon-r-plain',
      'Julia': 'devicon-julia-plain',
      'Perl': 'devicon-perl-plain',
      'Clojure': 'devicon-clojure-plain',
      'Erlang': 'devicon-erlang-plain',
      'OCaml': 'devicon-ocaml-plain',
      'Zig': 'devicon-zig-plain'
    };
    return mapping[lang] || null;
  }

  function formatAge(dateStr, translate) {
    if (!dateStr) return '';
    const date = new Date(dateStr);
    const now = new Date();
    const diffMs = now - date;
    const diffDays = Math.floor(diffMs / (1000 * 60 * 60 * 24));

    if (diffDays === 0) return translate('time.today');
    if (diffDays === 1) return translate('time.dayAgo');
    if (diffDays < 7) return translate('time.daysAgo', { n: diffDays });
    if (diffDays < 14) return translate('time.weekAgo');
    if (diffDays < 30) return translate('time.weeksAgo', { n: Math.floor(diffDays / 7) });
    if (diffDays < 60) return translate('time.monthAgo');
    if (diffDays < 365) return translate('time.monthsAgo', { n: Math.floor(diffDays / 30) });
    if (diffDays < 730) return translate('time.yearAgo');
    return translate('time.yearsAgo', { n: Math.floor(diffDays / 365) });
  }

  function formatNumber(count) {
    if (!count || count === 0) return '0';
    if (count >= 1000000) return `${(count / 1000000).toFixed(1)}M`;
    if (count >= 1000) return `${(count / 1000).toFixed(1)}k`;
    return String(count);
  }

  // Extract org and repo from "org/repo" format
  function parseRepo(repoName) {
    const parts = (repoName || '').split('/');
    return {
      org: parts[0] || '',
      repo: parts[1] || repoName
    };
  }

  $: issueAge = formatAge(issue.created_at, $t);
  $: repoParts = parseRepo(issue.repo);
  $: languageIcon = getDeviconClass(issue.language);
</script>

<div
  bind:this={card}
  class="card"
  class:is-top={isTop}
  class:dragging={isDragging}
  class:exiting={isExiting}
  class:previewing={isPreviewing}
  style="transform: translate({translateX}px, {translateY}px) rotate({rotation}deg)"
  on:mousedown={handleStart}
  on:mousemove={handleMove}
  on:mouseup={handleEnd}
  on:mouseleave={handleEnd}
  on:touchstart|preventDefault={handleStart}
  on:touchmove|preventDefault={handleMove}
  on:touchend|preventDefault={handleEnd}
  role="button"
  tabindex="0"
>
  <!-- Swipe indicators (ghost labels) -->
  <div class="indicator left" style="opacity: {leftIndicator}">{$t('swipeCard.skip')}</div>
  <div class="indicator right" style="opacity: {rightIndicator}">{$t('swipeCard.save')}</div>
  <div class="indicator up" style="opacity: {upIndicator}">{$t('swipeCard.info')}</div>

  <!-- Language logo watermark -->
  {#if languageIcon}
    <div class="language-watermark">
      <i class={languageIcon}></i>
    </div>
  {/if}

  <div class="card-content">
    <!-- Header: Repo + Stats -->
    <div class="header-row">
      <div class="repo-info">
        <span class="org-name">{repoParts.org}</span>
        <span class="repo-separator">/</span>
        <span class="repo-name">{repoParts.repo}</span>
      </div>
      <div class="stats-inline">
        <span class="stat"><i class="fa-solid fa-star"></i> {formatNumber(issue.repo_stars)}</span>
        <span class="stat"><i class="fa-solid fa-code-fork"></i> {formatNumber(issue.repo_forks)}</span>
        <span class="stat"><i class="fa-solid fa-users"></i> {formatNumber(issue.repo_contributors)}</span>
      </div>
    </div>

    <!-- Repo description -->
    {#if issue.repo_description}
      <p class="repo-description">{issue.repo_description}</p>
    {/if}

    <!-- Title: Large and prominent -->
    <h2 class="title">{issue.title}</h2>

    <!-- Issue age + comments -->
    <div class="issue-meta">
      {#if issueAge}
        <span class="age">{issueAge}</span>
      {/if}
      {#if issue.comment_count > 0}
        <span class="comments"><i class="fa-solid fa-comment"></i> {issue.comment_count}</span>
      {/if}
    </div>

    <!-- Description: markdown with fade -->
    <div class="description-container">
      <div class="description">
        {@html descriptionHtml}
      </div>
    </div>

    <!-- Footer: Tags + Language -->
    <div class="footer">
      <div class="footer-left">
        {#if issue.tags && issue.tags.length > 0}
          {#each issue.tags.slice(0, 2) as tag}
            <span class="tag">{tag}</span>
          {/each}
        {/if}
      </div>
      <div class="footer-right">
        {#if issue.language}
          <span class="language-badge" style="border-color: {getLanguageColor(issue.language)}">
            <span class="language-pip" style="background-color: {getLanguageColor(issue.language)}"></span>
            {issue.language}
          </span>
        {/if}
      </div>
    </div>

    <!-- Tap hint -->
    <p class="card-hint">{$t('cardStack.tapToReadMore')}</p>
  </div>
</div>

<style>
  .card {
    position: absolute;
    width: calc(100% - 24px);
    height: calc(100% - 24px);
    max-width: 500px;
    max-height: 700px;
    background: var(--bg-card);
    border: 1px solid var(--border-color);
    border-radius: 12px;
    box-shadow: 0 8px 32px var(--shadow-color);
    cursor: grab;
    user-select: none;
    transition: transform 0.15s ease-out, box-shadow 0.2s;
    overflow: hidden;
    touch-action: none;
    -webkit-touch-callout: none;
    -webkit-user-select: none;
  }

  .card.is-top {
    z-index: 10;
  }

  .card.dragging {
    cursor: grabbing;
    transition: none;
  }

  .card.previewing {
    transition: transform 0.15s ease-out;
  }

  .card.exiting {
    transition: transform 0.2s ease-out;
    pointer-events: none;
  }

  .card-content {
    padding: 20px;
    height: 100%;
    display: flex;
    flex-direction: column;
    position: relative;
    z-index: 1;
  }

  /* Language watermark in bottom right */
  .language-watermark {
    position: absolute;
    bottom: 60px;
    right: 20px;
    font-size: 140px;
    opacity: 0.06;
    color: var(--text-primary);
    pointer-events: none;
    z-index: 0;
    line-height: 1;
  }

  /* Ghost indicators */
  .indicator {
    position: absolute;
    top: 50%;
    transform: translateY(-50%);
    font-size: 22px;
    font-weight: 700;
    letter-spacing: 2px;
    padding: 10px 16px;
    border-radius: 6px;
    pointer-events: none;
    z-index: 100;
    text-transform: uppercase;
  }

  .indicator.left {
    left: 15%;
    color: #fff;
    border: 2px solid var(--color-skip);
    background: var(--color-skip);
    text-shadow: 0 1px 2px rgba(0, 0, 0, 0.3);
  }

  .indicator.right {
    right: 15%;
    color: #fff;
    border: 2px solid var(--color-save);
    background: var(--color-save);
    text-shadow: 0 1px 2px rgba(0, 0, 0, 0.3);
  }

  .indicator.up {
    top: 20%;
    left: 50%;
    transform: translateX(-50%);
    color: #fff;
    border: 2px solid var(--color-info, #3b82f6);
    background: var(--color-info, #3b82f6);
    text-shadow: 0 1px 2px rgba(0, 0, 0, 0.3);
  }

  /* Header row */
  .header-row {
    display: flex;
    justify-content: space-between;
    align-items: center;
    margin-bottom: 6px;
    flex-wrap: wrap;
    gap: 8px;
  }

  .repo-info {
    display: flex;
    align-items: baseline;
    gap: 2px;
  }

  .org-name {
    color: var(--text-secondary);
    font-size: 15px;
    font-weight: 500;
  }

  .repo-separator {
    color: var(--text-muted);
    font-size: 15px;
  }

  .repo-name {
    color: var(--text-primary);
    font-size: 15px;
    font-weight: 600;
  }

  .stats-inline {
    display: flex;
    gap: 12px;
  }

  .stat {
    display: flex;
    align-items: center;
    gap: 4px;
    color: var(--text-tertiary);
    font-size: 13px;
  }

  .stat i {
    font-size: 12px;
  }

  .repo-description {
    color: var(--text-tertiary);
    font-size: 13px;
    line-height: 1.4;
    margin-bottom: 14px;
    display: -webkit-box;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  /* Title: large and prominent */
  .title {
    font-size: 30px;
    font-weight: 600;
    line-height: 1.3;
    margin-bottom: 8px;
    color: var(--text-primary);
  }

  /* Issue metadata */
  .issue-meta {
    display: flex;
    align-items: center;
    gap: 12px;
    margin-bottom: 14px;
    color: var(--text-tertiary);
    font-size: 13px;
  }

  .comments {
    display: flex;
    align-items: center;
    gap: 4px;
  }

  .comments i {
    font-size: 12px;
  }

  /* Description: monospace with fade at bottom */
  .description-container {
    flex: 1;
    min-height: 0;
    overflow: hidden;
    margin-bottom: 12px;
    mask-image: linear-gradient(to bottom, black 0%, black 85%, transparent 100%);
    -webkit-mask-image: linear-gradient(to bottom, black 0%, black 85%, transparent 100%);
  }

  .description {
    font-family: ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, monospace;
    font-size: 14px;
    line-height: 1.5;
    color: var(--text-secondary);
  }

  /* Markdown element styles - all monospace */
  .description :global(h1),
  .description :global(h2),
  .description :global(h3),
  .description :global(h4),
  .description :global(h5),
  .description :global(h6) {
    font-family: inherit;
    font-size: 14px;
    font-weight: 700;
    color: var(--text-primary);
    margin: 0 0 8px 0;
  }

  .description :global(p) {
    margin: 0 0 8px 0;
  }

  .description :global(p:last-child) {
    margin-bottom: 0;
  }

  .description :global(ul),
  .description :global(ol) {
    margin: 0 0 8px 0;
    padding-left: 20px;
  }

  .description :global(li) {
    margin-bottom: 4px;
  }

  .description :global(code) {
    background: var(--bg-tertiary);
    padding: 1px 4px;
    border-radius: 3px;
    font-size: 13px;
  }

  .description :global(pre) {
    background: var(--bg-tertiary);
    padding: 8px;
    border-radius: 4px;
    overflow-x: auto;
    margin: 0 0 8px 0;
  }

  .description :global(pre code) {
    background: none;
    padding: 0;
  }

  .description :global(a) {
    color: var(--color-link);
  }

  .description :global(strong) {
    color: var(--text-primary);
    font-weight: 600;
  }

  .description :global(blockquote) {
    border-left: 3px solid var(--border-color);
    margin: 0 0 8px 0;
    padding-left: 12px;
    color: var(--text-tertiary);
  }

  /* Footer: language + tags */
  .footer {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 8px;
    margin-bottom: 8px;
  }

  .footer-left {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .footer-right {
    display: flex;
    gap: 6px;
    flex-wrap: wrap;
    justify-content: flex-end;
  }

  .language-badge {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 4px 10px;
    background: var(--bg-tertiary);
    border: 1px solid;
    border-radius: 6px;
    font-size: 13px;
    font-weight: 500;
    color: var(--text-primary);
  }

  .language-pip {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    flex-shrink: 0;
  }

  .tag {
    padding: 3px 8px;
    background: var(--bg-tertiary);
    color: var(--text-secondary);
    border-radius: 4px;
    font-size: 12px;
    font-weight: 500;
    white-space: nowrap;
  }

  .card-hint {
    text-align: center;
    font-size: 13px;
    color: var(--text-muted);
    margin-top: auto;
  }

  @media (min-width: 640px) {
    .card {
      border-radius: 16px;
    }

    .card-content {
      padding: 28px;
    }

    .indicator {
      font-size: 28px;
      padding: 12px 20px;
    }

    .title {
      font-size: 34px;
    }

    .description {
      font-size: 15px;
    }

    .language-watermark {
      font-size: 180px;
      bottom: 80px;
      right: 30px;
    }

    .stats-bar {
      gap: 20px;
    }

    .stat {
      font-size: 15px;
    }

    .stat i {
      font-size: 14px;
    }
  }
</style>
