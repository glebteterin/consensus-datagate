// Package llm evaluates a pull request against approval criteria using OpenAI.
//
// The model is only asked to CLASSIFY which criteria a PR matches; it never sees
// the per-criterion approve flag and never makes the final approve/reject call.
// That decision is computed deterministically in the criteria package.
package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	openai "github.com/sashabaranov/go-openai"

	"github.com/glebteterin/consensus-datagate/internal/criteria"
)

// PRContext is the information about a PR shown to the model.
type PRContext struct {
	Repo   string
	Number int
	Title  string
	Body   string
	Author string
	Files  []string
	Diff   string
}

// Evaluator classifies a PR against criteria.
type Evaluator interface {
	Evaluate(ctx context.Context, pr PRContext, crit []criteria.Criterion) (matched []string, reasoning string, err error)
}

type evaluator struct {
	client *openai.Client
	model  string
}

// New builds an OpenAI-backed Evaluator.
func New(apiKey, model string) Evaluator {
	return &evaluator{client: openai.NewClient(apiKey), model: model}
}

const systemPrompt = `You are a meticulous code-review assistant. You are given a GitHub pull request and a list of named criteria, each with a description. Your only job is to decide, for each criterion, whether the pull request matches that criterion's description. Be conservative: only mark a criterion as matched when the evidence in the PR clearly satisfies its description. Do not infer intent beyond what the diff and metadata show. Respond ONLY with the requested JSON.`

// modelResponse is the structured JSON the model must return.
type modelResponse struct {
	Matches []struct {
		Name    string `json:"name"`
		Matched bool   `json:"matched"`
	} `json:"matches"`
	Reasoning string `json:"reasoning"`
}

func (e *evaluator) Evaluate(ctx context.Context, pr PRContext, crit []criteria.Criterion) ([]string, string, error) {
	userPrompt := buildUserPrompt(pr, crit)

	req := openai.ChatCompletionRequest{
		Model:       e.model,
		Temperature: 0,
		ResponseFormat: &openai.ChatCompletionResponseFormat{
			Type: openai.ChatCompletionResponseFormatTypeJSONObject,
		},
		Messages: []openai.ChatCompletionMessage{
			{Role: openai.ChatMessageRoleSystem, Content: systemPrompt},
			{Role: openai.ChatMessageRoleUser, Content: userPrompt},
		},
	}

	// One retry on malformed JSON.
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		resp, err := e.client.CreateChatCompletion(ctx, req)
		if err != nil {
			return nil, "", fmt.Errorf("openai chat completion: %w", err)
		}
		if len(resp.Choices) == 0 {
			lastErr = fmt.Errorf("openai returned no choices")
			continue
		}
		content := resp.Choices[0].Message.Content
		var parsed modelResponse
		if err := json.Unmarshal([]byte(content), &parsed); err != nil {
			lastErr = fmt.Errorf("parse model JSON: %w (content: %s)", err, truncate(content, 500))
			continue
		}
		matched := matchedNames(parsed, crit)
		return matched, strings.TrimSpace(parsed.Reasoning), nil
	}
	return nil, "", lastErr
}

// matchedNames returns the names the model marked matched, keeping only names
// that correspond to a real criterion (guards against model hallucination).
func matchedNames(resp modelResponse, crit []criteria.Criterion) []string {
	known := make(map[string]struct{}, len(crit))
	for _, c := range crit {
		known[c.Name] = struct{}{}
	}
	var out []string
	for _, m := range resp.Matches {
		if !m.Matched {
			continue
		}
		if _, ok := known[m.Name]; ok {
			out = append(out, m.Name)
		}
	}
	return out
}

func buildUserPrompt(pr PRContext, crit []criteria.Criterion) string {
	var b strings.Builder
	b.WriteString("## Pull request\n")
	fmt.Fprintf(&b, "Repository: %s\n", pr.Repo)
	fmt.Fprintf(&b, "Number: #%d\n", pr.Number)
	fmt.Fprintf(&b, "Author: %s\n", pr.Author)
	fmt.Fprintf(&b, "Title: %s\n", pr.Title)
	if strings.TrimSpace(pr.Body) != "" {
		fmt.Fprintf(&b, "Description:\n%s\n", pr.Body)
	}
	b.WriteString("\nChanged files:\n")
	if len(pr.Files) == 0 {
		b.WriteString("(none reported)\n")
	}
	for _, f := range pr.Files {
		fmt.Fprintf(&b, "- %s\n", f)
	}
	b.WriteString("\nUnified diff:\n```diff\n")
	b.WriteString(pr.Diff)
	b.WriteString("\n```\n")

	b.WriteString("\n## Criteria\n")
	for _, c := range crit {
		fmt.Fprintf(&b, "- name: %q\n  description: %s\n", c.Name, c.Description)
	}

	b.WriteString(`
## Task
For every criterion above, decide whether this pull request matches its description.
Return ONLY a JSON object of this exact shape:
{
  "matches": [ { "name": "<criterion name>", "matched": true|false }, ... ],
  "reasoning": "<one or two sentences: a short, concrete reason for your matches, citing the specific files or changes that drove them>"
}
Include one entry in "matches" for every criterion listed above. Keep "reasoning" brief (max ~280 characters).`)

	return b.String()
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
