const API_BASE = '/api';
const headers = { 'Content-Type': 'application/json', 'X-Gitafix': '1' };

async function fetchJSON(url, options = {}) {
  const response = await fetch(API_BASE + url, { ...options, headers, mode: 'same-origin' });
  if (!response.ok) {
    const error = new Error(`API error: ${response.status}`);
    error.status = response.status;
    throw error;
  }
  return response.status === 204 ? null : response.json();
}

export async function startSession() {
  const legacy = localStorage.getItem('gitafix_device_id');
  const migrate = legacy && localStorage.getItem('gitafix_onboarding_complete') === 'true';
  await fetchJSON('/session', {
    method: 'POST',
    body: JSON.stringify(migrate ? { legacy_id: legacy } : {})
  });
  // Keep the previous identifier until we know the browser accepted the cookie.
  await fetchJSON('/session');
  localStorage.removeItem('gitafix_device_id');
}

export function deleteAccount() {
  return fetchJSON('/user/delete', { method: 'POST', body: '{}' });
}

export async function getIssues(limit = 16) {
  return fetchJSON(`/issues?limit=${limit}`);
}

export async function recordSwipe(issueId, direction, viewedTime = 0, moreInfo = false) {
  return fetchJSON('/swipe', {
    method: 'POST',
    body: JSON.stringify({
      issue_id: issueId,
      direction,
      viewed_time: viewedTime,
      more_info: moreInfo
    })
  });
}

export async function undoSwipe(swipeId) {
  return fetchJSON('/swipe/undo', {
    method: 'POST',
    body: JSON.stringify({
      swipe_id: swipeId
    })
  });
}

export async function saveIssue(issueId) {
  return fetchJSON('/saved', {
    method: 'POST',
    body: JSON.stringify({
      issue_id: issueId
    })
  });
}

export async function getSavedIssues() {
  return fetchJSON(`/saved`);
}

export async function deleteSavedIssue(issueId) {
  return fetchJSON('/saved', {
    method: 'DELETE',
    body: JSON.stringify({
      issue_id: issueId
    })
  });
}

export async function getRankedSavedIssues() {
  return fetchJSON(`/saved/ranked`);
}

export async function getPreferences() {
  return fetchJSON(`/preferences`);
}

export async function updatePreferences(preferences) {
  return fetchJSON('/preferences', {
    method: 'POST',
    body: JSON.stringify({
      ...preferences
    })
  });
}

export async function checkHealth() {
  return fetchJSON('/health');
}

export async function getConfig() {
  return fetchJSON('/config');
}

/**
 * Look up a GitHub user's profile to detect languages and skills
 * @param {string} username - GitHub username
 * @returns {Promise<{username: string, avatar_url: string, languages: string[], skills: string[], stats: object, cached: boolean}>}
 * @throws {Error} with message containing 'not_found', 'rate_limited', or 'github_error'
 */
export async function lookupGitHubProfile(username) {
  const response = await fetch(`${API_BASE}/github/user/${encodeURIComponent(username)}/profile`, {
    headers, mode: 'same-origin'
  });

  const data = await response.json();

  if (!response.ok) {
    // Include error code in the error message for handling
    const error = new Error(data.message || `API error: ${response.status}`);
    error.code = data.error;
    error.status = response.status;
    throw error;
  }

  return data;
}

/**
 * Get user statistics including swipe counts and remaining issues
 * @returns {Promise<{swipes: {left, right, total}, remaining: {total, filtered, available, saved}}>}
 */
export async function getStats() {
  return fetchJSON(`/stats`);
}

export function getLibrary(list, page) {
  return fetchJSON(`/library/${encodeURIComponent(list)}?page=${page}`);
}

// Favorites - repos/orgs user wants to see more of
export async function getFavorites() {
  return fetchJSON(`/favorites`);
}

export async function addFavorite(itemType, itemName) {
  return fetchJSON(`/favorites`, {
    method: 'POST',
    body: JSON.stringify({
      item_type: itemType,
      item_name: itemName
    })
  });
}

export async function removeFavorite(itemType, itemName) {
  return fetchJSON(`/favorites`, {
    method: 'DELETE',
    body: JSON.stringify({
      item_type: itemType,
      item_name: itemName
    })
  });
}

// Blocks - repos/orgs user never wants to see
export async function getBlocks() {
  return fetchJSON(`/blocks`);
}

export async function addBlock(itemType, itemName) {
  return fetchJSON(`/blocks`, {
    method: 'POST',
    body: JSON.stringify({
      item_type: itemType,
      item_name: itemName
    })
  });
}

export async function removeBlock(itemType, itemName) {
  return fetchJSON(`/blocks`, {
    method: 'DELETE',
    body: JSON.stringify({
      item_type: itemType,
      item_name: itemName
    })
  });
}

/**
 * Get site-wide statistics with optional time filtering
 * @param {string} period - 'today', 'week', 'month', 'year', or 'all'
 * @returns {Promise<object>} Site-wide stats including usage, top issues, repos, etc.
 */
export async function getAdminStats(period = 'all') {
  return fetchJSON(`/site-stats?period=${period}`);
}

/**
 * Flag an issue as inappropriate
 * @param {number} issueId
 * @param {string[]} reasons - Array of reason codes: 'wrong_language', 'wrong_framework', 'not_beginner', 'stale', 'not_open_source'
 * @returns {Promise<{success: boolean}>}
 */
export async function flagIssue(issueId, reasons) {
  return fetchJSON(`/issues/${issueId}/flag`, {
    method: 'POST',
    body: JSON.stringify({ reasons })
  });
}
