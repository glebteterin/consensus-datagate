package jirabot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/glebteterin/consensus-datagate/internal/jira"
	"github.com/glebteterin/consensus-datagate/internal/llm"
)

// toolset returns the Jira tool definitions exposed to the model.
func toolset() []llm.Tool {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

	return []llm.Tool{
		{
			Name:        "search_issues",
			Description: "Search Jira issues using a JQL query. Returns a compact list of matching issues.",
			Parameters: object(props{
				"jql": str("A valid Jira JQL query, e.g. 'project = PROJ AND status = \"In Progress\" ORDER BY updated DESC'."),
			}, "jql"),
		},
		{
			Name:        "get_issue",
			Description: "Fetch a single Jira issue by its key.",
			Parameters: object(props{
				"key": str("The issue key, e.g. PROJ-123."),
			}, "key"),
		},
		{
			Name:        "create_issue",
			Description: "Create a new Jira issue.",
			Parameters: object(props{
				"project":     str("Project key. If omitted, the configured default project is used."),
				"issue_type":  str("Issue type name, e.g. Task, Bug, Story. Defaults to Task."),
				"summary":     str("Short summary/title of the issue."),
				"description": str("Optional longer description (plain text)."),
			}, "summary"),
		},
		{
			Name:        "add_comment",
			Description: "Add a comment to a Jira issue.",
			Parameters: object(props{
				"key":  str("The issue key, e.g. PROJ-123."),
				"body": str("The comment text (plain text)."),
			}, "key", "body"),
		},
		{
			Name:        "list_transitions",
			Description: "List the available workflow transitions (status changes) for an issue. Use this to find the transition id/name before transitioning.",
			Parameters: object(props{
				"key": str("The issue key, e.g. PROJ-123."),
			}, "key"),
		},
		{
			Name:        "transition_issue",
			Description: "Move an issue to a new status. Provide either transition_id or the target status name (transition_name).",
			Parameters: object(props{
				"key":             str("The issue key, e.g. PROJ-123."),
				"transition_id":   str("The transition id from list_transitions (preferred)."),
				"transition_name": str("The target status/transition name, e.g. 'In Progress'. Matched case-insensitively."),
			}, "key"),
		},
		{
			Name:        "find_user",
			Description: "Find Jira users by name or email to obtain an accountId (needed for assignment).",
			Parameters: object(props{
				"query": str("Name or email to search for."),
			}, "query"),
		},
		{
			Name:        "assign_issue",
			Description: "Assign an issue to a user by their Jira accountId (use find_user first if you only have a name).",
			Parameters: object(props{
				"key":        str("The issue key, e.g. PROJ-123."),
				"account_id": str("The assignee's Jira accountId."),
			}, "key", "account_id"),
		},
		{
			Name:        "update_issue",
			Description: "Update fields on an issue. fields is a JSON object of Jira field ids to values, e.g. {\"summary\":\"new title\",\"priority\":{\"name\":\"High\"}}.",
			Parameters: object(props{
				"key":    str("The issue key, e.g. PROJ-123."),
				"fields": map[string]any{"type": "object", "description": "Jira fields to set, as a JSON object."},
			}, "key", "fields"),
		},
	}
}

// writeTools are gated by DRY_RUN.
var writeTools = map[string]bool{
	"create_issue":     true,
	"add_comment":      true,
	"transition_issue": true,
	"assign_issue":     true,
	"update_issue":     true,
}

// dispatcher executes tool calls against the Jira client.
type dispatcher struct {
	jira           jira.Client
	defaultProject string
	maxSearch      int
	dryRun         bool
}

