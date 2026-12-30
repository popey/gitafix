package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"gitafix/config"
	"gitafix/database"
)

// Use the same definition of a match for discovery and the profile counters
// and lists. The caller aliases issues as i.
func issueFilter(ctx context.Context, userID string) (string, []any, string, error) {
	var langs, humans, username string
	var age, stars int
	err := database.DB.QueryRowContext(ctx, `
  SELECT COALESCE(languages,'[]'),COALESCE(human_languages,'[]'),
    COALESCE(issue_age_preference,0),COALESCE(min_repo_stars,0),COALESCE(github_username,'')
  FROM user_preferences WHERE user_id=?`, userID).Scan(&langs, &humans, &age, &stars, &username)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", nil, "", err
	}
	var languages, human []string
	if err == nil {
		if err := json.Unmarshal([]byte(langs), &languages); err != nil {
			return "", nil, "", err
		}
		if err := json.Unmarshal([]byte(humans), &human); err != nil {
			return "", nil, "", err
		}
	}
	if len(human) == 0 {
		human = []string{"en"}
	}
	filter := ` WHERE COALESCE(i.state,'open')='open'
 AND LENGTH(COALESCE(i.description,''))>20
 AND NOT EXISTS (SELECT 1 FROM user_blocks b WHERE b.user_id=? AND b.item_type='repo'
   AND b.platform=i.platform AND b.host=i.host AND b.target_id=i.project_id)
 AND NOT EXISTS (SELECT 1 FROM user_blocks b WHERE b.user_id=? AND b.item_type='org'
   AND b.platform=i.platform AND b.host=i.host AND b.target_id=i.namespace_id)
 `
	args := []any{userID, userID}
	if stars > 0 {
		// A missing count cannot satisfy an explicit minimum.
		filter += " AND i.repo_stars>=? "
		args = append(args, stars)
	} else {
		// The one-star quality rule only applies to GitHub.
		filter += " AND (i.platform<>'github' OR i.repo_stars>=1) "
	}
	if age > 0 {
		filter += " AND i.created_at>=datetime('now', '-' || ? || ' days') "
		args = append(args, age)
	}
	if expanded := config.ExpandLanguages(languages); len(expanded) > 0 {
		filter += " AND LOWER(i.language) IN (?" + strings.Repeat(",?", len(expanded)-1) + ") "
		for _, l := range expanded {
			args = append(args, l)
		}
	}
	filter += " AND (i.detected_language IN (?" + strings.Repeat(",?", len(human)-1) + ") OR i.detected_language IS NULL OR i.detected_language='' OR COALESCE(i.language_confidence,0)<0.1) "
	for _, l := range human {
		args = append(args, l)
	}
	return filter, args, username, nil
}

const unswiped = ` AND i.id NOT IN (SELECT issue_id FROM swipe_history WHERE user_id=?)
 AND i.id NOT IN (SELECT issue_id FROM saved_issues WHERE user_id=?) `
