// Command jira-bot is the second agent in consensus-datagate: a Mattermost bot
// that other agents talk to in natural language to query Jira and manage tickets.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/glebteterin/consensus-datagate/internal/config"
	"github.com/glebteterin/consensus-datagate/internal/jira"
	"github.com/glebteterin/consensus-datagate/internal/jirabot"
	"github.com/glebteterin/consensus-datagate/internal/mattermost"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.LoadJiraBot()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	mm := mattermost.New(cfg.MattermostURL, cfg.MattermostToken)
	botID, err := mm.GetMe(ctx)
	if err != nil {
		return err
	}

	jiraClient := jira.New(cfg.JiraBaseURL, cfg.JiraEmail, cfg.JiraAPIToken)

	agent := jirabot.New(cfg, mm, jiraClient, botID, log)
	if err := agent.Run(ctx); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}
