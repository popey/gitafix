import { writable, derived, get } from 'svelte/store';

// Available locales
export const locales = {
  en: 'English',
  es: 'Español',
  fr: 'Français',
  de: 'Deutsch',
  zh: '中文',
  ja: '日本語',
  pt: 'Português',
  ko: '한국어'
};

// Current locale
export const locale = writable('en');

// Translations store
const translations = writable({});

// Load translations for a locale
export async function loadTranslations(loc) {
  try {
    const module = await import(`./locales/${loc}.json`);
    translations.update(t => ({ ...t, [loc]: module.default }));
    return true;
  } catch (e) {
    console.warn(`Failed to load translations for ${loc}:`, e);
    // Fall back to English if available
    if (loc !== 'en') {
      try {
        const en = await import('./locales/en.json');
        translations.update(t => ({ ...t, [loc]: en.default }));
      } catch (e2) {
        console.error('Failed to load English fallback:', e2);
      }
    }
    return false;
  }
}

// Initialize with browser language or default to English
export async function initLocale(preferredLocales = []) {
  // Priority: user preference > browser language > English
  const browserLang = typeof navigator !== 'undefined'
    ? navigator.language?.split('-')[0]
    : 'en';

  const candidates = [...preferredLocales, browserLang, 'en'];

  for (const loc of candidates) {
    if (locales[loc]) {
      await loadTranslations(loc);
      locale.set(loc);
      return loc;
    }
  }

  // Default to English
  await loadTranslations('en');
  locale.set('en');
  return 'en';
}

// Translation function - gets nested keys like 'onboarding.welcome.title'
function getNestedValue(obj, path) {
  return path.split('.').reduce((acc, part) => acc?.[part], obj);
}

// Derived store that provides the t() function
export const t = derived(
  [locale, translations],
  ([$locale, $translations]) => {
    return (key, params = {}) => {
      const trans = $translations[$locale] || $translations['en'] || {};
      let text = getNestedValue(trans, key);

      if (text === undefined) {
        // Return key as fallback (helps identify missing translations)
        console.warn(`Missing translation: ${key}`);
        return key;
      }

      // Simple parameter substitution: {name} -> params.name
      if (params && typeof text === 'string') {
        Object.entries(params).forEach(([k, v]) => {
          text = text.replace(new RegExp(`\\{${k}\\}`, 'g'), v);
        });
      }

      return text;
    };
  }
);

// Helper to change locale
export async function setLocale(loc) {
  if (!locales[loc]) {
    console.warn(`Unknown locale: ${loc}`);
    return false;
  }

  const $translations = get(translations);
  if (!$translations[loc]) {
    await loadTranslations(loc);
  }

  locale.set(loc);

  // Persist preference
  if (typeof localStorage !== 'undefined') {
    localStorage.setItem('bugswipe_locale', loc);
  }

  return true;
}

// Get saved locale preference
export function getSavedLocale() {
  if (typeof localStorage !== 'undefined') {
    return localStorage.getItem('bugswipe_locale');
  }
  return null;
}
