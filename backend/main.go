package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"gitafix/config"
	"gitafix/database"
	"gitafix/github"
	"gitafix/handlers"
	appmiddleware "gitafix/middleware"
	"gitafix/reports"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
)

func main() {
	// CLI flags
	generateReport := flag.Bool("report", false, "Generate stats report and exit")
	flag.Parse()
	// Load configuration
	configPath := os.Getenv("CONFIG_PATH")
	if configPath == "" {
		configPath = "./config.json"
	}
	if err := config.Load(configPath); err != nil {
		log.Printf("Warning: Failed to load config from %s: %v", configPath, err)
	}

	// Initialize database
	dbPath := os.Getenv("DATABASE_PATH")
	if dbPath == "" {
		dbPath = "./data/gitafix.db"
	}

	if err := database.Initialize(dbPath); err != nil {
		log.Fatalf("Failed to initialize database: %v", err)
	}
	defer database.Close()

	// Run migrations
	if err := database.RunMigrations(); err != nil {
		log.Fatalf("Failed to run migrations: %v", err)
	}

	// Handle -report flag: generate report and exit
	if *generateReport {
		dataDir := filepath.Dir(dbPath)
		report, err := reports.GenerateReport()
		if err != nil {
			log.Fatalf("Failed to generate report: %v", err)
		}
		fmt.Println(report.ToMarkdown())
		// Also write to file
		if err := reports.WriteReportToFile(dataDir); err != nil {
			log.Printf("Warning: Failed to write report file: %v", err)
		}
		return
	}

	// Seed issues in background if database is empty (non-blocking so server starts immediately)
	go func() {
		if err := handlers.SeedIssuesIfEmpty(); err != nil {
			log.Printf("Warning: Failed to seed issues: %v", err)
		}
	}()

	// Start background issue validation worker (every 30 minutes)
	github.StartValidationWorker(30 * time.Minute)

	// Start hourly stats report generator
	dataDir := filepath.Dir(dbPath)
	reports.StartReportScheduler(dataDir)

	// Create router
	r := chi.NewRouter()

	// Rate limiter: 100 requests per minute per IP (generous for normal use, blocks enumeration)
	rateLimiter := appmiddleware.NewRateLimiter(100, time.Minute)

	// Middleware
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(rateLimiter.Limit)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   []string{"*"},
		AllowedMethods:   []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type"},
		AllowCredentials: true,
		MaxAge:           300,
	}))

	// API routes
	r.Route("/api", func(r chi.Router) {
		r.Get("/health", handlers.HealthCheck)
		r.Get("/config", handlers.GetConfig)
		r.Get("/issues", handlers.GetIssues)
		r.Post("/swipe", handlers.RecordSwipe)
		r.Post("/swipe/undo", handlers.UndoSwipe)
		r.Post("/saved", handlers.SaveIssue)
		r.Get("/saved", handlers.GetSavedIssues)
		r.Delete("/saved", handlers.DeleteSavedIssue)
		r.Get("/saved/ranked", handlers.GetRankedSavedIssues)
		r.Get("/preferences", handlers.GetPreferences)
		r.Post("/preferences", handlers.UpdatePreferences)
		r.Post("/user/delete", handlers.DeleteUser)

		// GitHub profile lookup
		r.Get("/github/user/{username}/profile", handlers.GetGitHubUserProfile)

		// User stats
		r.Get("/stats", handlers.GetStats)

		// Favorites (repos/orgs user wants to see more of)
		r.Get("/favorites", handlers.GetFavorites)
		r.Post("/favorites", handlers.AddFavorite)
		r.Delete("/favorites", handlers.RemoveFavorite)

		// Blocks (repos/orgs user never wants to see)
		r.Get("/blocks", handlers.GetBlocks)
		r.Post("/blocks", handlers.AddBlock)
		r.Delete("/blocks", handlers.RemoveBlock)

		// Issue flags (user reports - admin-only visibility in reports)
		r.Post("/issues/{issueID}/flag", handlers.FlagIssue)

		// Admin endpoints (dev only)
		r.Get("/admin/issues", handlers.GetAllIssues)
		r.Get("/admin/issues/skipped", handlers.GetSkippedIssues)
		r.Get("/admin/issues/saved", handlers.GetSavedIssuesDump)
		r.Get("/admin/issues/available", handlers.GetAvailableIssues)
		r.Get("/admin/issues/filtered", handlers.GetFilteredIssues)

		// Site-wide stats (public)
		r.Get("/admin/stats", handlers.GetAdminStats)
	})

	// Start server
	port := os.Getenv("PORT")
	if port == "" {
		port = "5010"
	}

	log.Printf("Starting gitafix server on port %s", port)
	if err := http.ListenAndServe(":"+port, r); err != nil {
		log.Fatalf("Server failed: %v", err)
	}
}
