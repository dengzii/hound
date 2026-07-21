package bootstrap

import (
	"context"
	"fmt"
	"strings"

	agentadapter "github.com/dengzii/hound/internal/adapter/agent/openaicompat"
	"github.com/dengzii/hound/internal/adapter/chunker/smart"
	embeddingadapter "github.com/dengzii/hound/internal/adapter/embedding/openaicompat"
	lexicalbleve "github.com/dengzii/hound/internal/adapter/lexical/bleve"
	preprocessorsmart "github.com/dengzii/hound/internal/adapter/preprocessor/smart"
	queryunderstandingadapter "github.com/dengzii/hound/internal/adapter/queryunderstanding/openaicompat"
	rerankadapter "github.com/dengzii/hound/internal/adapter/rerank/openaicompat"
	summaryadapter "github.com/dengzii/hound/internal/adapter/summary/openaicompat"
	tasksqlite "github.com/dengzii/hound/internal/adapter/task/sqlite"
	uploadlocal "github.com/dengzii/hound/internal/adapter/upload/local"
	"github.com/dengzii/hound/internal/adapter/vector/chromem"
	vectorMongoDB "github.com/dengzii/hound/internal/adapter/vector/mongodb"
	"github.com/dengzii/hound/internal/adapter/vector/qdrant"
	"github.com/dengzii/hound/internal/adapter/webfetch/httpfetch"
	"github.com/dengzii/hound/internal/adapter/websearch/provider"
	"github.com/dengzii/hound/internal/config"
	"github.com/dengzii/hound/internal/ports"
)

type components struct {
	preprocessor      ports.Preprocessor
	chunker           ports.Chunker
	uploadStore       ports.UploadStore
	embedder          ports.Embedder
	reranker          ports.Reranker
	vectorStore       ports.VectorStore
	lexicalIndex      ports.LexicalIndex
	taskStore         ports.IngestionTaskStore
	webSearcher       ports.WebSearcher
	webFetcher        ports.WebFetcher
	agentModel        ports.AgentModel
	queryUnderstander ports.QueryUnderstander
	summarizer        ports.Summarizer
}

func buildComponents(configValue config.Config) (components, error) {
	uploadStore, err := uploadlocal.New(uploadlocal.Config{Root: configValue.Ingestion.UploadDir})
	if err != nil {
		return components{}, fmt.Errorf("prepare upload storage: %w", err)
	}
	vectorStore, err := buildVectorStore(configValue.Vector)
	if err != nil {
		return components{}, err
	}
	embedder, err := buildEmbedder(configValue.Embedding)
	if err != nil {
		_ = vectorStore.Close()
		return components{}, err
	}
	if err := prepareVectorStore(configValue, vectorStore, embedder); err != nil {
		_ = vectorStore.Close()
		return components{}, err
	}
	reranker, err := buildReranker(configValue.Rerank)
	if err != nil {
		_ = vectorStore.Close()
		return components{}, err
	}
	agentModel, err := buildAgentModel(configValue.Agentic)
	if err != nil {
		_ = vectorStore.Close()
		return components{}, err
	}
	queryUnderstander, err := buildQueryUnderstander(configValue.QueryUnderstanding)
	if err != nil {
		_ = vectorStore.Close()
		return components{}, err
	}
	summarizer, err := buildSummarizer(configValue.Summary)
	if err != nil {
		_ = vectorStore.Close()
		return components{}, err
	}
	lexicalIndex, err := buildLexicalIndex(configValue.Lexical)
	if err != nil {
		_ = vectorStore.Close()
		return components{}, err
	}
	taskStore, err := buildTaskStore(configValue.TaskStore)
	if err != nil {
		if lexicalIndex != nil {
			_ = lexicalIndex.Close()
		}
		_ = vectorStore.Close()
		return components{}, err
	}
	result := components{
		uploadStore: uploadStore,
		preprocessor: preprocessorsmart.New(preprocessorsmart.Config{
			MaxExtractedBytes: preprocessingExtractionLimit(configValue),
			PDFTextCommand:    configValue.Preprocessing.PDFTextCommand,
			OCRCommand:        configValue.Preprocessing.OCRCommand,
			LegacyDOCCommand:  configValue.Preprocessing.LegacyDOCCommand,
		}),
		chunker: smart.New(smart.Config{
			DefaultSize:       configValue.Chunking.DefaultSize,
			DefaultOverlap:    configValue.Chunking.DefaultOverlap,
			DefaultParentSize: configValue.Chunking.DefaultParentSize,
		}),
		embedder:          embedder,
		reranker:          reranker,
		vectorStore:       vectorStore,
		lexicalIndex:      lexicalIndex,
		taskStore:         taskStore,
		agentModel:        agentModel,
		queryUnderstander: queryUnderstander,
		summarizer:        summarizer,
	}
	if configValue.WebSearch.Enabled {
		result.webSearcher = provider.New(provider.Config{
			Name:    configValue.WebSearch.Provider,
			BaseURL: configValue.WebSearch.BaseURL,
			APIKey:  configValue.WebSearch.APIKey,
			Timeout: configValue.WebSearch.Timeout.Duration,
		})
	}
	if configValue.WebFetch.Enabled {
		result.webFetcher = httpfetch.New(httpfetch.Config{
			UserAgent:    configValue.WebFetch.UserAgent,
			MaxBodyBytes: configValue.WebFetch.MaxBodyBytes,
			Timeout:      configValue.WebFetch.Timeout.Duration,
		})
	}
	return result, nil
}

