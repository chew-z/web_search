package main

import (
	"context"
	_ "embed"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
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

const decisionsModel = "gemini-decision-2"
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
	client := &http.Client{Transport: ipv4Transport(httpClient.Transport), Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	sdk := newDecisionClient(client, endpoint, key)
	s.AddTool(tool, func(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		start := time.Now()
		args := r.GetArguments()
		data, err := json.Marshal(map[string]any{"model": decisionsModel, "input": args["input"], "questions": args["questions"]})
		if err != nil {
			return mcp.NewToolResultError("Invalid decisions input"), nil
		}
		result := callDecisions(ctx, sdk, data)
		if !result.IsError {
			questions, _ := args["questions"].(map[string]any)
			content, _ := result.StructuredContent.(map[string]any)
			usage, _ := content["usage"].(map[string]any)
			logDecisionsCompleted(questions, usage, time.Since(start))
		}
		return result, nil
	})
}

func logDecisionsCompleted(questions, usage map[string]any, duration time.Duration) {
	counts := make(map[string]int)
	for _, raw := range questions {
		q, _ := raw.(map[string]any)
		kind, _ := q["type"].(string)
		counts[kind]++
	}
	fields := []any{"model", decisionsModel, "questions", len(questions),
		"noul", counts["noul"], "choice", counts["choice"], "score", counts["score"],
		"duration", duration.String()}
	// Missing usage differs from a reported zero. Only log numeric counts.
	if n, ok := usage["total_input_tokens"].(float64); ok {
		fields = append(fields, "input_tokens", n)
	}
	if n, ok := usage["total_output_tokens"].(float64); ok {
		fields = append(fields, "output_tokens", n)
	}
	Info("decisions completed", fields...)
}

// ipv4Transport dials Google over IPv4 only. Gemini geolocates the caller by
// source address, and karma's (OVH Warsaw) IPv6 address is refused as an
// unsupported location while its IPv4 address is accepted. A transport that is
// not an *http.Transport is returned unchanged.
func ipv4Transport(base http.RoundTripper) http.RoundTripper {
	t, ok := base.(*http.Transport)
	if !ok {
		return base
	}
	t = t.Clone()
	dial := t.DialContext
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network == "tcp" || network == "tcp6" {
			network = "tcp4"
		}
		return dial(ctx, network, addr)
	}
	return t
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
		Warn("decisions request failed", "error_type", fmt.Sprintf("%T", err), "canceled", ctx.Err() != nil)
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
// for standard API errors. Free-form messages can echo private input, so only
// identifier-shaped code, status and reason values are reported and logged.
func decisionHTTPError(status int, body io.Reader) *mcp.CallToolResult {
	msg := fmt.Sprintf("Gemini decisions returned HTTP %d", status)
	raw, _ := io.ReadAll(io.LimitReader(body, 16<<10))
	var payload struct {
		Error struct {
			Code    any    `json:"code"`
			Status  string `json:"status"`
			Details []struct {
				Reason string `json:"reason"`
			} `json:"details"`
		} `json:"error"`
	}
	parsed := json.Unmarshal(raw, &payload) == nil
	code, _ := payload.Error.Code.(string)
	code = errorIdentifier(code)
	apiStatus := errorIdentifier(payload.Error.Status)
	var reasons []string
	for _, detail := range payload.Error.Details {
		if r := errorIdentifier(detail.Reason); r != "" {
			reasons = append(reasons, r)
		}
	}
	Warn("decisions upstream error", "http_status", status, "body_bytes", len(raw), "parsed", parsed,
		"code", code, "status", apiStatus, "reasons", reasons)
	if slices.Contains(reasons, "API_KEY_INVALID") {
		return mcp.NewToolResultError(msg + " (API_KEY_INVALID). Check GEMINI_API_KEY on the server.")
	}
	switch code {
	case "safety", "prohibited_content", "blocklist", "image_safety", "content_blocked":
		return mcp.NewToolResultError(msg + " (input blocked: " + code + ")")
	}
	var parts []string
	for _, p := range append([]string{code, apiStatus}, reasons...) {
		if p != "" && !slices.Contains(parts, p) {
			parts = append(parts, p)
		}
	}
	if len(parts) > 0 {
		msg += " (" + strings.Join(parts, ", ") + ")"
	}
	return mcp.NewToolResultError(msg)
}

// errorIdentifier returns s when it looks like an error identifier
// (letters, digits, underscore, dot, hyphen; at most 64 bytes), else "".
// Anything else may be free text and is withheld.
func errorIdentifier(s string) string {
	if len(s) == 0 || len(s) > 64 {
		return ""
	}
	if strings.ContainsFunc(s, func(c rune) bool {
		return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.-", c)
	}) {
		return ""
	}
	return s
}