func (d *dispatcher) dispatch(ctx context.Context, name, argsJSON string) (string, error) {
	if d.dryRun && writeTools[name] {
		return fmt.Sprintf("DRY_RUN enabled: skipped write action %q (args: %s)", name, argsJSON), nil
	}

	switch name {
	case "search_issues":
		var a struct {
			JQL string `json:"jql"`
		}
		if err := llm.DecodeArgs(argsJSON, &a); err != nil {
			return "", err
		}
		issues, err := d.jira.Search(ctx, a.JQL, d.maxSearch)
		if err != nil {
			return "", err
		}
		return jsonResult(map[string]any{"count": len(issues), "issues": issues})

	case "get_issue":
		var a struct {
			Key string `json:"key"`
		}
		if err := llm.DecodeArgs(argsJSON, &a); err != nil {
			return "", err
		}
		iss, err := d.jira.GetIssue(ctx, a.Key)
		if err != nil {
			return "", err
		}
		return jsonResult(iss)

	case "create_issue":
		var a struct {
			Project     string `json:"project"`
			IssueType   string `json:"issue_type"`
			Summary     string `json:"summary"`
			Description string `json:"description"`
		}
		if err := llm.DecodeArgs(argsJSON, &a); err != nil {
			return "", err
		}
		if a.Project == "" {
			a.Project = d.defaultProject
		}
		if a.Project == "" {
			return "", fmt.Errorf("no project specified and no default project configured")
		}
		if a.IssueType == "" {
			a.IssueType = "Task"
		}
		key, err := d.jira.CreateIssue(ctx, a.Project, a.IssueType, a.Summary, a.Description)
		if err != nil {
			return "", err
		}
		return jsonResult(map[string]any{"created": key})

	case "add_comment":
		var a struct {
			Key  string `json:"key"`
			Body string `json:"body"`
		}
		if err := llm.DecodeArgs(argsJSON, &a); err != nil {
			return "", err
		}
		if err := d.jira.AddComment(ctx, a.Key, a.Body); err != nil {
			return "", err
		}
		return jsonResult(map[string]any{"commented": a.Key})

	case "list_transitions":
		var a struct {
			Key string `json:"key"`
		}
		if err := llm.DecodeArgs(argsJSON, &a); err != nil {
			return "", err
		}
		ts, err := d.jira.ListTransitions(ctx, a.Key)
		if err != nil {
			return "", err
		}
		return jsonResult(map[string]any{"transitions": ts})

	case "transition_issue":
		var a struct {
			Key            string `json:"key"`
			TransitionID   string `json:"transition_id"`
			TransitionName string `json:"transition_name"`
		}
		if err := llm.DecodeArgs(argsJSON, &a); err != nil {
			return "", err
		}
		id := a.TransitionID
		if id == "" && a.TransitionName != "" {
			resolved, err := d.resolveTransition(ctx, a.Key, a.TransitionName)
			if err != nil {
				return "", err
			}
			id = resolved
		}
		if id == "" {
			return "", fmt.Errorf("provide transition_id or transition_name")
		}
		if err := d.jira.Transition(ctx, a.Key, id); err != nil {
			return "", err
		}
		return jsonResult(map[string]any{"transitioned": a.Key, "transition_id": id})

	case "find_user":
		var a struct {
			Query string `json:"query"`
		}
		if err := llm.DecodeArgs(argsJSON, &a); err != nil {
			return "", err
		}
		users, err := d.jira.FindUser(ctx, a.Query)
		if err != nil {
			return "", err
		}
		return jsonResult(map[string]any{"users": users})

	case "assign_issue":
		var a struct {
			Key       string `json:"key"`
			AccountID string `json:"account_id"`
		}
		if err := llm.DecodeArgs(argsJSON, &a); err != nil {
			return "", err
		}
		if err := d.jira.Assign(ctx, a.Key, a.AccountID); err != nil {
			return "", err
		}
		return jsonResult(map[string]any{"assigned": a.Key, "account_id": a.AccountID})

	case "update_issue":
		var a struct {
			Key    string         `json:"key"`
			Fields map[string]any `json:"fields"`
		}
		if err := llm.DecodeArgs(argsJSON, &a); err != nil {
			return "", err
		}
		if len(a.Fields) == 0 {
			return "", fmt.Errorf("no fields provided")
		}
		if err := d.jira.UpdateIssue(ctx, a.Key, a.Fields); err != nil {
			return "", err
		}
		return jsonResult(map[string]any{"updated": a.Key})

	default:
		return "", fmt.Errorf("unknown tool %q", name)
	}
}

// resolveTransition maps a target status/transition name to its id.
func (d *dispatcher) resolveTransition(ctx context.Context, key, name string) (string, error) {
	ts, err := d.jira.ListTransitions(ctx, key)
	if err != nil {
		return "", err
	}
	for _, t := range ts {
		if strings.EqualFold(t.Name, name) || strings.EqualFold(t.To, name) {
			return t.ID, nil
		}
	}
	names := make([]string, 0, len(ts))
	for _, t := range ts {
		names = append(names, t.Name)
	}
	return "", fmt.Errorf("no transition matching %q; available: %s", name, strings.Join(names, ", "))
}

func jsonResult(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ---- small JSON-schema builders ----

type props map[string]any

func object(p props, required ...string) map[string]any {
	schema := map[string]any{
		"type":       "object",
		"properties": map[string]any(p),
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}
