const API_BASE = '/api';

async function fetchJSON(url, options = {}) {
  const response = await fetch(`${API_BASE}${url}`, {
    headers: {
      'Content-Type': 'application/json',
      ...options.headers
    },
    ...options
  });

  if (!response.ok) {
    throw new Error(`API error: ${response.status}`);
  }

  return response.json();
}

export async function getIssues(limit = 16, userId = 1) {
  return fetchJSON(`/issues?limit=${limit}&user_id=${userId}`);
}

export async function recordSwipe(userId, issueId, direction, viewedTime = 0, moreInfo = false) {
  return fetchJSON('/swipe', {
    method: 'POST',
    body: JSON.stringify({
      user_id: userId,
      issue_id: issueId,
      direction,
      viewed_time: viewedTime,
      more_info: moreInfo
    })
  });
}

export async function undoSwipe(userId, swipeId) {
  return fetchJSON('/swipe/undo', {
    method: 'POST',
    body: JSON.stringify({
      user_id: userId,
      swipe_id: swipeId
    })
  });
}

export async function saveIssue(userId, issueId) {
  return fetchJSON('/saved', {
    method: 'POST',
    body: JSON.stringify({
      user_id: userId,
      issue_id: issueId
    })
  });
}

export async function getSavedIssues(userId = 1) {
  return fetchJSON(`/saved?user_id=${userId}`);
}

export async function deleteSavedIssue(userId, issueId) {
  return fetchJSON('/saved', {
    method: 'DELETE',
    body: JSON.stringify({
      user_id: userId,
      issue_id: issueId
    })
  });
}

export async function getRankedSavedIssues(userId = 1) {
  return fetchJSON(`/saved/ranked?user_id=${userId}`);
}

export async function getPreferences(userId) {
  return fetchJSON(`/preferences?user_id=${userId}`);
}

export async function updatePreferences(userId, preferences) {
  return fetchJSON('/preferences', {
    method: 'POST',
    body: JSON.stringify({
      user_id: userId,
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
    headers: {
      'Content-Type': 'application/json'
    }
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
 * @param {number} userId
 * @returns {Promise<{swipes: {left, right, total}, remaining: {total, filtered, available, saved}}>}
 */
export async function getStats(userId) {
  return fetchJSON(`/stats?user_id=${userId}`);
}

// Admin endpoints
export async function getAllIssues() {
  return fetchJSON('/admin/issues');
}

export async function getSkippedIssues(userId = 1) {
  return fetchJSON(`/admin/issues/skipped?user_id=${userId}`);
}

export async function getSavedIssuesDump(userId = 1) {
  return fetchJSON(`/admin/issues/saved?user_id=${userId}`);
}

export async function getAvailableIssues(userId = 1) {
  return fetchJSON(`/admin/issues/available?user_id=${userId}`);
}

export async function getFilteredIssues(userId = 1) {
  return fetchJSON(`/admin/issues/filtered?user_id=${userId}`);
}

// Favorites - repos/orgs user wants to see more of
export async function getFavorites(userId) {
  return fetchJSON(`/favorites?user_id=${userId}`);
}

export async function addFavorite(userId, itemType, itemName) {
  return fetchJSON(`/favorites?user_id=${userId}`, {
    method: 'POST',
    body: JSON.stringify({
      item_type: itemType,
      item_name: itemName
    })
  });
}

export async function removeFavorite(userId, itemType, itemName) {
  return fetchJSON(`/favorites?user_id=${userId}`, {
    method: 'DELETE',
    body: JSON.stringify({
      item_type: itemType,
      item_name: itemName
    })
  });
}

// Blocks - repos/orgs user never wants to see
export async function getBlocks(userId) {
  return fetchJSON(`/blocks?user_id=${userId}`);
}

export async function addBlock(userId, itemType, itemName) {
  return fetchJSON(`/blocks?user_id=${userId}`, {
    method: 'POST',
    body: JSON.stringify({
      item_type: itemType,
      item_name: itemName
    })
  });
}

export async function removeBlock(userId, itemType, itemName) {
  return fetchJSON(`/blocks?user_id=${userId}`, {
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
  return fetchJSON(`/admin/stats?period=${period}`);
}

/**
 * Flag an issue as inappropriate
 * @param {string} userId
 * @param {number} issueId
 * @param {string[]} reasons - Array of reason codes: 'wrong_language', 'wrong_framework', 'not_beginner', 'stale', 'not_open_source'
 * @returns {Promise<{success: boolean}>}
 */
export async function flagIssue(userId, issueId, reasons) {
  return fetchJSON(`/issues/${issueId}/flag?user_id=${userId}`, {
    method: 'POST',
    body: JSON.stringify({ reasons })
  });
}
