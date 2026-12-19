package handlers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"time"

	"gitafix/database"
)

const cookieName = "__Host-gitafix"
const lifetime = 365 * 24 * time.Hour

var legacyID = regexp.MustCompile(`(?i)^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)

type accountKey struct{}

func accountID(r *http.Request) string {
	return r.Context().Value(accountKey{}).(string)
}

func sessionCookie(value string, age int) *http.Cookie {
	return &http.Cookie{Name: cookieName, Value: value, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: age}
}

func lookupSession(r *http.Request) (string, error) {
	c, err := r.Cookie(cookieName)
	if err != nil || len(c.Value) != 64 {
		return "", sql.ErrNoRows
	}
	digest := sha256.Sum256([]byte(c.Value))
	var id string
	err = database.DB.QueryRowContext(r.Context(), `SELECT id FROM users WHERE session_digest=? AND session_expires>unixepoch()`, digest[:]).Scan(&id)
	return id, err
}

// The browser must send a non-simple header. The API never enables CORS.
func SameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		site := r.Header.Get("Sec-Fetch-Site")
		if r.Header.Get("X-Gitafix") != "1" || (site != "" && site != "same-origin") {
			http.Error(w, "Same-origin request required", http.StatusForbidden)
			return
		}
		if r.URL.Query().Has("user_id") {
			http.Error(w, "Unexpected account identifier", 400)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// StartSession resumes an existing session or creates one. Legacy device IDs
// can only be exchanged once, during an explicitly enabled rollout window.
func StartSession(until time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, err := lookupSession(r)
		if err == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "Session unavailable", 503)
			return
		}

		var req struct {
			LegacyID string `json:"legacy_id"`
		}
		if !decodeBody(w, r, &req) {
			return
		}
		secret := make([]byte, 32)
		rand.Read(secret)
		token := hex.EncodeToString(secret)
		digest := sha256.Sum256([]byte(token))
		expires := time.Now().Add(lifetime).Unix()
		if req.LegacyID != "" {
			if !time.Now().Before(until) || !legacyID.MatchString(req.LegacyID) {
				http.Error(w, "Migration unavailable", 409)
				return
			}
			var result sql.Result
			result, err = database.DB.ExecContext(r.Context(), `UPDATE users SET session_digest=?,session_expires=? WHERE id=? AND session_digest IS NULL`, digest[:], expires, req.LegacyID)
			if err == nil {
				var changed int64
				changed, err = result.RowsAffected()
				if err == nil && changed != 1 {
					http.Error(w, "Migration unavailable", 409)
					return
				}
			}
		} else {
			var id [16]byte
			rand.Read(id[:])
			id[6] = (id[6] & 15) | 64
			id[8] = (id[8] & 63) | 128
			user := fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
			_, err = database.DB.ExecContext(r.Context(), `INSERT INTO users(id,session_digest,session_expires) VALUES(?,?,?)`, user, digest[:], expires)
		}
		if err != nil {
			http.Error(w, "Session unavailable", 503)
			return
		}
		http.SetCookie(w, sessionCookie(token, int(lifetime.Seconds())))
		w.WriteHeader(http.StatusNoContent)
	}
}

func RequireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := lookupSession(r)
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "Session required", 401)
			return
		}
		if err != nil {
			http.Error(w, "Session unavailable", 503)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), accountKey{}, id)))
	})
}

func DeleteUser(w http.ResponseWriter, r *http.Request) {
	var req struct{}
	if !decodeBody(w, r, &req) {
		return
	}
	result, err := database.DB.ExecContext(r.Context(), `DELETE FROM users WHERE id=?`, accountID(r))
	if err != nil {
		http.Error(w, "Could not delete account", 500)
		return
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		http.Error(w, "Account unavailable", 409)
		return
	}
	http.SetCookie(w, sessionCookie("", -1))
	w.WriteHeader(http.StatusNoContent)
}
