package domain

import "time"

type Document struct {
	ID       string          `json:"id,omitempty"`
	URI      string          `json:"uri,omitempty"`
	Title    string          `json:"title,omitempty"`
	Content  string          `json:"content"`
	MIMEType string          `json:"mime_type,omitempty"`
	Source   *DocumentSource `json:"source,omitempty"`
	Metadata map[string]any  `json:"metadata,omitempty"`
}

type PreprocessingOptions struct {
	Strategy string `json:"strategy,omitempty"`
}

type PreprocessedDocument struct {
	Document Document
	Strategy string
	Sections []PreprocessedSection
}

type PreprocessedSection struct {
	Content  string
	Metadata map[string]any
}

type DocumentSource struct {
	Type          string `json:"type,omitempty"`
	URI           string `json:"uri,omitempty"`
	Path          string `json:"path,omitempty"`
	Filename      string `json:"filename,omitempty"`
	FileSize      *int64 `json:"file_size,omitempty"`
	ContentSHA256 string `json:"content_sha256,omitempty"`
	Page          *int   `json:"page,omitempty"`
	Section       string `json:"section,omitempty"`
}

type Chunk struct {
	ID         string         `json:"id"`
	DocumentID string         `json:"document_id"`
	Collection string         `json:"collection"`
	Content    string         `json:"content"`
	Position   int            `json:"position"`
	Start      int            `json:"start"`
	End        int            `json:"end"`
	ParentID   string         `json:"parent_id,omitempty"`
	Parent     *ParentChunk   `json:"-"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

type ParentChunk struct {
	ID         string         `json:"id"`
	DocumentID string         `json:"document_id"`
	Collection string         `json:"collection"`
	Content    string         `json:"content"`
	Position   int            `json:"position"`
	Start      int            `json:"start"`
	End        int            `json:"end"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

type ChunkingOptions struct {
	Strategy   string `json:"strategy,omitempty"`
	Size       int    `json:"size,omitempty"`
	Overlap    int    `json:"overlap,omitempty"`
	ParentSize int    `json:"parent_size,omitempty"`
	MaxTokens  int    `json:"max_tokens,omitempty"`
}

type IngestionTaskStatus string

const (
	IngestionTaskQueued    IngestionTaskStatus = "queued"
	IngestionTaskRunning   IngestionTaskStatus = "running"
	IngestionTaskCompleted IngestionTaskStatus = "completed"
	IngestionTaskFailed    IngestionTaskStatus = "failed"
)

type IngestionTask struct {
	ID                 string              `json:"id"`
	Status             IngestionTaskStatus `json:"status"`
	Collection         string              `json:"collection"`
	DocumentCount      int                 `json:"document_count"`
	ProcessedDocuments int                 `json:"processed_documents"`
	CreatedSummaries   int                 `json:"created_summaries"`
	CreatedParents     int                 `json:"created_parents"`
	CreatedChunks      int                 `json:"created_chunks"`
	DocumentIDs        []string            `json:"document_ids"`
	DocumentTitles     []string            `json:"document_titles,omitempty"`
	Error              string              `json:"error,omitempty"`
	CreatedAt          time.Time           `json:"created_at"`
	StartedAt          *time.Time          `json:"started_at,omitempty"`
	FinishedAt         *time.Time          `json:"finished_at,omitempty"`
}
