package application

import (
	"context"
	"errors"
	"testing"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestUnderstandQueryNormalizesModelOutputAndRemovesSecurityFilters(t *testing.T) {
	understander := &queryUnderstanderStub{result: domain.QueryUnderstanding{
		PrimaryIntent:   domain.QueryTrackMixed,
		Confidence:      0.9,
		RetrievalIntent: domain.RetrievalIntentComparison,
		MetadataFilters: domain.Filter{"tenant_id": "untrusted", "status": "active"},
		SubQueries: []domain.QuerySubQuery{
			{Query: "first", TargetTrack: domain.QueryTrackKnowledge},
			{Query: "first", TargetTrack: domain.QueryTrackKnowledge},
			{Query: "second", TargetTrack: domain.QueryTrackMemory},
		},
		ExpandedTerms: []string{"term", "term", "other"},
	}}
	service := NewService(Dependencies{
		Options:           Options{QueryUnderstanding: QueryUnderstandingServiceOptions{Enabled: true, MaxSubQueries: 2}},
		QueryUnderstander: understander,
	})
	defer closeIngestionTestService(t, service)

	result, err := service.UnderstandQuery(context.Background(), QueryUnderstandingRequest{Query: "compare the systems"})
	if err != nil {
		t.Fatalf("understand query: %v", err)
	}
	understanding := result.Understanding
	if understanding.Source != "model" || len(understanding.SubQueries) != 2 || len(understanding.ExpandedTerms) != 2 {
		t.Fatalf("unexpected normalized understanding: %#v", understanding)
	}
	if _, exists := understanding.MetadataFilters["tenant_id"]; exists {
		t.Fatalf("untrusted security filter was retained: %#v", understanding.MetadataFilters)
	}
	if understanding.MetadataFilters["status"] != "active" {
		t.Fatalf("non-security model hint was lost: %#v", understanding.MetadataFilters)
	}
}

func TestUnderstandQueryFallsBackToRules(t *testing.T) {
	service := NewService(Dependencies{
		Options:           Options{QueryUnderstanding: QueryUnderstandingServiceOptions{Enabled: true, RuleFallback: true, MaxSubQueries: 3}},
		QueryUnderstander: &queryUnderstanderStub{err: errors.New("model unavailable")},
	})
	defer closeIngestionTestService(t, service)

	result, err := service.UnderstandQuery(context.Background(), QueryUnderstandingRequest{Query: "这个报错怎么解决；还有哪些步骤"})
	if err != nil {
		t.Fatalf("rule fallback: %v", err)
	}
	if result.Understanding.Source != "rules" || result.Understanding.RetrievalIntent != domain.RetrievalIntentHowTo || len(result.Understanding.SubQueries) != 2 {
		t.Fatalf("unexpected fallback understanding: %#v", result.Understanding)
	}
}

func TestSearchRetainsOriginalQueryAndMergesUnderstoodSubQueries(t *testing.T) {
	embedder := &queryCaptureEmbedder{}
	store := &ingestionVectorStoreStub{
		records:    []ports.VectorRecord{{ID: "parent", DocumentID: "doc", ParentID: "parent", Kind: ports.VectorRecordParent, Content: "parent"}},
		searchHits: []domain.SearchHit{{ID: "child", DocumentID: "doc", ChunkID: "child", ParentID: "parent", Score: 0.8, Content: "evidence"}},
	}
	service := NewService(Dependencies{
		Options: Options{
			DefaultCollection:  "documents",
			QueryUnderstanding: QueryUnderstandingServiceOptions{Enabled: true, MinConfidence: 0.6, MaxSubQueries: 2},
		},
		Embedder:    embedder,
		VectorStore: store,
		QueryUnderstander: &queryUnderstanderStub{result: domain.QueryUnderstanding{
			PrimaryIntent:   domain.QueryTrackKnowledge,
			Confidence:      0.9,
			RetrievalIntent: domain.RetrievalIntentComparison,
			MetadataFilters: domain.Filter{"tenant_id": "untrusted", "status": "draft"},
			SubQueries: []domain.QuerySubQuery{
				{Query: "sub one", TargetTrack: domain.QueryTrackKnowledge},
				{Query: "sub two", TargetTrack: domain.QueryTrackKnowledge},
			},
		}},
	})
	defer closeIngestionTestService(t, service)

	result, err := service.Search(context.Background(), SearchRequest{
		Query: "original", Understand: true, Filter: domain.Filter{"status": "active"},
	})
	if err != nil {
		t.Fatalf("search understood query: %v", err)
	}
	if result.Understanding == nil || result.Understanding.Source != "model" || len(result.Hits) != 1 {
		t.Fatalf("unexpected understood search result: %#v", result)
	}
	if len(embedder.inputs) != 3 || embedder.inputs[0] != "original" || embedder.inputs[1] != "sub one" || embedder.inputs[2] != "sub two" {
		t.Fatalf("original and subqueries were not all embedded: %#v", embedder.inputs)
	}
	store.mu.Lock()
	queries := append([]ports.VectorQuery(nil), store.queries...)
	store.mu.Unlock()
	if len(queries) != 3 {
		t.Fatalf("unexpected vector query count: %#v", queries)
	}
	for _, query := range queries {
		if len(query.Filter) != 1 || query.Filter["status"] != "active" {
			t.Fatalf("model metadata filters were applied automatically: %#v", query.Filter)
		}
	}
}

func TestPrepareSearchUnderstandingIgnoresLowConfidenceRewrite(t *testing.T) {
	service := NewService(Dependencies{
		Options: Options{QueryUnderstanding: QueryUnderstandingServiceOptions{Enabled: true, MinConfidence: 0.8, MaxSubQueries: 2}},
		QueryUnderstander: &queryUnderstanderStub{result: domain.QueryUnderstanding{
			PrimaryIntent: domain.QueryTrackKnowledge, Confidence: 0.4,
			RetrievalIntent: domain.RetrievalIntentComparison,
			SubQueries:      []domain.QuerySubQuery{{Query: "rewritten", TargetTrack: domain.QueryTrackKnowledge}},
		}},
	})
	defer closeIngestionTestService(t, service)
	request, understanding, queries, err := service.prepareSearchUnderstanding(context.Background(), SearchRequest{Query: "original", Understand: true})
	if err != nil {
		t.Fatalf("prepare low-confidence query: %v", err)
	}
	if understanding == nil || request.Intent != "" || len(queries) != 1 || queries[0] != "original" {
		t.Fatalf("low-confidence rewrite changed retrieval: request=%#v understanding=%#v queries=%#v", request, understanding, queries)
	}
}

type queryUnderstanderStub struct {
	result domain.QueryUnderstanding
	err    error
}

func (understander *queryUnderstanderStub) Understand(context.Context, string, ports.QueryUnderstandingOptions) (domain.QueryUnderstanding, error) {
	return understander.result, understander.err
}

type queryCaptureEmbedder struct {
	inputs []string
}

func (embedder *queryCaptureEmbedder) Embed(_ context.Context, inputs []string, _ ports.EmbedOptions) ([]domain.Embedding, error) {
	embedder.inputs = append(embedder.inputs, inputs...)
	result := make([]domain.Embedding, len(inputs))
	for index := range inputs {
		result[index] = domain.Embedding{Index: index, Vector: []float32{0.1, 0.2}}
	}
	return result, nil
}

func (*queryCaptureEmbedder) Model() string { return "query-model" }

func (*queryCaptureEmbedder) Dimensions() int { return 2 }
