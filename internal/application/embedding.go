package application

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func (service *Service) Embed(ctx context.Context, request EmbeddingRequest) (result EmbeddingResult, resultErr error) {
	startedAt := time.Now()
	cacheHits := 0
	cacheMisses := 0
	defer func() {
		outcome := "success"
		if resultErr != nil {
			outcome = "error"
		}
		service.metrics.RecordEmbedding(outcome, time.Since(startedAt), cacheHits, cacheMisses)
	}()
	if len(request.Inputs) == 0 {
		return EmbeddingResult{}, fmt.Errorf("%w: inputs must contain at least one item", domain.ErrInvalidArgument)
	}
	for index, input := range request.Inputs {
		if strings.TrimSpace(input) == "" {
			return EmbeddingResult{}, fmt.Errorf("%w: inputs[%d] must not be empty", domain.ErrInvalidArgument, index)
		}
	}
	if request.Purpose != "" && request.Purpose != domain.EmbeddingPurposeDocument && request.Purpose != domain.EmbeddingPurposeQuery {
		return EmbeddingResult{}, fmt.Errorf("%w: purpose must be document or query", domain.ErrInvalidArgument)
	}
	if service.embedder == nil {
		return EmbeddingResult{}, fmt.Errorf("%w: embedding", domain.ErrUnavailable)
	}

	model := strings.TrimSpace(request.Model)
	if model == "" {
		model = strings.TrimSpace(service.embedder.Model())
	}
	if model == "" {
		return EmbeddingResult{}, fmt.Errorf("%w: embedding provider returned an empty model", domain.ErrUpstream)
	}
	instruction := strings.TrimSpace(request.Instruction)
	dimensionsHint := service.embedder.Dimensions()
	embeddings := make([]domain.Embedding, len(request.Inputs))
	type pendingInput struct {
		key       [32]byte
		input     string
		positions []int
	}
	pendingByKey := make(map[[32]byte]int, len(request.Inputs))
	pending := make([]pendingInput, 0, len(request.Inputs))
	now := time.Now()
	for index, input := range request.Inputs {
		key := embeddingCacheKey(model, dimensionsHint, request.Purpose, instruction, input)
		if vector, ok := service.embeddingCache.Get(key, now); ok {
			embeddings[index] = domain.Embedding{Index: index, Vector: vector}
			cacheHits++
			continue
		}
		cacheMisses++
		if pendingIndex, exists := pendingByKey[key]; exists {
			pending[pendingIndex].positions = append(pending[pendingIndex].positions, index)
			continue
		}
		pendingByKey[key] = len(pending)
		pending = append(pending, pendingInput{key: key, input: input, positions: []int{index}})
	}
	if len(pending) > 0 {
		inputs := make([]string, len(pending))
		for index := range pending {
			inputs[index] = pending[index].input
		}
		created, err := service.embedder.Embed(ctx, inputs, ports.EmbedOptions{Purpose: request.Purpose, Model: strings.TrimSpace(request.Model), Instruction: instruction})
		if err != nil {
			return EmbeddingResult{}, fmt.Errorf("create embeddings: %w", err)
		}
		orderedCreated, _, err := validateEmbeddings(created, len(inputs))
		if err != nil {
			return EmbeddingResult{}, err
		}
		for index, item := range pending {
			vector := orderedCreated[index].Vector
			service.embeddingCache.Put(item.key, vector, now)
			for _, position := range item.positions {
				embeddings[position] = domain.Embedding{Index: position, Vector: append([]float32(nil), vector...)}
			}
		}
	}

	ordered, dimensions, err := validateEmbeddings(embeddings, len(request.Inputs))
	if err != nil {
		return EmbeddingResult{}, err
	}
	if strings.TrimSpace(request.Model) == "" && service.embedder.Dimensions() > 0 && dimensions != service.embedder.Dimensions() {
		return EmbeddingResult{}, fmt.Errorf(
			"%w: embedding provider returned %d dimensions, configured for %d",
			domain.ErrUpstream,
			dimensions,
			service.embedder.Dimensions(),
		)
	}

	return EmbeddingResult{
		Model:      model,
		Dimensions: dimensions,
		Embeddings: ordered,
	}, nil
}

