import { writable, get } from 'svelte/store';
import { getSavedIssues, deleteSavedIssue } from '../api/client.js';
import { userId } from './user.js';

export const savedIssues = writable([]);
export const savedLoading = writable(false);
export const savedError = writable(null);

export async function fetchSavedIssues() {
  savedLoading.set(true);
  savedError.set(null);

  const currentUserId = get(userId);

  try {
    const response = await getSavedIssues(currentUserId);
    savedIssues.set(response.saved_issues || []);
  } catch (e) {
    savedError.set(e.message);
    console.error('Failed to fetch saved issues:', e);
  } finally {
    savedLoading.set(false);
  }
}

export async function removeSavedIssue(issueId) {
  const currentUserId = get(userId);

  // Optimistically update UI
  savedIssues.update(issues => issues.filter(s => s.issue.id !== issueId));

  try {
    await deleteSavedIssue(currentUserId, issueId);
  } catch (e) {
    console.error('Failed to delete saved issue:', e);
    // Refetch to restore state on error
    fetchSavedIssues();
  }
}