func buildQueryUnderstander(configValue config.QueryUnderstandingConfig) (ports.QueryUnderstander, error) {
	if !configValue.Enabled {
		return nil, nil
	}
	switch configValue.Provider {
	case "openai-compatible":
		client, err := queryunderstandingadapter.New(queryunderstandingadapter.Config{
			BaseURL: configValue.BaseURL,
			APIKey:  configValue.APIKey,
			Model:   configValue.Model,
			Timeout: configValue.Timeout.Duration,
		})
		if err != nil {
			return nil, fmt.Errorf("prepare query understanding provider: %w", err)
		}
		return client, nil
	default:
		return nil, fmt.Errorf("unsupported query understanding provider %q", configValue.Provider)
	}
}

func buildSummarizer(configValue config.SummaryConfig) (ports.Summarizer, error) {
	if !configValue.Enabled {
		return nil, nil
	}
	mode := strings.ToLower(strings.TrimSpace(configValue.Mode))
	if mode == "" || mode == "extractive" {
		return nil, nil
	}
	switch mode {
	case "llm", "hybrid":
		if configValue.Provider != "openai-compatible" {
			return nil, fmt.Errorf("unsupported summary provider %q", configValue.Provider)
		}
		client, err := summaryadapter.New(summaryadapter.Config{
			BaseURL: configValue.BaseURL,
			APIKey:  configValue.APIKey,
			Model:   configValue.Model,
			Timeout: configValue.Timeout.Duration,
		})
		if err != nil {
			return nil, fmt.Errorf("prepare summary provider: %w", err)
		}
		return client, nil
	default:
		return nil, fmt.Errorf("unsupported summary mode %q", configValue.Mode)
	}
}

func preprocessingExtractionLimit(configValue config.Config) int64 {
	if configValue.Chunking.MaxExtractedBytes > 0 {
		return configValue.Chunking.MaxExtractedBytes
	}
	return configValue.Preprocessing.MaxExtractedBytes
}

func buildTaskStore(configValue config.TaskStoreConfig) (ports.IngestionTaskStore, error) {
	switch configValue.Driver {
	case "sqlite":
		store, err := tasksqlite.New(tasksqlite.Config{Path: configValue.Path})
		if err != nil {
			return nil, fmt.Errorf("prepare task store: %w", err)
		}
		return store, nil
	default:
		return nil, fmt.Errorf("unsupported task store driver %q", configValue.Driver)
	}
}

func buildLexicalIndex(configValue config.LexicalConfig) (ports.LexicalIndex, error) {
	if !configValue.Enabled {
		return nil, nil
	}
	index, err := lexicalbleve.New(lexicalbleve.Config{
		Path:                      configValue.Path,
		PersisterNapUnderNumFiles: configValue.PersisterNapUnderNumFiles,
	})
	if err != nil {
		return nil, fmt.Errorf("prepare lexical index: %w", err)
	}
	return index, nil
}

