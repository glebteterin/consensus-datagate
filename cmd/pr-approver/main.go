// Command pr-approver is the first agent in consensus-datagate: a polling
// service that auto-approves and squash-merges GitHub PRs for an org based on
// an LLM evaluation against user-supplied criteria.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/glebteterin/consensus-datagate/internal/approver"
	"github.com/glebteterin/consensus-datagate/internal/config"
	"github.com/glebteterin/consensus-datagate/internal/criteria"
	"github.com/glebteterin/consensus-datagate/internal/github"
	"github.com/glebteterin/consensus-datagate/internal/llm"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	crit, err := criteria.Load(cfg.CriteriaFile)
	if err != nil {
		return err
	}

	// Fail fast: a rule opts into the alternative token but none is configured.
	if criteria.RequiresAltToken(crit) && cfg.GitHubAltToken == "" {
		return fmt.Errorf("a criterion sets altToken:true but GITHUB_ALT_TOKEN is not configured")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	ghc := github.New(ctx, cfg.GitHubToken)
	botLogin, err := ghc.Login(ctx)
	if err != nil {
		return err
	}

	// Build the alternative-token client (used only for approvals on opted-in
	// rules) when configured.
	var altGH github.Client
	var altLogin string
	if cfg.GitHubAltToken != "" {
		altGH = github.New(ctx, cfg.GitHubAltToken)
		if altLogin, err = altGH.Login(ctx); err != nil {
			return fmt.Errorf("alternative token: %w", err)
		}
	}

	eval := llm.New(cfg.OpenAIKey, cfg.OpenAIModel)

	app := approver.New(cfg, crit, ghc, altGH, eval, botLogin, altLogin, log)
	if err := app.Run(ctx); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}
