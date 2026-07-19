package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dengzii/hound/internal/application"
	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestEmbeddingAndRerankRoutes(t *testing.T) {
	service := application.NewService(application.Dependencies{
		Options:  application.Options{DefaultRerankTopK: 2},
		Embedder: httpEmbedderStub{},
		Reranker: httpRerankerStub{},
	})
	server, err := New(Options{Listen: "127.0.0.1:0", MaxBodyBytes: 4096, API: service})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}

	tests := []struct {
		path string
		body string
		want string
	}{
		{
			path: "/api/v1/embeddings",
			body: `{"inputs":["example"],"purpose":"query","instruction":"Retrieve relevant passages."}`,
			want: `"dimensions":2`,
		},
		{
			path: "/api/v1/rerank",
			body: `{"query":"example","documents":[{"id":"one","content":"first"}]}`,
			want: `"score":0.9`,
		},
	}
	for _, test := range tests {
		request := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(test.body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		server.server.Handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), test.want) {
			t.Fatalf("unexpected response for %s: %d %s", test.path, response.Code, response.Body.String())
		}
	}
}

func TestEmbeddingValidationErrorIsBadRequest(t *testing.T) {
	service := application.NewService(application.Dependencies{Embedder: httpEmbedderStub{}})
	server, err := New(Options{Listen: "127.0.0.1:0", MaxBodyBytes: 4096, API: service})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/embeddings", strings.NewReader(`{"inputs":[]}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
	}
}

func TestRerankInvalidProviderResponseIsBadGateway(t *testing.T) {
	service := application.NewService(application.Dependencies{Reranker: emptyHTTPRerankerStub{}})
	server, err := New(Options{Listen: "127.0.0.1:0", MaxBodyBytes: 4096, API: service})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}
	request := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/rerank",
		strings.NewReader(`{"query":"example","documents":[{"id":"one","content":"first"}]}`),
	)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadGateway || !strings.Contains(response.Body.String(), `"code":"upstream_error"`) {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
	}
}

type httpEmbedderStub struct{}

func (httpEmbedderStub) Embed(context.Context, []string, ports.EmbedOptions) ([]domain.Embedding, error) {
	return []domain.Embedding{{Index: 0, Vector: []float32{0.1, 0.2}}}, nil
}

func (httpEmbedderStub) Model() string {
	return "embed-model"
}

func (httpEmbedderStub) Dimensions() int {
	return 2
}

type httpRerankerStub struct{}

func (httpRerankerStub) Rerank(_ context.Context, _ string, documents []domain.RerankDocument, _ ports.RerankOptions) ([]domain.RankedDocument, error) {
	return []domain.RankedDocument{{Index: 0, Score: 0.9, Document: documents[0]}}, nil
}

func (httpRerankerStub) Model() string {
	return "rerank-model"
}

type emptyHTTPRerankerStub struct{}

func (emptyHTTPRerankerStub) Rerank(context.Context, string, []domain.RerankDocument, ports.RerankOptions) ([]domain.RankedDocument, error) {
	return nil, nil
}

func (emptyHTTPRerankerStub) Model() string {
	return "rerank-model"
}
