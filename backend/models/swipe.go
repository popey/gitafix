package models

import "time"

type Swipe struct {
	ID         int64     `json:"id"`
	UserID     string    `json:"user_id"`
	IssueID    int64     `json:"issue_id"`
	Direction  string    `json:"direction"`
	ViewedTime int       `json:"viewed_time"`
	MoreInfo   bool      `json:"more_info"`
	Timestamp  time.Time `json:"timestamp"`
}

type SwipeRequest struct {
	UserID     string `json:"user_id"`
	IssueID    int64  `json:"issue_id"`
	Direction  string `json:"direction"`
	ViewedTime int    `json:"viewed_time"`
	MoreInfo   bool   `json:"more_info"`
}

type SwipeResponse struct {
	Success bool  `json:"success"`
	SwipeID int64 `json:"swipe_id"`
}

type SavedIssue struct {
	ID              int64     `json:"id"`
	Issue           Issue     `json:"issue"`
	PreferenceScore float64   `json:"preference_score,omitempty"`
	SavedAt         time.Time `json:"saved_at"`
}

type SavedIssuesResponse struct {
	SavedIssues []SavedIssue `json:"saved_issues"`
}
