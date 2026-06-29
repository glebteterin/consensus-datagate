// Package github wraps go-github with the narrow set of operations the
// pr-approver agent needs, behind an interface so the approver loop can be
// tested with a mock.
package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	gh "github.com/google/go-github/v66/github"
	"golang.org/x/oauth2"

	"github.com/glebteterin/consensus-datagate/internal/config"
)

// PR is a trimmed view of a pull request carrying just what the agent needs.
type PR struct {
	Repo    string // repository name (without org prefix)
	Number  int
	Title   string
	Body    string
	Author  string
	Branch  string   // head ref
	HeadSHA string   // head commit SHA; changes when new commits are pushed
	Files   []string // changed file paths
}

// Key uniquely identifies the PR within an org ("repo#number"). Repo names are
// unique within an org and the org is fixed for a run, so this is collision-free.
func (p PR) Key() string { return fmt.Sprintf("%s#%d", p.Repo, p.Number) }

// FullName returns "org/repo" for logging.
func (p PR) FullName(org string) string { return org + "/" + p.Repo }

// Client is the subset of GitHub behaviour the approver depends on.
type Client interface {
	// Login returns the authenticated user's login (the "bot" identity).
	Login(ctx context.Context) (string, error)
	// ListOpenPRs returns all open, non-draft PRs across the org's repositories.
	ListOpenPRs(ctx context.Context, org string) ([]PR, error)
	// Diff returns the unified diff for a PR, truncated to maxBytes.
	Diff(ctx context.Context, org, repo string, number, maxBytes int) (string, error)
	// HasApprovedBy reports whether login has already submitted an APPROVED review.
	HasApprovedBy(ctx context.Context, org, repo string, number int, login string) (bool, error)
	// ChecksGreen reports whether the PR is mergeable and all checks/statuses pass.
	ChecksGreen(ctx context.Context, org, repo string, number int) (bool, error)
	// Approve submits an approving review.
	Approve(ctx context.Context, org, repo string, number int, body string) error
	// Merge merges the PR using the given method.
	Merge(ctx context.Context, org, repo string, number int, method config.MergeMethod) error
}

type client struct {
	gh *gh.Client
}

// New builds a GitHub client authenticated with a personal access token.
func New(ctx context.Context, token string) Client {
	ts := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token})
	return &client{gh: gh.NewClient(oauth2.NewClient(ctx, ts))}
}

func (c *client) Login(ctx context.Context) (string, error) {
	u, _, err := c.gh.Users.Get(ctx, "")
	if err != nil {
		return "", fmt.Errorf("get authenticated user: %w", err)
	}
	return u.GetLogin(), nil
}

