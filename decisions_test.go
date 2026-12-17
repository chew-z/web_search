package main

import (
	"context"
	json "encoding/json/v2"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/server"
)

func TestDecisionsRegistration(t *testing.T) {
	for _, key := range []string{"", "gemini"} {
		s := NewMCPServer(MCPConfig{GeminiAPIKey: key})
		tool := s.GetTool("decisions")
		if (tool != nil) != (key != "") || s.GetTool("gpt_websearch") == nil {
			t.Fatal("unexpected tool registration")
		}
		if tool == nil {
			continue
		}
		a := tool.Tool.Annotations
		if a.ReadOnlyHint == nil || !*a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint || a.OpenWorldHint == nil || !*a.OpenWorldHint {
			t.Errorf("decisions annotations = %+v", a)
		}
	}
}

func TestDecisionsMCP(t *testing.T) {
	var logs strings.Builder
	previous := SLogger()
	logger = slog.New(slog.NewJSONHandler(&logs, nil))
	t.Cleanup(func() { logger = previous })
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1beta/decisions" || r.Method != http.MethodPost || r.Header.Get("x-goog-api-key") != "gemini" || r.Header.Get("Authorization") != "" {
			t.Error("wrong request credentials or method")
		}
		var payload struct {
			Model     string         `json:"model"`
			Questions map[string]any `json:"questions"`
			Input     []any          `json:"input"`
		}
		if err := json.UnmarshalRead(r.Body, &payload); err != nil || payload.Model != "gemini-decision-2" || len(payload.Questions) != 3 || len(payload.Input) != 2 {
			t.Errorf("unexpected payload %+v: %v", payload, err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"answers":{"a":{"type":"noul","noul":0.95},"b":{"type":"choice","choice":"x"},"c":{"type":"score","score":0.9}},"usage":{"total_tokens":25,"total_input_tokens":25,"total_output_tokens":0},"extra":true}`)
	}))
	defer upstream.Close()
	s := server.NewMCPServer("test", "1", server.WithInputSchemaValidation(), server.WithOutputSchemaValidation())
	registerDecisions(s, "gemini", upstream.URL)
	const args = `{"input":[{"type":"text","text":"test"},{"type":"image","mime_type":"image/png","data":"YQ=="}],"questions":{"a":{"type":"noul","instructions":"OK?"},"b":{"type":"choice","instructions":"Pick","criteria":{"x":"one","y":"two"}},"c":{"type":"score","instructions":"Rate","criteria":["low","high"]}}}`
	call := func(args string) string {
		msg := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"decisions","arguments":` + args + `}}`
		body, err := json.Marshal(s.HandleMessage(t.Context(), []byte(msg)))
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	got := call(args)
	for _, want := range []string{`"structuredContent"`, `"extra":true`, `"total_tokens":25`, `"noul":0.95`} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s in %s", want, got)
		}
	}
	for _, invalid := range []string{
		strings.Replace(args, `"input":`, `"model":"override","input":`, 1),
		strings.Replace(args, `"a":`, `"bad key":`, 1),
		strings.Replace(args, `"low","high"`, `"low"`, 1),
		`{"input":"test","questions":{}}`,
	} {
		if result := call(invalid); strings.Contains(result, "structuredContent") {
			t.Errorf("accepted invalid request: %s", result)
		}
	}
	var event map[string]any
	if err := json.Unmarshal([]byte(logs.String()), &event); err != nil {
		t.Fatalf("expected one log record: %v (%s)", err, logs.String())
	}
	duration, _ := event["duration"].(string)
	if _, err := time.ParseDuration(duration); err != nil {
		t.Fatal(err)
	}
	delete(event, "time")
	delete(event, "duration")
	want := map[string]any{
		"level": "INFO", "msg": "decisions completed", "model": "gemini-decision-2",
		"questions": 3.0, "noul": 1.0, "choice": 1.0, "score": 1.0,
		"input_tokens": 25.0, "output_tokens": 0.0,
	}
	if !reflect.DeepEqual(event, want) {
		t.Errorf("unexpected log fields: %v", event)
	}
	if calls.Load() != 1 {
		t.Errorf("got %d upstream calls", calls.Load())
	}
}

