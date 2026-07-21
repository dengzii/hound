package application

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestSearchReturnsParentsWithMatchedChildEvidence(t *testing.T) {
	store := &ingestionVectorStoreStub{
		records: []ports.VectorRecord{
			{ID: "parent-1", DocumentID: "doc-1", ChunkID: "parent-1", ParentID: "parent-1", Kind: ports.VectorRecordChild, Content: "matched one", ParentContent: "large parent one", ParentMetadata: map[string]any{"uri": "https://example.com/one"}},
			{ID: "parent-2", DocumentID: "doc-2", ChunkID: "parent-2", ParentID: "parent-2", Kind: ports.VectorRecordChild, Content: "matched three", ParentContent: "large parent two"},
		},
		searchHits: []domain.SearchHit{
			{ID: "child-1", DocumentID: "doc-1", ChunkID: "child-1", ParentID: "parent-1", Score: 0.95, Content: "matched one", Metadata: map[string]any{"start_char": 10, "end_char": 21}},
			{ID: "child-2", DocumentID: "doc-1", ChunkID: "child-2", ParentID: "parent-1", Score: 0.82, Content: "matched two", Metadata: map[string]any{"start_char": 30, "end_char": 41}},
			{ID: "child-3", DocumentID: "doc-2", ChunkID: "child-3", ParentID: "parent-2", Score: 0.77, Content: "matched three", Metadata: map[string]any{"start_char": 5, "end_char": 18}},
		},
	}
	service := NewService(Dependencies{
		Options:     Options{DefaultCollection: "documents"},
		Embedder:    ingestionEmbedderStub{},
		VectorStore: store,
	})
	defer closeIngestionTestService(t, service)

	result, err := service.Search(context.Background(), SearchRequest{
		Query:         "find this",
		TopK:          2,
		EvidenceLimit: 2,
		Filter:        domain.Filter{"category": "guide"},
	})
	if err != nil {
		t.Fatalf("search documents: %v", err)
	}
	if result.Mode != domain.SearchModeVector || len(result.Hits) != 2 {
		t.Fatalf("unexpected search result: %#v", result)
	}
	first := result.Hits[0]
	if first.ID != "parent-1" || first.ParentID != "parent-1" || first.Content != "large parent one" || first.Score != 0.95 || first.URI != "https://example.com/one" {
		t.Fatalf("unexpected first parent: %#v", first)
	}
	if len(first.Evidence) != 2 || first.Evidence[0].ChunkID != "child-1" || first.Evidence[0].Start != 10 || first.Evidence[0].End != 21 || first.Evidence[1].ChunkID != "child-2" {
		t.Fatalf("unexpected child evidence: %#v", first.Evidence)
	}
	if result.Hits[1].ID != "parent-2" || len(result.Hits[1].Evidence) != 1 {
		t.Fatalf("unexpected second parent: %#v", result.Hits[1])
	}

	store.mu.Lock()
	queries := append([]ports.VectorQuery(nil), store.queries...)
	store.mu.Unlock()
	if len(queries) != 1 || queries[0].RecordKind != ports.VectorRecordChild || queries[0].TopK != 16 || queries[0].Filter["category"] != "guide" {
		t.Fatalf("unexpected vector query: %#v", queries)
	}
}

func TestSearchValidatesParentChildOptions(t *testing.T) {
	service := NewService(Dependencies{})
	defer closeIngestionTestService(t, service)

	_, err := service.Search(context.Background(), SearchRequest{})
	if !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected empty query error, got %v", err)
	}
	_, err = service.Search(context.Background(), SearchRequest{Query: "query", EvidenceLimit: maxEvidenceLimit + 1})
	if !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected evidence limit error, got %v", err)
	}
	_, err = service.Search(context.Background(), SearchRequest{Query: "query", Intent: "unsupported"})
	if !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected retrieval intent error, got %v", err)
	}
}

