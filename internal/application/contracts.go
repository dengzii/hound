package application

import (
	"time"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

type IngestDocumentsRequest struct {
	Collection    string                      `json:"collection,omitempty"`
	DocumentType  IngestionDocumentType       `json:"document_type,omitempty"`
	Documents     []domain.Document           `json:"documents"`
	Preprocessing domain.PreprocessingOptions `json:"preprocessing,omitempty"`
	Chunking      domain.ChunkingOptions      `json:"chunking,omitempty"`
}

type IngestDocumentsResult struct {
	Task domain.IngestionTask `json:"task"`
}

type IngestUploadedDocumentsRequest struct {
	Collection    string
	DocumentType  IngestionDocumentType
	Files         []ports.StoredUpload
	Preprocessing domain.PreprocessingOptions
	Chunking      domain.ChunkingOptions
	Source        domain.DocumentSource
	Metadata      map[string]any
}

type ListIngestionTasksRequest struct {
	Status domain.IngestionTaskStatus
	Limit  int
}

type ListIngestionTasksResult struct {
	Tasks []domain.IngestionTask `json:"tasks"`
	Total int                    `json:"total"`
	Queue IngestionQueueStatus   `json:"queue"`
}

type IngestionQueueStatus struct {
	State     string `json:"state"`
	Capacity  int    `json:"capacity"`
	Workers   int    `json:"workers"`
	Queued    int    `json:"queued"`
	Running   int    `json:"running"`
	Completed int    `json:"completed"`
	Failed    int    `json:"failed"`
}

type SearchRequest struct {
	Collection               string                 `json:"collection,omitempty"`
	Query                    string                 `json:"query"`
	Intent                   domain.RetrievalIntent `json:"intent,omitempty"`
	Instruction              string                 `json:"instruction,omitempty"`
	TopK                     int                    `json:"top_k,omitempty"`
	HNSWEf                   *int                   `json:"hnsw_ef,omitempty"`
	MinScore                 float64                `json:"min_score,omitempty"`
	EvidenceLimit            int                    `json:"evidence_limit,omitempty"`
	Filter                   domain.Filter          `json:"filter,omitempty"`
	Understand               bool                   `json:"understand,omitempty"`
	DeferredPayload          *bool                  `json:"deferred_payload,omitempty"`
	ChildCandidateMultiplier int                    `json:"child_candidate_multiplier,omitempty"`
	SummaryRouteCandidates   int                    `json:"summary_route_candidates,omitempty"`
	RoutedSearchMode         RoutedSearchMode       `json:"routed_search_mode,omitempty"`
}

type HybridSearchRequest struct {
	SearchRequest
	VectorWeight  float64 `json:"vector_weight,omitempty"`
	KeywordWeight float64 `json:"keyword_weight,omitempty"`
	Rerank        bool    `json:"rerank,omitempty"`
}

type SearchResult struct {
	Mode          domain.SearchMode          `json:"mode"`
	Hits          []domain.SearchHit         `json:"hits"`
	Understanding *domain.QueryUnderstanding `json:"understanding,omitempty"`
}

type QueryUnderstandingRequest struct {
	Query string `json:"query"`
}

type QueryUnderstandingResult struct {
	Understanding domain.QueryUnderstanding `json:"understanding"`
}

type EmbeddingRequest struct {
	Inputs      []string                `json:"inputs"`
	Model       string                  `json:"model,omitempty"`
	Purpose     domain.EmbeddingPurpose `json:"purpose,omitempty"`
	Instruction string                  `json:"instruction,omitempty"`
}

type EmbeddingResult struct {
	Model      string             `json:"model"`
	Dimensions int                `json:"dimensions"`
	Embeddings []domain.Embedding `json:"embeddings"`
}

type RerankRequest struct {
	Query     string                  `json:"query"`
	Documents []domain.RerankDocument `json:"documents"`
	Model     string                  `json:"model,omitempty"`
	TopK      int                     `json:"top_k,omitempty"`
}

type RerankResult struct {
	Model   string                  `json:"model"`
	Results []domain.RankedDocument `json:"results"`
}

type WebSearchRequest struct {
	Query    string `json:"query"`
	TopK     int    `json:"top_k,omitempty"`
	Language string `json:"language,omitempty"`
	Region   string `json:"region,omitempty"`
	SafeMode string `json:"safe_mode,omitempty"`
}

type WebSearchResult struct {
	Results []domain.WebSearchResult `json:"results"`
}

type WebFetchRequest struct {
	URL              string `json:"url"`
	RenderJavaScript bool   `json:"render_javascript,omitempty"`
	ExtractMainText  bool   `json:"extract_main_text,omitempty"`
}

type WebFetchResult struct {
	Resource domain.FetchedResource `json:"resource"`
}

type AgenticSearchRequest struct {
	Query        string `json:"query"`
	Instructions string `json:"instructions,omitempty"`
	MaxSteps     int    `json:"max_steps,omitempty"`
}

type AgenticSearchResult struct {
	Answer  string                   `json:"answer,omitempty"`
	Sources []domain.WebSearchResult `json:"sources,omitempty"`
	TraceID string                   `json:"trace_id,omitempty"`
}

type AgenticFetchRequest struct {
	URL          string `json:"url"`
	Instructions string `json:"instructions,omitempty"`
	MaxSteps     int    `json:"max_steps,omitempty"`
}

type AgenticFetchResult struct {
	Resource domain.FetchedResource `json:"resource"`
	TraceID  string                 `json:"trace_id,omitempty"`
}

type DatabaseStatusRequest struct {
	Collection string
}

type DatabaseStatusResult struct {
	Status              string    `json:"status"`
	Driver              string    `json:"driver"`
	Collection          string    `json:"collection"`
	Metric              string    `json:"metric"`
	Dimensions          int       `json:"dimensions"`
	PointsCount         uint64    `json:"points_count"`
	IndexedVectorsCount uint64    `json:"indexed_vectors_count"`
	SegmentsCount       uint64    `json:"segments_count"`
	CheckedAt           time.Time `json:"checked_at"`
	Detail              string    `json:"detail,omitempty"`
}

type ListCollectionsResult struct {
	DefaultCollection string   `json:"default_collection"`
	Collections       []string `json:"collections"`
}

type ListDatabaseRecordsRequest struct {
	Collection string
	Limit      int
	Cursor     string
	RecordKind string
	DocumentID string
}

type DatabaseRecord struct {
	ID         string         `json:"id"`
	DocumentID string         `json:"document_id,omitempty"`
	ChunkID    string         `json:"chunk_id,omitempty"`
	ParentID   string         `json:"parent_id,omitempty"`
	RecordKind string         `json:"record_kind"`
	Content    string         `json:"content,omitempty"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

type ListDatabaseRecordsResult struct {
	Collection string           `json:"collection"`
	Records    []DatabaseRecord `json:"records"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

type DeleteDatabaseRecordRequest struct {
	Collection string
	ID         string
}

type DeleteDatabaseDocumentRequest struct {
	Collection string
	DocumentID string
}
