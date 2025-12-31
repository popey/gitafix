import { writable, derived, get } from 'svelte/store';
import { getIssues, recordSwipe, undoSwipe } from '../api/client.js';
import { userId } from './user.js';

export const issues = writable([]);
export const currentIndex = writable(0);
export const loading = writable(false);
export const error = writable(null);

// Track the last swipe for undo functionality
export const lastSwipe = writable(null);

export const currentIssue = derived(
  [issues, currentIndex],
  ([$issues, $currentIndex]) => $issues[$currentIndex] || null
);

export const remainingCount = derived(
  [issues, currentIndex],
  ([$issues, $currentIndex]) => $issues.length - $currentIndex
);

const BATCH_SIZE = 16;
const PRELOAD_THRESHOLD = 4;
let isFetching = false;

export async function fetchIssues() {
  if (isFetching) return;
  isFetching = true;
  loading.set(true);
  error.set(null);

  const currentUserId = get(userId);

  try {
    const response = await getIssues(BATCH_SIZE, currentUserId);
    // Dedupe by issue ID to avoid showing same issue twice
    issues.update(current => {
      const existingIds = new Set(current.map(i => i.id));
      const newIssues = response.issues.filter(i => !existingIds.has(i.id));
      return [...current, ...newIssues];
    });
  } catch (e) {
    error.set(e.message);
    console.error('Failed to fetch issues:', e);
  } finally {
    loading.set(false);
    isFetching = false;
  }
}

export async function swipe(direction) {
  const currentUserId = get(userId);
  const currentIssues = get(issues);
  const idx = get(currentIndex);

  const currentIssueData = currentIssues[idx];
  if (!currentIssueData) return null;

  // Move to next card
  currentIndex.update(i => i + 1);

  // Record swipe in background
  let swipeId = null;
  try {
    const response = await recordSwipe(currentUserId, currentIssueData.id, direction);
    swipeId = response.swipe_id;

    // Store last swipe for undo
    lastSwipe.set({
      swipeId,
      issue: currentIssueData,
      direction,
      index: idx,
    });
  } catch (e) {
    console.error('Failed to record swipe:', e);
  }

  // Check if we need to preload more issues
  const remaining = get(remainingCount);

  if (remaining <= PRELOAD_THRESHOLD) {
    fetchIssues();
  }

  return { issue: currentIssueData, direction, swipeId };
}

export async function undoLastSwipe() {
  const last = get(lastSwipe);
  if (!last) return false;

  const currentUserId = get(userId);

  try {
    // Call backend to undo the swipe
    await undoSwipe(currentUserId, last.swipeId);

    // Move back to the previous card
    currentIndex.set(last.index);

    // Clear last swipe (can only undo once)
    lastSwipe.set(null);

    return true;
  } catch (e) {
    console.error('Failed to undo swipe:', e);
    return false;
  }
}

export function resetIssues() {
  issues.set([]);
  currentIndex.set(0);
  error.set(null);
  lastSwipe.set(null);
}
