import { writable } from 'svelte/store';
import { updatePreferences } from '../api/client.js';

export const view = writable('swipe'); // 'swipe' | 'saved' | 'profile'

// Check if onboarding is complete
const storedOnboarding = typeof localStorage !== 'undefined'
  ? localStorage.getItem('gitafix_onboarding_complete')
  : null;

export const onboardingComplete = writable(storedOnboarding === 'true');

// User preferences from onboarding
const storedPrefs = typeof localStorage !== 'undefined'
  ? localStorage.getItem('gitafix_preferences')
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
    localStorage.setItem('gitafix_preferences', JSON.stringify(preferences));
  }

  // Sync to backend BEFORE marking onboarding complete
  // This ensures issue filtering works on first fetch
  try {
    await updatePreferences({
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
    localStorage.setItem('gitafix_onboarding_complete', 'true');
  }
}

export function resetOnboarding() {
  onboardingComplete.set(false);
  userPreferences.set({ skills: [], languages: [], frameworks: [], humanLanguages: ['en'], githubUsername: null });

  if (typeof localStorage !== 'undefined') {
    localStorage.removeItem('gitafix_onboarding_complete');
    localStorage.removeItem('gitafix_preferences');
  }
}
