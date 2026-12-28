import { writable } from 'svelte/store';
import { getFavorites, addFavorite, removeFavorite, getBlocks, addBlock, removeBlock } from '../api/client.js';
import { fetchIssues, resetIssues } from './issues.js';

// A namespace is the exact parent supplied by the adapter. A slash in a
// tracker name alone does not imply support for group actions.
export function issueTarget(issue, item_type) {
  if (!issue?.platform || !issue.host) return null;
  const { platform, host } = issue;
  const target_id = item_type === 'org' ? issue.namespace_id : issue.project_id;
  const item_name = item_type === 'org' ? issue.namespace : issue.repo;
  return target_id && item_name ? { platform, host, item_type, target_id, item_name } : null;
}

export function hasTarget(items, target) {
  return !!target && items.some(item => {
    if (item.platform !== target.platform || item.host !== target.host || item.item_type !== target.item_type) {
      return false;
    }
    if (item.target_id === target.target_id) return true;
    // A refresh can replace a provisional GitHub key while a card is open.
    return target.platform === 'github' && target.host === 'github.com' &&
      (item.target_id === `path:${target.item_name.toLowerCase()}` ||
       target.target_id === `path:${item.item_name.toLowerCase()}`);
  });
}

export function targetLabel(item) {
  return item.host === 'github.com' && item.platform === 'github'
    ? item.item_name : `${item.host} · ${item.item_name}`;
}

function createList(name, getList, add, remove) {
  const { subscribe, set, update } = writable([]);

  // A response started before a successful change may arrive last.
  let pending;
  async function load() {
    const request = pending = {};
    try {
      const response = await getList();
      if (request === pending) set(response[name] || []);
    } catch (err) {
      console.error(`Failed to load ${name}:`, err);
    } finally {
      if (request === pending) pending = undefined;
    }
  }

  return {
    subscribe,
    load,
    async add(target) {
      try {
        await add(target);
      } catch (err) {
        console.error(`Failed to add to ${name}:`, err);
        return false;
      }
      if (name === 'blocks') {
        // Start replacing cards immediately without waiting on another list request.
        resetIssues();
        void fetchIssues();
        update(items => hasTarget(items, target) ? items : [...items, target]);
        // If initial loading hasn't finished we still need older blocks.
        if (pending) void load();
      } else {
        await load();
      }
      return true;
    },
    async remove(target) {
      try {
        await remove(target);
        await load();
      } catch (err) {
        console.error(`Failed to remove from ${name}:`, err);
      }
    }
  };
}

export const favorites = createList('favorites', getFavorites, addFavorite, removeFavorite);
export const blocks = createList('blocks', getBlocks, addBlock, removeBlock);
