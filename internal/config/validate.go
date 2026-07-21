package config

import (
	"fmt"
	"math"
	"strings"
)

func (config Config) Validate() error {
	if strings.TrimSpace(config.Server.Listen) == "" {
		return fmt.Errorf("server.listen is required")
	}
	if config.Server.ReadTimeout.Duration <= 0 || config.Server.WriteTimeout.Duration <= 0 || config.Server.ShutdownTimeout.Duration <= 0 {
		return fmt.Errorf("server timeouts must be greater than zero")
	}
	if config.Server.MaxBodyBytes <= 0 {
		return fmt.Errorf("server.max_body_bytes must be greater than zero")
	}
	if config.Observability.Enabled {
		metricsPath := strings.TrimSpace(config.Observability.Path)
		if !strings.HasPrefix(metricsPath, "/") {
			return fmt.Errorf("observability.path must start with /")
		}
		if metricsPath == "/" || metricsPath == "/healthz" || metricsPath == "/readyz" || strings.HasPrefix(metricsPath, "/api/") || strings.HasPrefix(metricsPath, "/admin") {
			return fmt.Errorf("observability.path conflicts with a reserved HTTP route")
		}
	}
	if config.Chunking.DefaultSize <= 0 || config.Chunking.DefaultOverlap < 0 || config.Chunking.DefaultOverlap >= config.Chunking.DefaultSize {
		return fmt.Errorf("chunking defaults require size > overlap >= 0")
	}
	if config.Chunking.DefaultParentSize < config.Chunking.DefaultSize {
		return fmt.Errorf("chunking.default_parent_size must be greater than or equal to default_size")
	}
	if config.Preprocessing.MaxExtractedBytes <= 0 {
		return fmt.Errorf("preprocessing.max_extracted_bytes must be greater than zero")
	}
	commands := []struct {
		name   string
		tokens []string
	}{
		{name: "pdf_text_command", tokens: config.Preprocessing.PDFTextCommand},
		{name: "ocr_command", tokens: config.Preprocessing.OCRCommand},
		{name: "legacy_doc_command", tokens: config.Preprocessing.LegacyDOCCommand},
	}
	for _, command := range commands {
		if err := validatePreprocessingCommand(command.tokens); err != nil {
			return fmt.Errorf("preprocessing.%s %w", command.name, err)
		}
	}
	if config.Chunking.MaxExtractedBytes < 0 {
		return fmt.Errorf("chunking.max_extracted_bytes must not be negative")
	}
	if config.Summary.Enabled {
		mode := strings.ToLower(strings.TrimSpace(config.Summary.Mode))
		if mode == "" {
			mode = "extractive"
		}
		switch mode {
		case "extractive":
		case "llm", "hybrid":
			if config.Summary.Provider != "openai-compatible" || strings.TrimSpace(config.Summary.BaseURL) == "" || strings.TrimSpace(config.Summary.Model) == "" {
				return fmt.Errorf("summary requires openai-compatible provider, base_url, and model when mode is %q", mode)
			}
			if config.Summary.Timeout.Duration <= 0 {
				return fmt.Errorf("summary.timeout must be greater than zero when mode is %q", mode)
			}
		default:
			return fmt.Errorf("unsupported summary.mode %q", config.Summary.Mode)
		}
		if config.Summary.MinDocumentChars <= 0 || config.Summary.MinParentCount <= 0 {
			return fmt.Errorf("summary min_document_chars and min_parent_count must be greater than zero")
		}
		if config.Summary.MaxDocumentChars <= 0 || config.Summary.MaxSectionChars <= 0 || config.Summary.MaxSectionSummaries <= 0 || config.Summary.MaxLLMSummaries <= 0 || config.Summary.MaxInputChars <= 0 {
			return fmt.Errorf("summary max lengths and max_llm_summaries must be greater than zero")
		}
		if config.Summary.RouteCandidates <= 0 {
			return fmt.Errorf("summary.route_candidates must be greater than zero")
		}
	}
	if config.Ingestion.QueueSize <= 0 || config.Ingestion.Workers <= 0 || config.Ingestion.TaskHistoryLimit <= 0 {
		return fmt.Errorf("ingestion queue_size, workers, and task_history_limit must be greater than zero")
	}
	if strings.TrimSpace(config.Ingestion.UploadDir) == "" {
		return fmt.Errorf("ingestion.upload_dir is required")
	}
	if config.TaskStore.Driver != "sqlite" {
		return fmt.Errorf("unsupported task_store.driver %q", config.TaskStore.Driver)
	}
	if strings.TrimSpace(config.TaskStore.Path) == "" {
		return fmt.Errorf("task_store.path is required")
	}
	if config.Vector.DefaultCollection == "" {
		return fmt.Errorf("vector.default_collection is required")
	}
	switch config.Vector.Driver {
	case "chromem":
		if config.Vector.Chromem.Path == "" {
			return fmt.Errorf("vector.chromem.path is required for chromem")
		}
	case "qdrant":
		if config.Vector.Qdrant.URL == "" {
			return fmt.Errorf("vector.qdrant.url is required for qdrant")
		}
		if config.Vector.Qdrant.HNSWEf < 0 {
			return fmt.Errorf("vector.qdrant.hnsw_ef must not be negative")
		}
		quantization := config.Vector.Qdrant.ScalarQuantization
		if quantization.Enabled && (!finite(quantization.Quantile) || quantization.Quantile < 0.5 || quantization.Quantile > 1) {
			return fmt.Errorf("vector.qdrant.scalar_quantization.quantile must be between 0.5 and 1")
		}
		seenQuantizationCollections := make(map[string]struct{}, len(quantization.ExistingCollections))
		for _, collection := range quantization.ExistingCollections {
			collection = strings.TrimSpace(collection)
			if collection == "" {
				return fmt.Errorf("vector.qdrant.scalar_quantization.existing_collections must not contain empty names")
			}
			if _, exists := seenQuantizationCollections[collection]; exists {
				return fmt.Errorf("vector.qdrant.scalar_quantization.existing_collections contains duplicate %q", collection)
			}
			seenQuantizationCollections[collection] = struct{}{}
		}
	case "mongodb":
		if strings.TrimSpace(config.Vector.MongoDB.URI) == "" || strings.TrimSpace(config.Vector.MongoDB.Database) == "" {
			return fmt.Errorf("vector.mongodb.uri and database are required for mongodb")
		}
		if config.Vector.MongoDB.Timeout.Duration <= 0 || config.Vector.MongoDB.NumCandidatesMultiplier <= 0 {
			return fmt.Errorf("vector.mongodb timeout and num_candidates_multiplier must be greater than zero")
		}
	default:
		return fmt.Errorf("unsupported vector.driver %q", config.Vector.Driver)
	}
	switch config.Vector.Metric {
	case "cosine", "dot", "euclidean":
	default:
		return fmt.Errorf("unsupported vector.metric %q", config.Vector.Metric)
	}
	if config.Lexical.Enabled && strings.TrimSpace(config.Lexical.Path) == "" {
		return fmt.Errorf("lexical.path is required when lexical indexing is enabled")
	}
	if config.Lexical.PersisterNapUnderNumFiles < 0 {
		return fmt.Errorf("lexical.persister_nap_under_num_files cannot be negative")
	}
	if config.Embedding.Provider == "" {
		return fmt.Errorf("embedding.provider is required")
	}
	if strings.TrimSpace(config.Embedding.BaseURL) == "" {
		return fmt.Errorf("embedding.base_url is required")
	}
	if config.Embedding.Model == "" {
		return fmt.Errorf("embedding.model is required")
	}
	if config.Embedding.Dimensions <= 0 {
		return fmt.Errorf("embedding.dimensions must be greater than zero")
	}
	if config.Embedding.BatchSize <= 0 {
		return fmt.Errorf("embedding.batch_size must be greater than zero")
	}
	if config.Embedding.Timeout.Duration <= 0 {
		return fmt.Errorf("embedding.timeout must be greater than zero")
	}
	if config.Embedding.Cache.Enabled && (config.Embedding.Cache.MaxEntries <= 0 || config.Embedding.Cache.TTL.Duration <= 0) {
		return fmt.Errorf("embedding.cache max_entries and ttl must be greater than zero")
	}
	if config.QueryUnderstanding.Enabled {
		if config.QueryUnderstanding.Provider != "openai-compatible" || strings.TrimSpace(config.QueryUnderstanding.BaseURL) == "" || strings.TrimSpace(config.QueryUnderstanding.Model) == "" {
			return fmt.Errorf("query_understanding requires openai-compatible provider, base_url, and model")
		}
		if config.QueryUnderstanding.Timeout.Duration <= 0 || !finite(config.QueryUnderstanding.MinConfidence) || config.QueryUnderstanding.MinConfidence < 0 || config.QueryUnderstanding.MinConfidence > 1 || config.QueryUnderstanding.MaxSubQueries <= 0 {
			return fmt.Errorf("query_understanding timeout, min_confidence, and max_sub_queries are invalid")
		}
	}
	if config.Retrieval.ChildCandidateMultiplier <= 0 || config.Retrieval.MaxChildCandidates <= 0 {
		return fmt.Errorf("retrieval child_candidate_multiplier and max_child_candidates must be greater than zero")
	}
	switch strings.ToLower(strings.TrimSpace(config.Retrieval.RoutedSearchMode)) {
	case "always", "adaptive", "disabled":
	default:
		return fmt.Errorf("unsupported retrieval.routed_search_mode %q", config.Retrieval.RoutedSearchMode)
	}
	softWeighting := config.Retrieval.SoftWeighting
	if softWeighting.Enabled {
		weights := []float64{
			softWeighting.QualityWeight, softWeighting.FreshnessWeight,
			softWeighting.OfficialWeight, softWeighting.PublishedWeight,
			softWeighting.CommunityWeight, softWeighting.GeneratedWeight,
			softWeighting.MinimumMultiplier, softWeighting.MaximumMultiplier,
		}
		for _, weight := range weights {
			if !finite(weight) {
				return fmt.Errorf("retrieval.soft_weighting weights must be finite")
			}
		}
		if softWeighting.FreshnessHalfLife.Duration <= 0 || softWeighting.MinimumMultiplier <= 0 || softWeighting.MinimumMultiplier > 1 || softWeighting.MaximumMultiplier < 1 || softWeighting.MaximumMultiplier < softWeighting.MinimumMultiplier {
			return fmt.Errorf("retrieval.soft_weighting multiplier bounds and freshness_half_life are invalid")
		}
	}
	if config.Rerank.Enabled {
		if config.Rerank.Provider == "" || strings.TrimSpace(config.Rerank.BaseURL) == "" || config.Rerank.Model == "" {
			return fmt.Errorf("rerank.provider, rerank.base_url, and rerank.model are required when rerank is enabled")
		}
		if config.Rerank.TopK <= 0 {
			return fmt.Errorf("rerank.top_k must be greater than zero")
		}
		if config.Rerank.Timeout.Duration <= 0 {
			return fmt.Errorf("rerank.timeout must be greater than zero")
		}
	}
	if config.WebSearch.Enabled && config.WebSearch.Provider == "" {
		return fmt.Errorf("web_search.provider is required when web search is enabled")
	}
	if config.Agentic.Enabled && (config.Agentic.Provider == "" || config.Agentic.Model == "") {
		return fmt.Errorf("agentic.provider and agentic.model are required when agentic is enabled")
	}
	return nil
}

func validatePreprocessingCommand(command []string) error {
	if len(command) == 0 {
		return nil
	}
	hasInput := false
	for index, token := range command {
		if strings.TrimSpace(token) == "" {
			return fmt.Errorf("must not contain an empty token at index %d", index)
		}
		if strings.Contains(token, "{input}") {
			hasInput = true
		}
	}
	if !hasInput {
		return fmt.Errorf("must contain an {input} token")
	}
	return nil
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}
