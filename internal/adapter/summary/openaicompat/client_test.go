package openaicompat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dengzii/hound/internal/ports"
)

func TestClientSummarizesSource(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v1/chat/completions" || request.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("unexpected request: path=%q authorization=%q", request.URL.Path, request.Header.Get("Authorization"))
		}
		var body map[string]any
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		if body["model"] != "summary-model" || body["temperature"] != float64(0) {
			t.Errorf("unexpected request body: %#v", body)
		}
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "```\nDense summary\n```"}}},
		})
	}))
	defer server.Close()

	client, err := New(Config{BaseURL: server.URL + "/v1", APIKey: "secret", Model: "summary-model", Timeout: time.Second})
	if err != nil {
		t.Fatalf("create client: %v", err)
	}
	result, err := client.Summarize(context.Background(), ports.SummaryRequest{Content: "source", Scope: "section", MaxChars: 100})
	if err != nil || result != "Dense summary" {
		t.Fatalf("unexpected summary result: %q err=%v", result, err)
	}
}

func TestClientRejectsInvalidConfiguration(t *testing.T) {
	if _, err := New(Config{BaseURL: "file:///tmp/model", Model: "summary", Timeout: time.Second}); err == nil {
		t.Fatal("expected invalid base URL error")
	}
}
