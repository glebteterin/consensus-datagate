package llm

import (
	"context"
	"encoding/json"
	"fmt"

	openai "github.com/sashabaranov/go-openai"
)

// Tool describes a function the model may call. Parameters is a JSON Schema
// object (use a map[string]any) describing the arguments.
type Tool struct {
	Name        string
	Description string
	Parameters  map[string]any
}

// DispatchFunc executes a tool call by name with the raw JSON arguments string
// the model produced, and returns a string result to feed back to the model.
// Returning an error is fine — it is reported back to the model so it can adapt.
type DispatchFunc func(ctx context.Context, name, argsJSON string) (string, error)

// ToolRunner drives a multi-step tool-use conversation with the model.
type ToolRunner struct {
	client   *openai.Client
	model    string
	maxSteps int
}

// NewToolRunner builds a ToolRunner. maxSteps bounds how many tool round-trips
// are allowed before giving up.
func NewToolRunner(apiKey, model string, maxSteps int) *ToolRunner {
	if maxSteps <= 0 {
		maxSteps = 6
	}
	return &ToolRunner{client: openai.NewClient(apiKey), model: model, maxSteps: maxSteps}
}

// Run executes the tool-use loop: it sends the conversation plus tool defs to
// the model, executes any tool calls via dispatch, and repeats until the model
// returns a plain text answer (or maxSteps is exhausted). It returns the final
// assistant message text.
//
// history should already include the system prompt and the user message(s).
func (r *ToolRunner) Run(ctx context.Context, history []openai.ChatCompletionMessage, tools []Tool, dispatch DispatchFunc) (string, error) {
	oaTools := toOpenAITools(tools)
	messages := append([]openai.ChatCompletionMessage(nil), history...)

	for step := 0; step < r.maxSteps; step++ {
		resp, err := r.client.CreateChatCompletion(ctx, openai.ChatCompletionRequest{
			Model:       r.model,
			Temperature: 0,
			Messages:    messages,
			Tools:       oaTools,
		})
		if err != nil {
			return "", fmt.Errorf("openai chat completion: %w", err)
		}
		if len(resp.Choices) == 0 {
			return "", fmt.Errorf("openai returned no choices")
		}
		msg := resp.Choices[0].Message
		messages = append(messages, msg)

		// No tool calls => this is the final answer.
		if len(msg.ToolCalls) == 0 {
			return msg.Content, nil
		}

		// Execute each requested tool call and append its result.
		for _, tc := range msg.ToolCalls {
			result, err := dispatch(ctx, tc.Function.Name, tc.Function.Arguments)
			if err != nil {
				result = "error: " + err.Error()
			}
			messages = append(messages, openai.ChatCompletionMessage{
				Role:       openai.ChatMessageRoleTool,
				Content:    result,
				ToolCallID: tc.ID,
			})
		}
	}

	// Out of steps: make one final call without tools to force a text summary.
	resp, err := r.client.CreateChatCompletion(ctx, openai.ChatCompletionRequest{
		Model:       r.model,
		Temperature: 0,
		Messages: append(messages, openai.ChatCompletionMessage{
			Role:    openai.ChatMessageRoleUser,
			Content: "Stop calling tools and give your best final answer now based on what you have.",
		}),
	})
	if err != nil {
		return "", fmt.Errorf("openai final summary: %w", err)
	}
	if len(resp.Choices) == 0 {
		return "", fmt.Errorf("openai returned no choices on final summary")
	}
	return resp.Choices[0].Message.Content, nil
}

func toOpenAITools(tools []Tool) []openai.Tool {
	out := make([]openai.Tool, 0, len(tools))
	for _, t := range tools {
		out = append(out, openai.Tool{
			Type: openai.ToolTypeFunction,
			Function: &openai.FunctionDefinition{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  t.Parameters,
			},
		})
	}
	return out
}

// DecodeArgs unmarshals a tool call's JSON argument string into v. It is a small
// convenience for dispatch implementations.
func DecodeArgs(argsJSON string, v any) error {
	if argsJSON == "" {
		return nil
	}
	return json.Unmarshal([]byte(argsJSON), v)
}
