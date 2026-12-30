package github

import (
	"time"

	"gitafix/config"
	"gitafix/sources"
	"gitafix/workers"
)

// Keep a margin for interactive requests until GitHub resets the quota.
func lowBudget(limit *RateLimitInfo) bool {
	return limit != nil && limit.Reset.After(time.Now()) && limit.Remaining <= max(2, limit.Limit/10)
}

func Job(client *sources.Client) workers.Job {
	languages := config.GetGitHubLanguages()
	if len(languages) == 0 {
		languages = defaultLanguages
	}
	return languageJob(client, languages)
}

func languageJob(client *sources.Client, languages []string) workers.Job {
	j := workers.Job{
		Provider:    provider{client: client},
		Interactive: client.Authenticated(),
		// A reserved search slot is not an attempted page. Wait before
		// advancing the cursor, without pausing core validation requests.
		BudgetDelay: func() time.Duration {
			delay := client.BudgetDelay()
			if search := lastSearchRateLimit.Load(); lowBudget(search) {
				delay = max(delay, min(time.Until(search.Reset), time.Hour))
			}
			return delay
		},
		Limited: func() bool {
			return client.Paused() || lowBudget(lastCoreRateLimit.Load()) || client.BudgetDelay() > 0
		},
	}
	for _, lang := range languages {
		j.Pages = append(j.Pages,
			workers.Page{Provider: provider{client: client, language: lang, label: "good first issue"}, Limit: 30},
			workers.Page{Provider: provider{client: client, language: lang, label: "help wanted"}, Limit: 20, Delay: 2 * time.Second},
		)
	}
	return j
}
