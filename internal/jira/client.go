// Package jira is a thin Jira Cloud REST API v3 client exposing just the
// operations the jira-bot agent needs, behind an interface so the agent's tool
// dispatch can be tested with a mock.
package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Issue is a compact view of a Jira issue, kept small to control LLM token use.
type Issue struct {
	Key      string `json:"key"`
	Summary  string `json:"summary"`
	Status   string `json:"status,omitempty"`
	Type     string `json:"type,omitempty"`
	Priority string `json:"priority,omitempty"`
	Assignee string `json:"assignee,omitempty"`
	Reporter string `json:"reporter,omitempty"`
	Updated  string `json:"updated,omitempty"`
	URL      string `json:"url,omitempty"`
}

// Transition is an available workflow transition for an issue.
type Transition struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	To   string `json:"to,omitempty"`
}

// User is a compact Jira user reference.
type User struct {
	AccountID   string `json:"accountId"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email,omitempty"`
}

// Client is the subset of Jira behaviour the agent depends on.
type Client interface {
	Search(ctx context.Context, jql string, maxResults int) ([]Issue, error)
	GetIssue(ctx context.Context, key string) (*Issue, error)
	CreateIssue(ctx context.Context, project, issueType, summary, description string) (string, error)
	AddComment(ctx context.Context, key, body string) error
	ListTransitions(ctx context.Context, key string) ([]Transition, error)
	Transition(ctx context.Context, key, transitionID string) error
	FindUser(ctx context.Context, query string) ([]User, error)
	Assign(ctx context.Context, key, accountID string) error
	UpdateIssue(ctx context.Context, key string, fields map[string]any) error
}

type client struct {
	base  string
	email string
	token string
	http  *http.Client
}

// New builds a Jira Cloud client using Basic auth (email + API token).
func New(baseURL, email, apiToken string) Client {
	return &client{
		base:  strings.TrimRight(baseURL, "/"),
		email: email,
		token: apiToken,
		http:  &http.Client{Timeout: 30 * time.Second},
	}
}

