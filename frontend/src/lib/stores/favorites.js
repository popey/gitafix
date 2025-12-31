import { writable, get } from 'svelte/store';
import { getFavorites, addFavorite, removeFavorite, getBlocks, addBlock, removeBlock } from '../api/client.js';
import { userId } from './user.js';
import { resetIssues } from './issues.js';

// Favorites store
function createFavoritesStore() {
  const { subscribe, set, update } = writable([]);

  return {
    subscribe,
    load: async () => {
      try {
        const currentUserId = get(userId);
        const response = await getFavorites(currentUserId);
        set(response.favorites || []);
      } catch (err) {
        console.error('Failed to load favorites:', err);
      }
    },
    add: async (itemType, itemName) => {
      try {
        const currentUserId = get(userId);
        await addFavorite(currentUserId, itemType, itemName);
        // Refresh the list
        const response = await getFavorites(currentUserId);
        set(response.favorites || []);
      } catch (err) {
        console.error('Failed to add favorite:', err);
      }
    },
    remove: async (itemType, itemName) => {
      try {
        const currentUserId = get(userId);
        await removeFavorite(currentUserId, itemType, itemName);
        // Refresh the list
        const response = await getFavorites(currentUserId);
        set(response.favorites || []);
      } catch (err) {
        console.error('Failed to remove favorite:', err);
      }
    },
    isFavorite: (items, itemType, itemName) => {
      return items.some(f => f.item_type === itemType && f.item_name === itemName);
    }
  };
}

// Blocks store
function createBlocksStore() {
  const { subscribe, set, update } = writable([]);

  return {
    subscribe,
    load: async () => {
      try {
        const currentUserId = get(userId);
        const response = await getBlocks(currentUserId);
        set(response.blocks || []);
      } catch (err) {
        console.error('Failed to load blocks:', err);
      }
    },
    add: async (itemType, itemName) => {
      try {
        const currentUserId = get(userId);
        await addBlock(currentUserId, itemType, itemName);
        // Refresh the list
        const response = await getBlocks(currentUserId);
        set(response.blocks || []);
        // Clear the issue queue so blocked repos are immediately excluded
        resetIssues();
      } catch (err) {
        console.error('Failed to add block:', err);
      }
    },
    remove: async (itemType, itemName) => {
      try {
        const currentUserId = get(userId);
        await removeBlock(currentUserId, itemType, itemName);
        // Refresh the list
        const response = await getBlocks(currentUserId);
        set(response.blocks || []);
      } catch (err) {
        console.error('Failed to remove block:', err);
      }
    },
    isBlocked: (items, itemType, itemName) => {
      return items.some(b => b.item_type === itemType && b.item_name === itemName);
    }
  };
}

export const favorites = createFavoritesStore();
export const blocks = createBlocksStore();
