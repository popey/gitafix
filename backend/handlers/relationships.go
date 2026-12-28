package handlers

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"

	"gitafix/database"
)

// The two lists have the same target and ownership rules. Only these fixed
// table names are used to construct SQL, never a path supplied by the client.
type relationshipList string

const (
	Favorites relationshipList = "favorites"
	Blocks    relationshipList = "blocks"
)

type target struct {
	Platform string `json:"platform"`
	Host     string `json:"host"`
	ItemType string `json:"item_type"`
	TargetID string `json:"target_id"`
	ItemName string `json:"item_name"`
}

type relationship struct {
	target
	ID        int64  `json:"id"`
	CreatedAt string `json:"created_at"`
}

func (list relationshipList) List(w http.ResponseWriter, r *http.Request) {
	rows, err := database.DB.QueryContext(r.Context(), `
		SELECT id, platform, host, item_type, target_id, item_name, created_at
		FROM user_`+string(list)+` WHERE user_id=? ORDER BY created_at DESC, id DESC`, accountID(r))
	if err != nil {
		http.Error(w, "List unavailable", 500)
		return
	}
	defer rows.Close()
	items := []relationship{}
	for rows.Next() {
		var item relationship
		if err := rows.Scan(&item.ID, &item.Platform, &item.Host, &item.ItemType,
			&item.TargetID, &item.ItemName, &item.CreatedAt); err != nil {
			http.Error(w, "List unavailable", 500)
			return
		}
		items = append(items, item)
	}
	if rows.Err() != nil {
		http.Error(w, "List unavailable", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[relationshipList][]relationship{list: items})
}

// Change accepts old GitHub-only name requests or a complete scoped identity.
// Never interpret a partial identity as a request to change GitHub settings.
func (list relationshipList) Change(w http.ResponseWriter, r *http.Request) {
	var t target
	if !decodeBody(w, r, &t) {
		return
	}
	if t.ItemType != "repo" && t.ItemType != "org" {
		http.Error(w, "Invalid item_type", 400)
		return
	}
	table := "user_" + string(list)
	key, path := "project_id", "repo"
	legacyKey := database.GitHubProjectTarget
	if t.ItemType == "org" {
		key, path = "namespace_id", "namespace"
		legacyKey = database.GitHubNamespaceTarget
	}

	args := []any{sql.Named("user", accountID(r)), sql.Named("kind", t.ItemType)}
	insert := `INSERT INTO ` + table + `(user_id,item_type,platform,host,target_id,item_name) `
	remove := `DELETE FROM ` + table + ` WHERE user_id=:user AND item_type=:kind `
	var query string
	if t.Platform == "" && t.Host == "" && t.TargetID == "" {
		if t.ItemName == "" || len(t.ItemName) > 150 || strings.ContainsAny(t.ItemName, "\r\n\x00") {
			http.Error(w, "Invalid GitHub name", 400)
			return
		}
		args = append(args, sql.Named("name", t.ItemName))
		if r.Method == http.MethodDelete {
			// A project may have disappeared from the catalogue. Prefer the
			// current ID when the same GitHub path has since been reused.
			query = remove + `AND platform='github' AND host='github.com' AND target_id=(
				SELECT target_id FROM ` + table + ` WHERE user_id=:user AND item_type=:kind
				AND platform='github' AND host='github.com' AND item_name=:name COLLATE NOCASE
				ORDER BY target_id=(` + legacyKey + `) DESC, id DESC LIMIT 1)`
		} else {
			query = insert + `VALUES(:user,:kind,'github','github.com',` + legacyKey + `,:name)
				ON CONFLICT DO NOTHING`
		}
	} else {
		if t.Platform == "" || t.Host == "" || t.TargetID == "" {
			http.Error(w, "Incomplete target", 400)
			return
		}
		args = append(args, sql.Named("platform", t.Platform), sql.Named("host", t.Host))
		targetID := ":target"
		// GitHub metadata may have arrived while this card was on screen.
		// Only provisional GitHub keys can resolve by path.
		if name, ok := strings.CutPrefix(t.TargetID, "path:"); ok && t.Platform == "github" && t.Host == "github.com" {
			targetID = legacyKey
			args = append(args, sql.Named("name", name))
		} else {
			args = append(args, sql.Named("target", t.TargetID))
		}
		if r.Method == http.MethodDelete {
			query = remove + `AND platform=:platform AND host=:host AND target_id=` + targetID
		} else {
			// Use the catalogue's display name, including long nested paths.
			// Do not trust a client-supplied name or manufacture an owner.
			query = insert + `SELECT :user,:kind,platform,host,` + key + `,` + path + `
				FROM issues WHERE platform=:platform AND host=:host AND ` + key + `=` + targetID + ` AND ` + path + `<>''
				ORDER BY COALESCE(last_checked_at,fetched_at) DESC,id DESC LIMIT 1
				ON CONFLICT DO UPDATE SET item_name=excluded.item_name`
		}
	}
	result, err := database.DB.ExecContext(r.Context(), query, args...)
	if err != nil {
		http.Error(w, "Could not update list", 500)
		return
	}
	if r.Method == http.MethodPost && t.TargetID != "" {
		if count, _ := result.RowsAffected(); count == 0 {
			http.Error(w, "Unknown target", 400)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}
