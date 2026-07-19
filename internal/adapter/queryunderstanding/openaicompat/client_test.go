package openaicompat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestClientUnderstandsStructuredQuery(t *testing.T) {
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
		if body["model"] != "qu-model" {
			t.Errorf("unexpected model: %#v", body["model"])
		}
		writer.Header().Set("Content-Type", "application/json")
		content := "```json\n{\"primary_intent\":\"knowledge\",\"confidence\":0.9,\"retrieval_intent\":\"definition\",\"sub_queries\":[{\"query\":\"vector search\",\"target_track\":\"knowledge\"}],\"expanded_terms\":[\"ANN\"]}\n```"
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": content}}},
		})
	}))
	defer server.Close()

	client, err := New(Config{BaseURL: server.URL + "/v1", APIKey: "secret", Model: "qu-model", Timeout: time.Second})
	if err != nil {
		t.Fatalf("create client: %v", err)
	}
	result, err := client.Understand(context.Background(), "what is vector search", ports.QueryUnderstandingOptions{MaxSubQueries: 2})
	if err != nil {
		t.Fatalf("understand query: %v", err)
	}
	if result.PrimaryIntent != domain.QueryTrackKnowledge || result.RetrievalIntent != domain.RetrievalIntentDefinition || result.Source != "model" || len(result.SubQueries) != 1 {
		t.Fatalf("unexpected understanding: %#v", result)
	}
}

func TestClientRejectsInvalidConfiguration(t *testing.T) {
	if _, err := New(Config{BaseURL: "file:///tmp/model", Model: "qu", Timeout: time.Second}); err == nil {
		t.Fatal("expected invalid base URL error")
	}
}
