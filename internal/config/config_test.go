package config

import (
	"testing"
	"time"
)

func TestLoad_Defaults(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "tok")
	t.Setenv("GITHUB_ORG", "acme")
	t.Setenv("OPENAI_API_KEY", "key")

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OpenAIModel != "gpt-4o" {
		t.Errorf("model default = %q", cfg.OpenAIModel)
	}
	if cfg.PollInterval != 5*time.Minute {
		t.Errorf("poll default = %v", cfg.PollInterval)
	}
	if cfg.MergeMethod != MergeSquash {
		t.Errorf("merge default = %v", cfg.MergeMethod)
	}
	if !cfg.RequireCheck || cfg.DryRun {
		t.Errorf("bool defaults wrong: require=%v dry=%v", cfg.RequireCheck, cfg.DryRun)
	}
}

func TestLoad_MissingRequired(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GITHUB_ORG", "")
	t.Setenv("OPENAI_API_KEY", "")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for missing required vars")
	}
}

func TestLoad_InvalidValues(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "tok")
	t.Setenv("GITHUB_ORG", "acme")
	t.Setenv("OPENAI_API_KEY", "key")
	t.Setenv("POLL_INTERVAL", "soon")
	t.Setenv("MERGE_METHOD", "yolo")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for invalid values")
	}
}
