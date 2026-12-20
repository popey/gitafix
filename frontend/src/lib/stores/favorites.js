import { writable } from 'svelte/store';
import { getFavorites, addFavorite, removeFavorite, getBlocks, addBlock, removeBlock } from '../api/client.js';
import { fetchIssues, resetIssues } from './issues.js';

// Favorites store
function createFavoritesStore() {
  const { subscribe, set, update } = writable([]);

  return {
    subscribe,
    load: async () => {
      try {
        const response = await getFavorites();
        set(response.favorites || []);
      } catch (err) {
        console.error('Failed to load favorites:', err);
      }
    },
    add: async (itemType, itemName) => {
      try {
        await addFavorite(itemType, itemName);
        // Refresh the list
        const response = await getFavorites();
        set(response.favorites || []);
      } catch (err) {
        console.error('Failed to add favorite:', err);
      }
    },
    remove: async (itemType, itemName) => {
      try {
        await removeFavorite(itemType, itemName);
        // Refresh the list
        const response = await getFavorites();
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
        const response = await getBlocks();
        set(response.blocks || []);
      } catch (err) {
        console.error('Failed to load blocks:', err);
      }
    },
    add: async (itemType, itemName) => {
      try {
        await addBlock(itemType, itemName);
      } catch (err) {
        console.error('Failed to add block:', err);
        return false;
      }
      resetIssues();
      void fetchIssues();
      // Do not delay the replacement cards on a separate block list request.
      update(items => [...items, { item_type: itemType, item_name: itemName }]);
      return true;
    },
    remove: async (itemType, itemName) => {
      try {
        await removeBlock(itemType, itemName);
        // Refresh the list
        const response = await getBlocks();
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