func (c *client) ListOpenPRs(ctx context.Context, org string) ([]PR, error) {
	// Search is org-wide and avoids listing every repo separately.
	query := fmt.Sprintf("org:%s is:pr is:open draft:false", org)
	opts := &gh.SearchOptions{ListOptions: gh.ListOptions{PerPage: 100}}

	var prs []PR
	for {
		res, resp, err := c.gh.Search.Issues(ctx, query, opts)
		if err != nil {
			return nil, fmt.Errorf("search PRs for org %q: %w", org, err)
		}
		for _, issue := range res.Issues {
			repo := repoFromIssue(org, issue)
			if repo == "" {
				continue
			}
			pr, err := c.loadPR(ctx, org, repo, issue.GetNumber())
			if err != nil {
				return nil, err
			}
			prs = append(prs, pr)
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return prs, nil
}

// loadPR fetches the full PR plus its changed file list.
func (c *client) loadPR(ctx context.Context, org, repo string, number int) (PR, error) {
	pr, _, err := c.gh.PullRequests.Get(ctx, org, repo, number)
	if err != nil {
		return PR{}, fmt.Errorf("get PR %s/%s#%d: %w", org, repo, number, err)
	}

	var files []string
	fopts := &gh.ListOptions{PerPage: 100}
	for {
		fs, resp, err := c.gh.PullRequests.ListFiles(ctx, org, repo, number, fopts)
		if err != nil {
			return PR{}, fmt.Errorf("list files for PR %s/%s#%d: %w", org, repo, number, err)
		}
		for _, f := range fs {
			files = append(files, f.GetFilename())
		}
		if resp.NextPage == 0 {
			break
		}
		fopts.Page = resp.NextPage
	}

	return PR{
		Repo:    repo,
		Number:  number,
		Title:   pr.GetTitle(),
		Body:    pr.GetBody(),
		Author:  pr.GetUser().GetLogin(),
		Branch:  pr.GetHead().GetRef(),
		HeadSHA: pr.GetHead().GetSHA(),
		Files:   files,
	}, nil
}

func (c *client) Diff(ctx context.Context, org, repo string, number, maxBytes int) (string, error) {
	diff, _, err := c.gh.PullRequests.GetRaw(ctx, org, repo, number, gh.RawOptions{Type: gh.Diff})
	if err != nil {
		// GitHub returns 406 when the diff exceeds its size limits (e.g. more than
		// 300 files). That isn't fatal: the caller still has the PR metadata and
		// changed-file list, so degrade to a placeholder rather than failing.
		var apiErr *gh.ErrorResponse
		if errors.As(err, &apiErr) && apiErr.Response != nil && apiErr.Response.StatusCode == http.StatusNotAcceptable {
			return "[diff unavailable: too large for the GitHub diff API; evaluate using the PR metadata and changed-file list]", nil
		}
		return "", fmt.Errorf("get diff for PR %s/%s#%d: %w", org, repo, number, err)
	}
	if maxBytes > 0 && len(diff) > maxBytes {
		diff = diff[:maxBytes] + "\n…[diff truncated]…"
	}
	return diff, nil
}

func (c *client) HasApprovedBy(ctx context.Context, org, repo string, number int, login string) (bool, error) {
	opts := &gh.ListOptions{PerPage: 100}
	for {
		reviews, resp, err := c.gh.PullRequests.ListReviews(ctx, org, repo, number, opts)
		if err != nil {
			return false, fmt.Errorf("list reviews for PR %s/%s#%d: %w", org, repo, number, err)
		}
		for _, r := range reviews {
			if r.GetUser().GetLogin() == login && r.GetState() == "APPROVED" {
				return true, nil
			}
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return false, nil
}

func (c *client) ChecksGreen(ctx context.Context, org, repo string, number int) (bool, error) {
	pr, _, err := c.gh.PullRequests.Get(ctx, org, repo, number)
	if err != nil {
		return false, fmt.Errorf("get PR %s/%s#%d: %w", org, repo, number, err)
	}
	// Mergeable is nil while GitHub computes it; treat unknown as not-ready.
	if pr.Mergeable == nil || !pr.GetMergeable() {
		return false, nil
	}
	ref := pr.GetHead().GetSHA()

	// Legacy commit statuses.
	status, _, err := c.gh.Repositories.GetCombinedStatus(ctx, org, repo, ref, &gh.ListOptions{PerPage: 100})
	if err != nil {
		return false, fmt.Errorf("combined status for %s/%s@%s: %w", org, repo, ref, err)
	}
	if status.GetTotalCount() > 0 && status.GetState() != "success" {
		return false, nil
	}

	// Check runs (GitHub Actions and apps).
	checks, _, err := c.gh.Checks.ListCheckRunsForRef(ctx, org, repo, ref, &gh.ListCheckRunsOptions{
		ListOptions: gh.ListOptions{PerPage: 100},
	})
	if err != nil {
		return false, fmt.Errorf("check runs for %s/%s@%s: %w", org, repo, ref, err)
	}
	for _, run := range checks.CheckRuns {
		if run.GetStatus() != "completed" {
			return false, nil
		}
		switch run.GetConclusion() {
		case "success", "neutral", "skipped":
			// passing
		default:
			return false, nil
		}
	}
	return true, nil
}

func (c *client) Approve(ctx context.Context, org, repo string, number int, body string) error {
	event := "APPROVE"
	req := &gh.PullRequestReviewRequest{Event: &event}
	// Only attach a review comment when one is provided; an empty body posts no comment.
	if body != "" {
		req.Body = &body
	}
	_, _, err := c.gh.PullRequests.CreateReview(ctx, org, repo, number, req)
	if err != nil {
		// GitHub returns 404 for a write to a repo the token can't write to
		// (it hides existence rather than returning 403). Make that actionable.
		var apiErr *gh.ErrorResponse
		if errors.As(err, &apiErr) && apiErr.Response != nil && apiErr.Response.StatusCode == http.StatusNotFound {
			return fmt.Errorf("approve PR %s/%s#%d: 404 — the token lacks write access to this repo "+
				"(needs 'Pull requests: read and write'; for fine-grained PATs the repo must be included, "+
				"and the account must be a collaborator with push access): %w", org, repo, number, err)
		}
		return fmt.Errorf("approve PR %s/%s#%d: %w", org, repo, number, err)
	}
	return nil
}

func (c *client) Merge(ctx context.Context, org, repo string, number int, method config.MergeMethod) error {
	opts := &gh.PullRequestOptions{MergeMethod: string(method)}
	_, _, err := c.gh.PullRequests.Merge(ctx, org, repo, number, "", opts)
	if err != nil {
		// A 405 means not mergeable yet (e.g. checks still pending); surface a clear error.
		var apiErr *gh.ErrorResponse
		if errors.As(err, &apiErr) && apiErr.Response != nil && apiErr.Response.StatusCode == http.StatusMethodNotAllowed {
			return fmt.Errorf("merge PR %s/%s#%d not allowed yet: %s", org, repo, number, apiErr.Message)
		}
		return fmt.Errorf("merge PR %s/%s#%d: %w", org, repo, number, err)
	}
	return nil
}

// repoFromIssue extracts the repository name from a search result's HTML URL,
// which has the form https://github.com/<org>/<repo>/pull/<n>.
func repoFromIssue(org string, issue *gh.Issue) string {
	url := issue.GetHTMLURL()
	marker := "github.com/" + org + "/"
	i := strings.Index(url, marker)
	if i < 0 {
		// Fall back to the repository_url field: .../repos/<org>/<repo>
		repoURL := issue.GetRepositoryURL()
		if j := strings.LastIndex(repoURL, "/"); j >= 0 {
			return repoURL[j+1:]
		}
		return ""
	}
	rest := url[i+len(marker):]
	if j := strings.Index(rest, "/"); j >= 0 {
		return rest[:j]
	}
	return ""
}
