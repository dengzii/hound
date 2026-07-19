package application

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

type QueryUnderstandingServiceOptions struct {
	Enabled       bool
	RuleFallback  bool
	MinConfidence float64
	MaxSubQueries int
}

func (service *Service) UnderstandQuery(ctx context.Context, request QueryUnderstandingRequest) (result QueryUnderstandingResult, resultErr error) {
	startedAt := time.Now()
	metricSource := "rules"
	metricOutcome := "success"
	defer func() {
		if resultErr != nil {
			metricOutcome = "error"
		}
		service.metrics.RecordQueryUnderstanding(metricSource, metricOutcome, time.Since(startedAt))
	}()
	query := strings.TrimSpace(request.Query)
	if query == "" {
		return QueryUnderstandingResult{}, fmt.Errorf("%w: query must not be empty", domain.ErrInvalidArgument)
	}
	options := service.options.QueryUnderstanding
	var understanding domain.QueryUnderstanding
	var err error
	if options.Enabled && service.queryUnderstander != nil {
		metricSource = "model"
		understanding, err = service.queryUnderstander.Understand(ctx, query, ports.QueryUnderstandingOptions{MaxSubQueries: options.MaxSubQueries})
		if err == nil {
			err = normalizeQueryUnderstanding(query, &understanding, options.MaxSubQueries)
		}
	}
	if !options.Enabled || service.queryUnderstander == nil || err != nil {
		if err != nil && !options.RuleFallback {
			return QueryUnderstandingResult{}, err
		}
		if err != nil {
			metricOutcome = "fallback"
		}
		metricSource = "rules"
		understanding = ruleBasedQueryUnderstanding(query, options.MaxSubQueries)
	}
	return QueryUnderstandingResult{Understanding: understanding}, nil
}

func (service *Service) prepareSearchUnderstanding(ctx context.Context, request SearchRequest) (SearchRequest, *domain.QueryUnderstanding, []string, error) {
	queries := []string{strings.TrimSpace(request.Query)}
	if !request.Understand {
		return request, nil, queries, nil
	}
	result, err := service.UnderstandQuery(ctx, QueryUnderstandingRequest{Query: request.Query})
	if err != nil {
		return SearchRequest{}, nil, nil, err
	}
	understanding := result.Understanding
	if understanding.Confidence >= service.options.QueryUnderstanding.MinConfidence {
		if request.Intent == "" && understanding.RetrievalIntent != "" {
			request.Intent = understanding.RetrievalIntent
		}
		seen := map[string]struct{}{strings.ToLower(queries[0]): {}}
		for _, subQuery := range understanding.SubQueries {
			query := strings.TrimSpace(subQuery.Query)
			key := strings.ToLower(query)
			if query == "" {
				continue
			}
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			queries = append(queries, query)
			if len(queries) > service.options.QueryUnderstanding.MaxSubQueries {
				break
			}
		}
	}
	return request, &understanding, queries, nil
}

func normalizeQueryUnderstanding(original string, value *domain.QueryUnderstanding, maximum int) error {
	if value.PrimaryIntent != domain.QueryTrackMemory && value.PrimaryIntent != domain.QueryTrackKnowledge && value.PrimaryIntent != domain.QueryTrackMixed {
		return fmt.Errorf("%w: query understanding returned invalid primary_intent", domain.ErrUpstream)
	}
	if math.IsNaN(value.Confidence) || math.IsInf(value.Confidence, 0) || value.Confidence < 0 || value.Confidence > 1 {
		return fmt.Errorf("%w: query understanding returned invalid confidence", domain.ErrUpstream)
	}
	if value.RetrievalIntent != "" && !domain.IsValidRetrievalIntent(value.RetrievalIntent) {
		return fmt.Errorf("%w: query understanding returned invalid retrieval_intent", domain.ErrUpstream)
	}
	if maximum <= 0 {
		maximum = 3
	}
	seen := make(map[string]struct{})
	subQueries := make([]domain.QuerySubQuery, 0, min(len(value.SubQueries), maximum))
	for _, item := range value.SubQueries {
		item.Query = strings.TrimSpace(item.Query)
		if item.Query == "" || (item.TargetTrack != domain.QueryTrackMemory && item.TargetTrack != domain.QueryTrackKnowledge) {
			continue
		}
		key := strings.ToLower(item.Query)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		subQueries = append(subQueries, item)
		if len(subQueries) == maximum {
			break
		}
	}
	if len(subQueries) == 0 {
		subQueries = []domain.QuerySubQuery{{Query: original, TargetTrack: domain.QueryTrackKnowledge}}
	}
	value.SubQueries = subQueries
	value.ExpandedTerms = normalizeTerms(value.ExpandedTerms, 3)
	removeUntrustedSecurityFilters(value.MetadataFilters)
	value.Source = "model"
	return nil
}

