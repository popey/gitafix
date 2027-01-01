package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"gitafix/codeberg"
	"gitafix/config"
	"gitafix/database"
	"gitafix/github"
	"gitafix/gitlab"
	"gitafix/handlers"
	"gitafix/launchpad"
	appmiddleware "gitafix/middleware"
	"gitafix/reports"
	"gitafix/sources"
	"gitafix/workers"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

func main() {
	// CLI flags
	generateReport := flag.Bool("report", false, "Generate stats report and exit")
	serveOnly := flag.Bool("serve-only", false, "Disable scheduled jobs and external issue fetching")
	recheck := flag.String("recheck", "", "Revalidate a cached open issue URL and exit")
	flag.Parse()
	clients, err := sources.Load(os.Getenv, nil)
	if err != nil {
		log.Fatal(err)
	}
	// Load configuration
	configPath := os.Getenv("CONFIG_PATH")
	if configPath == "" {
		configPath = "./config.json"
	}
	if err := config.Load(configPath); err != nil {
		log.Printf("Warning: Failed to load config from %s: %v", configPath, err)
	}

	github.InitLanguageMap(config.Get().Languages)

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

	jobs := issueWorkers(clients, *serveOnly)
	if *recheck != "" {
		if err := jobs.RecheckURL(context.Background(), *recheck); err != nil {
			log.Fatal(err)
		}
		return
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

	var deadline time.Time
	if raw := os.Getenv("LEGACY_MIGRATION_UNTIL"); raw != "" {
		var err error
		deadline, err = time.Parse(time.RFC3339, raw)
		if err != nil || deadline.After(time.Now().Add(30*24*time.Hour)) {
			log.Fatal("Invalid migration deadline (maximum 30 days)")
		}
	}
	var proxy netip.Addr
	if raw := os.Getenv("TRUSTED_PROXY_IP"); raw != "" {
		var err error
		proxy, err = netip.ParseAddr(raw)
		if err != nil {
			log.Fatal("Invalid trusted proxy IP")
		}
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "5010"
	}
	platforms := sources.Platforms(clients)
	listener, err := listenAPI(":"+port, platforms)
	if err != nil {
		log.Fatal(err)
	}
	if !*serveOnly {
		go jobs.Run(context.Background(), 10*time.Minute, 6*time.Hour)
		// Start hourly stats report generator
		dataDir := filepath.Dir(dbPath)
		reports.StartReportScheduler(dataDir)
	}

	server := &http.Server{Handler: newRouter(deadline, proxy, jobs, platforms),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	log.Printf("Starting gitafix server on port %s", port)
	log.Fatal(server.Serve(listener))
}

// A process that cannot take over the port must not clear preferences
// belonging to readers of the running service.
func listenAPI(addr string, platforms []sources.Platform) (net.Listener, error) {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	if err := handlers.ResetDisabledPreferences(platforms); err != nil {
		listener.Close()
		return nil, fmt.Errorf("reset disabled platform preferences: %w", err)
	}
	return listener, nil
}

func issueWorkers(clients map[string]*sources.Client, serveOnly bool) *workers.Workers {
	// Rehearsals must also suppress interactive profile and activity requests.
	if serveOnly {
		clients = nil
	}
	github.SetClient(clients["github"])
	var jobs []workers.Job
	if client := clients["github"]; client != nil {
		jobs = append(jobs, github.Job(client))
	}
	if client := clients["gitlab"]; client != nil {
		jobs = append(jobs, gitlab.Job(client))
	}
	if client := clients["codeberg"]; client != nil {
		jobs = append(jobs, codeberg.Job(client))
	}
	if client := clients["launchpad"]; client != nil {
		jobs = append(jobs, launchpad.Job(client))
	}
	return workers.New(jobs...)
}

func newRouter(deadline time.Time, proxy netip.Addr, jobs *workers.Workers, platforms []sources.Platform) http.Handler {
	feed := handlers.Feed{Workers: jobs, Platforms: platforms}
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Get("/api/health", handlers.HealthCheck)
	r.Route("/api", func(r chi.Router) {
		r.Use(appmiddleware.NewRateLimiter(100, time.Minute, proxy).Limit)
		r.Get("/config", feed.GetConfig)
		r.Group(func(r chi.Router) {
			r.Use(handlers.SameOrigin)
			r.Post("/session", handlers.StartSession(deadline))
			r.Group(func(r chi.Router) {
				r.Use(handlers.RequireSession)
				r.Get("/session", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
				r.Get("/issues", feed.GetIssues)
				r.Post("/swipe", handlers.RecordSwipe)
				r.Post("/swipe/undo", handlers.UndoSwipe)
				r.Post("/saved", handlers.SaveIssue)
				r.Get("/saved", handlers.GetSavedIssues)
				r.Delete("/saved", handlers.DeleteSavedIssue)
				r.Get("/saved/ranked", handlers.GetRankedSavedIssues)
				r.Get("/preferences", handlers.GetPreferences)
				r.Post("/preferences", feed.UpdatePreferences)
				r.Post("/user/delete", handlers.DeleteUser)

				// GitHub profile lookup
				r.Get("/github/user/{username}/profile", handlers.GetGitHubUserProfile)

				// User stats
				r.Get("/stats", feed.GetStats)

				// Favorites (repos/orgs user wants to see more of)
				r.Get("/favorites", handlers.Favorites.List)
				r.Post("/favorites", handlers.Favorites.Change)
				r.Delete("/favorites", handlers.Favorites.Change)

				// Blocks (repos/orgs user never wants to see)
				r.Get("/blocks", handlers.Blocks.List)
				r.Post("/blocks", handlers.Blocks.Change)
				r.Delete("/blocks", handlers.Blocks.Change)

				// Issue flags (user reports - admin-only visibility in reports)
				r.Post("/issues/{issueID}/flag", handlers.FlagIssue)

				r.Get("/library/{list}", feed.Library)
				r.Get("/site-stats", handlers.GetAdminStats)
			})
		})
	})
	return r
}
