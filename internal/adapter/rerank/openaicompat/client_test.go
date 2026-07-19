package openaicompat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestRerankMapsProviderIndexesToDocuments(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/v1/rerank" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
		}
		if request.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("unexpected authorization header %q", request.Header.Get("Authorization"))
		}
		var body struct {
			Model     string   `json:"model"`
			Query     string   `json:"query"`
			Documents []string `json:"documents"`
			TopN      int      `json:"top_n"`
		}
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		if body.Model != "override-model" || body.Query != "query" || body.TopN != 2 || len(body.Documents) != 3 {
			t.Errorf("unexpected request body %#v", body)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"results":[{"index":1,"relevance_score":0.9},{"index":0,"score":0.4}]}`))
	}))
	defer server.Close()

	client, err := New(Config{BaseURL: server.URL + "/v1/", APIKey: "secret", Model: "rerank-model", Timeout: time.Second})
	if err != nil {
		t.Fatalf("create client: %v", err)
	}
	documents := []domain.RerankDocument{
		{ID: "one", Content: "first"},
		{ID: "two", Content: "second", Metadata: map[string]any{"source": "test"}},
		{ID: "three", Content: "third"},
	}
	results, err := client.Rerank(context.Background(), "query", documents, ports.RerankOptions{Model: "override-model", TopK: 2})
	if err != nil {
		t.Fatalf("rerank documents: %v", err)
	}
	if client.Model() != "rerank-model" {
		t.Fatalf("unexpected configured model %q", client.Model())
	}
	if len(results) != 2 || results[0].Index != 1 || results[0].Score != 0.9 || results[0].Document.ID != "two" {
		t.Fatalf("unexpected results %#v", results)
	}
	if results[1].Index != 0 || results[1].Score != 0.4 || results[1].Document.ID != "one" {
		t.Fatalf("unexpected fallback score result %#v", results[1])
	}
}

func TestRerankReturnsTypedUpstreamError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Error(writer, "model unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	client, err := New(Config{BaseURL: server.URL, Model: "rerank-model", Timeout: time.Second})
	if err != nil {
		t.Fatalf("create client: %v", err)
	}
	_, err = client.Rerank(context.Background(), "query", []domain.RerankDocument{{ID: "one", Content: "first"}}, ports.RerankOptions{})
	if !errors.Is(err, domain.ErrUpstream) {
		t.Fatalf("expected upstream error, got %v", err)
	}
}