// do performs an authenticated JSON request. If out is non-nil the response body
// is decoded into it. reqBody, if non-nil, is JSON-encoded.
func (c *client) do(ctx context.Context, method, path string, reqBody, out any) error {
	var body io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		body = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.email, c.token)
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("%s %s: jira returned %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

// ---- Raw API payload shapes ----

type apiIssue struct {
	Key    string `json:"key"`
	Fields struct {
		Summary   string    `json:"summary"`
		Updated   string    `json:"updated"`
		Status    *apiNamed `json:"status"`
		IssueType *apiNamed `json:"issuetype"`
		Priority  *apiNamed `json:"priority"`
		Assignee  *apiUser  `json:"assignee"`
		Reporter  *apiUser  `json:"reporter"`
	} `json:"fields"`
}

type apiNamed struct {
	Name string `json:"name"`
}

type apiUser struct {
	AccountID    string `json:"accountId"`
	DisplayName  string `json:"displayName"`
	EmailAddress string `json:"emailAddress"`
}

func (c *client) toIssue(a apiIssue) Issue {
	iss := Issue{
		Key:     a.Key,
		Summary: a.Fields.Summary,
		Updated: a.Fields.Updated,
		URL:     c.base + "/browse/" + a.Key,
	}
	if a.Fields.Status != nil {
		iss.Status = a.Fields.Status.Name
	}
	if a.Fields.IssueType != nil {
		iss.Type = a.Fields.IssueType.Name
	}
	if a.Fields.Priority != nil {
		iss.Priority = a.Fields.Priority.Name
	}
	if a.Fields.Assignee != nil {
		iss.Assignee = a.Fields.Assignee.DisplayName
	}
	if a.Fields.Reporter != nil {
		iss.Reporter = a.Fields.Reporter.DisplayName
	}
	return iss
}

const issueFields = "summary,status,issuetype,priority,assignee,reporter,updated"

func (c *client) Search(ctx context.Context, jql string, maxResults int) ([]Issue, error) {
	if maxResults <= 0 {
		maxResults = 20
	}
	reqBody := map[string]any{
		"jql":        jql,
		"maxResults": maxResults,
		"fields":     strings.Split(issueFields, ","),
	}
	var out struct {
		Issues []apiIssue `json:"issues"`
	}
	// /search/jql is the current Jira Cloud search endpoint.
	if err := c.do(ctx, http.MethodPost, "/rest/api/3/search/jql", reqBody, &out); err != nil {
		return nil, err
	}
	issues := make([]Issue, 0, len(out.Issues))
	for _, a := range out.Issues {
		issues = append(issues, c.toIssue(a))
	}
	return issues, nil
}

func (c *client) GetIssue(ctx context.Context, key string) (*Issue, error) {
	var a apiIssue
	path := "/rest/api/3/issue/" + url.PathEscape(key) + "?fields=" + url.QueryEscape(issueFields)
	if err := c.do(ctx, http.MethodGet, path, nil, &a); err != nil {
		return nil, err
	}
	iss := c.toIssue(a)
	return &iss, nil
}

func (c *client) CreateIssue(ctx context.Context, project, issueType, summary, description string) (string, error) {
	fields := map[string]any{
		"project":   map[string]any{"key": project},
		"issuetype": map[string]any{"name": issueType},
		"summary":   summary,
	}
	if strings.TrimSpace(description) != "" {
		fields["description"] = adfText(description)
	}
	var out struct {
		Key string `json:"key"`
	}
	if err := c.do(ctx, http.MethodPost, "/rest/api/3/issue", map[string]any{"fields": fields}, &out); err != nil {
		return "", err
	}
	return out.Key, nil
}

func (c *client) AddComment(ctx context.Context, key, body string) error {
	reqBody := map[string]any{"body": adfText(body)}
	return c.do(ctx, http.MethodPost, "/rest/api/3/issue/"+url.PathEscape(key)+"/comment", reqBody, nil)
}

func (c *client) ListTransitions(ctx context.Context, key string) ([]Transition, error) {
	var out struct {
		Transitions []struct {
			ID   string    `json:"id"`
			Name string    `json:"name"`
			To   *apiNamed `json:"to"`
		} `json:"transitions"`
	}
	if err := c.do(ctx, http.MethodGet, "/rest/api/3/issue/"+url.PathEscape(key)+"/transitions", nil, &out); err != nil {
		return nil, err
	}
	ts := make([]Transition, 0, len(out.Transitions))
	for _, t := range out.Transitions {
		tr := Transition{ID: t.ID, Name: t.Name}
		if t.To != nil {
			tr.To = t.To.Name
		}
		ts = append(ts, tr)
	}
	return ts, nil
}

func (c *client) Transition(ctx context.Context, key, transitionID string) error {
	reqBody := map[string]any{"transition": map[string]any{"id": transitionID}}
	return c.do(ctx, http.MethodPost, "/rest/api/3/issue/"+url.PathEscape(key)+"/transitions", reqBody, nil)
}

func (c *client) FindUser(ctx context.Context, query string) ([]User, error) {
	var out []apiUser
	path := "/rest/api/3/user/search?query=" + url.QueryEscape(query)
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	users := make([]User, 0, len(out))
	for _, u := range out {
		users = append(users, User{AccountID: u.AccountID, DisplayName: u.DisplayName, Email: u.EmailAddress})
	}
	return users, nil
}

func (c *client) Assign(ctx context.Context, key, accountID string) error {
	reqBody := map[string]any{"accountId": accountID}
	return c.do(ctx, http.MethodPut, "/rest/api/3/issue/"+url.PathEscape(key)+"/assignee", reqBody, nil)
}

func (c *client) UpdateIssue(ctx context.Context, key string, fields map[string]any) error {
	return c.do(ctx, http.MethodPut, "/rest/api/3/issue/"+url.PathEscape(key), map[string]any{"fields": fields}, nil)
}

// adfText wraps a plain string in a minimal Atlassian Document Format document,
// required by Jira Cloud v3 for rich-text fields like description and comment body.
func adfText(text string) map[string]any {
	paragraphs := strings.Split(text, "\n")
	content := make([]any, 0, len(paragraphs))
	for _, p := range paragraphs {
		para := map[string]any{"type": "paragraph"}
		if p != "" {
			para["content"] = []any{map[string]any{"type": "text", "text": p}}
		}
		content = append(content, para)
	}
	return map[string]any{
		"type":    "doc",
		"version": 1,
		"content": content,
	}
}