func TestSearchResolvesIntentAndExplicitInstruction(t *testing.T) {
	embedder := &capturingSearchEmbedder{}
	service := NewService(Dependencies{
		Options:     Options{DefaultCollection: "documents"},
		Embedder:    embedder,
		VectorStore: &ingestionVectorStoreStub{},
	})
	defer closeIngestionTestService(t, service)

	_, err := service.Search(context.Background(), SearchRequest{
		Query:  "compare databases",
		Intent: domain.RetrievalIntentComparison,
	})
	if err != nil {
		t.Fatalf("search with intent: %v", err)
	}
	_, err = service.Search(context.Background(), SearchRequest{
		Query:       "define vector database",
		Intent:      domain.RetrievalIntentDefinition,
		Instruction: "Retrieve definitions from the product manual.",
	})
	if err != nil {
		t.Fatalf("search with explicit instruction: %v", err)
	}
	if len(embedder.options) != 2 {
		t.Fatalf("unexpected embedding calls: %#v", embedder.options)
	}
	if embedder.options[0].Purpose != domain.EmbeddingPurposeQuery || embedder.options[0].Instruction != "Given a comparison query, retrieve passages containing comparable facts about the subjects." {
		t.Fatalf("unexpected intent instruction: %#v", embedder.options[0])
	}
	if embedder.options[1].Instruction != "Retrieve definitions from the product manual." {
		t.Fatalf("explicit instruction did not take precedence: %#v", embedder.options[1])
	}
}

func TestSearchUsesSummaryRouteAndKeepsGlobalChildFallback(t *testing.T) {
	hnswEf := 384
	store := &ingestionVectorStoreStub{
		records: []ports.VectorRecord{
			{ID: "parent-routed", DocumentID: "doc-routed", ParentID: "parent-routed", Kind: ports.VectorRecordParent, Content: "routed parent"},
			{ID: "parent-global", DocumentID: "doc-global", ParentID: "parent-global", Kind: ports.VectorRecordParent, Content: "global parent"},
		},
		searchHitsByKind: map[ports.VectorRecordKind][]domain.SearchHit{
			ports.VectorRecordSummary: {
				{ID: "summary-routed", DocumentID: "doc-routed", RecordKind: string(ports.VectorRecordSummary), Score: 0.93},
			},
			ports.VectorRecordChild: {
				{ID: "child-global", DocumentID: "doc-global", ChunkID: "child-global", ParentID: "parent-global", Score: 0.86, Content: "global evidence"},
			},
		},
		routedSearchHits: []domain.SearchHit{
			{ID: "child-routed", DocumentID: "doc-routed", ChunkID: "child-routed", ParentID: "parent-routed", Score: 0.91, Content: "routed evidence"},
		},
	}
	service := NewService(Dependencies{
		Options: Options{
			DefaultCollection: "documents",
			Summary:           SummaryOptions{Enabled: true, RouteCandidates: 7},
		},
		Embedder:    ingestionEmbedderStub{},
		VectorStore: store,
	})
	defer closeIngestionTestService(t, service)

	result, err := service.Search(context.Background(), SearchRequest{Query: "vector databases", TopK: 2, HNSWEf: &hnswEf})
	if err != nil {
		t.Fatalf("summary routed search: %v", err)
	}
	if len(result.Hits) != 2 || result.Hits[0].DocumentID != "doc-routed" || result.Hits[1].DocumentID != "doc-global" {
		t.Fatalf("unexpected routed and fallback results: %#v", result.Hits)
	}
	if result.Hits[0].Content != "routed parent" || len(result.Hits[0].Evidence) != 1 || result.Hits[0].Evidence[0].Content != "routed evidence" {
		t.Fatalf("summary leaked into final evidence or parent was not loaded: %#v", result.Hits[0])
	}

	store.mu.Lock()
	queries := append([]ports.VectorQuery(nil), store.queries...)
	store.mu.Unlock()
	if len(queries) != 3 || queries[0].RecordKind != ports.VectorRecordSummary || queries[0].TopK != 7 {
		t.Fatalf("unexpected summary query: %#v", queries)
	}
	for _, query := range queries {
		if query.HNSWEf == nil || *query.HNSWEf != hnswEf {
			t.Fatalf("hnsw_ef override was not propagated to every vector query: %#v", queries)
		}
	}
	if queries[1].RecordKind != ports.VectorRecordChild || len(queries[1].DocumentIDs) != 0 {
		t.Fatalf("unexpected global child query: %#v", queries[1])
	}
	if queries[2].RecordKind != ports.VectorRecordChild || len(queries[2].DocumentIDs) != 1 || queries[2].DocumentIDs[0] != "doc-routed" {
		t.Fatalf("unexpected routed child query: %#v", queries[2])
	}
}

