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

func TestVectorSearchRouteReturnsParentWithEvidence(t *testing.T) {
	vectorStore := &httpSearchVectorStoreStub{}
	service := application.NewService(application.Dependencies{
		Options: application.Options{
			DefaultCollection: "documents",
			Summary:           application.SummaryOptions{Enabled: true, RouteCandidates: 12},
			Retrieval: application.RetrievalOptions{
				DeferredPayload:          true,
				ChildCandidateMultiplier: 8,
				MaxChildCandidates:       1000,
				RoutedSearchMode:         application.RoutedSearchAlways,
			},
		},
		Embedder:    httpEmbedderStub{},
		VectorStore: vectorStore,
	})
	defer service.Close(context.Background())
	server, err := New(Options{Listen: "127.0.0.1:0", MaxBodyBytes: 4096, API: service})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/v1/search", strings.NewReader(`{"query":"example","intent":"factoid","instruction":"Retrieve exact answers.","top_k":1,"hnsw_ef":321,"evidence_limit":2,"deferred_payload":false,"child_candidate_multiplier":3,"summary_route_candidates":4,"routed_search_mode":"disabled"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("unexpected search response: %d %s", response.Code, response.Body.String())
	}
	var result application.SearchResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode search response: %v", err)
	}
	if len(result.Hits) != 1 || result.Hits[0].ID != "parent-1" || result.Hits[0].Content != "large parent" || len(result.Hits[0].Evidence) != 1 {
		t.Fatalf("unexpected search result: %#v", result)
	}
	if result.Hits[0].Evidence[0].ChunkID != "child-1" || result.Hits[0].Evidence[0].Content != "small matching child" {
		t.Fatalf("unexpected evidence: %#v", result.Hits[0].Evidence)
	}
	if vectorStore.query.RecordKind != ports.VectorRecordChild {
		t.Fatalf("search did not filter child records: %#v", vectorStore.query)
	}
	if vectorStore.query.HNSWEf == nil || *vectorStore.query.HNSWEf != 321 {
		t.Fatalf("search did not propagate hnsw_ef: %#v", vectorStore.query)
	}
	if vectorStore.query.TopK != 3 || vectorStore.query.PayloadMode != ports.VectorPayloadFull || len(vectorStore.query.DocumentIDs) != 0 {
		t.Fatalf("search did not propagate retrieval request overrides: %#v", vectorStore.query)
	}
}

func TestHybridSearchRouteReturnsFusedResults(t *testing.T) {
	vectorStore := &httpSearchVectorStoreStub{}
	service := application.NewService(application.Dependencies{
		Options:      application.Options{DefaultCollection: "documents"},
		Embedder:     httpEmbedderStub{},
		VectorStore:  vectorStore,
		LexicalIndex: &httpSearchLexicalIndexStub{},
	})
	defer service.Close(context.Background())
	server, err := New(Options{Listen: "127.0.0.1:0", MaxBodyBytes: 4096, API: service})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/v1/search/hybrid", strings.NewReader(`{"query":"example","intent":"reference","top_k":1,"hnsw_ef":654,"vector_weight":0.7,"keyword_weight":0.3}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("unexpected hybrid search response: %d %s", response.Code, response.Body.String())
	}
	var result application.SearchResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode hybrid response: %v", err)
	}
	if result.Mode != domain.SearchModeHybrid || len(result.Hits) != 1 || result.Hits[0].ID != "parent-1" {
		t.Fatalf("unexpected hybrid result: %#v", result)
	}
	if result.Hits[0].Evidence[0].Score != 1 {
		t.Fatalf("expected fused evidence score, got %#v", result.Hits[0].Evidence)
	}
	if vectorStore.query.HNSWEf == nil || *vectorStore.query.HNSWEf != 654 {
		t.Fatalf("hybrid search did not propagate hnsw_ef: %#v", vectorStore.query)
	}
}

type httpSearchVectorStoreStub struct {
	query ports.VectorQuery
}

func (*httpSearchVectorStoreStub) Close() error { return nil }

func (*httpSearchVectorStoreStub) EnsureCollection(context.Context, ports.CollectionSpec) error {
	return nil
}

func (*httpSearchVectorStoreStub) Upsert(context.Context, string, []ports.VectorRecord) error {
	return nil
}

func (store *httpSearchVectorStoreStub) Search(_ context.Context, query ports.VectorQuery) ([]domain.SearchHit, error) {
	store.query = query
	return []domain.SearchHit{{
		ID:         "child-1",
		DocumentID: "doc-1",
		ChunkID:    "child-1",
		ParentID:   "parent-1",
		Score:      0.9,
		Content:    "small matching child",
		Metadata:   map[string]any{"start_char": 5, "end_char": 25},
		RecordKind: "child",
	}}, nil
}

func (*httpSearchVectorStoreStub) Get(_ context.Context, _ string, ids []string) ([]domain.SearchHit, error) {
	if len(ids) == 0 || ids[0] != "parent-1" {
		return nil, nil
	}
	return []domain.SearchHit{{
		ID:         "parent-1",
		DocumentID: "doc-1",
		ParentID:   "parent-1",
		Content:    "large parent",
		RecordKind: "parent",
	}}, nil
}

func (*httpSearchVectorStoreStub) List(context.Context, ports.VectorListQuery) (ports.VectorRecordPage, error) {
	return ports.VectorRecordPage{Records: []ports.VectorRecord{}}, nil
}

func (*httpSearchVectorStoreStub) Delete(context.Context, ports.DeleteSelector) error { return nil }

func (*httpSearchVectorStoreStub) Ping(context.Context) error { return nil }

func (*httpSearchVectorStoreStub) Stats(context.Context, string) (ports.VectorStoreStats, error) {
	return ports.VectorStoreStats{}, nil
}

type httpSearchLexicalIndexStub struct{}

func (*httpSearchLexicalIndexStub) Close() error { return nil }

func (*httpSearchLexicalIndexStub) Upsert(context.Context, string, []ports.LexicalRecord) error {
	return nil
}

func (*httpSearchLexicalIndexStub) Replace(context.Context, string, []string, []ports.LexicalRecord) error {
	return nil
}

func (*httpSearchLexicalIndexStub) Search(context.Context, ports.LexicalQuery) ([]domain.SearchHit, error) {
	return []domain.SearchHit{{
		ID:         "child-1",
		DocumentID: "doc-1",
		ChunkID:    "child-1",
		ParentID:   "parent-1",
		Score:      5,
		Content:    "small matching child",
		Metadata:   map[string]any{"start_char": 5, "end_char": 25},
		RecordKind: "child",
	}}, nil
}

func (*httpSearchLexicalIndexStub) Delete(context.Context, ports.DeleteSelector) error { return nil }

func (*httpSearchLexicalIndexStub) Ping(context.Context) error { return nil }
