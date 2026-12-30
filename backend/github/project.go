package github

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"gitafix/issues"
)

const githubSource = `platform='github' AND host='github.com'`

func native(p issues.Project) bool {
	return p.ID != "" && p.NamespaceID != "" && !strings.HasPrefix(p.ID, "path:") && !strings.HasPrefix(p.NamespaceID, "path:")
}

// Use the IDs returned by the repository endpoint. The same browser path
// could later be reused by a different project.
func (info RepoInfo) project(repo string) (issues.Project, bool) {
	owner, _, ok := strings.Cut(repo, "/")
	if !ok || info.ID <= 0 || info.Owner.ID <= 0 || (info.FullName != "" && !strings.EqualFold(info.FullName, repo)) {
		return issues.Project{}, false
	}
	return issues.Project{
		Name: repo, ID: strconv.FormatInt(info.ID, 10), NamespaceID: strconv.FormatInt(info.Owner.ID, 10),
		Namespace: owner, URL: "https://github.com/" + repo,
	}, true
}

func (info RepoInfo) details(item *issues.Issue) {
	if language := strings.TrimSpace(info.Language); language != "" {
		item.ProjectLanguage = &language
	}
	item.ProjectDescription = info.Description
	item.Stars = info.StargazersCount
	item.Forks = info.ForksCount
}

func promoteProject(ctx context.Context, tx *sql.Tx, repo, projectID, namespaceID string) error {
	owner, _, _ := strings.Cut(repo, "/")
	return issues.PromoteProject(ctx, tx, provider{}.Source(), issues.Project{
		Name: repo, ID: projectID, Namespace: owner, NamespaceID: namespaceID,
	})
}
