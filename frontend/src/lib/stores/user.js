import { writable, get } from 'svelte/store';
import { updatePreferences } from '../api/client.js';

// Generate UUID v4 with fallback for older browsers
function generateUUID() {
  // Try native crypto.randomUUID first (modern browsers)
  if (typeof crypto !== 'undefined' && crypto.randomUUID) {
    return crypto.randomUUID();
  }
  // Fallback for older browsers
  return 'xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx'.replace(/[xy]/g, function(c) {
    const r = Math.random() * 16 | 0;
    const v = c === 'x' ? r : (r & 0x3 | 0x8);
    return v.toString(16);
  });
}

// Generate or retrieve anonymous device ID (UUID v4, no PII)
function getOrCreateDeviceId() {
  try {
    if (typeof localStorage === 'undefined') return generateUUID();

    let deviceId = localStorage.getItem('bugswipe_device_id');
    if (!deviceId) {
      deviceId = generateUUID();
      localStorage.setItem('bugswipe_device_id', deviceId);
    }
    return deviceId;
  } catch (e) {
    console.error('Failed to get/create device ID:', e);
    return generateUUID();
  }
}

export const userId = writable(getOrCreateDeviceId());
export const view = writable('swipe'); // 'swipe' | 'saved' | 'profile'

// Check if onboarding is complete
const storedOnboarding = typeof localStorage !== 'undefined'
  ? localStorage.getItem('bugswipe_onboarding_complete')
  : null;

export const onboardingComplete = writable(storedOnboarding === 'true');

// User preferences from onboarding
const storedPrefs = typeof localStorage !== 'undefined'
  ? localStorage.getItem('bugswipe_preferences')
  : null;

export const userPreferences = writable(
  storedPrefs ? JSON.parse(storedPrefs) : {
    skills: [],
    languages: [],
    frameworks: [],
    humanLanguages: ['en'], // Default to English
    githubUsername: null,
  }
);

export async function completeOnboarding(preferences) {
  userPreferences.set(preferences);

  if (typeof localStorage !== 'undefined') {
    localStorage.setItem('bugswipe_preferences', JSON.stringify(preferences));
  }

  // Sync to backend BEFORE marking onboarding complete
  // This ensures issue filtering works on first fetch
  const currentUserId = get(userId);
  try {
    await updatePreferences(currentUserId, {
      github_username: preferences.githubUsername || '',
      languages: preferences.languages || [],
      human_languages: preferences.humanLanguages || ['en'],
      frameworks: preferences.frameworks || [],
      organizations: [],
      issue_age_preference: 30,
      tag_weights: {}
    });
  } catch (err) {
    console.warn('Failed to sync preferences to backend:', err);
    // Continue anyway - better to show unfiltered issues than block forever
  }

  // Mark onboarding complete AFTER preferences are synced
  onboardingComplete.set(true);
  if (typeof localStorage !== 'undefined') {
    localStorage.setItem('bugswipe_onboarding_complete', 'true');
  }
}

export function resetOnboarding() {
  onboardingComplete.set(false);
  userPreferences.set({ skills: [], languages: [], frameworks: [], humanLanguages: ['en'], githubUsername: null });

  if (typeof localStorage !== 'undefined') {
    localStorage.removeItem('bugswipe_onboarding_complete');
    localStorage.removeItem('bugswipe_preferences');
  }
}

export function resetUser() {
  // Generate a new device ID (UUID)
  const newDeviceId = generateUUID();
  try {
    if (typeof localStorage !== 'undefined') {
      localStorage.setItem('bugswipe_device_id', newDeviceId);
    }
  } catch (e) {
    console.error('Failed to save device ID:', e);
  }
  userId.set(newDeviceId);
  resetOnboarding();
}
