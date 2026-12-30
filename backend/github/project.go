package github

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
)

const githubSource = `platform='github' AND host='github.com'`

type project struct {
	id, namespaceID, namespace, url string
}

// Use the IDs returned by the repository endpoint. The same browser path
// could later be reused by a different project.
func (info RepoInfo) project(repo string) (project, bool) {
	owner, _, ok := strings.Cut(repo, "/")
	if !ok || info.ID <= 0 || info.Owner.ID <= 0 || (info.FullName != "" && !strings.EqualFold(info.FullName, repo)) {
		return project{}, false
	}
	return project{
		id:          strconv.FormatInt(info.ID, 10),
		namespaceID: strconv.FormatInt(info.Owner.ID, 10),
		namespace:   owner,
		url:         "https://github.com/" + repo,
	}, true
}

// Resolve provisional IDs together. Updating just one row would split a
// project's ranking and let unrefreshed siblings evade a block. Never move
// rows at the old path of a transferred issue or overwrite a native ID.
func promoteProject(ctx context.Context, tx *sql.Tx, repo, projectID, namespaceID string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE issues SET project_id=? WHERE `+githubSource+`
        AND project_id='path:'||lower(?) AND repo=? COLLATE NOCASE`, projectID, repo, repo); err != nil {
		return err
	}
	if namespaceID == "" {
		return nil
	}
	owner, _, _ := strings.Cut(repo, "/")
	_, err := tx.ExecContext(ctx, `UPDATE issues SET namespace_id=? WHERE `+githubSource+`
        AND namespace_id='path:'||lower(?) AND namespace=? COLLATE NOCASE`, namespaceID, owner, owner)
	return err
}
