import { writable } from 'svelte/store';
import { getSavedIssues, deleteSavedIssue } from '../api/client.js';

export const savedIssues = writable([]);
export const savedLoading = writable(false);
export const savedError = writable(null);

export async function fetchSavedIssues() {
  savedLoading.set(true);
  savedError.set(null);

  try {
    const response = await getSavedIssues();
    savedIssues.set(response.saved_issues || []);
  } catch (e) {
    savedError.set(e.message);
    console.error('Failed to fetch saved issues:', e);
  } finally {
    savedLoading.set(false);
  }
}

export async function removeSavedIssue(issueId) {

  // Optimistically update UI
  savedIssues.update(issues => issues.filter(s => s.issue.id !== issueId));

  try {
    await deleteSavedIssue(issueId);
  } catch (e) {
    console.error('Failed to delete saved issue:', e);
    // Refetch to restore state on error
    fetchSavedIssues();
  }
}
