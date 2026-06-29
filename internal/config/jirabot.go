package config

import (
	"fmt"
	"os"
	"strings"
)

// RespondMode controls which Mattermost posts the jira-bot reacts to.
type RespondMode string

const (
	RespondBoth     RespondMode = "both"     // DMs + @mentions (default)
	RespondDMs      RespondMode = "dms"      // direct messages only
	RespondMentions RespondMode = "mentions" // @mentions only
	RespondAll      RespondMode = "all"      // every visible post (use with care)
)

// JiraBotConfig holds runtime configuration for the jira-bot agent.
type JiraBotConfig struct {
	MattermostURL   string // MATTERMOST_URL (required), e.g. https://mm.example.com
	MattermostToken string // MATTERMOST_TOKEN (required), bot access token

	JiraBaseURL  string // JIRA_BASE_URL (required), e.g. https://acme.atlassian.net
	JiraEmail    string // JIRA_EMAIL (required)
	JiraAPIToken string // JIRA_API_TOKEN (required)

	OpenAIKey   string // OPENAI_API_KEY (required)
	OpenAIModel string // OPENAI_MODEL (default gpt-4o)

	DefaultProject string      // JIRA_DEFAULT_PROJECT (optional)
	MaxToolSteps   int         // MAX_TOOL_STEPS (default 6)
	MaxSearch      int         // MAX_SEARCH_RESULTS (default 20)
	RespondTo      RespondMode // RESPOND_TO (default both)
	ThreadContext  bool        // THREAD_CONTEXT (default true)
	DryRun         bool        // DRY_RUN (default false) — block Jira write tools
}

// LoadJiraBot reads jira-bot configuration from the environment, applying
// defaults and validating required values. It reuses the shared env helpers.
func LoadJiraBot() (*JiraBotConfig, error) {
	c := &JiraBotConfig{
		MattermostURL:   strings.TrimRight(os.Getenv("MATTERMOST_URL"), "/"),
		MattermostToken: os.Getenv("MATTERMOST_TOKEN"),
		JiraBaseURL:     strings.TrimRight(os.Getenv("JIRA_BASE_URL"), "/"),
		JiraEmail:       os.Getenv("JIRA_EMAIL"),
		JiraAPIToken:    os.Getenv("JIRA_API_TOKEN"),
		OpenAIKey:       os.Getenv("OPENAI_API_KEY"),
		OpenAIModel:     getenvDefault("OPENAI_MODEL", "gpt-4o"),
		DefaultProject:  os.Getenv("JIRA_DEFAULT_PROJECT"),
	}

	var errs []string
	required := map[string]string{
		"MATTERMOST_URL":   c.MattermostURL,
		"MATTERMOST_TOKEN": c.MattermostToken,
		"JIRA_BASE_URL":    c.JiraBaseURL,
		"JIRA_EMAIL":       c.JiraEmail,
		"JIRA_API_TOKEN":   c.JiraAPIToken,
		"OPENAI_API_KEY":   c.OpenAIKey,
	}
	for name, val := range required {
		if val == "" {
			errs = append(errs, name+" is required")
		}
	}

	var err error
	if c.MaxToolSteps, err = parseInt("MAX_TOOL_STEPS", 6); err != nil {
		errs = append(errs, err.Error())
	}
	if c.MaxToolSteps <= 0 {
		errs = append(errs, "MAX_TOOL_STEPS must be positive")
	}
	if c.MaxSearch, err = parseInt("MAX_SEARCH_RESULTS", 20); err != nil {
		errs = append(errs, err.Error())
	}
	if c.MaxSearch <= 0 {
		errs = append(errs, "MAX_SEARCH_RESULTS must be positive")
	}
	if c.RespondTo, err = parseRespondMode("RESPOND_TO", RespondBoth); err != nil {
		errs = append(errs, err.Error())
	}
	if c.ThreadContext, err = parseBool("THREAD_CONTEXT", true); err != nil {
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

func parseRespondMode(key string, def RespondMode) (RespondMode, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	switch RespondMode(strings.ToLower(v)) {
	case RespondBoth, RespondDMs, RespondMentions, RespondAll:
		return RespondMode(strings.ToLower(v)), nil
	default:
		return def, fmt.Errorf("%s must be one of both|dms|mentions|all: %q", key, v)
	}
}
