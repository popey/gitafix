package issues

import (
	"maps"
	"strings"
)

// Match whole labels, including namespaced labels like "difficulty: beginner".
// Separators and case can vary between a provider and operator settings.
var separators = strings.NewReplacer("-", " ", "_", " ")

func labelKey(label string) string {
	return strings.Join(strings.Fields(separators.Replace(strings.ToLower(label))), " ")
}

// SameLabels compares the normalized sets without changing display order
// or spelling on a card.
func SameLabels(a, b []string) bool {
	keys := func(tags []string) map[string]bool {
		set := make(map[string]bool, len(tags))
		for _, tag := range tags {
			set[labelKey(tag)] = true
		}
		return set
	}
	return maps.Equal(keys(a), keys(b))
}

func labelScore(key string) int {
	switch key {
	case "good first issue", "first timers only":
		return 3
	case "beginner", "easy", "starter":
		return 2
	case "help wanted":
		return 1
	}
	return 0
}

func beginnerScore(tags []string, aliases map[string]string) int {
	// As with multiple tags, use the strongest match if aliases normalize
	// to the same key. Never depend on Go map iteration order.
	targets := make(map[string]int, len(aliases))
	for label, target := range aliases {
		if key := labelKey(label); key != "" {
			targets[key] = max(targets[key], labelScore(target))
		}
	}
	score := 0
	for _, tag := range tags {
		key := labelKey(tag)
		points, configured := targets[key]
		if !configured {
			if i := strings.LastIndexByte(key, ':'); i >= 0 {
				key = strings.TrimSpace(key[i+1:])
			}
			points = labelScore(key)
		}
		score = max(score, points)
	}
	return score
}

// BeginnerLabels keeps the first spelling of each label for display. Use
// the same normalized keys and aliases for discovery and stored ranking.
func BeginnerLabels(tags []string, aliases map[string]string) ([]string, bool) {
	unique := make([]string, 0, len(tags))
	seen := make(map[string]bool)
	for _, tag := range tags {
		key := labelKey(tag)
		if !seen[key] {
			seen[key] = true
			unique = append(unique, tag)
		}
	}
	return unique, beginnerScore(unique, aliases) > 0
}
