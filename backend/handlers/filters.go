package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"gitafix/config"
	"gitafix/database"
)

type rankingPreferences struct {
	username, preferred string
	platforms           []string
}

// Use the same definition of a match for discovery and the profile counters
// and lists. The caller aliases issues as i.
func (feed Feed) issueFilter(ctx context.Context, userID string) (string, []any, rankingPreferences, error) {
	var langs, humans string
	var ranking rankingPreferences
	var selection sql.NullString
	var age, stars int
	err := database.DB.QueryRowContext(ctx, `
  SELECT COALESCE(languages,'[]'),COALESCE(human_languages,'[]'),
    COALESCE(issue_age_preference,0),COALESCE(min_repo_stars,0),COALESCE(github_username,''),platforms,preferred_platform
  FROM user_preferences WHERE user_id=?`, userID).Scan(&langs, &humans, &age, &stars, &ranking.username, &selection, &ranking.preferred)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", nil, rankingPreferences{}, err
	}
	var languages, human []string
	if err == nil {
		if err := json.Unmarshal([]byte(langs), &languages); err != nil {
			return "", nil, rankingPreferences{}, err
		}
		if err := json.Unmarshal([]byte(humans), &human); err != nil {
			return "", nil, rankingPreferences{}, err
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
	var selected []string
	if selection.Valid {
		if err := json.Unmarshal([]byte(selection.String), &selected); err != nil {
			return "", nil, rankingPreferences{}, err
		}
	}
	// Intersect at read time. An unavailable explicit selection stays empty
	// until the reader changes it or the source returns.
	var placeholders []string
	column := "i.platform"
	for _, p := range feed.Platforms {
		if !selection.Valid || slices.Contains(selected, p.ID) {
			placeholders = append(placeholders, "?")
			args = append(args, p.ID)
			ranking.platforms = append(ranking.platforms, p.ID)
		}
	}
	// An index on (platform, host, ...) can force a full sort of the
	// catalogue for a date-ordered library page. For broad selections,
	// unary + lets SQLite use the date or language index instead. Keep
	// the platform index available for narrow single-source searches.
	if !selection.Valid || len(placeholders) > 1 || slices.Contains(selected, "github") {
		column = "+i.platform"
	}
	// SQLite defines IN () as false.
	filter += " AND " + column + " IN (" + strings.Join(placeholders, ",") + ") "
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
	return filter, args, ranking, nil
}

const unswiped = ` AND i.id NOT IN (SELECT issue_id FROM swipe_history WHERE user_id=?)
 AND i.id NOT IN (SELECT issue_id FROM saved_issues WHERE user_id=?) `