func TestSearchRejectsNonPositiveHNSWEf(t *testing.T) {
	hnswEf := 0
	service := NewService(Dependencies{Options: Options{DefaultCollection: "documents"}})
	defer closeIngestionTestService(t, service)

	_, err := service.Search(context.Background(), SearchRequest{Query: "invalid tuning", HNSWEf: &hnswEf})
	if !errors.Is(err, domain.ErrInvalidArgument) || !strings.Contains(err.Error(), "hnsw_ef") {
		t.Fatalf("unexpected hnsw_ef validation error: %v", err)
	}
}

func TestHybridSearchFusesVectorAndKeywordChildHits(t *testing.T) {
	store := &ingestionVectorStoreStub{
		records: []ports.VectorRecord{
			{ID: "parent-1", DocumentID: "doc-1", ParentID: "parent-1", Kind: ports.VectorRecordParent, Content: "parent one"},
			{ID: "parent-2", DocumentID: "doc-2", ParentID: "parent-2", Kind: ports.VectorRecordParent, Content: "parent two"},
			{ID: "parent-3", DocumentID: "doc-3", ParentID: "parent-3", Kind: ports.VectorRecordParent, Content: "parent three"},
		},
		searchHits: []domain.SearchHit{
			{ID: "child-1", DocumentID: "doc-1", ChunkID: "child-1", ParentID: "parent-1", Score: 0.8, Content: "dense match"},
			{ID: "child-2", DocumentID: "doc-2", ChunkID: "child-2", ParentID: "parent-2", Score: 0.4, Content: "both match"},
		},
	}
	lexical := &applicationLexicalIndexStub{
		hits: []domain.SearchHit{
			{ID: "child-2", DocumentID: "doc-2", ChunkID: "child-2", ParentID: "parent-2", Score: 9, Content: "both match"},
			{ID: "child-3", DocumentID: "doc-3", ChunkID: "child-3", ParentID: "parent-3", Score: 3, Content: "keyword match"},
		},
	}
	service := NewService(Dependencies{
		Options:      Options{DefaultCollection: "documents"},
		Embedder:     ingestionEmbedderStub{},
		VectorStore:  store,
		LexicalIndex: lexical,
	})
	defer closeIngestionTestService(t, service)

	result, err := service.HybridSearch(context.Background(), HybridSearchRequest{
		SearchRequest: SearchRequest{
			Query:         "hybrid query",
			TopK:          3,
			EvidenceLimit: 1,
			Filter:        domain.Filter{"status": "active"},
		},
		VectorWeight:  0.5,
		KeywordWeight: 0.5,
	})
	if err != nil {
		t.Fatalf("hybrid search: %v", err)
	}
	if result.Mode != domain.SearchModeHybrid || len(result.Hits) != 3 {
		t.Fatalf("unexpected hybrid result: %#v", result)
	}
	if result.Hits[0].ID != "parent-2" || result.Hits[0].Score != 0.75 {
		t.Fatalf("expected fused hit first, got %#v", result.Hits[0])
	}
	if result.Hits[1].ID != "parent-1" || result.Hits[1].Score != 0.5 {
		t.Fatalf("expected vector-only hit second, got %#v", result.Hits[1])
	}
	if result.Hits[2].ID != "parent-3" {
		t.Fatalf("expected keyword-only hit third, got %#v", result.Hits[2])
	}

	store.mu.Lock()
	vectorQueries := append([]ports.VectorQuery(nil), store.queries...)
	store.mu.Unlock()
	if len(vectorQueries) != 1 || vectorQueries[0].TopK != 24 || vectorQueries[0].RecordKind != ports.VectorRecordChild {
		t.Fatalf("unexpected vector query: %#v", vectorQueries)
	}
	if lexical.query.Collection != "documents" || lexical.query.Query != "hybrid query" || lexical.query.TopK != 24 || lexical.query.Filter["status"] != "active" {
		t.Fatalf("unexpected lexical query: %#v", lexical.query)
	}
}

func TestHybridSearchRequiresLexicalIndexWhenKeywordWeighted(t *testing.T) {
	service := NewService(Dependencies{
		Options:     Options{DefaultCollection: "documents"},
		Embedder:    ingestionEmbedderStub{},
		VectorStore: &ingestionVectorStoreStub{},
	})
	defer closeIngestionTestService(t, service)

	_, err := service.HybridSearch(context.Background(), HybridSearchRequest{
		SearchRequest: SearchRequest{Query: "keyword needed"},
		VectorWeight:  1,
		KeywordWeight: 1,
	})
	if !errors.Is(err, domain.ErrUnavailable) {
		t.Fatalf("expected lexical unavailable error, got %v", err)
	}
}

