package handlers

import (
	"database/sql"
	"encoding/json"

	"gitafix/models"
)

// Keep source and project metadata consistent across the feed, saved
// issues and library. The library needn't load the full issue text.
const issueSummary = `i.id,i.github_id,i.platform,i.host,i.external_id,i.project_id,
    i.namespace_id,i.namespace,i.project_url,i.lookup_key,i.title,i.repo,COALESCE(i.language,''),
    i.url,i.created_at,COALESCE(i.state,'open'),i.comment_count,i.repo_stars,i.repo_contributors,i.repo_forks`

func summaryDest(i *models.Issue) []any {
	return []any{&i.ID, &i.GitHubID, &i.Platform, &i.Host, &i.ExternalID, &i.ProjectID,
		&i.NamespaceID, &i.Namespace, &i.ProjectURL, &i.LookupKey, &i.Title, &i.Repo, &i.Language,
		&i.URL, &i.CreatedAt, &i.State, &i.CommentCount, &i.RepoStars, &i.RepoContributors, &i.RepoForks}
}

const issueColumns = issueSummary + `,COALESCE(i.description,''),COALESCE(i.tags,'[]'),
    COALESCE(i.repo_description,''),COALESCE(i.detected_language,''),COALESCE(i.language_confidence,0)`

func scanIssue(rows *sql.Rows, i *models.Issue, extra ...any) error {
	var tags string
	dest := append(summaryDest(i), &i.Description, &tags, &i.RepoDescription, &i.DetectedLanguage, &i.LanguageConfidence)
	if err := rows.Scan(append(dest, extra...)...); err != nil {
		return err
	}
	json.Unmarshal([]byte(tags), &i.Tags)
	return nil
}
