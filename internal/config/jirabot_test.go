package config

import "testing"

func setJiraBotRequired(t *testing.T) {
	t.Helper()
	t.Setenv("MATTERMOST_URL", "https://mm.example.com/")
	t.Setenv("MATTERMOST_TOKEN", "mmtok")
	t.Setenv("JIRA_BASE_URL", "https://acme.atlassian.net")
	t.Setenv("JIRA_EMAIL", "bot@acme.com")
	t.Setenv("JIRA_API_TOKEN", "jtok")
	t.Setenv("OPENAI_API_KEY", "key")
}

func TestLoadJiraBot_Defaults(t *testing.T) {
	setJiraBotRequired(t)

	cfg, err := LoadJiraBot()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OpenAIModel != "gpt-4o" {
		t.Errorf("model default = %q", cfg.OpenAIModel)
	}
	if cfg.MaxToolSteps != 6 || cfg.MaxSearch != 20 {
		t.Errorf("numeric defaults wrong: steps=%d search=%d", cfg.MaxToolSteps, cfg.MaxSearch)
	}
	if cfg.RespondTo != RespondBoth {
		t.Errorf("respond default = %q", cfg.RespondTo)
	}
	if !cfg.ThreadContext || cfg.DryRun {
		t.Errorf("bool defaults wrong: thread=%v dry=%v", cfg.ThreadContext, cfg.DryRun)
	}
	if cfg.MattermostURL != "https://mm.example.com" {
		t.Errorf("trailing slash not trimmed: %q", cfg.MattermostURL)
	}
}

func TestLoadJiraBot_MissingRequired(t *testing.T) {
	t.Setenv("MATTERMOST_URL", "")
	t.Setenv("MATTERMOST_TOKEN", "")
	t.Setenv("JIRA_BASE_URL", "")
	t.Setenv("JIRA_EMAIL", "")
	t.Setenv("JIRA_API_TOKEN", "")
	t.Setenv("OPENAI_API_KEY", "")
	if _, err := LoadJiraBot(); err == nil {
		t.Fatal("expected error for missing required vars")
	}
}

func TestLoadJiraBot_InvalidValues(t *testing.T) {
	setJiraBotRequired(t)
	t.Setenv("RESPOND_TO", "whenever")
	t.Setenv("MAX_TOOL_STEPS", "lots")
	if _, err := LoadJiraBot(); err == nil {
		t.Fatal("expected error for invalid values")
	}
}
