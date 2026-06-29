// Package approver orchestrates the polling loop: it lists open PRs, asks the
// LLM which criteria each matches, applies the deterministic "any reject wins"
// rule, and approves + merges the ones that qualify.
package approver

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/glebteterin/consensus-datagate/internal/config"
	"github.com/glebteterin/consensus-datagate/internal/criteria"
	"github.com/glebteterin/consensus-datagate/internal/github"
	"github.com/glebteterin/consensus-datagate/internal/llm"
)

// Approver wires together the dependencies for one agent run.
type Approver struct {
	cfg      *config.Config
	crit     []criteria.Criterion
	gh       github.Client // primary token: listing, diff, checks, merge, and default approvals
	altGH    github.Client // alternative token: approvals only; nil if unconfigured
	eval     llm.Evaluator
	log      *slog.Logger
	botLogin string // primary identity login
	altLogin string // alternative identity login; empty if no alt token

	// declined caches the head SHA of PRs the LLM declined, keyed by PR.Key().
	// Subsequent polls skip the LLM call while the PR is unchanged; a new commit
	// (different SHA) busts the entry and triggers a fresh evaluation.
	declinedMu sync.Mutex
	declined   map[string]string
}

// New builds an Approver. botLogin/altLogin are the authenticated GitHub
// identities used to detect previously-submitted approvals (idempotency).
// altGH/altLogin may be zero when no alternative token is configured.
func New(cfg *config.Config, crit []criteria.Criterion, ghc, altGH github.Client, eval llm.Evaluator, botLogin, altLogin string, log *slog.Logger) *Approver {
	return &Approver{cfg: cfg, crit: crit, gh: ghc, altGH: altGH, eval: eval, botLogin: botLogin, altLogin: altLogin, log: log, declined: map[string]string{}}
}

