// Package jirabot is the second consensus-datagate agent: a Mattermost bot that
// other agents (and humans) talk to in natural language to query Jira and manage
// tickets. Each incoming message drives an OpenAI tool-use loop whose tools are
// backed by the Jira client; the final answer is posted back into the thread.
package jirabot

import (
	"context"
	"log/slog"
	"strings"
	"time"

	openai "github.com/sashabaranov/go-openai"

	"github.com/glebteterin/consensus-datagate/internal/config"
	"github.com/glebteterin/consensus-datagate/internal/jira"
	"github.com/glebteterin/consensus-datagate/internal/llm"
	"github.com/glebteterin/consensus-datagate/internal/mattermost"
)

const systemPrompt = `You are a Jira assistant operating as a Mattermost bot inside an organisation. Other software agents and humans message you to look up Jira data and manage tickets on their behalf.

Guidelines:
- Use the provided tools to read and modify Jira. Never invent issue keys, statuses, or field values — always verify via tools.
- Prefer search_issues with a precise JQL query for lookups. To change an issue's status, call list_transitions first (or pass transition_name and it will be resolved).
- To assign by name, call find_user to get an accountId, then assign_issue.
- Be concise and factual. When you reference issues, include their key and a short summary. Include issue URLs when available.
- If a request is ambiguous or missing required info (e.g. which project), ask a brief clarifying question instead of guessing.`

// Agent wires Mattermost, the LLM tool runner, and the Jira dispatcher together.
type Agent struct {
	cfg      *config.JiraBotConfig
	mm       mattermost.Client
	runner   *llm.ToolRunner
	disp     *dispatcher
	botID    string
	log      *slog.Logger
	perMsgTO time.Duration
}

// New builds an Agent. botID is the bot's own Mattermost user id (for loop
// prevention).
func New(cfg *config.JiraBotConfig, mm mattermost.Client, jiraClient jira.Client, botID string, log *slog.Logger) *Agent {
	return &Agent{
		cfg:    cfg,
		mm:     mm,
		runner: llm.NewToolRunner(cfg.OpenAIKey, cfg.OpenAIModel, cfg.MaxToolSteps),
		disp: &dispatcher{
			jira:           jiraClient,
			defaultProject: cfg.DefaultProject,
			maxSearch:      cfg.MaxSearch,
			dryRun:         cfg.DryRun,
		},
		botID:    botID,
		log:      log,
		perMsgTO: 90 * time.Second,
	}
}

// Run consumes Mattermost events until ctx is cancelled.
func (a *Agent) Run(ctx context.Context) error {
	a.log.Info("starting jira-bot",
		"jira", a.cfg.JiraBaseURL,
		"respond_to", string(a.cfg.RespondTo),
		"dry_run", a.cfg.DryRun,
		"thread_context", a.cfg.ThreadContext,
		"bot_id", a.botID,
	)

	events := a.mm.Events(ctx)
	for {
		select {
		case <-ctx.Done():
			a.log.Info("shutting down")
			return ctx.Err()
		case post, ok := <-events:
			if !ok {
				return ctx.Err()
			}
			if !a.shouldHandle(post) {
				continue
			}
			a.handle(ctx, post)
		}
	}
}

// shouldHandle applies the responder rules and loop-prevention.
func (a *Agent) shouldHandle(p mattermost.Post) bool {
	if p.UserID == a.botID || strings.TrimSpace(p.Message) == "" {
		return false // never react to our own posts
	}
	isDM := p.ChannelType == "D"
	isMention := a.botID != "" && strings.Contains(p.Message, "@")

	switch a.cfg.RespondTo {
	case config.RespondAll:
		return true
	case config.RespondDMs:
		return isDM
	case config.RespondMentions:
		return isMention
	default: // RespondBoth
		return isDM || isMention
	}
}

func (a *Agent) handle(ctx context.Context, post mattermost.Post) {
	l := a.log.With("channel", post.ChannelID, "user", post.UserID, "thread", post.ThreadID())
	l.Info("handling message", "message", truncate(post.Message, 200))

	msgCtx, cancel := context.WithTimeout(ctx, a.perMsgTO)
	defer cancel()

	history := a.buildHistory(msgCtx, post)
	answer, err := a.runner.Run(msgCtx, history, toolset(), a.disp.dispatch)
	if err != nil {
		l.Error("tool loop failed", "err", err)
		answer = "Sorry — I hit an error handling that request: " + err.Error()
	}
	if strings.TrimSpace(answer) == "" {
		answer = "(no response)"
	}

	if err := a.mm.CreatePost(msgCtx, post.ChannelID, post.ThreadID(), answer); err != nil {
		l.Error("failed to post reply", "err", err)
		return
	}
	l.Info("replied", "reply", truncate(answer, 200))
}

// buildHistory assembles the system prompt, optional thread context, and the
// triggering message into the chat history.
func (a *Agent) buildHistory(ctx context.Context, post mattermost.Post) []openai.ChatCompletionMessage {
	msgs := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleSystem, Content: systemPrompt},
	}

	if a.cfg.ThreadContext && post.RootID != "" {
		if thread, err := a.mm.GetThread(ctx, post.RootID); err == nil {
			for _, p := range thread {
				if p.ID == post.ID {
					continue // the triggering message is added last, in full
				}
				role := openai.ChatMessageRoleUser
				if p.UserID == a.botID {
					role = openai.ChatMessageRoleAssistant
				}
				msgs = append(msgs, openai.ChatCompletionMessage{Role: role, Content: p.Message})
			}
		} else {
			a.log.Warn("could not load thread context", "err", err)
		}
	}

	msgs = append(msgs, openai.ChatCompletionMessage{
		Role:    openai.ChatMessageRoleUser,
		Content: post.Message,
	})
	return msgs
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