func TestHybridSearchReranksExpandedParentCandidates(t *testing.T) {
	store := &ingestionVectorStoreStub{
		records: []ports.VectorRecord{
			{ID: "parent-1", DocumentID: "doc-1", ParentID: "parent-1", Kind: ports.VectorRecordParent, Content: "first parent"},
			{ID: "parent-2", DocumentID: "doc-2", ParentID: "parent-2", Kind: ports.VectorRecordParent, Content: "second parent"},
			{ID: "parent-3", DocumentID: "doc-3", ParentID: "parent-3", Kind: ports.VectorRecordParent, Content: "third parent"},
		},
		searchHits: []domain.SearchHit{
			{ID: "child-1", DocumentID: "doc-1", ChunkID: "child-1", ParentID: "parent-1", Score: 0.9, Content: "first evidence"},
			{ID: "child-2", DocumentID: "doc-2", ChunkID: "child-2", ParentID: "parent-2", Score: 0.8, Content: "second evidence"},
			{ID: "child-3", DocumentID: "doc-3", ChunkID: "child-3", ParentID: "parent-3", Score: 0.7, Content: "third evidence"},
		},
	}
	reranker := &applicationRerankerStub{ranked: []domain.RankedDocument{{Index: 1, Score: 0.97}}}
	service := NewService(Dependencies{
		Options:     Options{DefaultCollection: "documents"},
		Embedder:    ingestionEmbedderStub{},
		VectorStore: store,
		Reranker:    reranker,
	})
	defer closeIngestionTestService(t, service)

	result, err := service.HybridSearch(context.Background(), HybridSearchRequest{
		SearchRequest: SearchRequest{Query: "rerank candidates", TopK: 1},
		VectorWeight:  1,
		Rerank:        true,
	})
	if err != nil {
		t.Fatalf("hybrid search with rerank: %v", err)
	}
	if len(result.Hits) != 1 || result.Hits[0].ID != "parent-2" || result.Hits[0].Score != 0.97 {
		t.Fatalf("unexpected reranked result: %#v", result)
	}
	if len(reranker.documents) != 3 || reranker.options.TopK != 1 {
		t.Fatalf("rerank did not receive expanded candidates: documents=%#v options=%#v", reranker.documents, reranker.options)
	}
}

type applicationLexicalIndexStub struct {
	query   ports.LexicalQuery
	hits    []domain.SearchHit
	deletes []ports.DeleteSelector
}

type capturingSearchEmbedder struct {
	options []ports.EmbedOptions
}

func (embedder *capturingSearchEmbedder) Embed(_ context.Context, inputs []string, options ports.EmbedOptions) ([]domain.Embedding, error) {
	embedder.options = append(embedder.options, options)
	result := make([]domain.Embedding, len(inputs))
	for index := range inputs {
		result[index] = domain.Embedding{Index: index, Vector: []float32{0.1, 0.2}}
	}
	return result, nil
}

func (*capturingSearchEmbedder) Model() string { return "search-embedder" }

func (*capturingSearchEmbedder) Dimensions() int { return 2 }

func (*applicationLexicalIndexStub) Close() error { return nil }

func (*applicationLexicalIndexStub) Upsert(context.Context, string, []ports.LexicalRecord) error {
	return nil
}

func (*applicationLexicalIndexStub) Replace(context.Context, string, []string, []ports.LexicalRecord) error {
	return nil
}

func (index *applicationLexicalIndexStub) Search(_ context.Context, query ports.LexicalQuery) ([]domain.SearchHit, error) {
	index.query = query
	return append([]domain.SearchHit(nil), index.hits...), nil
}

func (index *applicationLexicalIndexStub) Delete(_ context.Context, selector ports.DeleteSelector) error {
	index.deletes = append(index.deletes, selector)
	return nil
}

func (*applicationLexicalIndexStub) Ping(context.Context) error { return nil }

type applicationRerankerStub struct {
	documents []domain.RerankDocument
	options   ports.RerankOptions
	ranked    []domain.RankedDocument
}

func (reranker *applicationRerankerStub) Rerank(
	_ context.Context,
	_ string,
	documents []domain.RerankDocument,
	options ports.RerankOptions,
) ([]domain.RankedDocument, error) {
	reranker.documents = append([]domain.RerankDocument(nil), documents...)
	reranker.options = options
	return append([]domain.RankedDocument(nil), reranker.ranked...), nil
}

func (*applicationRerankerStub) Model() string { return "rerank-model" }