func TestDecisionsErrors(t *testing.T) {
	data := []byte(`{"model":"gemini-decision-2","input":"test","questions":{"q":{"type":"noul","instructions":"OK?"}}}`)
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"invalid key", 400, `{"error":{"status":"INVALID_ARGUMENT","message":"secret","details":[{"reason":"API_KEY_INVALID"}]}}`},
		{"authorization", 401, "secret"}, {"quota", 429, "secret"}, {"upstream", 503, "secret"}, {"blocked", 200, `{"blocked":true}`}, {"invalid", 200, "secret"}, {"oversize", 200, strings.Repeat("x", maxResponseBodySize+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			got := callDecisions(t.Context(), newDecisionClient(srv.Client(), srv.URL, "secret"), data)
			data, err := json.Marshal(got)
			if tc.status == 400 && !strings.Contains(string(data), "API_KEY_INVALID") {
				t.Error("missing key diagnostic")
			}
			if err != nil || !got.IsError || strings.Contains(string(data), "secret") {
				t.Fatalf("unexpected error response: %v", err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !callDecisions(ctx, newDecisionClient(httpClient, decisionsURL, "secret"), data).IsError {
		t.Fatal("ignored cancellation")
	}
}

func TestDecisionContentForms(t *testing.T) {
	const text = `{"type":"text","text":"Hello"}`
	const image = `{"type":"image","mime_type":"image/png","data":"YQ=="}`
	for _, tc := range []struct {
		name, input, instructions string
		valid                     bool
	}{
		{"single text", text, text, true},
		{"single image", image, "[" + text + "]", true},
		{"string", `"Hello"`, `"Greeting?"`, true},
		{"media instruction", text, image, false},
		{"empty text", `{"type":"text"}`, text, false},
		{"missing media", `{"type":"image","mime_type":"image/png"}`, text, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var got, want any
				expected := `{"model":"gemini-decision-2","input":` + tc.input + `,"questions":{"q":{"type":"noul","instructions":` + tc.instructions + `}}}`
				if json.UnmarshalRead(r.Body, &got) != nil || json.Unmarshal([]byte(expected), &want) != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("unexpected payload: %+v", got)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"answers":{"q":{"type":"noul","noul":0.95}}}`)
			}))
			defer upstream.Close()
			s := server.NewMCPServer("test", "1", server.WithInputSchemaValidation())
			registerDecisions(s, "gemini", upstream.URL)
			msg := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"decisions","arguments":{"input":` + tc.input + `,"questions":{"q":{"type":"noul","instructions":` + tc.instructions + `}}}}}`
			body, err := json.Marshal(s.HandleMessage(t.Context(), []byte(msg)))
			if err != nil || strings.Contains(string(body), "structuredContent") != tc.valid || (calls.Load() == 1) != tc.valid {
				t.Fatalf("unexpected response: %s", body)
			}
		})
	}
}

func TestDecisionDiagnostics(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"error":{"code":"safety","message":"secret"}}`, "safety"},
		{`{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"secret"}}`, "INVALID_ARGUMENT"},
		{`{"error":{"code":"invalid_request","message":"secret"}}`, "invalid_request"},
		{`{"error":{"code":400,"status":"INVALID_ARGUMENT","details":[{"reason":"MODEL_NOT_FOUND"}]}}`, "INVALID_ARGUMENT, MODEL_NOT_FOUND"},
		{`{"error":{"code":"a secret phrase","status":"secret text here"}}`, "HTTP 400\""},
		{`not json secret`, "HTTP 400\""},
	} {
		got := decisionHTTPError(http.StatusBadRequest, strings.NewReader(tc.body))
		data, err := json.Marshal(got)
		if err != nil || !got.IsError || !strings.Contains(string(data), tc.want) || strings.Contains(string(data), "secret") {
			t.Errorf("diagnostic: %s", data)
		}
	}
}

func TestDecisionsIPv4Only(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	var networks []string
	base := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		networks = append(networks, network)
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Transport: ipv4Transport(base)}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if len(networks) != 1 || networks[0] != "tcp4" {
		t.Fatalf("dialed %v, want [tcp4]", networks)
	}
	other := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, nil })
	if base.DialContext == nil || ipv4Transport(other) == nil {
		t.Fatal("base transport altered or non-Transport dropped")
	}
}
