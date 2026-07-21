package application

import (
	"context"
	"fmt"
	"maps"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

const (
	defaultSearchTopK        = 10
	maxSearchTopK            = 100
	defaultEvidenceLimit     = 3
	maxEvidenceLimit         = 20
	defaultVectorWeight      = 0.7
	defaultKeywordWeight     = 0.3
	childCandidateMultiplier = 8
	maxSearchChildCandidates = 1000
	hybridRerankMultiplier   = 4
	retrievalStageSummary    = "summary_vector"
	retrievalStageGlobal     = "global_child_vector"
	retrievalStageRouted     = "routed_child_vector"
	retrievalStageParentLoad = "parent_load"
)

type parentSearchGroup struct {
	ID       string
	Score    float64
	Evidence []domain.SearchEvidence
	seen     map[string]struct{}
}

func (service *Service) Search(ctx context.Context, request SearchRequest) (result SearchResult, resultErr error) {
	startedAt := time.Now()
	defer func() {
		outcome := "success"
		if resultErr != nil {
			outcome = "error"
		}
		service.metrics.RecordRetrieval("vector", outcome, time.Since(startedAt))
	}()
	request, understanding, queries, err := service.prepareSearchUnderstanding(ctx, request)
	if err != nil {
		return SearchResult{}, err
	}
	options, err := service.normalizeSearchRequest(request)
	if err != nil {
		return SearchResult{}, err
	}
	if service.embedder == nil {
		return SearchResult{}, fmt.Errorf("%w: embedding", domain.ErrUnavailable)
	}
	if service.vectorStore == nil {
		return SearchResult{}, fmt.Errorf("%w: vector storage", domain.ErrUnavailable)
	}

	var childHits []domain.SearchHit
	queryTopK := dividedCandidateLimit(options.topK, len(queries))
	for _, query := range queries {
		queryRequest := request
		queryRequest.Query = query
		queryOptions := options
		queryOptions.query = query
		hits, searchErr := service.searchVectorChildren(ctx, queryRequest, queryOptions, queryTopK)
		if searchErr != nil {
			return SearchResult{}, searchErr
		}
		childHits = mergeChildHits(childHits, hits)
	}
	applySoftWeighting(childHits, service.options.SoftWeighting, time.Now().UTC())
	result, err = service.searchParents(ctx, options.collection, childHits, options.topK, options.evidenceLimit, options.deferredPayload, domain.SearchModeVector)
	if err != nil {
		return SearchResult{}, err
	}
	result.Understanding = understanding
	return result, nil
}

func (service *Service) searchVectorChildren(
	ctx context.Context,
	request SearchRequest,
	options normalizedSearchOptions,
	candidateTopK int,
) ([]domain.SearchHit, error) {
	embeddingResult, err := service.Embed(ctx, EmbeddingRequest{
		Inputs:      []string{options.query},
		Purpose:     domain.EmbeddingPurposeQuery,
		Instruction: options.instruction,
	})
	if err != nil {
		return nil, fmt.Errorf("embed search query: %w", err)
	}
	childLimit := searchChildCandidateLimit(candidateTopK, options.childCandidateMultiplier, options.maxChildCandidates)
	queryVector := embeddingResult.Embeddings[0].Vector
	childPayloadMode := ports.VectorPayloadFull
	if options.deferredPayload {
		childPayloadMode = ports.VectorPayloadCandidate
	}
	childQuery := ports.VectorQuery{
		Collection:  options.collection,
		Vector:      queryVector,
		TopK:        childLimit,
		HNSWEf:      request.HNSWEf,
		MinScore:    request.MinScore,
		Filter:      request.Filter,
		RecordKind:  ports.VectorRecordChild,
		PayloadMode: childPayloadMode,
	}
	if !service.options.Summary.Enabled || options.routedSearchMode == RoutedSearchDisabled {
		childHits, err := service.searchVectorStore(ctx, retrievalStageGlobal, childQuery)
		if err != nil {
			return nil, fmt.Errorf("search child vectors: %w", err)
		}
		return childHits, nil
	}

	summaryPayloadMode := ports.VectorPayloadFull
	if options.deferredPayload {
		summaryPayloadMode = ports.VectorPayloadIdentity
	}
	summaryQuery := ports.VectorQuery{
		Collection:  options.collection,
		Vector:      queryVector,
		TopK:        options.summaryRouteCandidates,
		HNSWEf:      request.HNSWEf,
		Filter:      request.Filter,
		RecordKind:  ports.VectorRecordSummary,
		PayloadMode: summaryPayloadMode,
	}
	summaryHits, childHits, err := service.searchSummaryAndGlobalChildren(ctx, summaryQuery, childQuery)
	if err != nil {
		return nil, err
	}
	routeDocumentIDs := uniqueHitDocumentIDs(summaryHits)
	if options.routedSearchMode == RoutedSearchAdaptive && uniqueHitParentCount(childHits) >= candidateTopK {
		return childHits, nil
	}
	if len(routeDocumentIDs) > 0 {
		routedHits, err := service.searchVectorStore(ctx, retrievalStageRouted, ports.VectorQuery{
			Collection:  options.collection,
			Vector:      queryVector,
			TopK:        childLimit,
			HNSWEf:      request.HNSWEf,
			MinScore:    request.MinScore,
			Filter:      request.Filter,
			RecordKind:  ports.VectorRecordChild,
			DocumentIDs: routeDocumentIDs,
			PayloadMode: childPayloadMode,
		})
		if err != nil {
			return nil, fmt.Errorf("search routed child vectors: %w", err)
		}
		childHits = mergeChildHits(childHits, routedHits)
	}
	return childHits, nil
}

type vectorSearchResult struct {
	stage string
	hits  []domain.SearchHit
	err   error
}

func (service *Service) searchSummaryAndGlobalChildren(
	ctx context.Context,
	summaryQuery ports.VectorQuery,
	childQuery ports.VectorQuery,
) ([]domain.SearchHit, []domain.SearchHit, error) {
	searchContext, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make(chan vectorSearchResult, 2)
	for _, search := range []struct {
		stage string
		query ports.VectorQuery
	}{
		{stage: retrievalStageSummary, query: summaryQuery},
		{stage: retrievalStageGlobal, query: childQuery},
	} {
		search := search
		go func() {
			hits, err := service.searchVectorStore(searchContext, search.stage, search.query)
			results <- vectorSearchResult{stage: search.stage, hits: hits, err: err}
		}()
	}

	var summaryHits, childHits []domain.SearchHit
	var firstErr error
	for range 2 {
		result := <-results
		if result.err != nil {
			if firstErr == nil {
				if result.stage == retrievalStageSummary {
					firstErr = fmt.Errorf("search summary vectors: %w", result.err)
				} else {
					firstErr = fmt.Errorf("search child vectors: %w", result.err)
				}
				cancel()
			}
			continue
		}
		switch result.stage {
		case retrievalStageSummary:
			summaryHits = result.hits
		case retrievalStageGlobal:
			childHits = result.hits
		}
	}
	return summaryHits, childHits, firstErr
}

func (service *Service) searchVectorStore(
	ctx context.Context,
	stage string,
	query ports.VectorQuery,
) (hits []domain.SearchHit, resultErr error) {
	startedAt := time.Now()
	defer func() {
		outcome := "success"
		if resultErr != nil {
			outcome = "error"
		}
		service.metrics.RecordRetrievalStage(stage, outcome, time.Since(startedAt))
	}()
	return service.vectorStore.Search(ctx, query)
}

type normalizedSearchOptions struct {
	query                    string
	instruction              string
	collection               string
	topK                     int
	evidenceLimit            int
	deferredPayload          bool
	childCandidateMultiplier int
	maxChildCandidates       int
	summaryRouteCandidates   int
	routedSearchMode         RoutedSearchMode
}

func (service *Service) normalizeSearchRequest(request SearchRequest) (normalizedSearchOptions, error) {
	query := strings.TrimSpace(request.Query)
	if query == "" {
		return normalizedSearchOptions{}, fmt.Errorf("%w: query must not be empty", domain.ErrInvalidArgument)
	}
	if math.IsNaN(request.MinScore) || math.IsInf(request.MinScore, 0) {
		return normalizedSearchOptions{}, fmt.Errorf("%w: min_score must be finite", domain.ErrInvalidArgument)
	}
	if request.HNSWEf != nil && *request.HNSWEf <= 0 {
		return normalizedSearchOptions{}, fmt.Errorf("%w: hnsw_ef must be greater than zero", domain.ErrInvalidArgument)
	}
	if request.ChildCandidateMultiplier < 0 {
		return normalizedSearchOptions{}, fmt.Errorf("%w: child_candidate_multiplier must be greater than zero", domain.ErrInvalidArgument)
	}
	if request.SummaryRouteCandidates < 0 {
		return normalizedSearchOptions{}, fmt.Errorf("%w: summary_route_candidates must be greater than zero", domain.ErrInvalidArgument)
	}
	routedSearchMode := service.options.Retrieval.RoutedSearchMode
	if request.RoutedSearchMode != "" {
		routedSearchMode = RoutedSearchMode(strings.ToLower(strings.TrimSpace(string(request.RoutedSearchMode))))
	}
	if !validRoutedSearchMode(routedSearchMode) {
		return normalizedSearchOptions{}, fmt.Errorf("%w: routed_search_mode must be one of always, adaptive, or disabled", domain.ErrInvalidArgument)
	}
	instruction, err := resolveQueryInstruction(request.Intent, request.Instruction)
	if err != nil {
		return normalizedSearchOptions{}, err
	}
	topK := request.TopK
	if topK == 0 {
		topK = defaultSearchTopK
	}
	if topK < 1 || topK > maxSearchTopK {
		return normalizedSearchOptions{}, fmt.Errorf("%w: top_k must be between 1 and %d", domain.ErrInvalidArgument, maxSearchTopK)
	}
	evidenceLimit := request.EvidenceLimit
	if evidenceLimit == 0 {
		evidenceLimit = defaultEvidenceLimit
	}
	if evidenceLimit < 1 || evidenceLimit > maxEvidenceLimit {
		return normalizedSearchOptions{}, fmt.Errorf("%w: evidence_limit must be between 1 and %d", domain.ErrInvalidArgument, maxEvidenceLimit)
	}
	collection := strings.TrimSpace(request.Collection)
	if collection == "" {
		collection = strings.TrimSpace(service.options.DefaultCollection)
	}
	if collection == "" {
		return normalizedSearchOptions{}, fmt.Errorf("%w: collection is required", domain.ErrInvalidArgument)
	}
	deferredPayload := service.options.Retrieval.DeferredPayload
	if request.DeferredPayload != nil {
		deferredPayload = *request.DeferredPayload
	}
	candidateMultiplier := service.options.Retrieval.ChildCandidateMultiplier
	if request.ChildCandidateMultiplier > 0 {
		candidateMultiplier = request.ChildCandidateMultiplier
	}
	summaryRouteCandidates := service.options.Summary.RouteCandidates
	if request.SummaryRouteCandidates > 0 {
		summaryRouteCandidates = request.SummaryRouteCandidates
	}
	return normalizedSearchOptions{
		query:                    query,
		instruction:              instruction,
		collection:               collection,
		topK:                     topK,
		evidenceLimit:            evidenceLimit,
		deferredPayload:          deferredPayload,
		childCandidateMultiplier: candidateMultiplier,
		maxChildCandidates:       service.options.Retrieval.MaxChildCandidates,
		summaryRouteCandidates:   summaryRouteCandidates,
		routedSearchMode:         routedSearchMode,
	}, nil
}

func searchChildCandidateLimit(topK, multiplier, maximum int) int {
	if multiplier > maximum/topK {
		return maximum
	}
	return topK * multiplier
}

func dividedCandidateLimit(total, queryCount int) int {
	if queryCount <= 1 {
		return total
	}
	return max(1, (total+queryCount-1)/queryCount)
}

func (service *Service) searchParents(
	ctx context.Context,
	collection string,
	childHits []domain.SearchHit,
	topK int,
	evidenceLimit int,
	deferredPayload bool,
	mode domain.SearchMode,
) (SearchResult, error) {
	groups, parentIDs := groupChildHits(childHits, topK, evidenceLimit)
	if len(parentIDs) == 0 {
		return SearchResult{Mode: mode, Hits: []domain.SearchHit{}}, nil
	}
	recordIDs, err := retrievalRecordIDs(groups, parentIDs, deferredPayload)
	if err != nil {
		return SearchResult{}, err
	}
	records, err := service.loadParentRecords(ctx, collection, recordIDs)
	if err != nil {
		return SearchResult{}, fmt.Errorf("load retrieval records: %w", err)
	}
	recordsByID := make(map[string]domain.SearchHit, len(records))
	for _, record := range records {
		recordsByID[record.ID] = record
	}
	if deferredPayload {
		if err := hydrateSearchEvidence(groups, recordsByID); err != nil {
			return SearchResult{}, err
		}
	}

	hits := make([]domain.SearchHit, 0, len(parentIDs))
	for _, parentID := range parentIDs {
		parent, exists := recordsByID[parentID]
		if !exists {
			return SearchResult{}, fmt.Errorf("parent record %q is missing", parentID)
		}
		switch parent.RecordKind {
		case string(ports.VectorRecordParent):
		case string(ports.VectorRecordChild):
			if strings.TrimSpace(parent.ParentContent) == "" {
				return SearchResult{}, fmt.Errorf("parent carrier %q has no parent content", parent.ID)
			}
			parent.Content = parent.ParentContent
			parent.Metadata = maps.Clone(parent.ParentMetadata)
			parent.URI = ""
			if parent.Metadata != nil {
				parent.URI, _ = parent.Metadata["uri"].(string)
			}
		default:
			return SearchResult{}, fmt.Errorf("parent record %q has kind %q", parent.ID, parent.RecordKind)
		}
		group := groups[parentID]
		hits = append(hits, domain.SearchHit{
			ID:         parent.ID,
			DocumentID: parent.DocumentID,
			ParentID:   parent.ID,
			Score:      group.Score,
			Content:    parent.Content,
			URI:        parent.URI,
			Metadata:   maps.Clone(parent.Metadata),
			Evidence:   group.Evidence,
		})
	}
	return SearchResult{Mode: mode, Hits: hits}, nil
}

func retrievalRecordIDs(
	groups map[string]*parentSearchGroup,
	parentIDs []string,
	deferredPayload bool,
) ([]string, error) {
	result := append([]string(nil), parentIDs...)
	if !deferredPayload {
		return result, nil
	}
	seen := make(map[string]struct{}, len(parentIDs))
	for _, parentID := range parentIDs {
		seen[parentID] = struct{}{}
	}
	for _, parentID := range parentIDs {
		for _, evidence := range groups[parentID].Evidence {
			evidenceID := strings.TrimSpace(evidence.ID)
			if evidenceID == "" {
				return nil, fmt.Errorf("evidence for parent %q has no record ID", parentID)
			}
			if _, exists := seen[evidenceID]; exists {
				continue
			}
			seen[evidenceID] = struct{}{}
			result = append(result, evidenceID)
		}
	}
	return result, nil
}

func hydrateSearchEvidence(
	groups map[string]*parentSearchGroup,
	recordsByID map[string]domain.SearchHit,
) error {
	for parentID, group := range groups {
		for index := range group.Evidence {
			evidence := &group.Evidence[index]
			record, exists := recordsByID[evidence.ID]
			if !exists {
				return fmt.Errorf("evidence record %q for parent %q is missing", evidence.ID, parentID)
			}
			if record.RecordKind != string(ports.VectorRecordChild) {
				return fmt.Errorf("evidence record %q has kind %q", evidence.ID, record.RecordKind)
			}
			if record.ChunkID != "" {
				evidence.ChunkID = record.ChunkID
			}
			evidence.Content = record.Content
			evidence.Start = metadataInteger(record.Metadata, "start_char")
			evidence.End = metadataInteger(record.Metadata, "end_char")
			evidence.Metadata = maps.Clone(record.Metadata)
		}
	}
	return nil
}

func (service *Service) loadParentRecords(
	ctx context.Context,
	collection string,
	recordIDs []string,
) (records []domain.SearchHit, resultErr error) {
	startedAt := time.Now()
	defer func() {
		outcome := "success"
		if resultErr != nil {
			outcome = "error"
		}
		service.metrics.RecordRetrievalStage(retrievalStageParentLoad, outcome, time.Since(startedAt))
	}()
	return service.vectorStore.Get(ctx, collection, recordIDs)
}
func uniqueHitDocumentIDs(hits []domain.SearchHit) []string {
	result := make([]string, 0, len(hits))
	seen := make(map[string]struct{}, len(hits))
	for _, hit := range hits {
		documentID := strings.TrimSpace(hit.DocumentID)
		if documentID == "" {
			continue
		}
		if _, exists := seen[documentID]; exists {
			continue
		}
		seen[documentID] = struct{}{}
		result = append(result, documentID)
	}
	return result
}

func uniqueHitParentCount(hits []domain.SearchHit) int {
	seen := make(map[string]struct{}, len(hits))
	for _, hit := range hits {
		parentID := strings.TrimSpace(hit.ParentID)
		if parentID != "" {
			seen[parentID] = struct{}{}
		}
	}
	return len(seen)
}

func mergeChildHits(hitSets ...[]domain.SearchHit) []domain.SearchHit {
	merged := make(map[string]domain.SearchHit)
	for _, hits := range hitSets {
		for _, hit := range hits {
			key := hit.ID
			if key == "" {
				key = hit.DocumentID + "\x00" + hit.ParentID + "\x00" + hit.ChunkID
			}
			if existing, exists := merged[key]; !exists || hit.Score > existing.Score {
				merged[key] = hit
			}
		}
	}
	result := make([]domain.SearchHit, 0, len(merged))
	for _, hit := range merged {
		result = append(result, hit)
	}
	sort.Slice(result, func(left, right int) bool {
		if result[left].Score == result[right].Score {
			return result[left].ID < result[right].ID
		}
		return result[left].Score > result[right].Score
	})
	return result
}

func (service *Service) HybridSearch(ctx context.Context, request HybridSearchRequest) (result SearchResult, resultErr error) {
	startedAt := time.Now()
	defer func() {
		outcome := "success"
		if resultErr != nil {
			outcome = "error"
		}
		service.metrics.RecordRetrieval("hybrid", outcome, time.Since(startedAt))
	}()
	searchRequest, understanding, queries, err := service.prepareSearchUnderstanding(ctx, request.SearchRequest)
	if err != nil {
		return SearchResult{}, err
	}
	request.SearchRequest = searchRequest
	options, err := service.normalizeSearchRequest(searchRequest)
	if err != nil {
		return SearchResult{}, err
	}
	vectorWeight := request.VectorWeight
	keywordWeight := request.KeywordWeight
	if vectorWeight == 0 && keywordWeight == 0 {
		vectorWeight = defaultVectorWeight
		keywordWeight = defaultKeywordWeight
	}
	if !validSearchWeight(vectorWeight) || !validSearchWeight(keywordWeight) {
		return SearchResult{}, fmt.Errorf("%w: search weights must be finite non-negative numbers", domain.ErrInvalidArgument)
	}
	if vectorWeight == 0 && keywordWeight == 0 {
		return SearchResult{}, fmt.Errorf("%w: at least one search weight must be greater than zero", domain.ErrInvalidArgument)
	}
	if service.vectorStore == nil {
		return SearchResult{}, fmt.Errorf("%w: vector storage", domain.ErrUnavailable)
	}

	parentCandidateLimit := options.topK
	if request.Rerank {
		parentCandidateLimit = min(options.topK*hybridRerankMultiplier, maxSearchTopK)
	}
	queryTopK := dividedCandidateLimit(parentCandidateLimit, len(queries))
	childLimit := searchChildCandidateLimit(queryTopK, options.childCandidateMultiplier, options.maxChildCandidates)
	var vectorHits []domain.SearchHit
	if vectorWeight > 0 {
		if service.embedder == nil {
			return SearchResult{}, fmt.Errorf("%w: embedding", domain.ErrUnavailable)
		}
		for _, query := range queries {
			queryRequest := request.SearchRequest
			queryRequest.Query = query
			queryOptions := options
			queryOptions.query = query
			hits, searchErr := service.searchVectorChildren(ctx, queryRequest, queryOptions, queryTopK)
			if searchErr != nil {
				return SearchResult{}, searchErr
			}
			vectorHits = mergeChildHits(vectorHits, hits)
		}
	}

	var keywordHits []domain.SearchHit
	if keywordWeight > 0 {
		if service.lexicalIndex == nil {
			return SearchResult{}, fmt.Errorf("%w: lexical index", domain.ErrUnavailable)
		}
		for _, query := range queries {
			hits, searchErr := service.lexicalIndex.Search(ctx, ports.LexicalQuery{
				Collection: options.collection,
				Query:      query,
				TopK:       childLimit,
				Filter:     request.Filter,
			})
			if searchErr != nil {
				return SearchResult{}, fmt.Errorf("search lexical index: %w", searchErr)
			}
			keywordHits = mergeChildHits(keywordHits, hits)
		}
	}

	hits := fuseChildHits(vectorHits, keywordHits, vectorWeight, keywordWeight)
	applySoftWeighting(hits, service.options.SoftWeighting, time.Now().UTC())
	result, err = service.searchParents(ctx, options.collection, hits, parentCandidateLimit, options.evidenceLimit, options.deferredPayload, domain.SearchModeHybrid)
	if err != nil {
		return SearchResult{}, err
	}
	if request.Rerank && len(result.Hits) > 0 {
		result.Hits, err = service.rerankSearchHits(ctx, options.query, result.Hits, options.topK)
		if err != nil {
			return SearchResult{}, err
		}
		applySoftWeighting(result.Hits, service.options.SoftWeighting, time.Now().UTC())
	}
	result.Understanding = understanding
	return result, nil
}

func validSearchWeight(weight float64) bool {
	return !math.IsNaN(weight) && !math.IsInf(weight, 0) && weight >= 0
}

func fuseChildHits(vectorHits, keywordHits []domain.SearchHit, vectorWeight, keywordWeight float64) []domain.SearchHit {
	fused := make(map[string]domain.SearchHit, len(vectorHits)+len(keywordHits))
	addWeightedHits := func(hits []domain.SearchHit, weight float64) {
		if weight == 0 || len(hits) == 0 {
			return
		}
		maxScore := 0.0
		for _, hit := range hits {
			if hit.Score > maxScore {
				maxScore = hit.Score
			}
		}
		for _, hit := range hits {
			key := childHitKey(hit)
			if key == "" {
				continue
			}
			weightedScore := weight
			if maxScore > 0 {
				weightedScore = (hit.Score / maxScore) * weight
			}
			existing, exists := fused[key]
			if !exists {
				hit.Score = weightedScore
				fused[key] = hit
				continue
			}
			if existing.Content == "" && hit.Content != "" {
				existing.Content = hit.Content
			}
			if len(existing.Metadata) == 0 && len(hit.Metadata) > 0 {
				existing.Metadata = hit.Metadata
			}
			if existing.DocumentID == "" {
				existing.DocumentID = hit.DocumentID
			}
			if existing.ParentID == "" {
				existing.ParentID = hit.ParentID
			}
			if existing.ChunkID == "" {
				existing.ChunkID = hit.ChunkID
			}
			existing.Score += weightedScore
			fused[key] = existing
		}
	}
	addWeightedHits(vectorHits, vectorWeight)
	addWeightedHits(keywordHits, keywordWeight)
	result := make([]domain.SearchHit, 0, len(fused))
	for _, hit := range fused {
		result = append(result, hit)
	}
	sort.Slice(result, func(left, right int) bool {
		if result[left].Score == result[right].Score {
			return result[left].ID < result[right].ID
		}
		return result[left].Score > result[right].Score
	})
	return result
}

func childHitKey(hit domain.SearchHit) string {
	if hit.ID != "" {
		return hit.ID
	}
	if hit.DocumentID == "" && hit.ParentID == "" && hit.ChunkID == "" {
		return ""
	}
	return hit.DocumentID + "\x00" + hit.ParentID + "\x00" + hit.ChunkID
}

func (service *Service) rerankSearchHits(ctx context.Context, query string, hits []domain.SearchHit, topK int) ([]domain.SearchHit, error) {
	documents := make([]domain.RerankDocument, len(hits))
	for index, hit := range hits {
		documents[index] = domain.RerankDocument{
			ID:       hit.ID,
			Content:  hit.Content,
			Metadata: maps.Clone(hit.Metadata),
		}
	}
	ranked, err := service.Rerank(ctx, RerankRequest{
		Query:     query,
		Documents: documents,
		TopK:      min(topK, len(documents)),
	})
	if err != nil {
		return nil, fmt.Errorf("rerank hybrid results: %w", err)
	}
	byID := make(map[string]domain.SearchHit, len(hits))
	for _, hit := range hits {
		byID[hit.ID] = hit
	}
	result := make([]domain.SearchHit, 0, len(ranked.Results))
	for _, rank := range ranked.Results {
		hit, exists := byID[rank.Document.ID]
		if !exists {
			continue
		}
		hit.Score = rank.Score
		result = append(result, hit)
	}
	return result, nil
}

func groupChildHits(childHits []domain.SearchHit, topK, evidenceLimit int) (map[string]*parentSearchGroup, []string) {
	groups := make(map[string]*parentSearchGroup)
	parentIDs := make([]string, 0, topK)
	for _, child := range childHits {
		parentID := strings.TrimSpace(child.ParentID)
		if parentID == "" {
			continue
		}
		group := groups[parentID]
		if group == nil {
			if len(parentIDs) == topK {
				continue
			}
			group = &parentSearchGroup{ID: parentID, Score: child.Score, seen: make(map[string]struct{})}
			groups[parentID] = group
			parentIDs = append(parentIDs, parentID)
		}
		if child.Score > group.Score {
			group.Score = child.Score
		}
		if len(group.Evidence) == evidenceLimit {
			continue
		}
		childID := child.ChunkID
		if childID == "" {
			childID = child.ID
		}
		if _, exists := group.seen[childID]; exists {
			continue
		}
		group.seen[childID] = struct{}{}
		group.Evidence = append(group.Evidence, domain.SearchEvidence{
			ID:       child.ID,
			ChunkID:  childID,
			Score:    child.Score,
			Content:  child.Content,
			Start:    metadataInteger(child.Metadata, "start_char"),
			End:      metadataInteger(child.Metadata, "end_char"),
			Metadata: maps.Clone(child.Metadata),
		})
	}
	return groups, parentIDs
}

func metadataInteger(metadata map[string]any, key string) int {
	value, exists := metadata[key]
	if !exists || value == nil {
		return 0
	}
	if number, ok := value.(interface{ Int64() (int64, error) }); ok {
		parsed, err := number.Int64()
		if err == nil {
			return int(parsed)
		}
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return int(reflected.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return int(reflected.Uint())
	case reflect.Float32, reflect.Float64:
		return int(reflected.Float())
	case reflect.String:
		parsed, _ := strconv.Atoi(reflected.String())
		return parsed
	default:
		return 0
	}
}