// Run polls until the context is cancelled. It runs one pass immediately, then
// every PollInterval.
func (a *Approver) Run(ctx context.Context) error {
	a.log.Info("starting pr-approver",
		"org", a.cfg.GitHubOrg,
		"poll_interval", a.cfg.PollInterval.String(),
		"merge_method", string(a.cfg.MergeMethod),
		"require_checks", a.cfg.RequireCheck,
		"dry_run", a.cfg.DryRun,
		"criteria", len(a.crit),
		"bot", a.botLogin,
	)

	ticker := time.NewTicker(a.cfg.PollInterval)
	defer ticker.Stop()

	for {
		if err := a.pollOnce(ctx); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			a.log.Error("poll cycle failed", "err", err)
		}
		select {
		case <-ctx.Done():
			a.log.Info("shutting down")
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// pollOnce processes every open PR once.
func (a *Approver) pollOnce(ctx context.Context) error {
	prs, err := a.gh.ListOpenPRs(ctx, a.cfg.GitHubOrg)
	if err != nil {
		return err
	}
	a.log.Info("polled open PRs", "count", len(prs))

	// Drop cache entries for PRs that are no longer open so the map can't grow
	// without bound as PRs merge or close.
	a.pruneDeclined(prs)

	for _, pr := range prs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := a.process(ctx, pr); err != nil {
			a.log.Error("failed to process PR", "pr", pr.FullName(a.cfg.GitHubOrg), "number", pr.Number, "err", err)
		}
	}
	return nil
}

// declinedUnchanged reports whether pr was previously declined at its current
// head SHA, meaning the LLM verdict still applies and can be reused.
func (a *Approver) declinedUnchanged(pr github.PR) bool {
	a.declinedMu.Lock()
	defer a.declinedMu.Unlock()
	sha, ok := a.declined[pr.Key()]
	return ok && sha == pr.HeadSHA
}

// markDeclined records that pr was declined at its current head SHA.
func (a *Approver) markDeclined(pr github.PR) {
	a.declinedMu.Lock()
	defer a.declinedMu.Unlock()
	a.declined[pr.Key()] = pr.HeadSHA
}

// pruneDeclined removes cache entries for PRs absent from the current open set.
func (a *Approver) pruneDeclined(open []github.PR) {
	live := make(map[string]struct{}, len(open))
	for _, pr := range open {
		live[pr.Key()] = struct{}{}
	}
	a.declinedMu.Lock()
	defer a.declinedMu.Unlock()
	for k := range a.declined {
		if _, ok := live[k]; !ok {
			delete(a.declined, k)
		}
	}
}

// process handles a single PR end to end.
func (a *Approver) process(ctx context.Context, pr github.PR) error {
	org := a.cfg.GitHubOrg
	l := a.log.With("pr", pr.FullName(org), "number", pr.Number)

	// Idempotency: if either identity already approved, only (re)attempt the
	// merge. Reviews are read-only, so the primary client can query both logins.
	approved, err := a.gh.HasApprovedBy(ctx, org, pr.Repo, pr.Number, a.botLogin)
	if err != nil {
		return err
	}
	if !approved && a.altLogin != "" {
		if approved, err = a.gh.HasApprovedBy(ctx, org, pr.Repo, pr.Number, a.altLogin); err != nil {
			return err
		}
	}
	if approved {
		l.Debug("already approved by bot; checking merge readiness")
		return a.tryMerge(ctx, pr, l)
	}

	// Skip the LLM call for a PR we already declined at this exact revision; a new
	// commit changes HeadSHA and falls through to a fresh evaluation.
	if a.declinedUnchanged(pr) {
		l.Debug("skipping previously declined PR (unchanged)", "head_sha", pr.HeadSHA)
		return nil
	}

	// Fetch the diff and evaluate against criteria.
	diff, err := a.gh.Diff(ctx, org, pr.Repo, pr.Number, a.cfg.MaxDiffBytes)
	if err != nil {
		return err
	}
	matched, reasoning, err := a.eval.Evaluate(ctx, llm.PRContext{
		Repo:   pr.Repo,
		Number: pr.Number,
		Title:  pr.Title,
		Body:   pr.Body,
		Author: pr.Author,
		Files:  pr.Files,
		Diff:   diff,
	}, a.crit)
	if err != nil {
		return err
	}

	decision := criteria.Decide(a.crit, matched)
	l.Info("evaluated PR",
		"matched", decision.Matched,
		"approve", decision.Approve,
		"reason", decision.Reason,
		"llm_reasoning", reasoning,
	)

	if !decision.Approve {
		a.markDeclined(pr)
		return nil
	}

	// Select the approving identity: the alternative token when an opted-in rule
	// matched, otherwise the primary (main). Merge always uses the primary token.
	approveClient, approveLogin, approveToken := a.gh, a.botLogin, "main"
	if decision.UseAltToken {
		approveClient, approveLogin, approveToken = a.altGH, a.altLogin, "alternative"
	}

	if a.cfg.DryRun {
		l.Info("DRY_RUN: would approve and merge",
			"reason", decision.Reason, "llm_reasoning", reasoning, "token", approveToken, "approve_as", approveLogin)
		return nil
	}

	// Approve with no review comment.
	if err := approveClient.Approve(ctx, org, pr.Repo, pr.Number, ""); err != nil {
		return fmt.Errorf("approving with %s token as %q: %w", approveToken, approveLogin, err)
	}
	l.Info("approved PR", "reason", decision.Reason, "llm_reasoning", reasoning, "token", approveToken, "approve_as", approveLogin)

	return a.tryMerge(ctx, pr, l)
}

// tryMerge merges the PR if checks are green (or check enforcement is off).
// When checks aren't ready it returns nil; the next poll will retry the merge,
// and because the approving review already exists no further LLM call is made.
func (a *Approver) tryMerge(ctx context.Context, pr github.PR, l *slog.Logger) error {
	org := a.cfg.GitHubOrg

	if a.cfg.RequireCheck {
		green, err := a.gh.ChecksGreen(ctx, org, pr.Repo, pr.Number)
		if err != nil {
			return err
		}
		if !green {
			l.Info("merge pending: checks not green yet")
			return nil
		}
	}

	if a.cfg.DryRun {
		l.Info("DRY_RUN: would merge", "method", string(a.cfg.MergeMethod))
		return nil
	}

	if err := a.gh.Merge(ctx, org, pr.Repo, pr.Number, a.cfg.MergeMethod); err != nil {
		return err
	}
	l.Info("merged PR", "method", string(a.cfg.MergeMethod))
	return nil
}
