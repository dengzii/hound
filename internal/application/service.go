package application

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/observability"
	"github.com/dengzii/hound/internal/ports"
)

type API interface {
	IngestDocuments(context.Context, IngestDocumentsRequest) (IngestDocumentsResult, error)
	IngestUploadedDocuments(context.Context, IngestUploadedDocumentsRequest) (IngestDocumentsResult, error)
	ListIngestionTasks(context.Context, ListIngestionTasksRequest) (ListIngestionTasksResult, error)
	UnderstandQuery(context.Context, QueryUnderstandingRequest) (QueryUnderstandingResult, error)
	Search(context.Context, SearchRequest) (SearchResult, error)
	HybridSearch(context.Context, HybridSearchRequest) (SearchResult, error)
	Embed(context.Context, EmbeddingRequest) (EmbeddingResult, error)
	Rerank(context.Context, RerankRequest) (RerankResult, error)
	WebSearch(context.Context, WebSearchRequest) (WebSearchResult, error)
	WebFetch(context.Context, WebFetchRequest) (WebFetchResult, error)
	AgenticSearch(context.Context, AgenticSearchRequest) (AgenticSearchResult, error)
	AgenticFetch(context.Context, AgenticFetchRequest) (AgenticFetchResult, error)
	ListCollections(context.Context) (ListCollectionsResult, error)
	DatabaseStatus(context.Context, DatabaseStatusRequest) (DatabaseStatusResult, error)
	ListDatabaseRecords(context.Context, ListDatabaseRecordsRequest) (ListDatabaseRecordsResult, error)
	DeleteDatabaseRecord(context.Context, DeleteDatabaseRecordRequest) error
	DeleteDatabaseDocument(context.Context, DeleteDatabaseDocumentRequest) error
}

type Dependencies struct {
	Options           Options
	Preprocessor      ports.Preprocessor
	Chunker           ports.Chunker
	UploadStore       ports.UploadStore
	Embedder          ports.Embedder
	Reranker          ports.Reranker
	VectorStore       ports.VectorStore
	LexicalIndex      ports.LexicalIndex
	TaskStore         ports.IngestionTaskStore
	WebSearcher       ports.WebSearcher
	WebFetcher        ports.WebFetcher
	AgentModel        ports.AgentModel
	QueryUnderstander ports.QueryUnderstander
	Summarizer        ports.Summarizer
	Metrics           *observability.Registry
}

type RoutedSearchMode string

const (
	RoutedSearchAlways   RoutedSearchMode = "always"
	RoutedSearchAdaptive RoutedSearchMode = "adaptive"
	RoutedSearchDisabled RoutedSearchMode = "disabled"
)

type RetrievalOptions struct {
	DeferredPayload          bool
	ChildCandidateMultiplier int
	MaxChildCandidates       int
	RoutedSearchMode         RoutedSearchMode
}

type Options struct {
	VectorDriver        string
	DefaultCollection   string
	VectorMetric        string
	EmbeddingDimensions int
	DefaultRerankTopK   int
	DefaultWebResults   int
	AgenticMaxSteps     int
	IngestionQueueSize  int
	IngestionWorkers    int
	IngestionTaskLimit  int
	Summary             SummaryOptions
	EmbeddingCache      EmbeddingCacheOptions
	QueryUnderstanding  QueryUnderstandingServiceOptions
	Retrieval           RetrievalOptions
	SoftWeighting       SoftWeightingOptions
}

type SummaryOptions struct {
	Mode                string
	Enabled             bool
	MinDocumentChars    int
	MinParentCount      int
	MaxDocumentChars    int
	MaxSectionChars     int
	MaxSectionSummaries int
	MaxLLMSummaries     int
	MaxInputChars       int
	RouteCandidates     int
}

type Service struct {
	options           Options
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
	metrics           *observability.Registry
	embeddingCache    *embeddingCache
	ingestion         *ingestionQueue
	collections       sync.Map
}

