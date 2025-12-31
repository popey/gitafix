package models

import "time"

// GitHubProfile represents the detected profile data from a GitHub user
type GitHubProfile struct {
	Username      string         `json:"username"`
	AvatarURL     string         `json:"avatar_url"`
	Languages     []string       `json:"languages"`
	Skills        []string       `json:"skills"`
	Stats         GitHubStats    `json:"stats"`
	Cached        bool           `json:"cached"`
	CachedAt      *time.Time     `json:"cached_at,omitempty"`
}

// GitHubStats contains counts of analyzed data
type GitHubStats struct {
	ReposAnalyzed int `json:"repos_analyzed"`
	PRsFound      int `json:"prs_found"`
	ReviewsFound  int `json:"reviews_found"`
}

// GitHubProfileCache represents the cached profile data in the database
type GitHubProfileCache struct {
	Username      string    `json:"username"`
	AvatarURL     string    `json:"avatar_url"`
	Languages     []string  `json:"languages"`
	Skills        []string  `json:"skills"`
	ReposAnalyzed int       `json:"repos_analyzed"`
	PRsFound      int       `json:"prs_found"`
	ReviewsFound  int       `json:"reviews_found"`
	FetchedAt     time.Time `json:"fetched_at"`
}

// ToProfile converts a cache entry to a GitHubProfile response
func (c *GitHubProfileCache) ToProfile() *GitHubProfile {
	return &GitHubProfile{
		Username:  c.Username,
		AvatarURL: c.AvatarURL,
		Languages: c.Languages,
		Skills:    c.Skills,
		Stats: GitHubStats{
			ReposAnalyzed: c.ReposAnalyzed,
			PRsFound:      c.PRsFound,
			ReviewsFound:  c.ReviewsFound,
		},
		Cached:   true,
		CachedAt: &c.FetchedAt,
	}
}

// IsExpired returns true if the cache entry is older than 24 hours
func (c *GitHubProfileCache) IsExpired() bool {
	return time.Since(c.FetchedAt) > 24*time.Hour
}

// ShouldRefresh returns true if the cache is stale (>12 hours) but not expired
func (c *GitHubProfileCache) ShouldRefresh() bool {
	age := time.Since(c.FetchedAt)
	return age > 12*time.Hour && age <= 24*time.Hour
}
