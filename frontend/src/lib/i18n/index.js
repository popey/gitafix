import { writable, derived, get } from 'svelte/store';

// Available locales - keys must match filenames (without .json)
// Display names shown in language selector
export const locales = {
  'cy': 'Cymraeg',
  'de': 'Deutsch',
  'es': 'Español',
  'en-GB': 'English (UK)',
  'en-US': 'English (US)',
  'fr': 'Français',
  'id': 'Bahasa Indonesia',
  'ja': '日本語',
  'ko': '한국어',
  'pl': 'Polski',
  'pt-BR': 'Português (Brasil)',
  'pt-PT': 'Português (Portugal)',
  'ru': 'Русский',
  'uk': 'Українська',
  'vi': 'Tiếng Việt',
  'zh-CN': '中文 (简体)',
  'zh-TW': '中文 (繁體)'
};

// Default fallback locale
const DEFAULT_LOCALE = 'en-GB';

// Map base language codes to their default regional variant
// Used when browser reports 'en' but we have 'en-GB' and 'en-US'
const baseToRegional = {
  'en': 'en-GB',
  'pt': 'pt-PT',
  'zh': 'zh-CN'
};

// Current locale
export const locale = writable(DEFAULT_LOCALE);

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
    // Fall back to default if this isn't already it
    if (loc !== DEFAULT_LOCALE) {
      try {
        const fallback = await import(`./locales/${DEFAULT_LOCALE}.json`);
        translations.update(t => ({ ...t, [loc]: fallback.default }));
      } catch (e2) {
        console.error(`Failed to load fallback locale ${DEFAULT_LOCALE}:`, e2);
      }
    }
    return false;
  }
}

// Find the best matching locale for a given language code
function findBestLocale(lang) {
  if (!lang) return null;

  // Normalize: en_GB -> en-GB
  const normalized = lang.replace('_', '-');

  // Exact match (e.g., 'en-GB' matches 'en-GB')
  if (locales[normalized]) {
    return normalized;
  }

  // Case-insensitive match (e.g., 'en-gb' matches 'en-GB')
  const lowerLang = normalized.toLowerCase();
  for (const loc of Object.keys(locales)) {
    if (loc.toLowerCase() === lowerLang) {
      return loc;
    }
  }

  // Base language match (e.g., 'en' -> 'en-GB' via baseToRegional)
  const baseLang = normalized.split('-')[0].toLowerCase();
  if (baseToRegional[baseLang]) {
    return baseToRegional[baseLang];
  }

  // Find any locale starting with this base (e.g., 'pt' finds 'pt-BR' or 'pt-PT')
  for (const loc of Object.keys(locales)) {
    if (loc.toLowerCase().startsWith(baseLang + '-') || loc.toLowerCase() === baseLang) {
      return loc;
    }
  }

  return null;
}

// Initialize with browser language or default
export async function initLocale(preferredLocales = []) {
  await loadTranslations(DEFAULT_LOCALE);
  // Get browser languages (navigator.languages is more complete than navigator.language)
  const browserLangs = typeof navigator !== 'undefined'
    ? [...(navigator.languages || []), navigator.language].filter(Boolean)
    : [];

  // Priority: saved preference > browser languages > default
  const candidates = [...preferredLocales, ...browserLangs, DEFAULT_LOCALE];

  for (const lang of candidates) {
    const matched = findBestLocale(lang);
    if (matched) {
      if (matched !== DEFAULT_LOCALE) await loadTranslations(matched);
      locale.set(matched);
      return matched;
    }
  }

  // Fallback to default
  await loadTranslations(DEFAULT_LOCALE);
  locale.set(DEFAULT_LOCALE);
  return DEFAULT_LOCALE;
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
      const trans = $translations[$locale] || $translations[DEFAULT_LOCALE] || {};
      let text = getNestedValue(trans, key) ?? getNestedValue($translations[DEFAULT_LOCALE], key);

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
    localStorage.setItem('gitafix_locale', loc);
  }

  return true;
}

// Get saved locale preference
export function getSavedLocale() {
  if (typeof localStorage !== 'undefined') {
    return localStorage.getItem('gitafix_locale');
  }
  return null;
}
