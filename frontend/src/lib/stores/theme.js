import { writable } from 'svelte/store';

// Get initial theme from localStorage or system preference
function getInitialTheme() {
  try {
    if (typeof window === 'undefined') return 'dark';

    const stored = localStorage.getItem('theme');
    if (stored) return stored;

    return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  } catch (e) {
    console.error('Failed to get initial theme:', e);
    return 'dark';
  }
}

export const theme = writable(getInitialTheme());

// Subscribe to changes and update DOM + localStorage
theme.subscribe(value => {
  try {
    if (typeof window === 'undefined') return;

    document.documentElement.setAttribute('data-theme', value);
    localStorage.setItem('theme', value);

    // Update meta theme-color for mobile browsers
    const metaTheme = document.querySelector('meta[name="theme-color"]');
    if (metaTheme) {
      metaTheme.content = value === 'dark' ? '#121212' : '#ffffff';
    }
  } catch (e) {
    console.error('Failed to update theme:', e);
  }
});

export function toggleTheme() {
  theme.update(current => current === 'dark' ? 'light' : 'dark');
}
