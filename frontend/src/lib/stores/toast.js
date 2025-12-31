import { writable, get } from 'svelte/store';
import { undoLastSwipe } from './issues.js';

// Toast state
export const toast = writable(null);

let dismissTimer = null;

/**
 * Show a toast notification after a swipe
 * @param {Object} options
 * @param {string} options.direction - 'left' or 'right'
 * @param {Object} options.issue - The issue that was swiped
 */
export function showToast({ direction, issue }) {
  // Clear any existing timer
  if (dismissTimer) {
    clearTimeout(dismissTimer);
  }

  toast.set({
    direction,
    issue,
  });

  // Auto-dismiss after 4 seconds
  dismissTimer = setTimeout(() => {
    dismissToast();
  }, 4000);
}

export function dismissToast() {
  if (dismissTimer) {
    clearTimeout(dismissTimer);
    dismissTimer = null;
  }
  toast.set(null);
}

export async function handleUndo() {
  dismissToast();
  await undoLastSwipe();
}
