package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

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
 AND LENGTH(COALESCE(i.description,''))>20 AND COALESCE(i.repo_stars,0)>=?
 AND i.repo COLLATE NOCASE NOT IN (SELECT item_name FROM user_blocks WHERE user_id=? AND item_type='repo')
 AND NOT EXISTS (SELECT 1 FROM user_blocks b WHERE b.user_id=? AND b.item_type='org'
   AND substr(i.repo,1,instr(i.repo,'/')-1)=b.item_name COLLATE NOCASE)
 `
	args := []any{max(1, stars), userID, userID}
	if age > 0 {
		filter += " AND i.created_at>=datetime('now', '-' || ? || ' days') "
		args = append(args, age)
	}
	if expanded := expandLanguages(languages); len(expanded) > 0 {
		filter += " AND LOWER(i.language) IN (LOWER(?)" + strings.Repeat(",LOWER(?)", len(expanded)-1) + ") "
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
