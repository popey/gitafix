// Map every accepted spelling to the same option, including legacy preferences.
export function languageOptions(languages) {
  const options = new Map();
  for (const language of languages) {
    const names = [language.id, language.label, language.github_name,
      ...(language.aliases || []), ...(language.github_names || [])];
    for (const name of names) {
      if (name) options.set(name.toLowerCase(), language);
    }
  }
  return options;
}

// Keep custom languages while using the same IDs as onboarding for known ones.
export function selectedLanguageIds(values, options) {
  const selected = new Map();
  for (const value of values) {
    const name = value.trim();
    if (!name) continue;
    const id = options.get(name.toLowerCase())?.id ?? name;
    if (!selected.has(id.toLowerCase())) selected.set(id.toLowerCase(), id);
  }
  return [...selected.values()];
}
