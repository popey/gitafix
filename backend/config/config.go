package config

import (
	"encoding/json"
	"log"
	"os"
	"sync"
)

// Language represents a programming language option
type Language struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Color       string   `json:"color"`
	Aliases     []string `json:"aliases,omitempty"`
	GitHubName  string   `json:"github_name,omitempty"`
	GitHubNames []string `json:"github_names,omitempty"`
}

// Framework represents a framework option
type Framework struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Skill represents a contribution skill option
type Skill struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Icon  string `json:"icon"`
}

// HumanLanguage represents a written/spoken language for filtering issues
type HumanLanguage struct {
	ID    string `json:"id"`    // ISO 639-1 code (e.g., "en", "fr")
	Label string `json:"label"` // Display name (e.g., "English", "French")
}

// AppConfig holds all application configuration
type AppConfig struct {
	Languages      []Language             `json:"languages"`
	Frameworks     map[string][]Framework `json:"frameworks"`
	Skills         []Skill                `json:"skills"`
	HumanLanguages []HumanLanguage        `json:"humanLanguages"`
}

var (
	config     *AppConfig
	configOnce sync.Once
	configPath string
)

// Load reads the configuration from file
func Load(path string) error {
	configPath = path

	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	var cfg AppConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return err
	}

	config = &cfg
	log.Printf("Loaded config: %d languages, %d framework groups, %d skills, %d human languages",
		len(cfg.Languages), len(cfg.Frameworks), len(cfg.Skills), len(cfg.HumanLanguages))

	return nil
}

// Get returns the current configuration
func Get() *AppConfig {
	if config == nil {
		return &AppConfig{
			Languages:      []Language{},
			Frameworks:     map[string][]Framework{},
			Skills:         []Skill{},
			HumanLanguages: []HumanLanguage{{ID: "en", Label: "English"}},
		}
	}
	return config
}

// GetGitHubLanguages returns the list of GitHub language names for fetching issues
func GetGitHubLanguages() []string {
	if config == nil {
		return []string{}
	}

	var langs []string
	for _, l := range config.Languages {
		if len(l.GitHubNames) > 0 {
			langs = append(langs, l.GitHubNames...)
		} else if l.GitHubName != "" {
			langs = append(langs, l.GitHubName)
		} else {
			langs = append(langs, l.Label)
		}
	}
	return langs
}

// Reload re-reads the configuration from file (for hot reload)
func Reload() error {
	if configPath == "" {
		return nil
	}
	return Load(configPath)
}
