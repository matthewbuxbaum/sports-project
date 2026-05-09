// Package agent wraps Anthropic Claude with structured tool-use for MVP's
// betting analysis. The agent layer is intentionally product-agnostic - the
// caller provides system + user prompts and a tool registry; v2 fantasy will
// reuse this same Run loop with a different prompt + toolset.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const anthropicURL = "https://api.anthropic.com/v1/messages"
const anthropicVersion = "2023-06-01"

// Tool is one named function the model can call.
type Tool struct {
	Name        string                                                         `json:"name"`
	Description string                                                         `json:"description"`
	Schema      map[string]any                                                 `json:"input_schema"`
	Run         func(ctx context.Context, args json.RawMessage) (any, error)  `json:"-"`
}

// Agent issues messages to Claude with tool use enabled.
type Agent struct {
	apiKey     string
	model      string
	httpClient *http.Client
	maxTurns   int
}

// New returns a configured Agent. maxTurns caps tool-use iterations.
func New(apiKey, model string) *Agent {
	return &Agent{
		apiKey:     apiKey,
		model:      model,
		httpClient: &http.Client{Timeout: 120 * time.Second},
		maxTurns:   8,
	}
}

// RunRequest bundles the inputs to one agent run.
type RunRequest struct {
	System string
	User   string
	Tools  []Tool
	// MaxTokens for the model output. 4096 is a good default.
	MaxTokens int
}

// Run executes the agent loop until the model returns a final assistant
// message (no further tool calls), or maxTurns is hit. Returns the final
// concatenated text content.
func (a *Agent) Run(ctx context.Context, req RunRequest) (string, error) {
	maxTok := req.MaxTokens
	if maxTok == 0 {
		maxTok = 4096
	}
	tools := buildToolsPayload(req.Tools)
	toolsByName := map[string]Tool{}
	for _, t := range req.Tools {
		toolsByName[t.Name] = t
	}

	messages := []msg{
		{Role: "user", Content: []block{{Type: "text", Text: req.User}}},
	}

	for turn := 0; turn < a.maxTurns; turn++ {
		resp, err := a.call(ctx, callRequest{
			Model:     a.model,
			System:    req.System,
			Messages:  messages,
			Tools:     tools,
			MaxTokens: maxTok,
		})
		if err != nil {
			return "", fmt.Errorf("agent turn %d: %w", turn, err)
		}

		// If the model wants to use tools, execute and feed back.
		var toolUses []block
		var textParts []string
		for _, b := range resp.Content {
			switch b.Type {
			case "text":
				textParts = append(textParts, b.Text)
			case "tool_use":
				toolUses = append(toolUses, b)
			}
		}

		if len(toolUses) == 0 || resp.StopReason != "tool_use" {
			// Final answer.
			out := ""
			for _, t := range textParts {
				out += t
			}
			return out, nil
		}

		// Append assistant message with the tool_use blocks.
		messages = append(messages, msg{Role: "assistant", Content: resp.Content})

		// Run each tool and build a single user message with all tool_result blocks.
		var results []block
		for _, b := range toolUses {
			tool, ok := toolsByName[b.Name]
			if !ok {
				results = append(results, block{
					Type:      "tool_result",
					ToolUseID: b.ID,
					IsError:   true,
					Content:   fmt.Sprintf("unknown tool %q", b.Name),
				})
				continue
			}
			val, err := tool.Run(ctx, b.Input)
			if err != nil {
				results = append(results, block{
					Type:      "tool_result",
					ToolUseID: b.ID,
					IsError:   true,
					Content:   err.Error(),
				})
				continue
			}
			payload, err := json.Marshal(val)
			if err != nil {
				results = append(results, block{
					Type:      "tool_result",
					ToolUseID: b.ID,
					IsError:   true,
					Content:   "encode tool result: " + err.Error(),
				})
				continue
			}
			results = append(results, block{
				Type:      "tool_result",
				ToolUseID: b.ID,
				Content:   string(payload),
			})
		}
		messages = append(messages, msg{Role: "user", Content: results})
	}

	return "", errors.New("agent: max turns exceeded")
}

// ----------------------------------------------------------------------
// HTTP transport
// ----------------------------------------------------------------------

type callRequest struct {
	Model     string `json:"model"`
	System    string `json:"system,omitempty"`
	Messages  []msg  `json:"messages"`
	Tools     []toolDef `json:"tools,omitempty"`
	MaxTokens int    `json:"max_tokens"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
}

type msg struct {
	Role    string  `json:"role"`
	Content []block `json:"content"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Content   string          `json:"content,omitempty"`
}

type callResponse struct {
	ID         string  `json:"id"`
	Type       string  `json:"type"`
	Role       string  `json:"role"`
	Model      string  `json:"model"`
	Content    []block `json:"content"`
	StopReason string  `json:"stop_reason"`
}

func (a *Agent) call(ctx context.Context, body callRequest) (*callResponse, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, anthropicURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", a.apiKey)
	req.Header.Set("anthropic-version", anthropicVersion)

	// Simple retry on 429 and 5xx, up to 3 attempts.
	var resp *http.Response
	for attempt := 0; attempt < 3; attempt++ {
		resp, err = a.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			resp.Body.Close()
			time.Sleep(time.Duration(attempt+1) * 2 * time.Second)
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, anthropicURL, bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("x-api-key", a.apiKey)
			req.Header.Set("anthropic-version", anthropicVersion)
			continue
		}
		break
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bts, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("anthropic http %d: %s", resp.StatusCode, string(bts))
	}
	var out callResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

func buildToolsPayload(tools []Tool) []toolDef {
	out := make([]toolDef, 0, len(tools))
	for _, t := range tools {
		out = append(out, toolDef{Name: t.Name, Description: t.Description, InputSchema: t.Schema})
	}
	return out
}