func NewService(dependencies Dependencies) *Service {
	dependencies.Options.Summary = normalizeSummaryOptions(dependencies.Options.Summary)
	dependencies.Options.Retrieval = normalizeRetrievalOptions(dependencies.Options.Retrieval)
	if dependencies.Options.QueryUnderstanding.MaxSubQueries <= 0 {
		dependencies.Options.QueryUnderstanding.MaxSubQueries = 3
	}
	service := &Service{
		options:           dependencies.Options,
		preprocessor:      dependencies.Preprocessor,
		chunker:           dependencies.Chunker,
		uploadStore:       dependencies.UploadStore,
		embedder:          dependencies.Embedder,
		reranker:          dependencies.Reranker,
		vectorStore:       dependencies.VectorStore,
		lexicalIndex:      dependencies.LexicalIndex,
		taskStore:         dependencies.TaskStore,
		webSearcher:       dependencies.WebSearcher,
		webFetcher:        dependencies.WebFetcher,
		agentModel:        dependencies.AgentModel,
		queryUnderstander: dependencies.QueryUnderstander,
		summarizer:        dependencies.Summarizer,
		metrics:           dependencies.Metrics,
		embeddingCache:    newEmbeddingCache(dependencies.Options.EmbeddingCache),
	}
	service.ingestion = newIngestionQueue(ingestionQueueOptions{
		Capacity:     dependencies.Options.IngestionQueueSize,
		Workers:      dependencies.Options.IngestionWorkers,
		HistoryLimit: dependencies.Options.IngestionTaskLimit,
		Processor:    service.processIngestionJob,
		Store:        dependencies.TaskStore,
		Metrics:      dependencies.Metrics,
	})
	return service
}

func normalizeRetrievalOptions(options RetrievalOptions) RetrievalOptions {
	if options.ChildCandidateMultiplier <= 0 {
		options.ChildCandidateMultiplier = childCandidateMultiplier
	}
	if options.MaxChildCandidates <= 0 {
		options.MaxChildCandidates = maxSearchChildCandidates
	}
	options.RoutedSearchMode = RoutedSearchMode(strings.ToLower(strings.TrimSpace(string(options.RoutedSearchMode))))
	if options.RoutedSearchMode == "" {
		options.RoutedSearchMode = RoutedSearchAlways
	}
	return options
}

func validRoutedSearchMode(mode RoutedSearchMode) bool {
	switch mode {
	case RoutedSearchAlways, RoutedSearchAdaptive, RoutedSearchDisabled:
		return true
	default:
		return false
	}
}

func normalizeSummaryOptions(options SummaryOptions) SummaryOptions {
	if !options.Enabled {
		return options
	}
	if options.MinDocumentChars <= 0 {
		options.MinDocumentChars = 10000
	}
	if options.MinParentCount <= 0 {
		options.MinParentCount = 8
	}
	if options.MaxDocumentChars <= 0 {
		options.MaxDocumentChars = 1600
	}
	if options.MaxSectionChars <= 0 {
		options.MaxSectionChars = 800
	}
	if options.MaxSectionSummaries <= 0 {
		options.MaxSectionSummaries = 128
	}
	if options.MaxLLMSummaries <= 0 {
		options.MaxLLMSummaries = 32
	}
	if options.MaxInputChars <= 0 {
		options.MaxInputChars = 12000
	}
	if strings.TrimSpace(options.Mode) == "" {
		options.Mode = "extractive"
	}
	if options.RouteCandidates <= 0 {
		options.RouteCandidates = 12
	}
	return options
}

func (service *Service) Close(ctx context.Context) error {
	queueErr := service.ingestion.Close(ctx)
	var lexicalErr error
	if service.lexicalIndex != nil {
		lexicalErr = service.lexicalIndex.Close()
	}
	var taskStoreErr error
	if service.taskStore != nil {
		taskStoreErr = service.taskStore.Close()
	}
	return errors.Join(queueErr, lexicalErr, taskStoreErr)
}

func notImplemented(feature string) error {
	return fmt.Errorf("%w: %s", domain.ErrNotImplemented, feature)
}