func prepareVectorStore(configValue config.Config, vectorStore ports.VectorStore, embedder ports.Embedder) error {
	ctx := context.Background()
	if configValue.Vector.Driver == "qdrant" {
		timedContext, cancel := context.WithTimeout(ctx, configValue.Vector.Qdrant.Timeout.Duration)
		defer cancel()
		ctx = timedContext
	}
	if configValue.Vector.Driver == "mongodb" {
		timedContext, cancel := context.WithTimeout(ctx, configValue.Vector.MongoDB.Timeout.Duration)
		defer cancel()
		ctx = timedContext
	}
	if err := vectorStore.EnsureCollection(ctx, ports.CollectionSpec{
		Name:       configValue.Vector.DefaultCollection,
		Dimensions: embedder.Dimensions(),
		Metric:     configValue.Vector.Metric,
	}); err != nil {
		return fmt.Errorf("prepare vector collection: %w", err)
	}
	if configValue.Vector.Driver == "qdrant" && configValue.Vector.Qdrant.ScalarQuantization.Enabled {
		store, ok := vectorStore.(*qdrant.Store)
		if !ok {
			return fmt.Errorf("prepare scalar quantization: unexpected qdrant vector store %T", vectorStore)
		}
		for _, collection := range configValue.Vector.Qdrant.ScalarQuantization.ExistingCollections {
			collection = strings.TrimSpace(collection)
			if collection == configValue.Vector.DefaultCollection {
				continue
			}
			if err := store.EnsureScalarQuantization(ctx, collection); err != nil {
				return fmt.Errorf("prepare scalar quantization for collection %q: %w", collection, err)
			}
		}
	}
	return nil
}

func buildAgentModel(configValue config.AgenticConfig) (ports.AgentModel, error) {
	if !configValue.Enabled {
		return nil, nil
	}
	switch configValue.Provider {
	case "openai-compatible":
		return agentadapter.New(agentadapter.Config{
			BaseURL: configValue.BaseURL,
			APIKey:  configValue.APIKey,
			Model:   configValue.Model,
			Timeout: configValue.Timeout.Duration,
		}), nil
	default:
		return nil, fmt.Errorf("unsupported agentic provider %q", configValue.Provider)
	}
}

func buildVectorStore(configValue config.VectorConfig) (ports.VectorStore, error) {
	switch configValue.Driver {
	case "chromem":
		return chromem.New(chromem.Config{Path: configValue.Chromem.Path})
	case "qdrant":
		store, err := qdrant.New(qdrant.Config{
			URL:           configValue.Qdrant.URL,
			APIKey:        configValue.Qdrant.APIKey,
			Timeout:       configValue.Qdrant.Timeout.Duration,
			HNSWEf:        configValue.Qdrant.HNSWEf,
			OnDisk:        configValue.Qdrant.OnDisk,
			HNSWOnDisk:    configValue.Qdrant.HNSWOnDisk,
			OnDiskPayload: configValue.Qdrant.OnDiskPayload,
			ScalarQuantization: qdrant.ScalarQuantizationConfig{
				Enabled:   configValue.Qdrant.ScalarQuantization.Enabled,
				Quantile:  configValue.Qdrant.ScalarQuantization.Quantile,
				AlwaysRAM: configValue.Qdrant.ScalarQuantization.AlwaysRAM,
				Rescore:   configValue.Qdrant.ScalarQuantization.Rescore,
			},
		})
		if err != nil {
			return nil, err
		}
		return store, nil
	case "mongodb":
		return vectorMongoDB.New(vectorMongoDB.Config{
			URI:                     configValue.MongoDB.URI,
			Database:                configValue.MongoDB.Database,
			CollectionPrefix:        configValue.MongoDB.CollectionPrefix,
			SearchIndex:             configValue.MongoDB.SearchIndex,
			Timeout:                 configValue.MongoDB.Timeout.Duration,
			NumCandidatesMultiplier: configValue.MongoDB.NumCandidatesMultiplier,
			AutoCreateIndex:         configValue.MongoDB.AutoCreateIndex,
			FilterFields:            configValue.MongoDB.FilterFields,
		})
	default:
		return nil, fmt.Errorf("unsupported vector driver %q", configValue.Driver)
	}
}

func buildEmbedder(configValue config.EmbeddingConfig) (ports.Embedder, error) {
	switch configValue.Provider {
	case "openai-compatible":
		client, err := embeddingadapter.New(embeddingadapter.Config{
			BaseURL:    configValue.BaseURL,
			APIKey:     configValue.APIKey,
			Model:      configValue.Model,
			Dimensions: configValue.Dimensions,
			BatchSize:  configValue.BatchSize,
			Timeout:    configValue.Timeout.Duration,
		})
		return client, err
	default:
		return nil, fmt.Errorf("unsupported embedding provider %q", configValue.Provider)
	}
}

func buildReranker(configValue config.RerankConfig) (ports.Reranker, error) {
	if !configValue.Enabled {
		return nil, nil
	}
	switch configValue.Provider {
	case "openai-compatible":
		client, err := rerankadapter.New(rerankadapter.Config{
			BaseURL: configValue.BaseURL,
			APIKey:  configValue.APIKey,
			Model:   configValue.Model,
			Timeout: configValue.Timeout.Duration,
		})
		return client, err
	default:
		return nil, fmt.Errorf("unsupported rerank provider %q", configValue.Provider)
	}
}
