package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dengzii/hound/internal/application"
	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestRerankRouteMapsRequestAndResponse(t *testing.T) {
	reranker := &recordingHTTPReranker{}
	service := application.NewService(application.Dependencies{
		Options:  application.Options{DefaultRerankTopK: 2},
		Reranker: reranker,
	})
	server, err := New(Options{Listen: "127.0.0.1:0", MaxBodyBytes: 4096, API: service})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}

	request := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/rerank",
		strings.NewReader(`{
			"query":"example query",
			"model":"request-model",
			"documents":[
				{"id":"one","content":"first"},
				{"id":"two","content":"second","metadata":{"source":"test"}},
				{"id":"three","content":"third"}
			]
		}`),
	)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()

	server.server.Handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", response.Code, response.Body.String())
	}
	if reranker.query != "example query" {
		t.Fatalf("unexpected query %q", reranker.query)
	}
	if reranker.options.Model != "request-model" || reranker.options.TopK != 2 {
		t.Fatalf("unexpected rerank options %#v", reranker.options)
	}
	if len(reranker.documents) != 3 || reranker.documents[1].Metadata["source"] != "test" {
		t.Fatalf("unexpected documents %#v", reranker.documents)
	}

	var result application.RerankResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if result.Model != "request-model" || len(result.Results) != 2 {
		t.Fatalf("unexpected result %#v", result)
	}
	if result.Results[0].Index != 1 || result.Results[0].Document.ID != "two" || result.Results[0].Score != 0.9 {
		t.Fatalf("unexpected first result %#v", result.Results[0])
	}
	if result.Results[1].Index != 0 || result.Results[1].Document.ID != "one" || result.Results[1].Score != 0.4 {
		t.Fatalf("unexpected second result %#v", result.Results[1])
	}
}

func TestRerankRouteReturnsUnavailableWhenDisabled(t *testing.T) {
	service := application.NewService(application.Dependencies{})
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

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("unexpected status %d: %s", response.Code, response.Body.String())
	}
	var errorResponse struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &errorResponse); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if errorResponse.Error.Code != "capability_unavailable" {
		t.Fatalf("unexpected error response %#v", errorResponse)
	}
}

type recordingHTTPReranker struct {
	query     string
	documents []domain.RerankDocument
	options   ports.RerankOptions
}

func (reranker *recordingHTTPReranker) Rerank(
	_ context.Context,
	query string,
	documents []domain.RerankDocument,
	options ports.RerankOptions,
) ([]domain.RankedDocument, error) {
	reranker.query = query
	reranker.documents = append([]domain.RerankDocument(nil), documents...)
	reranker.options = options
	return []domain.RankedDocument{
		{Index: 1, Score: 0.9},
		{Index: 0, Score: 0.4},
	}, nil
}

func (*recordingHTTPReranker) Model() string {
	return "configured-model"
}
