// Package config loads and validates the pr-approver agent configuration from
// environment variables.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// MergeMethod is the GitHub merge strategy used when merging an approved PR.
type MergeMethod string

const (
	MergeSquash MergeMethod = "squash"
	MergeMerge  MergeMethod = "merge"
	MergeRebase MergeMethod = "rebase"
)

// Config holds all runtime configuration for the pr-approver agent.
type Config struct {
	GitHubToken    string        // GITHUB_TOKEN (required)
	GitHubAltToken string        // GITHUB_ALT_TOKEN (optional; required only if a criterion sets altToken)
	GitHubOrg      string        // GITHUB_ORG (required)
	OpenAIKey      string        // OPENAI_API_KEY (required)
	OpenAIModel    string        // OPENAI_MODEL (default gpt-4o)
	CriteriaFile   string        // CRITERIA_FILE (default /app/criteria.json)
	PollInterval   time.Duration // POLL_INTERVAL (default 5m)
	MergeMethod    MergeMethod   // MERGE_METHOD (default squash)
	MaxDiffBytes   int           // MAX_DIFF_BYTES (default 30000)
	RequireCheck   bool          // REQUIRE_CHECKS (default true)
	DryRun         bool          // DRY_RUN (default false)
}

// Load reads configuration from the environment, applying defaults and
// validating required values. It returns an error listing every problem found
// so misconfiguration can be fixed in one pass.
func Load() (*Config, error) {
	c := &Config{
		GitHubToken:    os.Getenv("GITHUB_TOKEN"),
		GitHubAltToken: os.Getenv("GITHUB_ALT_TOKEN"),
		GitHubOrg:      os.Getenv("GITHUB_ORG"),
		OpenAIKey:      os.Getenv("OPENAI_API_KEY"),
		OpenAIModel:    getenvDefault("OPENAI_MODEL", "gpt-4o"),
		CriteriaFile:   getenvDefault("CRITERIA_FILE", "data/criteria.json"),
	}

	var errs []string

	if c.GitHubToken == "" {
		errs = append(errs, "GITHUB_TOKEN is required")
	}
	if c.GitHubOrg == "" {
		errs = append(errs, "GITHUB_ORG is required")
	}
	if c.OpenAIKey == "" {
		errs = append(errs, "OPENAI_API_KEY is required")
	}

	var err error
	if c.PollInterval, err = parseDuration("POLL_INTERVAL", 5*60*time.Second); err != nil {
		errs = append(errs, err.Error())
	}
	if c.PollInterval <= 0 {
		errs = append(errs, "POLL_INTERVAL must be positive")
	}

	if c.MergeMethod, err = parseMergeMethod("MERGE_METHOD", MergeSquash); err != nil {
		errs = append(errs, err.Error())
	}

	if c.MaxDiffBytes, err = parseInt("MAX_DIFF_BYTES", 30000); err != nil {
		errs = append(errs, err.Error())
	}

	if c.RequireCheck, err = parseBool("REQUIRE_CHECKS", true); err != nil {
		errs = append(errs, err.Error())
	}
	if c.DryRun, err = parseBool("DRY_RUN", false); err != nil {
		errs = append(errs, err.Error())
	}

	if len(errs) > 0 {
		return nil, fmt.Errorf("invalid configuration:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return c, nil
}

func getenvDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func parseDuration(key string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return def, fmt.Errorf("%s is not a valid duration (e.g. 60s, 2m): %q", key, v)
	}
	return d, nil
}

func parseInt(key string, def int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def, fmt.Errorf("%s is not a valid integer: %q", key, v)
	}
	return n, nil
}

func parseBool(key string, def bool) (bool, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def, fmt.Errorf("%s is not a valid boolean (true/false): %q", key, v)
	}
	return b, nil
}

func parseMergeMethod(key string, def MergeMethod) (MergeMethod, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	switch MergeMethod(strings.ToLower(v)) {
	case MergeSquash, MergeMerge, MergeRebase:
		return MergeMethod(strings.ToLower(v)), nil
	default:
		return def, fmt.Errorf("%s must be one of squash|merge|rebase: %q", key, v)
	}
}
