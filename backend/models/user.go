package models

import "time"

type User struct {
	ID        int64     `json:"id"`
	Email     string    `json:"email,omitempty"`
	GitHubID  int64     `json:"github_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type UserPreferences struct {
	PreferredPlatform  string             `json:"preferred_platform"`
	Platforms          []string           `json:"platforms"`
	GitHubUsername     string             `json:"github_username,omitempty"`
	Languages          []string           `json:"languages"`       // Programming languages
	HumanLanguages     []string           `json:"human_languages"` // Written/spoken languages for issue filtering (ISO 639-1 codes)
	Frameworks         []string           `json:"frameworks"`
	Organizations      []string           `json:"organizations"`
	IssueAgePreference int                `json:"issue_age_preference"` // Max issue age in days (0 = no filter)
	MinRepoStars       int                `json:"min_repo_stars"`       // Minimum repo stars (0 = no filter)
	TagWeights         map[string]float64 `json:"tag_weights"`
	CreatedAt          time.Time          `json:"created_at,omitempty"`
	UpdatedAt          time.Time          `json:"updated_at,omitempty"`
}
