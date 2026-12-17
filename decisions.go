package main

import (
	"context"
	_ "embed"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"google.golang.org/genai/interactions"
	"google.golang.org/genai/interactions/models/apierrors"
	"google.golang.org/genai/interactions/models/components"
	"google.golang.org/genai/interactions/models/operations"
	"google.golang.org/genai/interactions/retry"
)

const decisionsURL = "https://generativelanguage.googleapis.com"

//go:embed decisions.schema.json
var decisionsSchema []byte

func registerDecisions(s *server.MCPServer, key, endpoint string) {
	tool := mcp.NewToolWithRawSchema("decisions",
		"Send shared text or media to Google Gemini Decision 2. Ask named questions using noul (probability of yes), choice (select one described option), or score (expected zero-based level on an ordered rubric). Returns answers keyed by question ID and token usage.", decisionsSchema)
	// NewToolWithRawSchema takes no options; it changes nothing and reaches Google.
	for _, opt := range []mcp.ToolOption{
		mcp.WithTitleAnnotation("Gemini Decisions"),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithOpenWorldHintAnnotation(true),
	} {
		opt(&tool)
	}
	client := &http.Client{Transport: httpClient.Transport, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	sdk := newDecisionClient(client, endpoint, key)
	s.AddTool(tool, func(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := r.GetArguments()
		data, err := json.Marshal(map[string]any{"model": "gemini-decision-2", "input": args["input"], "questions": args["questions"]})
		if err != nil {
			return mcp.NewToolResultError("Invalid decisions input"), nil
		}
		return callDecisions(ctx, sdk, data), nil
	})
}

// Bound the response before the SDK buffers it.
type decisionHTTPClient struct{ *http.Client }

func (c decisionHTTPClient) Do(req *http.Request) (*http.Response, error) {
	resp, err := c.Client.Do(req)
	if err == nil {
		resp.Body = http.MaxBytesReader(nil, resp.Body, maxResponseBodySize)
	}
	return resp, err
}

func newDecisionClient(client *http.Client, endpoint, key string) *interactions.GenAI {
	return interactions.New(
		interactions.WithClient(decisionHTTPClient{client}),
		interactions.WithServerURL(endpoint),
		interactions.WithAPIVersion("v1beta"),
		interactions.WithSecurity(components.Security{APIKey: &key}),
		interactions.WithRetryConfig(retry.Config{}), // One POST per tool call.
	)
}

func callDecisions(ctx context.Context, sdk *interactions.GenAI, data []byte) *mcp.CallToolResult {
	var request operations.CreateDecisionRequest
	if err := json.Unmarshal(data, &request.Body); err != nil {
		return mcp.NewToolResultError("Invalid decisions input")
	}
	response, err := sdk.Decisions.Create(ctx, request)
	if err != nil {
		if apiErr, ok := errors.AsType[*apierrors.APIError](err); ok {
			return decisionHTTPError(apiErr.StatusCode, strings.NewReader(apiErr.Body))
		}
		return mcp.NewToolResultError("Gemini decisions request failed or returned invalid data")
	}
	// The SDK restores the buffered body. Preserve fields outside its typed model.
	resp := response.HTTPMeta.Response
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return decisionHTTPError(resp.StatusCode, resp.Body)
	}
	var result map[string]any
	if json.UnmarshalRead(resp.Body, &result) != nil {
		return mcp.NewToolResultError("Invalid Gemini decisions response")
	}
	if answers, ok := result["answers"].(map[string]any); !ok || len(answers) == 0 {
		return mcp.NewToolResultError("Gemini returned no decisions. Input may have been blocked.")
	}
	return mcp.NewToolResultStructuredOnly(result)
}

// Gemini uses string codes for safety blocks and numeric codes with a status
// for standard API errors. Free-form messages can echo private input.
func decisionHTTPError(status int, body io.Reader) *mcp.CallToolResult {
	msg := fmt.Sprintf("Gemini decisions returned HTTP %d", status)
	var payload struct {
		Error struct {
			Code    any    `json:"code"`
			Status  string `json:"status"`
			Details []struct {
				Reason string `json:"reason"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.UnmarshalRead(io.LimitReader(body, 16<<10), &payload) == nil {
		for _, detail := range payload.Error.Details {
			if detail.Reason == "API_KEY_INVALID" {
				return mcp.NewToolResultError(msg + " (API_KEY_INVALID). Check GEMINI_API_KEY on the server.")
			}
		}
		switch code, _ := payload.Error.Code.(string); code {
		case "safety", "prohibited_content", "blocklist", "image_safety", "content_blocked":
			msg += " (input blocked: " + code + ")"
		default:
			switch payload.Error.Status {
			case "INVALID_ARGUMENT", "UNAUTHENTICATED", "PERMISSION_DENIED", "RESOURCE_EXHAUSTED", "FAILED_PRECONDITION", "NOT_FOUND", "UNAVAILABLE", "INTERNAL", "DEADLINE_EXCEEDED":
				msg += " (" + payload.Error.Status + ")"
			}
		}
	}
	return mcp.NewToolResultError(msg)
}
