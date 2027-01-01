import { writable, derived, get } from 'svelte/store';
import { getIssues, recordSwipe, undoSwipe, updatePreferences } from '../api/client.js';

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
// A reset invalidates pending responses from the previous filters or block list.
let generation = 0;
let swipeGeneration = 0;

// Profile may unmount before a save finishes. Serialize edits across
// remounts, and invalidate preloads immediately, before sending the POST.
let pendingSave;
export const failedFilters = writable(null);

export function saveFilters(preferences, pendingReset = '') {
  resetIssues();
  failedFilters.set(null);
  const send = () => updatePreferences(preferences);
  const request = pendingSave = (pendingSave ? pendingSave.then(send) : send())
    .catch(() => null)
    .then(result => {
      if (pendingSave === request) {
        pendingSave = undefined;
        // Keep the original deselection across remounts, separate from
        // the request body. A fresh GET may reflect another tab's edits.
        failedFilters.set(result ? null : { preferences, pendingReset });
      }
      return result;
    });
  return request;
}

export function filtersReady() {
  return pendingSave;
}

export async function fetchIssues() {
  if (get(loading)) return;
  const request = generation;
  loading.set(true);
  error.set(null);

  try {
    if (pendingSave) await pendingSave;
    if (generation !== request || get(failedFilters)) return;
    const response = await getIssues(BATCH_SIZE);
    if (generation !== request) return;
    // Dedupe by issue ID to avoid showing same issue twice
    issues.update(current => {
      const existingIds = new Set(current.map(i => i.id));
      const newIssues = response.issues.filter(issue => {
        if (existingIds.has(issue.id)) return false;
        existingIds.add(issue.id);
        return true;
      });
      return [...current, ...newIssues];
    });
  } catch (e) {
    if (generation !== request) return;
    error.set(e.message);
    console.error('Failed to fetch issues:', e);
  } finally {
    if (generation === request) loading.set(false);
  }
}

export async function swipe(direction) {
  const currentIssues = get(issues);
  const idx = get(currentIndex);

  const currentIssueData = currentIssues[idx];
  if (!currentIssueData) return null;

  // Invalidate older responses and pending undos as soon as the card moves.
  const request = ++swipeGeneration;
  lastSwipe.set(null);
  currentIndex.update(i => i + 1);

  // Record swipe in background
  let result = null;
  try {
    const response = await recordSwipe(currentIssueData.id, direction);
    if (swipeGeneration !== request) return null;
    result = { issue: currentIssueData, direction, swipeId: response.swipe_id };
    lastSwipe.set({ ...result, index: idx });
  } catch (e) {
    if (swipeGeneration !== request) return null;
    console.error('Failed to record swipe:', e);
  }

  // Check if we need to preload more issues
  const remaining = get(remainingCount);

  if (remaining <= PRELOAD_THRESHOLD) {
    fetchIssues();
  }

  return result;
}

export async function undoLastSwipe() {
  const last = get(lastSwipe);
  if (!last) return false;

  try {
    // Call backend to undo the swipe
    await undoSwipe(last.swipeId);
    if (get(lastSwipe) !== last) return false;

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
  generation++;
  swipeGeneration++;
  loading.set(false);
  issues.set([]);
  currentIndex.set(0);
  error.set(null);
  lastSwipe.set(null);
}
