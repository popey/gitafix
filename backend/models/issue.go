package models

import "time"

type Issue struct {
	ID                 int64     `json:"id"`
	GitHubID           *int64    `json:"github_id,omitempty"`
	Platform           string    `json:"platform"`
	Host               string    `json:"host"`
	ExternalID         string    `json:"external_id"`
	ProjectID          string    `json:"project_id"`
	NamespaceID        string    `json:"namespace_id"`
	Namespace          string    `json:"namespace"`
	ProjectURL         string    `json:"project_url"`
	LookupKey          string    `json:"lookup_key"`
	Title              string    `json:"title"`
	Description        string    `json:"description"`
	Repo               string    `json:"repo"`
	Language           string    `json:"language"`
	Tags               []string  `json:"tags"`
	URL                string    `json:"url"`
	CreatedAt          time.Time `json:"created_at"`
	FetchedAt          time.Time `json:"fetched_at,omitempty"`
	CommentCount       *int      `json:"comment_count"`
	RepoStars          *int      `json:"repo_stars"`
	RepoDescription    string    `json:"repo_description"`
	RepoContributors   *int      `json:"repo_contributors"`
	RepoForks          *int      `json:"repo_forks"`
	DetectedLanguage   string    `json:"detected_language,omitempty"`   // ISO 639-1 code (e.g., "en", "fr")
	LanguageConfidence float64   `json:"language_confidence,omitempty"` // 0.0-1.0 confidence score
	State              string    `json:"state"`                         // "open", "closed" or "unavailable"
}

type IssuesResponse struct {
	Issues  []Issue `json:"issues"`
	Total   int     `json:"total"`
	HasMore bool    `json:"has_more"`
}