func (service *Service) Rerank(ctx context.Context, request RerankRequest) (RerankResult, error) {
	query := strings.TrimSpace(request.Query)
	if query == "" {
		return RerankResult{}, fmt.Errorf("%w: query must not be empty", domain.ErrInvalidArgument)
	}
	if len(request.Documents) == 0 {
		return RerankResult{}, fmt.Errorf("%w: documents must contain at least one item", domain.ErrInvalidArgument)
	}
	for index, document := range request.Documents {
		if strings.TrimSpace(document.ID) == "" {
			return RerankResult{}, fmt.Errorf("%w: documents[%d].id must not be empty", domain.ErrInvalidArgument, index)
		}
		if strings.TrimSpace(document.Content) == "" {
			return RerankResult{}, fmt.Errorf("%w: documents[%d].content must not be empty", domain.ErrInvalidArgument, index)
		}
	}
	if request.TopK < 0 {
		return RerankResult{}, fmt.Errorf("%w: top_k must be greater than zero when provided", domain.ErrInvalidArgument)
	}
	if service.reranker == nil {
		return RerankResult{}, fmt.Errorf("%w: rerank", domain.ErrUnavailable)
	}

	topK := request.TopK
	if topK == 0 {
		topK = service.options.DefaultRerankTopK
	}
	if topK <= 0 || topK > len(request.Documents) {
		topK = len(request.Documents)
	}
	model := strings.TrimSpace(request.Model)
	results, err := service.reranker.Rerank(ctx, query, request.Documents, ports.RerankOptions{
		Model: model,
		TopK:  topK,
	})
	if err != nil {
		return RerankResult{}, fmt.Errorf("rerank documents: %w", err)
	}
	if model == "" {
		model = strings.TrimSpace(service.reranker.Model())
	}
	if model == "" {
		return RerankResult{}, fmt.Errorf("%w: rerank provider returned an empty model", domain.ErrUpstream)
	}

	validated, err := validateRankedDocuments(results, request.Documents, topK)
	if err != nil {
		return RerankResult{}, err
	}
	return RerankResult{Model: model, Results: validated}, nil
}

func validateEmbeddings(embeddings []domain.Embedding, inputCount int) ([]domain.Embedding, int, error) {
	if len(embeddings) != inputCount {
		return nil, 0, fmt.Errorf(
			"%w: embedding provider returned %d vectors for %d inputs",
			domain.ErrUpstream,
			len(embeddings),
			inputCount,
		)
	}
	ordered := append([]domain.Embedding(nil), embeddings...)
	sort.Slice(ordered, func(left, right int) bool {
		return ordered[left].Index < ordered[right].Index
	})
	dimensions := 0
	for index := range ordered {
		if ordered[index].Index != index {
			return nil, 0, fmt.Errorf("%w: embedding provider returned invalid index %d", domain.ErrUpstream, ordered[index].Index)
		}
		if len(ordered[index].Vector) == 0 {
			return nil, 0, fmt.Errorf("%w: embedding provider returned an empty vector at index %d", domain.ErrUpstream, index)
		}
		if dimensions == 0 {
			dimensions = len(ordered[index].Vector)
		} else if len(ordered[index].Vector) != dimensions {
			return nil, 0, fmt.Errorf("%w: embedding provider returned inconsistent dimensions", domain.ErrUpstream)
		}
		for _, value := range ordered[index].Vector {
			if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
				return nil, 0, fmt.Errorf("%w: embedding provider returned a non-finite value", domain.ErrUpstream)
			}
		}
	}
	return ordered, dimensions, nil
}

func validateRankedDocuments(results []domain.RankedDocument, documents []domain.RerankDocument, topK int) ([]domain.RankedDocument, error) {
	if len(results) == 0 {
		return nil, fmt.Errorf("%w: rerank provider returned no results", domain.ErrUpstream)
	}
	if len(results) > topK {
		results = results[:topK]
	}
	validated := make([]domain.RankedDocument, len(results))
	seen := make(map[int]struct{}, len(results))
	for rank, result := range results {
		if result.Index < 0 || result.Index >= len(documents) {
			return nil, fmt.Errorf("%w: rerank provider returned invalid index %d", domain.ErrUpstream, result.Index)
		}
		if _, exists := seen[result.Index]; exists {
			return nil, fmt.Errorf("%w: rerank provider returned duplicate index %d", domain.ErrUpstream, result.Index)
		}
		if math.IsNaN(result.Score) || math.IsInf(result.Score, 0) {
			return nil, fmt.Errorf("%w: rerank provider returned a non-finite score", domain.ErrUpstream)
		}
		seen[result.Index] = struct{}{}
		validated[rank] = domain.RankedDocument{
			Index:    result.Index,
			Score:    result.Score,
			Document: documents[result.Index],
		}
	}
	return validated, nil
}