func ruleBasedQueryUnderstanding(query string, maximum int) domain.QueryUnderstanding {
	lower := strings.ToLower(query)
	intent := domain.RetrievalIntentFactoid
	confidence := 0.55
	switch {
	case containsAny(lower, "how to", "how do", "如何", "怎么", "步骤"):
		intent, confidence = domain.RetrievalIntentHowTo, 0.78
	case containsAny(lower, "error", "failed", "exception", "报错", "失败", "故障"):
		intent, confidence = domain.RetrievalIntentTroubleshooting, 0.8
	case containsAny(lower, "compare", "versus", " vs ", "区别", "比较", "差异"):
		intent, confidence = domain.RetrievalIntentComparison, 0.78
	case containsAny(lower, "what is", "define", "是什么", "定义"):
		intent, confidence = domain.RetrievalIntentDefinition, 0.75
	case containsAny(lower, "summary", "summarize", "总结", "概述"):
		intent, confidence = domain.RetrievalIntentSummarization, 0.75
	}
	track := domain.QueryTrackKnowledge
	if containsAny(lower, "earlier", "previous", "we discussed", "刚才", "之前", "上次") {
		track = domain.QueryTrackMemory
	}
	parts := splitAtomicQueries(query, maximum)
	subQueries := make([]domain.QuerySubQuery, len(parts))
	for index, part := range parts {
		subQueries[index] = domain.QuerySubQuery{Query: part, TargetTrack: track}
	}
	return domain.QueryUnderstanding{PrimaryIntent: track, Confidence: confidence, RetrievalIntent: intent, MetadataFilters: domain.Filter{}, SubQueries: subQueries, ExpandedTerms: []string{}, Source: "rules"}
}

func splitAtomicQueries(query string, maximum int) []string {
	if maximum <= 0 {
		maximum = 3
	}
	parts := strings.FieldsFunc(query, func(value rune) bool { return value == ';' || value == '\uff1b' || value == '\n' })
	result := make([]string, 0, min(len(parts), maximum))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		result = append(result, part)
		if len(result) == maximum {
			break
		}
	}
	if len(result) == 0 {
		return []string{strings.TrimSpace(query)}
	}
	return result
}

func containsAny(value string, candidates ...string) bool {
	for _, candidate := range candidates {
		if strings.Contains(value, candidate) {
			return true
		}
	}
	return false
}

func normalizeTerms(values []string, maximum int) []string {
	result := make([]string, 0, min(len(values), maximum))
	seen := make(map[string]struct{})
	for _, value := range values {
		value = strings.TrimSpace(value)
		key := strings.ToLower(value)
		if value == "" {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, value)
		if len(result) == maximum {
			break
		}
	}
	return result
}

func removeUntrustedSecurityFilters(filter domain.Filter) {
	untrusted := map[string]struct{}{
		"tenant": {}, "tenant_id": {}, "organization_id": {}, "project_id": {},
		"user_id": {}, "owner_id": {}, "role": {}, "roles": {}, "acl": {},
		"permission": {}, "permissions": {}, "security_level": {},
	}
	for key := range filter {
		if _, exists := untrusted[strings.ToLower(strings.TrimSpace(key))]; exists {
			delete(filter, key)
		}
	}
}
