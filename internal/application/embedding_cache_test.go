package application

import (
	"context"
	"testing"
	"time"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestEmbedCachesAndDeduplicatesInputs(t *testing.T) {
	embedder := &countingEmbedder{}
	service := NewService(Dependencies{
		Options:  Options{EmbeddingCache: EmbeddingCacheOptions{Enabled: true, MaxEntries: 10, TTL: time.Hour}},
		Embedder: embedder,
	})
	defer closeIngestionTestService(t, service)

	request := EmbeddingRequest{
		Inputs:      []string{"alpha", "alpha", "beta"},
		Purpose:     domain.EmbeddingPurposeQuery,
		Instruction: "retrieve",
	}
	first, err := service.Embed(context.Background(), request)
	if err != nil {
		t.Fatalf("embed first request: %v", err)
	}
	if embedder.calls != 1 || len(embedder.inputs) != 1 || len(embedder.inputs[0]) != 2 {
		t.Fatalf("same-request inputs were not deduplicated: calls=%d inputs=%#v", embedder.calls, embedder.inputs)
	}
	if first.Embeddings[0].Vector[0] != first.Embeddings[1].Vector[0] {
		t.Fatalf("duplicate inputs returned different vectors: %#v", first.Embeddings)
	}

	first.Embeddings[0].Vector[0] = 99
	second, err := service.Embed(context.Background(), request)
	if err != nil {
		t.Fatalf("embed cached request: %v", err)
	}
	if embedder.calls != 1 {
		t.Fatalf("cached request called provider again: %d", embedder.calls)
	}
	if second.Embeddings[0].Vector[0] == 99 {
		t.Fatal("caller mutation changed cached vector")
	}
}

func TestEmbeddingCacheExpiresAndEvictsLeastRecentlyUsed(t *testing.T) {
	cache := newEmbeddingCache(EmbeddingCacheOptions{Enabled: true, MaxEntries: 2, TTL: time.Hour})
	now := time.Date(2026, time.July, 17, 0, 0, 0, 0, time.UTC)
	first := embeddingCacheKey("model", 2, domain.EmbeddingPurposeQuery, "", "first")
	second := embeddingCacheKey("model", 2, domain.EmbeddingPurposeQuery, "", "second")
	third := embeddingCacheKey("model", 2, domain.EmbeddingPurposeQuery, "", "third")
	cache.Put(first, []float32{1, 2}, now)
	cache.Put(second, []float32{2, 3}, now)
	if _, ok := cache.Get(first, now); !ok {
		t.Fatal("expected first cache entry")
	}
	cache.Put(third, []float32{3, 4}, now)
	if _, ok := cache.Get(second, now); ok {
		t.Fatal("least recently used entry was not evicted")
	}
	if _, ok := cache.Get(first, now.Add(time.Hour)); ok {
		t.Fatal("expired entry was returned")
	}
}

type countingEmbedder struct {
	calls  int
	inputs [][]string
}

func (embedder *countingEmbedder) Embed(_ context.Context, inputs []string, _ ports.EmbedOptions) ([]domain.Embedding, error) {
	embedder.calls++
	embedder.inputs = append(embedder.inputs, append([]string(nil), inputs...))
	result := make([]domain.Embedding, len(inputs))
	for index, input := range inputs {
		result[index] = domain.Embedding{Index: index, Vector: []float32{float32(len(input)), float32(index + 1)}}
	}
	return result, nil
}

func (*countingEmbedder) Model() string { return "cache-model" }

func (*countingEmbedder) Dimensions() int { return 2 }
