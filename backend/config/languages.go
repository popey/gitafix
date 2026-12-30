package config

import (
	"slices"
	"strings"
)

func (l Language) names() []string {
	return slices.Concat([]string{l.ID, l.Label, l.GitHubName}, l.GitHubNames, l.Aliases)
}

// HintLabel only publishes a known display label, never a raw value from
// private source settings. Hints are not free-form project metadata.
func HintLabel(hint string) string {
	hint = strings.TrimSpace(hint)
	if hint != "" {
		for _, l := range Get().Languages {
			if slices.ContainsFunc(l.names(), func(name string) bool { return strings.EqualFold(name, hint) }) {
				return l.Label
			}
		}
	}
	return ""
}

// ExpandLanguages matches IDs, labels and provider spellings in either
// direction. Keep original names on cards and use the existing LOWER(language)
// index for filtering, including rows imported before aliases were added.
func ExpandLanguages(selected []string) []string {
	if len(selected) == 0 {
		return nil
	}
	names := make(map[string]bool)
	for _, lang := range selected {
		name := strings.ToLower(strings.TrimSpace(lang))
		if name == "c / c++" { // Previously a single preference.
			names["c"], names["c++"] = true, true
		} else if name != "" {
			names[name] = true
		}
	}
	languages := Get().Languages
	if len(languages) == 0 {
		// Retain the legacy IDs if the optional config file is unavailable.
		languages = []Language{
			{ID: "cpp", Label: "C++"}, {ID: "csharp", Label: "C#"}, {ID: "fsharp", Label: "F#"},
			{ID: "shell", Label: "Shell / Bash", Aliases: []string{"Bash"}}, {ID: "objectivec", Label: "Objective-C"},
		}
	}
	for _, l := range languages {
		aliases := l.names()
		if slices.ContainsFunc(aliases, func(alias string) bool { return names[strings.ToLower(alias)] }) {
			for _, alias := range aliases {
				if alias != "" {
					names[strings.ToLower(alias)] = true
				}
			}
		}
	}
	expanded := make([]string, 0, len(names))
	for name := range names {
		expanded = append(expanded, name)
	}
	return expanded
}
